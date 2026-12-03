package controller_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/aksourav/ecs/internal/agent"
	"github.com/aksourav/ecs/internal/controller"
	"github.com/aksourav/ecs/internal/model"
	"github.com/aksourav/ecs/internal/runtime"
	"github.com/aksourav/ecs/internal/secrets"
	"github.com/aksourav/ecs/internal/store"
)

const nodeID = "node-test"

func mustBox() *secrets.Box {
	b, err := secrets.FromPassphrase("test-master-key")
	if err != nil {
		panic(err)
	}
	return b
}

func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run store-backed tests")
	}
	return dsn
}

type harness struct {
	store *store.Store
	ctrl  *controller.Controller
	agent *agent.Agent
	rt    *runtime.FakeRuntime
	tenant string
	ctx   context.Context
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	st, err := store.Open(ctx, testDSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)

	st.SetCrypto(mustBox())
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := st.Reset(ctx); err != nil {
		t.Fatalf("reset: %v", err)
	}

	tenant := model.Tenant{ID: "tenant-acme", Name: "acme"}
	quota := model.Quota{TenantID: tenant.ID, MaxCPU: 16000, MaxMemory: 32768, MaxTasks: 20, MaxVolumeGiB: 500}
	if err := st.CreateTenant(ctx, tenant, quota); err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	err = st.UpsertNode(ctx, model.Node{
		ID: nodeID, CPUCapacity: 16000, MemoryCapacity: 32768,
		CPUAllocatable: 16000, MemoryAllocatable: 32768, Status: "ACTIVE",
	})
	if err != nil {
		t.Fatalf("register node: %v", err)
	}

	rt := runtime.NewFake()
	return &harness{
		store:  st,
		ctrl:   controller.New(st, log, time.Second),
		agent:  agent.New(agent.Config{NodeID: nodeID, VolumeRoot: t.TempDir()}, st, rt, log),
		rt:     rt,
		tenant: tenant.ID,
		ctx:    ctx,
	}
}

func (h *harness) settle(t *testing.T, rounds int) {
	t.Helper()
	for i := 0; i < rounds; i++ {
		if err := h.ctrl.ReconcileAll(h.ctx); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		if err := h.agent.Converge(h.ctx); err != nil {
			t.Fatalf("converge: %v", err)
		}
		h.agent.WaitIdle(2 * time.Second)
	}
}

func (h *harness) running(t *testing.T, serviceID string) []model.Task {
	t.Helper()
	tasks, err := h.store.TasksForService(h.ctx, serviceID)
	if err != nil {
		t.Fatalf("tasks: %v", err)
	}
	var out []model.Task
	for _, task := range tasks {
		if task.State == model.TaskRunning {
			out = append(out, task)
		}
	}
	return out
}

func spec() model.TaskDefinitionSpec {
	return model.TaskDefinitionSpec{
		Family:     "acme-api",
		LaunchType: model.LaunchKata,
		CPU:        1024,
		Memory:     2048,
		Volumes: []model.VolumeSpec{
			{Name: "api-data", Type: model.VolumeBlock, SizeGiB: 20},
			{Name: "shared", Type: model.VolumeVirtioFS},
		},
		Containers: []model.Container{
			{
				Name: "api", Image: "registry/api@sha256:aa", Essential: true,
				PortMappings: []model.PortMapping{{ContainerPort: 8080}},
				MountPoints: []model.MountPoint{
					{SourceVolume: "api-data", ContainerPath: "/var/lib/api"},
					{SourceVolume: "shared", ContainerPath: "/shared"},
				},
			},
			{
				Name: "worker", Image: "registry/worker@sha256:bb",
				DependsOn:   []model.DependsOn{{ContainerName: "api", Condition: model.DependHealthy}},
				MountPoints: []model.MountPoint{{SourceVolume: "shared", ContainerPath: "/shared", ReadOnly: true}},
			},
			{Name: "cache", Image: "redis@sha256:cc", PortMappings: []model.PortMapping{{ContainerPort: 6379}}},
		},
	}
}

func (h *harness) service(t *testing.T, desired int) model.Service {
	t.Helper()
	def, err := h.store.RegisterTaskDefinition(h.ctx, h.tenant, "td-1", spec())
	if err != nil {
		t.Fatalf("register task definition: %v", err)
	}
	svc, err := h.store.CreateService(h.ctx, model.Service{
		ID: "svc-1", TenantID: h.tenant, Name: "api",
		TaskDefinitionID: def.ID, DesiredCount: desired,
		Deployment: model.DefaultDeploymentConfig(),
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	return svc
}

func TestServiceConvergesToDesiredCount(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 3)

	h.settle(t, 2)

	tasks := h.running(t, svc.ID)
	if len(tasks) != 3 {
		t.Fatalf("expected 3 running tasks, got %d", len(tasks))
	}
	for _, task := range tasks {
		if task.NodeID != nodeID {
			t.Errorf("task %s placed on %q, want %q", task.ID, task.NodeID, nodeID)
		}
		if len(task.Containers) != 3 {
			t.Errorf("task %s has %d containers, want 3", task.ID, len(task.Containers))
		}
	}
}

func TestEachReplicaIsItsOwnSandbox(t *testing.T) {
	h := newHarness(t)
	h.service(t, 3)
	h.settle(t, 2)

	launched := h.rt.Launched()
	if len(launched) != 3 {
		t.Fatalf("expected 3 sandboxes for 3 replicas, got %d", len(launched))
	}

	devices := map[string]string{}
	for _, sb := range launched {
		if len(sb.Containers) != 3 {
			t.Errorf("sandbox %s has %d containers, want 3", sb.TaskID, len(sb.Containers))
		}
		vol, ok := sb.Volume("api-data")
		if !ok {
			t.Fatalf("sandbox %s is missing the api-data volume", sb.TaskID)
		}
		if prev, clash := devices[vol.DevicePath]; clash {
			t.Fatalf("replicas %s and %s share block device %s; a block device has one writer",
				prev, sb.TaskID, vol.DevicePath)
		}
		devices[vol.DevicePath] = sb.TaskID
	}
}

func TestReplacesTaskKilledOutOfBand(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 2)
	h.settle(t, 2)

	before := h.running(t, svc.ID)
	if len(before) != 2 {
		t.Fatalf("setup: expected 2 running tasks, got %d", len(before))
	}

	h.rt.Vanish(before[0].ID)
	h.settle(t, 3)

	after := h.running(t, svc.ID)
	if len(after) != 2 {
		t.Fatalf("expected the controller to restore 2 tasks, got %d", len(after))
	}
	for _, task := range after {
		if task.ID == before[0].ID {
			t.Fatalf("task %s vanished from the runtime but is still reported running", task.ID)
		}
	}
}

