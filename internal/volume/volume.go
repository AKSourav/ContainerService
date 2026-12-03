package volume

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/aksourav/ecs/internal/model"
)

type Spec struct {
	TaskID   string
	TenantID string
	Name     string
	Type     model.VolumeType
	SizeGiB  int
}

type Provisioned struct {
	Name       string
	Type       model.VolumeType
	DevicePath string
	HostPath   string
}

type Manager interface {
	Provision(ctx context.Context, spec Spec) (Provisioned, error)
	Release(ctx context.Context, taskID, name string) error
	Close() error
}

func LVName(taskID, name string) string {
	return "ecs-" + taskID + "-" + name
}

type DirManager struct {
	root string

	mu   sync.Mutex
	made map[string]string
}

func NewDirManager(root string) *DirManager {
	if root == "" {
		root = "/var/lib/ecs/volumes"
	}
	return &DirManager{root: root, made: map[string]string{}}
}

func (m *DirManager) Provision(ctx context.Context, spec Spec) (Provisioned, error) {
	var dir string
	switch spec.Type {
	case model.VolumeBlock:
		dir = filepath.Join(m.root, "blocks", spec.TaskID, spec.Name)
	case model.VolumeVirtioFS:
		dir = filepath.Join(m.root, "shared", spec.TenantID, spec.Name)
	default:
		return Provisioned{}, fmt.Errorf("unsupported volume type %q", spec.Type)
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Provisioned{}, fmt.Errorf("create volume dir: %w", err)
	}

	m.mu.Lock()
	m.made[spec.TaskID+"/"+spec.Name] = dir
	m.mu.Unlock()

	out := Provisioned{Name: spec.Name, Type: spec.Type, HostPath: dir}
	if spec.Type == model.VolumeBlock {
		out.DevicePath = dir
	}
	return out, nil
}

func (m *DirManager) Release(ctx context.Context, taskID, name string) error {
	m.mu.Lock()
	dir, ok := m.made[taskID+"/"+name]
	delete(m.made, taskID+"/"+name)
	m.mu.Unlock()

	if !ok || !filepath.IsAbs(dir) {
		return nil
	}
	if filepath.Base(filepath.Dir(dir)) != taskID {
		return nil
	}
	return os.RemoveAll(dir)
}

func (m *DirManager) Close() error { return nil }

var _ Manager = (*DirManager)(nil)
