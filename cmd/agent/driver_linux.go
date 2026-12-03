//go:build linux

package main

import (
	"log/slog"
	"os"

	"github.com/aksourav/ecs/internal/runtime"
)

func init() {
	drivers["containerd"] = func(log *slog.Logger) (runtime.NodeRuntime, error) {
		return runtime.NewContainerd(runtime.ContainerdConfig{
			Address:    os.Getenv("CONTAINERD_ADDRESS"),
			KataConfig: os.Getenv("KATA_CONFIG_PATH"),
			LogRoot:    os.Getenv("ECS_LOG_ROOT"),
		}, log)
	}
}
