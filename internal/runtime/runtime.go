package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aksourav/ecs/internal/model"
)

var (
	ErrSandboxNotFound   = errors.New("sandbox not found")
	ErrContainerNotFound = errors.New("container not found")
)

type AttachedVolume struct {
	Name       string
	Type       model.VolumeType
	DevicePath string
	HostPath   string
}

type RegistryAuth struct {
	Registry string
	Username string
	Password string
}

type SandboxSpec struct {
	TaskID     string
	TenantID   string
	LaunchType model.LaunchType
	CPU        int
	Memory     int
	NetNSPath  string
	IP         string
	Volumes    []AttachedVolume
	Containers []model.Container
	Secrets    map[string]map[string]string
	Auths      []RegistryAuth
}

func (s SandboxSpec) Volume(name string) (AttachedVolume, bool) {
	for _, v := range s.Volumes {
		if v.Name == name {
			return v, true
		}
	}
	return AttachedVolume{}, false
}

type ContainerState struct {
	Name     string
	State    string
	ExitCode *int
	Healthy  bool
}

const (
	StateCreated = "CREATED"
	StateRunning = "RUNNING"
	StateStopped = "STOPPED"
)

type TaskMetrics struct {
	CPUPercent  float64
	MemoryBytes int64
	RxBytes     int64
	TxBytes     int64
}

type LogLine struct {
	Container string
	Stream    string
	Line      string
	At        time.Time
}

type ExecIO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	TTY    bool
}

type NodeRuntime interface {
	CreateSandbox(ctx context.Context, spec SandboxSpec) error
	StartContainer(ctx context.Context, taskID, container string) error
	Probe(ctx context.Context, taskID, container string, hc model.HealthCheck) (bool, error)
	Status(ctx context.Context, taskID string) ([]ContainerState, error)
	Metrics(ctx context.Context, taskID string) (TaskMetrics, error)
	DrainLogs(ctx context.Context, taskID string) ([]LogLine, error)
	Stop(ctx context.Context, taskID string, timeout time.Duration) error
	Exec(ctx context.Context, taskID, container string, cmd []string, io ExecIO) (int, error)
	Close() error
}

func StartOrder(containers []model.Container) ([]model.Container, error) {
	byName := make(map[string]model.Container, len(containers))
	for _, c := range containers {
		byName[c.Name] = c
	}

	const (
		white = 0
		grey  = 1
		black = 2
	)
	color := make(map[string]int, len(containers))
	var out []model.Container

	var visit func(string) error
	visit = func(name string) error {
		switch color[name] {
		case black:
			return nil
		case grey:
			return fmt.Errorf("dependency cycle at container %q", name)
		}
		color[name] = grey
		for _, d := range byName[name].DependsOn {
			if _, ok := byName[d.ContainerName]; !ok {
				return fmt.Errorf("container %q depends on unknown container %q", name, d.ContainerName)
			}
			if err := visit(d.ContainerName); err != nil {
				return err
			}
		}
		color[name] = black
		out = append(out, byName[name])
		return nil
	}

	for _, c := range containers {
		if err := visit(c.Name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func DefaultHealthCheck(hc model.HealthCheck) model.HealthCheck {
	if hc.Interval <= 0 {
		hc.Interval = 10
	}
	if hc.Timeout <= 0 {
		hc.Timeout = 5
	}
	if hc.Retries <= 0 {
		hc.Retries = 3
	}
	return hc
}
