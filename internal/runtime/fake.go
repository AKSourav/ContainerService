package runtime

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/aksourav/ecs/internal/model"
)

type FakeRuntime struct {
	mu        sync.Mutex
	sandboxes map[string]*fakeSandbox
	launched  []SandboxSpec
	clock     int64
	cpu       float64

	FailCreate  func(spec SandboxSpec) error
	FailStart   func(taskID, container string) error
	Unhealthy   map[string]bool
	ExitOnStart map[string]int
}

type fakeSandbox struct {
	spec       SandboxSpec
	containers map[string]*ContainerState
	logs       []LogLine
}

func NewFake() *FakeRuntime {
	return &FakeRuntime{
		sandboxes:   map[string]*fakeSandbox{},
		Unhealthy:   map[string]bool{},
		ExitOnStart: map[string]int{},
	}
}

func (f *FakeRuntime) CreateSandbox(ctx context.Context, spec SandboxSpec) error {
	if _, err := StartOrder(spec.Containers); err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.FailCreate != nil {
		if err := f.FailCreate(spec); err != nil {
			return err
		}
	}

	sb := &fakeSandbox{spec: spec, containers: map[string]*ContainerState{}}
	for _, c := range spec.Containers {
		sb.containers[c.Name] = &ContainerState{Name: c.Name, State: StateCreated}
	}
	f.sandboxes[spec.TaskID] = sb
	f.launched = append(f.launched, spec)
	return nil
}

func (f *FakeRuntime) StartContainer(ctx context.Context, taskID, container string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[taskID]
	if !ok {
		return ErrSandboxNotFound
	}
	st, ok := sb.containers[container]
	if !ok {
		return ErrContainerNotFound
	}
	if f.FailStart != nil {
		if err := f.FailStart(taskID, container); err != nil {
			return err
		}
	}

	if code, exits := f.ExitOnStart[container]; exits {
		st.State = StateStopped
		st.ExitCode = &code
		st.Healthy = false
	} else {
		st.State = StateRunning
		st.Healthy = !f.Unhealthy[container]
	}

	f.clock++
	sb.logs = append(sb.logs, LogLine{
		Container: container, Stream: "stdout",
		Line:      "started " + container,
		At:        time.Unix(f.clock, 0).UTC(),
	})
	return nil
}

func (f *FakeRuntime) Probe(ctx context.Context, taskID, container string, hc model.HealthCheck) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[taskID]
	if !ok {
		return false, ErrSandboxNotFound
	}
	st, ok := sb.containers[container]
	if !ok {
		return false, ErrContainerNotFound
	}
	if st.State != StateRunning {
		return false, nil
	}
	healthy := !f.Unhealthy[container]
	st.Healthy = healthy
	return healthy, nil
}

func (f *FakeRuntime) Status(ctx context.Context, taskID string) ([]ContainerState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[taskID]
	if !ok {
		return nil, ErrSandboxNotFound
	}
	out := make([]ContainerState, 0, len(sb.containers))
	for _, c := range sb.spec.Containers {
		if st, ok := sb.containers[c.Name]; ok {
			out = append(out, *st)
		}
	}
	return out, nil
}

func (f *FakeRuntime) Metrics(ctx context.Context, taskID string) (TaskMetrics, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[taskID]
	if !ok {
		return TaskMetrics{}, ErrSandboxNotFound
	}
	return TaskMetrics{
		CPUPercent:  f.cpu,
		MemoryBytes: int64(sb.spec.Memory) * 1024 * 1024 / 2,
	}, nil
}

func (f *FakeRuntime) DrainLogs(ctx context.Context, taskID string) ([]LogLine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[taskID]
	if !ok {
		return nil, ErrSandboxNotFound
	}
	out := sb.logs
	sb.logs = nil
	return out, nil
}

func (f *FakeRuntime) Stop(ctx context.Context, taskID string, timeout time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.sandboxes[taskID]; !ok {
		return ErrSandboxNotFound
	}
	delete(f.sandboxes, taskID)
	return nil
}

func (f *FakeRuntime) Exec(ctx context.Context, taskID, container string, cmd []string, io ExecIO) (int, error) {
	f.mu.Lock()
	sb, ok := f.sandboxes[taskID]
	f.mu.Unlock()

	if !ok {
		return 0, ErrSandboxNotFound
	}
	if _, ok := sb.containers[container]; !ok {
		return 0, ErrContainerNotFound
	}
	if io.Stdout != nil {
		fmt.Fprintf(io.Stdout, "fake exec %s/%s: %v\n", taskID, container, cmd)
	}
	return 0, nil
}

func (f *FakeRuntime) Close() error { return nil }

var _ NodeRuntime = (*FakeRuntime)(nil)

func (f *FakeRuntime) Launched() []SandboxSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]SandboxSpec, len(f.launched))
	copy(out, f.launched)
	return out
}

func (f *FakeRuntime) KillContainer(taskID, container string, exitCode int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sb, ok := f.sandboxes[taskID]
	if !ok {
		return
	}
	if st, ok := sb.containers[container]; ok {
		st.State = StateStopped
		st.ExitCode = &exitCode
		st.Healthy = false
	}
}

func (f *FakeRuntime) Vanish(taskID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sandboxes, taskID)
}

func (f *FakeRuntime) SetCPU(percent float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cpu = percent
}

func (f *FakeRuntime) SetUnhealthy(container string, unhealthy bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Unhealthy[container] = unhealthy
}
