//go:build linux

package runtime

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aksourav/ecs/internal/model"
	"github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/containers"
	"github.com/containerd/containerd/v2/pkg/cio"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/containerd/v2/pkg/oci"
	"github.com/containerd/errdefs"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

const (
	annotationContainerType = "io.katacontainers.pkg.oci.container_type"
	annotationSandboxID     = "io.katacontainers.pkg.oci.sandbox_id"
	annotationCRIType       = "io.kubernetes.cri.container-type"
	annotationCRISandboxID  = "io.kubernetes.cri.sandbox-id"

	containerTypeSandbox   = "pod_sandbox"
	containerTypeContainer = "pod_container"

	runtimeKata = "io.containerd.kata.v2"
	runtimeRunc = "io.containerd.runc.v2"

	snapshotterDevmapper = "devmapper"
	snapshotterOverlay   = "overlayfs"
)

type ContainerdConfig struct {
	Address    string
	KataConfig string
	LogRoot    string
}

type Containerd struct {
	client *client.Client
	cfg    ContainerdConfig
	log    *slog.Logger

	mu    sync.Mutex
	state map[string]*sandbox
}

type sandbox struct {
	spec       SandboxSpec
	containers map[string]*liveContainer
	order      []string
	logOffsets map[string]int64
	lastCPU    cpuSample
}

type liveContainer struct {
	name      string
	container client.Container
	task      client.Task
	started   bool
}

func NewContainerd(cfg ContainerdConfig, log *slog.Logger) (*Containerd, error) {
	if cfg.Address == "" {
		cfg.Address = "/run/containerd/containerd.sock"
	}
	if cfg.KataConfig == "" {
		cfg.KataConfig = "/opt/kata/share/defaults/kata-containers/configuration-clh.toml"
	}
	if cfg.LogRoot == "" {
		cfg.LogRoot = "/var/log/ecs"
	}
	c, err := client.New(cfg.Address)
	if err != nil {
		return nil, fmt.Errorf("connect containerd at %s: %w", cfg.Address, err)
	}
	return &Containerd{client: c, cfg: cfg, log: log, state: map[string]*sandbox{}}, nil
}

func (c *Containerd) Close() error { return c.client.Close() }

func (c *Containerd) CreateSandbox(ctx context.Context, spec SandboxSpec) error {
	ordered, err := StartOrder(spec.Containers)
	if err != nil {
		return err
	}
	if len(ordered) == 0 {
		return errors.New("task has no containers")
	}

	ctx = namespaces.WithNamespace(ctx, TenantNamespace(spec.TenantID))
	sb := &sandbox{
		spec:       spec,
		containers: map[string]*liveContainer{},
		logOffsets: map[string]int64{},
	}

	if err := os.MkdirAll(filepath.Join(c.cfg.LogRoot, spec.TaskID), 0o750); err != nil {
		return fmt.Errorf("log dir: %w", err)
	}

	for i, def := range ordered {
		live, err := c.createContainer(ctx, spec, def, i == 0)
		if err != nil {
			c.teardown(ctx, sb)
			return fmt.Errorf("container %s: %w", def.Name, err)
		}
		sb.containers[def.Name] = live
		sb.order = append(sb.order, def.Name)
	}

	c.mu.Lock()
	c.state[spec.TaskID] = sb
	c.mu.Unlock()
	return nil
}

