package controller

import (
	"context"
	"fmt"
	"time"

	"github.com/aksourav/ecs/internal/model"
)

func (c *Controller) Meter(ctx context.Context, window time.Duration) error {
	services, err := c.store.AllServices(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, svc := range services {
		seen[svc.TenantID] = true
	}

	end := time.Now().UTC()
	start := end.Add(-window)
	seconds := window.Seconds()

	for tenantID := range seen {
		tasks, err := c.store.ListTasks(ctx, tenantID)
		if err != nil {
			return err
		}
		var vcpuSeconds, gibSeconds, volumeGiBHours float64

		for _, t := range tasks {
			if t.State != model.TaskRunning {
				continue
			}
			def, err := c.store.TaskDefinition(ctx, tenantID, t.TaskDefinitionID)
			if err != nil {
				continue
			}
			vcpuSeconds += float64(def.Spec.CPU) / 1024 * seconds
			gibSeconds += float64(def.Spec.Memory) / 1024 * seconds
			for _, v := range def.Spec.Volumes {
				volumeGiBHours += float64(v.SizeGiB) * seconds / 3600
			}
		}

		metrics := map[string]float64{
			model.UsageVCPUSeconds: vcpuSeconds,
			model.UsageGiBSeconds:  gibSeconds,
			model.UsageVolumeGiBHr: volumeGiBHours,
		}
		for metric, qty := range metrics {
			if qty == 0 {
				continue
			}
			if err := c.store.RecordUsage(ctx, tenantID, "", metric, qty, start, end); err != nil {
				return fmt.Errorf("record usage: %w", err)
			}
		}
	}

	return c.store.RollUpUsage(ctx)
}
