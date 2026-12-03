package main

import (
	"fmt"
	"log/slog"

	"github.com/aksourav/ecs/internal/netns"
	"github.com/aksourav/ecs/internal/volume"
)

type netFactory func(*slog.Logger) (netns.Network, error)
type volFactory func(*slog.Logger, string) (volume.Manager, error)

var networks = map[string]netFactory{
	"fake": func(*slog.Logger) (netns.Network, error) { return netns.NewFake(), nil },
}

var volumes = map[string]volFactory{
	"dir": func(_ *slog.Logger, root string) (volume.Manager, error) {
		return volume.NewDirManager(root), nil
	},
}

func newNetwork(name string, log *slog.Logger) (netns.Network, error) {
	f, ok := networks[name]
	if !ok {
		return nil, fmt.Errorf("unknown network driver %q", name)
	}
	return f(log)
}

func newVolumes(name string, log *slog.Logger, root string) (volume.Manager, error) {
	f, ok := volumes[name]
	if !ok {
		return nil, fmt.Errorf("unknown volume driver %q", name)
	}
	return f(log, root)
}