func (c *Containerd) createContainer(ctx context.Context, spec SandboxSpec, def model.Container, isSandbox bool) (*liveContainer, error) {
	image, err := c.pull(ctx, spec, def.Image)
	if err != nil {
		return nil, err
	}

	id := containerID(spec.TaskID, def.Name)
	env := envSlice(def.Environment)
	if sec, ok := spec.Secrets[def.Name]; ok {
		env = append(env, envSlice(sec)...)
	}

	opts := []oci.SpecOpts{
		oci.WithImageConfig(image),
		oci.WithEnv(env),
		oci.WithMemoryLimit(uint64(memoryBytes(def.Memory, spec.Memory))),
		withMounts(spec, def),
		withAnnotations(spec.TaskID, isSandbox),
	}
	if len(def.Command) > 0 {
		opts = append(opts, oci.WithProcessArgs(def.Command...))
	}
	if spec.NetNSPath != "" {
		opts = append(opts, oci.WithLinuxNamespace(specs.LinuxNamespace{
			Type: specs.NetworkNamespace,
			Path: spec.NetNSPath,
		}))
	}

	container, err := c.client.NewContainer(ctx, id,
		client.WithSnapshotter(snapshotterFor(spec.LaunchType)),
		client.WithNewSnapshot(id+"-rootfs", image),
		client.WithNewSpec(opts...),
		client.WithRuntime(runtimeFor(spec.LaunchType), c.runtimeOptions(spec.LaunchType)),
		client.WithContainerLabels(map[string]string{
			"ecs.task": spec.TaskID, "ecs.tenant": spec.TenantID, "ecs.container": def.Name,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("create: %w", err)
	}

	task, err := container.NewTask(ctx, c.logIO(spec.TaskID, def.Name))
	if err != nil {
		container.Delete(ctx, client.WithSnapshotCleanup)
		return nil, fmt.Errorf("create task: %w", err)
	}
	return &liveContainer{name: def.Name, container: container, task: task}, nil
}

func (c *Containerd) pull(ctx context.Context, spec SandboxSpec, ref string) (client.Image, error) {
	opts := []client.RemoteOpt{
		client.WithPullUnpack,
		client.WithPullSnapshotter(snapshotterFor(spec.LaunchType)),
	}
	if resolver, ok := c.resolverFor(spec, ref); ok {
		opts = append(opts, client.WithResolver(resolver))
	}
	image, err := c.client.Pull(ctx, ref, opts...)
	if err != nil {
		return nil, fmt.Errorf("pull %s: %w", ref, err)
	}
	return image, nil
}

func (c *Containerd) StartContainer(ctx context.Context, taskID, container string) error {
	c.mu.Lock()
	sb, ok := c.state[taskID]
	c.mu.Unlock()
	if !ok {
		return ErrSandboxNotFound
	}
	lc, ok := sb.containers[container]
	if !ok {
		return ErrContainerNotFound
	}

	ctx = namespaces.WithNamespace(ctx, TenantNamespace(sb.spec.TenantID))
	if err := lc.task.Start(ctx); err != nil {
		return fmt.Errorf("start %s: %w", container, err)
	}
	lc.started = true
	return nil
}

func (c *Containerd) Probe(ctx context.Context, taskID, container string, hc model.HealthCheck) (bool, error) {
	if len(hc.Command) == 0 {
		return true, nil
	}
	cmd := hc.Command
	if strings.EqualFold(cmd[0], "CMD-SHELL") {
		cmd = []string{"/bin/sh", "-c", strings.Join(cmd[1:], " ")}
	} else if strings.EqualFold(cmd[0], "CMD") {
		cmd = cmd[1:]
	}

	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(hc.Timeout)*time.Second)
	defer cancel()

	code, err := c.Exec(probeCtx, taskID, container, cmd, ExecIO{})
	if err != nil {
		return false, nil
	}
	return code == 0, nil
}

func (c *Containerd) Status(ctx context.Context, taskID string) ([]ContainerState, error) {
	c.mu.Lock()
	sb, ok := c.state[taskID]
	c.mu.Unlock()
	if !ok {
		return nil, ErrSandboxNotFound
	}

	ctx = namespaces.WithNamespace(ctx, TenantNamespace(sb.spec.TenantID))
	out := make([]ContainerState, 0, len(sb.order))
	for _, name := range sb.order {
		lc := sb.containers[name]
		st := ContainerState{Name: name, State: StateCreated}
		if !lc.started {
			out = append(out, st)
			continue
		}
		status, err := lc.task.Status(ctx)
		switch {
		case errdefs.IsNotFound(err):
			st.State = StateStopped
		case err != nil:
			return nil, fmt.Errorf("status %s: %w", name, err)
		default:
			st.State = mapStatus(status.Status)
			if st.State == StateStopped {
				code := int(status.ExitStatus)
				st.ExitCode = &code
			}
			st.Healthy = st.State == StateRunning
		}
		out = append(out, st)
	}
	return out, nil
}

func (c *Containerd) Metrics(ctx context.Context, taskID string) (TaskMetrics, error) {
	c.mu.Lock()
	sb, ok := c.state[taskID]
	c.mu.Unlock()
	if !ok {
		return TaskMetrics{}, ErrSandboxNotFound
	}

	ctx = namespaces.WithNamespace(ctx, TenantNamespace(sb.spec.TenantID))
	var out TaskMetrics
	var usec int64
	for _, name := range sb.order {
		lc := sb.containers[name]
		if !lc.started {
			continue
		}
		m, err := lc.task.Metrics(ctx)
		if err != nil || m == nil {
			continue
		}
		cpuUsec, mem := decodeMetrics(m)
		usec += int64(cpuUsec)
		out.MemoryBytes += mem
	}

	now := time.Now()
	c.mu.Lock()
	prev := sb.lastCPU
	sb.lastCPU = cpuSample{usec: usec, at: now}
	c.mu.Unlock()

	if !prev.at.IsZero() && usec >= prev.usec {
		elapsed := now.Sub(prev.at).Microseconds()
		if elapsed > 0 {
			cores := float64(sb.spec.CPU) / 1024
			if cores <= 0 {
				cores = 1
			}
			out.CPUPercent = float64(usec-prev.usec) / float64(elapsed) / cores * 100
		}
	}
	return out, nil
}

func (c *Containerd) DrainLogs(ctx context.Context, taskID string) ([]LogLine, error) {
	c.mu.Lock()
	sb, ok := c.state[taskID]
	c.mu.Unlock()
	if !ok {
		return nil, ErrSandboxNotFound
	}

	var out []LogLine
	for _, name := range sb.order {
		path := c.logPath(taskID, name)
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		offset := sb.logOffsets[name]
		if _, err := f.Seek(offset, 0); err != nil {
			f.Close()
			continue
		}
		scanner := bufio.NewScanner(f)
		read := offset
		for scanner.Scan() {
			line := scanner.Text()
			read += int64(len(line)) + 1
			out = append(out, LogLine{
				Container: name, Stream: "stdout", Line: line, At: time.Now().UTC(),
			})
			if len(out) >= 2000 {
				break
			}
		}
		sb.logOffsets[name] = read
		f.Close()
	}
	return out, nil
}

func (c *Containerd) Stop(ctx context.Context, taskID string, timeout time.Duration) error {
	c.mu.Lock()
	sb, ok := c.state[taskID]
	delete(c.state, taskID)
	c.mu.Unlock()
	if !ok {
		return ErrSandboxNotFound
	}

	ctx = namespaces.WithNamespace(ctx, TenantNamespace(sb.spec.TenantID))
	c.gracefulStop(ctx, sb, timeout)
	c.teardown(ctx, sb)
	return nil
}

func (c *Containerd) gracefulStop(ctx context.Context, sb *sandbox, timeout time.Duration) {
	for i := len(sb.order) - 1; i >= 0; i-- {
		lc := sb.containers[sb.order[i]]
		if lc == nil || !lc.started {
			continue
		}
		exited, err := lc.task.Wait(ctx)
		if err != nil {
			continue
		}
		if err := lc.task.Kill(ctx, syscallSIGTERM); err != nil && !errdefs.IsNotFound(err) {
			c.log.Warn("sigterm failed", "container", lc.name, "err", err)
		}
		select {
		case <-exited:
		case <-time.After(timeout):
			if err := lc.task.Kill(ctx, syscallSIGKILL); err != nil && !errdefs.IsNotFound(err) {
				c.log.Warn("sigkill failed", "container", lc.name, "err", err)
			}
			<-exited
		}
	}
}

func (c *Containerd) teardown(ctx context.Context, sb *sandbox) {
	for i := len(sb.order) - 1; i >= 0; i-- {
		lc := sb.containers[sb.order[i]]
		if lc == nil {
			continue
		}
		if lc.task != nil {
			if _, err := lc.task.Delete(ctx, client.WithProcessKill); err != nil && !errdefs.IsNotFound(err) {
				c.log.Warn("delete task failed", "container", lc.name, "err", err)
			}
		}
		if lc.container != nil {
			if err := lc.container.Delete(ctx, client.WithSnapshotCleanup); err != nil && !errdefs.IsNotFound(err) {
				c.log.Warn("delete container failed", "container", lc.name, "err", err)
			}
		}
	}
}

func (c *Containerd) Exec(ctx context.Context, taskID, container string, cmd []string, eio ExecIO) (int, error) {
	c.mu.Lock()
	sb, ok := c.state[taskID]
	c.mu.Unlock()
	if !ok {
		return 0, ErrSandboxNotFound
	}
	lc, ok := sb.containers[container]
	if !ok {
		return 0, ErrContainerNotFound
	}
	if !lc.started {
		return 0, fmt.Errorf("container %q is not running", container)
	}

	ctx = namespaces.WithNamespace(ctx, TenantNamespace(sb.spec.TenantID))
	spec, err := lc.container.Spec(ctx)
	if err != nil {
		return 0, fmt.Errorf("spec: %w", err)
	}

	process := *spec.Process
	process.Args = cmd
	process.Terminal = eio.TTY

	streams := []cio.Opt{cio.WithStreams(eio.Stdin, eio.Stdout, eio.Stderr)}
	if eio.TTY {
		streams = append(streams, cio.WithTerminal)
	}

	execID := "exec-" + randomSuffix()
	p, err := lc.task.Exec(ctx, execID, &process, cio.NewCreator(streams...))
	if err != nil {
		return 0, fmt.Errorf("exec: %w", err)
	}
	defer p.Delete(context.WithoutCancel(ctx))

	exited, err := p.Wait(ctx)
	if err != nil {
		return 0, fmt.Errorf("wait: %w", err)
	}
	if err := p.Start(ctx); err != nil {
		return 0, fmt.Errorf("start exec: %w", err)
	}

	select {
	case status := <-exited:
		return int(status.ExitCode()), status.Error()
	case <-ctx.Done():
		p.Kill(context.WithoutCancel(ctx), syscallSIGKILL)
		return 0, ctx.Err()
	}
}

func withAnnotations(sandboxID string, isSandbox bool) oci.SpecOpts {
	kind, criKind := containerTypeContainer, "container"
	if isSandbox {
		kind, criKind = containerTypeSandbox, "sandbox"
	}
	return func(_ context.Context, _ oci.Client, _ *containers.Container, s *specs.Spec) error {
		if s.Annotations == nil {
			s.Annotations = map[string]string{}
		}
		s.Annotations[annotationContainerType] = kind
		s.Annotations[annotationSandboxID] = sandboxID
		s.Annotations[annotationCRIType] = criKind
		s.Annotations[annotationCRISandboxID] = sandboxID
		return nil
	}
}

func withMounts(spec SandboxSpec, def model.Container) oci.SpecOpts {
	return func(_ context.Context, _ oci.Client, _ *containers.Container, s *specs.Spec) error {
		for _, mp := range def.MountPoints {
			vol, ok := spec.Volume(mp.SourceVolume)
			if !ok {
				return fmt.Errorf("container %s references unknown volume %s", def.Name, mp.SourceVolume)
			}
			options := []string{"rbind"}
			if mp.ReadOnly {
				options = append(options, "ro")
			} else {
				options = append(options, "rw")
			}
			m := specs.Mount{Destination: mp.ContainerPath, Type: "bind", Options: options}
			switch vol.Type {
			case model.VolumeBlock:
				m.Source = vol.DevicePath
			case model.VolumeVirtioFS:
				m.Source = vol.HostPath
			default:
				return fmt.Errorf("volume %s has unsupported type %s", vol.Name, vol.Type)
			}
			s.Mounts = append(s.Mounts, m)
		}
		return nil
	}
}

func (c *Containerd) runtimeOptions(lt model.LaunchType) any {
	if lt != model.LaunchKata {
		return nil
	}
	return &kataOptions{ConfigPath: c.cfg.KataConfig}
}

func (c *Containerd) logPath(taskID, container string) string {
	return filepath.Join(c.cfg.LogRoot, taskID, container+".log")
}

func (c *Containerd) logIO(taskID, container string) cio.Creator {
	return cio.LogFile(c.logPath(taskID, container))
}

func runtimeFor(lt model.LaunchType) string {
	if lt == model.LaunchRunc {
		return runtimeRunc
	}
	return runtimeKata
}

func snapshotterFor(lt model.LaunchType) string {
	if lt == model.LaunchRunc {
		return snapshotterOverlay
	}
	return snapshotterDevmapper
}

func TenantNamespace(tenantID string) string { return "tenant-" + tenantID }

func containerID(taskID, container string) string { return taskID + "-" + container }

func envSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

func memoryBytes(container, task int) int {
	m := container
	if m <= 0 {
		m = task
	}
	return m * 1024 * 1024
}

func mapStatus(s client.ProcessStatus) string {
	switch s {
	case client.Running:
		return StateRunning
	case client.Created, client.Paused, client.Pausing:
		return StateCreated
	default:
		return StateStopped
	}
}

func randomSuffix() string {
	return strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
}

var _ NodeRuntime = (*Containerd)(nil)
