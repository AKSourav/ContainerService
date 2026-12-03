package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/aksourav/ecs/internal/model"
	"github.com/aksourav/ecs/internal/netns"
	"github.com/aksourav/ecs/internal/runtime"
	"github.com/aksourav/ecs/internal/store"
	"github.com/aksourav/ecs/internal/volume"
)

type Agent struct {
	nodeID   string
	store    *store.Store
	rt       runtime.NodeRuntime
	log      *slog.Logger
	interval time.Duration
	volRoot  string
	vols     volume.Manager
	net      netns.Network
	creds    *credentialVendor

	mu       sync.Mutex
	inflight map[string]bool
	failures map[string]int
}

type Config struct {
	NodeID     string
	Interval   time.Duration
	VolumeRoot string
	Volumes    volume.Manager
	Network    netns.Network
	SigningKey []byte
}

func New(cfg Config, s *store.Store, rt runtime.NodeRuntime, log *slog.Logger) *Agent {
	if cfg.Interval <= 0 {
		cfg.Interval = time.Second
	}
	if cfg.VolumeRoot == "" {
		cfg.VolumeRoot = "/var/lib/ecs/volumes"
	}
	if cfg.Volumes == nil {
		cfg.Volumes = volume.NewDirManager(cfg.VolumeRoot)
	}
	if cfg.Network == nil {
		cfg.Network = netns.NewFake()
	}
	return &Agent{
		nodeID:   cfg.NodeID,
		store:    s,
		rt:       rt,
		log:      log,
		interval: cfg.Interval,
		volRoot:  cfg.VolumeRoot,
		vols:     cfg.Volumes,
		net:      cfg.Network,
		creds:    newCredentialVendor(cfg.SigningKey, 15*time.Minute),
		inflight: map[string]bool{},
		failures: map[string]int{},
	}
}

