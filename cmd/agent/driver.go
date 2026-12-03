package main

import (
	"fmt"
	"log/slog"
	"sort"

	"github.com/aksourav/ecs/internal/runtime"
)

const defaultDriver = "fake"

type driverFunc func(*slog.Logger) (runtime.NodeRuntime, error)

var drivers = map[string]driverFunc{
	"fake": func(*slog.Logger) (runtime.NodeRuntime, error) { return runtime.NewFake(), nil },
}

func newRuntime(name string, log *slog.Logger) (runtime.NodeRuntime, error) {
	f, ok := drivers[name]
	if !ok {
		return nil, fmt.Errorf("unknown runtime %q, available: %v", name, driverNames())
	}
	return f(log)
}

func driverNames() []string {
	names := make([]string, 0, len(drivers))
	for n := range drivers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
