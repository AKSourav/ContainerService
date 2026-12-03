package controller

import (
	"errors"
	"fmt"

	"github.com/aksourav/ecs/internal/model"
)

var (
	ErrNoCapacity = errors.New("no node has capacity for this task")
	ErrNoNodes    = errors.New("no active nodes")
)

func Place(nodes []model.Node, spec model.TaskDefinitionSpec) (model.Node, error) {
	if len(nodes) == 0 {
		return model.Node{}, ErrNoNodes
	}

	var best model.Node
	found := false
	for _, n := range nodes {
		if n.CPUAllocatable < spec.CPU || n.MemoryAllocatable < spec.Memory {
			continue
		}
		if !found || n.MemoryAllocatable > best.MemoryAllocatable {
			best, found = n, true
		}
	}
	if !found {
		return model.Node{}, fmt.Errorf("%w: need %d cpu / %d MiB", ErrNoCapacity, spec.CPU, spec.Memory)
	}
	return best, nil
}

type Spend struct {
	CPU    int
	Memory int
	Tasks  int
}

type QuotaError struct {
	Resource string
	Used     int
	Request  int
	Limit    int
}

func (e QuotaError) Error() string {
	return fmt.Sprintf("quota exceeded for %s: %d in use + %d requested > limit %d",
		e.Resource, e.Used, e.Request, e.Limit)
}

func Admit(q model.Quota, used Spend, spec model.TaskDefinitionSpec) error {
	if used.CPU+spec.CPU > q.MaxCPU {
		return QuotaError{"cpu", used.CPU, spec.CPU, q.MaxCPU}
	}
	if used.Memory+spec.Memory > q.MaxMemory {
		return QuotaError{"memory", used.Memory, spec.Memory, q.MaxMemory}
	}
	if used.Tasks+1 > q.MaxTasks {
		return QuotaError{"tasks", used.Tasks, 1, q.MaxTasks}
	}

	volume := 0
	for _, v := range spec.Volumes {
		volume += v.SizeGiB
	}
	if volume > q.MaxVolumeGiB {
		return QuotaError{"volumeGiB", 0, volume, q.MaxVolumeGiB}
	}
	return nil
}