func (a *Agent) Run(ctx context.Context) error {
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()

	for {
		if err := a.Converge(ctx); err != nil && !errors.Is(err, context.Canceled) {
			a.log.Error("converge failed", "err", err)
		}
		if err := a.store.Heartbeat(ctx, a.nodeID); err != nil {
			a.log.Warn("heartbeat failed", "err", err)
		}
		select {
		case <-ctx.Done():
			a.drainInflight()
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (a *Agent) Converge(ctx context.Context) error {
	tasks, err := a.store.TasksForNode(ctx, a.nodeID)
	if err != nil {
		return fmt.Errorf("list tasks: %w", err)
	}
	for _, t := range tasks {
		if err := a.converge(ctx, t); err != nil {
			a.log.Error("task converge failed", "task", t.ID, "err", err)
		}
	}
	return nil
}

func (a *Agent) converge(ctx context.Context, t model.Task) error {
	if a.busy(t.ID) {
		return nil
	}
	if t.DesiredState == model.TaskStopped {
		if t.State == model.TaskStopped {
			return nil
		}
		return a.stop(ctx, t, "stopped by desired state")
	}

	switch t.State {
	case model.TaskProvisioning:
		a.spawn(t.ID, func(bg context.Context) { a.launch(bg, t) })
		return nil
	case model.TaskPending, model.TaskActivating:
		return nil
	case model.TaskRunning:
		return a.observe(ctx, t)
	}
	return nil
}

func (a *Agent) launch(ctx context.Context, t model.Task) {
	defer a.done(t.ID)

	def, err := a.store.TaskDefinition(ctx, t.TenantID, t.TaskDefinitionID)
	if err != nil {
		a.fail(ctx, t, "task definition: "+err.Error())
		return
	}

	if err := a.setState(ctx, t.ID, model.TaskPending, nil, ""); err != nil {
		a.log.Error("set pending", "task", t.ID, "err", err)
		return
	}

	spec, err := a.buildSpec(ctx, t, def.Spec)
	if err != nil {
		a.fail(ctx, t, "build spec: "+err.Error())
		return
	}
	if err := a.rt.CreateSandbox(ctx, spec); err != nil {
		a.fail(ctx, t, "create sandbox: "+err.Error())
		return
	}

	if err := a.setState(ctx, t.ID, model.TaskActivating, nil, spec.IP); err != nil {
		a.log.Error("set activating", "task", t.ID, "err", err)
	}

	ordered, err := runtime.StartOrder(def.Spec.Containers)
	if err != nil {
		a.teardownAndFail(ctx, t, def.Spec, "start order: "+err.Error())
		return
	}

	for _, c := range ordered {
		if err := a.waitForDependencies(ctx, t.ID, c, def.Spec); err != nil {
			a.teardownAndFail(ctx, t, def.Spec, err.Error())
			return
		}
		if err := a.rt.StartContainer(ctx, t.ID, c.Name); err != nil {
			a.teardownAndFail(ctx, t, def.Spec, fmt.Sprintf("start %s: %v", c.Name, err))
			return
		}
	}

	if err := a.waitEssentialHealthy(ctx, t.ID, def.Spec); err != nil {
		a.teardownAndFail(ctx, t, def.Spec, err.Error())
		return
	}

	states, err := a.rt.Status(ctx, t.ID)
	if err != nil {
		a.teardownAndFail(ctx, t, def.Spec, "status: "+err.Error())
		return
	}
	if err := a.store.MarkTaskRunning(ctx, t.ID, toStatuses(states), spec.IP); err != nil {
		a.log.Error("mark running", "task", t.ID, "err", err)
		return
	}
	a.event(ctx, t.TenantID, "TASK_RUNNING", t.ID, fmt.Sprintf("%s started on %s", def.Ref(), a.nodeID))
}

func (a *Agent) waitForDependencies(ctx context.Context, taskID string, c model.Container, spec model.TaskDefinitionSpec) error {
	for _, dep := range c.DependsOn {
		deadline := time.Now().Add(dependencyTimeout(dep.Condition, spec, dep.ContainerName))
		for {
			ok, err := a.dependencySatisfied(ctx, taskID, dep, spec)
			if err != nil {
				return fmt.Errorf("container %s dependency %s: %w", c.Name, dep.ContainerName, err)
			}
			if ok {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("container %s timed out waiting for %s to be %s",
					c.Name, dep.ContainerName, dep.Condition)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	return nil
}

func (a *Agent) dependencySatisfied(ctx context.Context, taskID string, dep model.DependsOn, spec model.TaskDefinitionSpec) (bool, error) {
	states, err := a.rt.Status(ctx, taskID)
	if err != nil {
		return false, err
	}
	var st *runtime.ContainerState
	for i := range states {
		if states[i].Name == dep.ContainerName {
			st = &states[i]
			break
		}
	}
	if st == nil {
		return false, runtime.ErrContainerNotFound
	}

	switch dep.Condition {
	case model.DependStart:
		return st.State == runtime.StateRunning || st.State == runtime.StateStopped, nil
	case model.DependComplete:
		return st.State == runtime.StateStopped, nil
	case model.DependSuccess:
		if st.State != runtime.StateStopped {
			return false, nil
		}
		if st.ExitCode != nil && *st.ExitCode != 0 {
			return false, fmt.Errorf("exited with code %d", *st.ExitCode)
		}
		return true, nil
	case model.DependHealthy:
		if st.State != runtime.StateRunning {
			return false, nil
		}
		hc, ok := healthCheckFor(spec, dep.ContainerName)
		if !ok {
			return true, nil
		}
		return a.rt.Probe(ctx, taskID, dep.ContainerName, hc)
	}
	return true, nil
}

func (a *Agent) waitEssentialHealthy(ctx context.Context, taskID string, spec model.TaskDefinitionSpec) error {
	for _, c := range spec.Containers {
		if !c.Essential || c.HealthCheck == nil {
			continue
		}
		hc := runtime.DefaultHealthCheck(*c.HealthCheck)
		deadline := time.Now().Add(time.Duration(hc.StartPeriod+hc.Interval*hc.Retries) * time.Second)
		for {
			ok, err := a.rt.Probe(ctx, taskID, c.Name, hc)
			if err != nil {
				return fmt.Errorf("probe %s: %w", c.Name, err)
			}
			if ok {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("essential container %s never became healthy", c.Name)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	return nil
}

func (a *Agent) observe(ctx context.Context, t model.Task) error {
	states, err := a.rt.Status(ctx, t.ID)
	if errors.Is(err, runtime.ErrSandboxNotFound) {
		return a.markStopped(ctx, t, nil, "sandbox disappeared")
	}
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}

	def, err := a.store.TaskDefinition(ctx, t.TenantID, t.TaskDefinitionID)
	if err != nil {
		return fmt.Errorf("task definition: %w", err)
	}

	if name, code, down := essentialDown(def.Spec.Containers, states); down {
		reason := fmt.Sprintf("essential container %q exited with code %d", name, code)
		a.rt.Stop(ctx, t.ID, stopTimeout(def.Spec))
		return a.markStopped(ctx, t, states, reason)
	}

	health := a.probeAll(ctx, t, def.Spec, states)
	if health == model.HealthUnhealthy {
		if name, exceeded := a.recordUnhealthy(t.ID, def.Spec, states); exceeded {
			reason := fmt.Sprintf("essential container %q failed its health check", name)
			a.rt.Stop(ctx, t.ID, stopTimeout(def.Spec))
			return a.markStopped(ctx, t, states, reason)
		}
	} else {
		a.clearFailures(t.ID)
	}

	a.sampleMetrics(ctx, t)
	a.shipLogs(ctx, t)

	return a.store.UpdateTaskObservation(ctx, t.ID, toStatuses(states), health)
}

func (a *Agent) probeAll(ctx context.Context, t model.Task, spec model.TaskDefinitionSpec, states []runtime.ContainerState) model.Health {
	result := model.HealthHealthy
	probed := false

	for i := range states {
		hc, ok := healthCheckFor(spec, states[i].Name)
		if !ok {
			continue
		}
		probed = true
		healthy, err := a.rt.Probe(ctx, t.ID, states[i].Name, hc)
		if err != nil {
			a.log.Warn("probe failed", "task", t.ID, "container", states[i].Name, "err", err)
			healthy = false
		}
		states[i].Healthy = healthy
		if !healthy {
			result = model.HealthUnhealthy
		}
	}
	if !probed {
		return model.HealthUnknown
	}
	return result
}

func (a *Agent) recordUnhealthy(taskID string, spec model.TaskDefinitionSpec, states []runtime.ContainerState) (string, bool) {
	for _, st := range states {
		if st.Healthy {
			continue
		}
		hc, ok := healthCheckFor(spec, st.Name)
		if !ok || !isEssential(spec, st.Name) {
			continue
		}
		a.mu.Lock()
		a.failures[taskID+"/"+st.Name]++
		count := a.failures[taskID+"/"+st.Name]
		a.mu.Unlock()
		if count >= hc.Retries {
			return st.Name, true
		}
	}
	return "", false
}

func (a *Agent) clearFailures(taskID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k := range a.failures {
		if len(k) > len(taskID) && k[:len(taskID)] == taskID {
			delete(a.failures, k)
		}
	}
}

func (a *Agent) sampleMetrics(ctx context.Context, t model.Task) {
	m, err := a.rt.Metrics(ctx, t.ID)
	if err != nil {
		return
	}
	if err := a.store.RecordTaskMetrics(ctx, t.ID, m.CPUPercent, m.MemoryBytes, m.RxBytes, m.TxBytes); err != nil {
		a.log.Warn("record metrics failed", "task", t.ID, "err", err)
	}
}

func (a *Agent) shipLogs(ctx context.Context, t model.Task) {
	lines, err := a.rt.DrainLogs(ctx, t.ID)
	if err != nil || len(lines) == 0 {
		return
	}
	batch := make([]store.LogRecord, 0, len(lines))
	for _, l := range lines {
		batch = append(batch, store.LogRecord{
			TenantID: t.TenantID, TaskID: t.ID,
			Container: l.Container, Stream: l.Stream, Line: l.Line, At: l.At,
		})
	}
	if err := a.store.AppendLogs(ctx, batch); err != nil {
		a.log.Warn("ship logs failed", "task", t.ID, "err", err)
	}
}

func (a *Agent) stop(ctx context.Context, t model.Task, reason string) error {
	def, err := a.store.TaskDefinition(ctx, t.TenantID, t.TaskDefinitionID)
	timeout := 30 * time.Second
	var spec model.TaskDefinitionSpec
	if err == nil {
		spec = def.Spec
		timeout = stopTimeout(spec)
	}

	if t.State == model.TaskRunning || t.State == model.TaskActivating {
		if err := a.setState(ctx, t.ID, model.TaskDeactivating, nil, ""); err != nil {
			a.log.Warn("set deactivating", "task", t.ID, "err", err)
		}
		a.shipLogs(ctx, t)
	}
	if err := a.setState(ctx, t.ID, model.TaskStopping, nil, ""); err != nil {
		a.log.Warn("set stopping", "task", t.ID, "err", err)
	}

	states, _ := a.rt.Status(ctx, t.ID)
	if err := a.rt.Stop(ctx, t.ID, timeout); err != nil && !errors.Is(err, runtime.ErrSandboxNotFound) {
		return fmt.Errorf("stop sandbox: %w", err)
	}
	a.releaseResources(ctx, t, spec)
	return a.markStopped(ctx, t, states, reason)
}

func (a *Agent) teardownAndFail(ctx context.Context, t model.Task, spec model.TaskDefinitionSpec, reason string) {
	a.rt.Stop(ctx, t.ID, stopTimeout(spec))
	a.releaseResources(ctx, t, spec)
	a.fail(ctx, t, reason)
}

func (a *Agent) fail(ctx context.Context, t model.Task, reason string) {
	if err := a.store.UpdateTaskState(ctx, t.ID, model.TaskStopped, nil, reason, ""); err != nil {
		a.log.Error("mark failed", "task", t.ID, "err", err)
	}
	a.event(ctx, t.TenantID, "TASK_LAUNCH_FAILED", t.ID, reason)
}

func (a *Agent) markStopped(ctx context.Context, t model.Task, states []runtime.ContainerState, reason string) error {
	if err := a.store.UpdateTaskState(ctx, t.ID, model.TaskStopped, toStatuses(states), reason, ""); err != nil {
		return fmt.Errorf("update state: %w", err)
	}
	a.clearFailures(t.ID)
	a.creds.forget(t.ID)
	a.event(ctx, t.TenantID, "TASK_STOPPED", t.ID, reason)
	return nil
}

func (a *Agent) setState(ctx context.Context, id string, state model.TaskState, states []model.ContainerStatus, ip string) error {
	return a.store.UpdateTaskState(ctx, id, state, states, "", ip)
}

func (a *Agent) buildSpec(ctx context.Context, t model.Task, spec model.TaskDefinitionSpec) (runtime.SandboxSpec, error) {
	secrets, err := a.resolveSecrets(ctx, t.TenantID, spec)
	if err != nil {
		return runtime.SandboxSpec{}, err
	}
	auths, err := a.store.RegistryAuths(ctx, t.TenantID)
	if err != nil {
		return runtime.SandboxSpec{}, err
	}
	rauths := make([]runtime.RegistryAuth, 0, len(auths))
	for _, x := range auths {
		rauths = append(rauths, runtime.RegistryAuth{Registry: x.Registry, Username: x.Username, Password: x.Password})
	}

	vols, err := a.provisionVolumes(ctx, t, spec)
	if err != nil {
		return runtime.SandboxSpec{}, err
	}

	alloc, err := a.net.Setup(ctx, t.ID, t.TenantID, exposedPorts(spec))
	if err != nil {
		return runtime.SandboxSpec{}, fmt.Errorf("network setup: %w", err)
	}
	if alloc.IP != "" && alloc.IP != t.IP {
		if err := a.store.AssignTaskIP(ctx, t.ID, alloc.IP); err != nil {
			a.log.Warn("record task ip failed", "task", t.ID, "err", err)
		}
	}

	return runtime.SandboxSpec{
		TaskID:     t.ID,
		TenantID:   t.TenantID,
		LaunchType: spec.LaunchType,
		CPU:        spec.CPU,
		Memory:     spec.Memory,
		NetNSPath:  alloc.NetNSPath,
		IP:         alloc.IP,
		Volumes:    vols,
		Containers: spec.Containers,
		Secrets:    secrets,
		Auths:      rauths,
	}, nil
}

func (a *Agent) provisionVolumes(ctx context.Context, t model.Task, spec model.TaskDefinitionSpec) ([]runtime.AttachedVolume, error) {
	out := make([]runtime.AttachedVolume, 0, len(spec.Volumes))
	for _, v := range spec.Volumes {
		p, err := a.vols.Provision(ctx, volume.Spec{
			TaskID: t.ID, TenantID: t.TenantID, Name: v.Name, Type: v.Type, SizeGiB: v.SizeGiB,
		})
		if err != nil {
			return nil, fmt.Errorf("provision volume %s: %w", v.Name, err)
		}
		out = append(out, runtime.AttachedVolume{
			Name: p.Name, Type: p.Type, DevicePath: p.DevicePath, HostPath: p.HostPath,
		})
		if err := a.store.CreateVolume(ctx, model.Volume{
			ID: t.ID + "-" + v.Name, TenantID: t.TenantID, TaskID: t.ID, NodeID: a.nodeID,
			Name: v.Name, Type: v.Type, SizeGiB: v.SizeGiB,
			DevicePath: p.DevicePath, HostPath: p.HostPath,
		}); err != nil {
			a.log.Warn("record volume failed", "task", t.ID, "volume", v.Name, "err", err)
		}
	}
	return out, nil
}

func (a *Agent) releaseResources(ctx context.Context, t model.Task, spec model.TaskDefinitionSpec) {
	for _, v := range spec.Volumes {
		if v.Type != model.VolumeBlock {
			continue
		}
		if err := a.vols.Release(ctx, t.ID, v.Name); err != nil {
			a.log.Warn("release volume failed", "task", t.ID, "volume", v.Name, "err", err)
		}
	}
	if err := a.net.Teardown(ctx, t.ID, t.TenantID); err != nil {
		a.log.Warn("network teardown failed", "task", t.ID, "err", err)
	}
	if err := a.store.DeleteVolumesForTask(ctx, t.ID); err != nil {
		a.log.Warn("delete volume records failed", "task", t.ID, "err", err)
	}
}

func exposedPorts(spec model.TaskDefinitionSpec) []int {
	var out []int
	for _, c := range spec.Containers {
		for _, p := range c.PortMappings {
			out = append(out, p.ContainerPort)
		}
	}
	return out
}

func (a *Agent) resolveSecrets(ctx context.Context, tenantID string, spec model.TaskDefinitionSpec) (map[string]map[string]string, error) {
	needed := map[string]bool{}
	for _, c := range spec.Containers {
		for _, ref := range c.Secrets {
			needed[ref] = true
		}
	}
	if len(needed) == 0 {
		return nil, nil
	}
	values, err := a.store.SecretValues(ctx, tenantID, keys(needed))
	if err != nil {
		return nil, fmt.Errorf("resolve secrets: %w", err)
	}

	out := map[string]map[string]string{}
	for _, c := range spec.Containers {
		if len(c.Secrets) == 0 {
			continue
		}
		resolved := map[string]string{}
		for env, ref := range c.Secrets {
			v, ok := values[ref]
			if !ok {
				return nil, fmt.Errorf("container %s references unknown secret %q", c.Name, ref)
			}
			resolved[env] = v
		}
		out[c.Name] = resolved
	}
	return out, nil
}

func (a *Agent) Exec(ctx context.Context, taskID, container string, cmd []string, io runtime.ExecIO) (int, error) {
	return a.rt.Exec(ctx, taskID, container, cmd, io)
}

func (a *Agent) busy(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.inflight[id]
}

func (a *Agent) spawn(id string, fn func(context.Context)) {
	a.mu.Lock()
	if a.inflight[id] {
		a.mu.Unlock()
		return
	}
	a.inflight[id] = true
	a.mu.Unlock()

	go fn(context.Background())
}

func (a *Agent) done(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.inflight, id)
}

func (a *Agent) drainInflight() {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		n := len(a.inflight)
		a.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (a *Agent) event(ctx context.Context, tenantID, kind, subject, message string) {
	err := a.store.AppendEvent(ctx, model.Event{
		TenantID: tenantID, Kind: kind, Subject: subject, Message: message,
	})
	if err != nil {
		a.log.Warn("append event failed", "err", err)
	}
}

func healthCheckFor(spec model.TaskDefinitionSpec, name string) (model.HealthCheck, bool) {
	for _, c := range spec.Containers {
		if c.Name == name && c.HealthCheck != nil {
			return runtime.DefaultHealthCheck(*c.HealthCheck), true
		}
	}
	return model.HealthCheck{}, false
}

func isEssential(spec model.TaskDefinitionSpec, name string) bool {
	for _, c := range spec.Containers {
		if c.Name == name {
			return c.Essential
		}
	}
	return false
}

func essentialDown(containers []model.Container, states []runtime.ContainerState) (string, int, bool) {
	byName := make(map[string]runtime.ContainerState, len(states))
	for _, s := range states {
		byName[s.Name] = s
	}
	for _, c := range containers {
		if !c.Essential {
			continue
		}
		s, ok := byName[c.Name]
		if !ok {
			return c.Name, 0, true
		}
		if s.State == runtime.StateStopped {
			code := 0
			if s.ExitCode != nil {
				code = *s.ExitCode
			}
			return c.Name, code, true
		}
	}
	return "", 0, false
}

func stopTimeout(spec model.TaskDefinitionSpec) time.Duration {
	max := 0
	for _, c := range spec.Containers {
		if c.StopTimeout > max {
			max = c.StopTimeout
		}
	}
	if max <= 0 {
		max = 30
	}
	if max > 120 {
		max = 120
	}
	return time.Duration(max) * time.Second
}

func dependencyTimeout(cond model.DependCondition, spec model.TaskDefinitionSpec, target string) time.Duration {
	if cond == model.DependHealthy {
		if hc, ok := healthCheckFor(spec, target); ok {
			return time.Duration(hc.StartPeriod+hc.Interval*hc.Retries+10) * time.Second
		}
	}
	return 120 * time.Second
}

func toStatuses(states []runtime.ContainerState) []model.ContainerStatus {
	out := make([]model.ContainerStatus, 0, len(states))
	for _, s := range states {
		out = append(out, model.ContainerStatus{
			Name: s.Name, State: s.State, ExitCode: s.ExitCode, Healthy: s.Healthy,
		})
	}
	return out
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (a *Agent) WaitIdle(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		n := len(a.inflight)
		a.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
