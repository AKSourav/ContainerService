//go:build linux

package volume

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/aksourav/ecs/internal/model"
)

type LVMConfig struct {
	VolumeGroup string
	ThinPool    string
	SharedRoot  string
	FSType      string
}

type LVMManager struct {
	cfg LVMConfig
	log *slog.Logger
}

func NewLVM(cfg LVMConfig, log *slog.Logger) (*LVMManager, error) {
	if cfg.VolumeGroup == "" {
		cfg.VolumeGroup = "ecsvg"
	}
	if cfg.ThinPool == "" {
		cfg.ThinPool = "ecspool"
	}
	if cfg.SharedRoot == "" {
		cfg.SharedRoot = "/var/lib/ecs/volumes/shared"
	}
	if cfg.FSType == "" {
		cfg.FSType = "ext4"
	}
	if _, err := exec.LookPath("lvcreate"); err != nil {
		return nil, fmt.Errorf("lvm2 is required for block volumes: %w", err)
	}
	return &LVMManager{cfg: cfg, log: log}, nil
}

func (m *LVMManager) Provision(ctx context.Context, spec Spec) (Provisioned, error) {
	switch spec.Type {
	case model.VolumeVirtioFS:
		dir := filepath.Join(m.cfg.SharedRoot, spec.TenantID, spec.Name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return Provisioned{}, fmt.Errorf("create shared dir: %w", err)
		}
		return Provisioned{Name: spec.Name, Type: spec.Type, HostPath: dir}, nil

	case model.VolumeBlock:
		return m.provisionBlock(ctx, spec)
	}
	return Provisioned{}, fmt.Errorf("unsupported volume type %q", spec.Type)
}

func (m *LVMManager) provisionBlock(ctx context.Context, spec Spec) (Provisioned, error) {
	if spec.SizeGiB <= 0 {
		return Provisioned{}, fmt.Errorf("block volume %s needs a size", spec.Name)
	}
	lv := LVName(spec.TaskID, spec.Name)
	device := filepath.Join("/dev", m.cfg.VolumeGroup, lv)

	if _, err := os.Stat(device); err == nil {
		return Provisioned{Name: spec.Name, Type: spec.Type, DevicePath: device}, nil
	}

	if err := m.run(ctx, "lvcreate",
		"--type", "thin",
		"--thinpool", m.cfg.ThinPool,
		"--virtualsize", fmt.Sprintf("%dG", spec.SizeGiB),
		"--name", lv,
		m.cfg.VolumeGroup,
	); err != nil {
		return Provisioned{}, fmt.Errorf("lvcreate %s: %w", lv, err)
	}

	if err := m.waitForDevice(device, 10*time.Second); err != nil {
		m.run(ctx, "lvremove", "-f", m.cfg.VolumeGroup+"/"+lv)
		return Provisioned{}, err
	}

	if err := m.run(ctx, "mkfs."+m.cfg.FSType, "-q", device); err != nil {
		m.run(ctx, "lvremove", "-f", m.cfg.VolumeGroup+"/"+lv)
		return Provisioned{}, fmt.Errorf("mkfs %s: %w", device, err)
	}

	m.log.Info("provisioned block volume", "task", spec.TaskID, "volume", spec.Name,
		"device", device, "sizeGiB", spec.SizeGiB)
	return Provisioned{Name: spec.Name, Type: spec.Type, DevicePath: device}, nil
}

func (m *LVMManager) Release(ctx context.Context, taskID, name string) error {
	lv := LVName(taskID, name)
	device := filepath.Join("/dev", m.cfg.VolumeGroup, lv)
	if _, err := os.Stat(device); err != nil {
		return nil
	}
	if err := m.run(ctx, "lvremove", "-f", m.cfg.VolumeGroup+"/"+lv); err != nil {
		return fmt.Errorf("lvremove %s: %w", lv, err)
	}
	return nil
}

func (m *LVMManager) Close() error { return nil }

func (m *LVMManager) waitForDevice(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("device %s did not appear within %s", path, timeout)
}

func (m *LVMManager) run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

var _ Manager = (*LVMManager)(nil)
