//go:build linux

package main

import (
	"log/slog"

	"github.com/aksourav/ecs/internal/netns"
	"github.com/aksourav/ecs/internal/volume"
)

func init() {
	networks["cni"] = func(log *slog.Logger) (netns.Network, error) {
		return netns.NewCNI(netns.CNIConfig{}, log)
	}
	volumes["lvm"] = func(log *slog.Logger, root string) (volume.Manager, error) {
		return volume.NewLVM(volume.LVMConfig{SharedRoot: root + "/shared"}, log)
	}
}