func TestEssentialContainerExitStopsTask(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 1)
	h.settle(t, 2)

	tasks := h.running(t, svc.ID)
	if len(tasks) != 1 {
		t.Fatalf("setup: expected 1 running task, got %d", len(tasks))
	}
	killed := tasks[0].ID

	h.rt.KillContainer(killed, "api", 137)
	if err := h.agent.Converge(h.ctx); err != nil {
		t.Fatalf("converge: %v", err)
	}

	task, err := h.store.Task(h.ctx, h.tenant, killed)
	if err != nil {
		t.Fatalf("task: %v", err)
	}
	if task.State != model.TaskStopped {
		t.Fatalf("expected task STOPPED after essential container exit, got %s", task.State)
	}
	if task.StoppedReason == "" {
		t.Error("stopped task must carry a reason")
	}
}

func TestNonEssentialContainerExitLeavesTaskRunning(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 1)
	h.settle(t, 2)

	tasks := h.running(t, svc.ID)
	killed := tasks[0].ID

	h.rt.KillContainer(killed, "worker", 1)
	if err := h.agent.Converge(h.ctx); err != nil {
		t.Fatalf("converge: %v", err)
	}

	task, err := h.store.Task(h.ctx, h.tenant, killed)
	if err != nil {
		t.Fatalf("task: %v", err)
	}
	if task.State != model.TaskRunning {
		t.Fatalf("a non-essential container exiting must not stop the task, got %s", task.State)
	}
}

func TestScaleDown(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 3)
	h.settle(t, 2)

	if _, err := h.store.UpdateService(h.ctx, h.tenant, svc.ID, 1, svc.TaskDefinitionID); err != nil {
		t.Fatalf("update service: %v", err)
	}
	h.settle(t, 3)

	if got := len(h.running(t, svc.ID)); got != 1 {
		t.Fatalf("expected 1 running task after scale-in, got %d", got)
	}
}

func TestQuotaRejectedBeforePlacement(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 3)

	if err := h.store.Reset(h.ctx); err != nil {
		t.Fatalf("reset: %v", err)
	}
	h = newHarness(t)
	svc = h.service(t, 3)

	quota := model.Quota{TenantID: h.tenant, MaxCPU: 1024, MaxMemory: 2048, MaxTasks: 1, MaxVolumeGiB: 500}
	if _, err := h.store.Pool().Exec(h.ctx,
		`UPDATE quotas SET max_cpu=$2, max_memory=$3, max_tasks=$4 WHERE tenant_id=$1`,
		quota.TenantID, quota.MaxCPU, quota.MaxMemory, quota.MaxTasks); err != nil {
		t.Fatalf("tighten quota: %v", err)
	}

	h.settle(t, 2)

	tasks := h.running(t, svc.ID)
	if len(tasks) != 1 {
		t.Fatalf("quota allows 1 task, got %d running", len(tasks))
	}

	events, err := h.store.ListEvents(h.ctx, h.tenant, 50)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	found := false
	for _, e := range events {
		if e.Kind == "QUOTA_EXCEEDED" {
			found = true
		}
	}
	if !found {
		t.Error("expected a QUOTA_EXCEEDED event when admission rejects a task")
	}
}

func TestLaunchFailureMarksTaskStopped(t *testing.T) {
	h := newHarness(t)
	h.rt.FailCreate = func(runtime.SandboxSpec) error { return errors.New("CannotPullContainerError") }

	svc := h.service(t, 1)
	h.settle(t, 2)

	if got := len(h.running(t, svc.ID)); got != 0 {
		t.Fatalf("expected no running tasks when launch fails, got %d", got)
	}

	tasks, err := h.store.ListTasks(h.ctx, h.tenant)
	if err != nil {
		t.Fatalf("tasks: %v", err)
	}
	if len(tasks) == 0 {
		t.Fatal("expected a stopped task recording the launch failure")
	}
	if tasks[0].StoppedReason == "" {
		t.Error("failed launch must record a stopped reason")
	}
}

func TestContainerStartOrderFollowsDependsOn(t *testing.T) {
	ordered, err := runtime.StartOrder(spec().Containers)
	if err != nil {
		t.Fatalf("start order: %v", err)
	}
	pos := map[string]int{}
	for i, c := range ordered {
		pos[c.Name] = i
	}
	if pos["api"] > pos["worker"] {
		t.Fatalf("worker dependsOn api, so api must start first: %v", names(ordered))
	}
}

func names(cs []model.Container) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return out
}
