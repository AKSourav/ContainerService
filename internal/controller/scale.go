package controller

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/aksourav/ecs/internal/model"
)

func (c *Controller) Autoscale(ctx context.Context) error {
	policies, err := c.store.ScalingPolicies(ctx)
	if err != nil {
		return fmt.Errorf("policies: %w", err)
	}
	for _, p := range policies {
		if err := c.applyPolicy(ctx, p); err != nil {
			c.log.Warn("scaling policy", "policy", p.ID, "err", err)
		}
	}
	return nil
}

func (c *Controller) applyPolicy(ctx context.Context, p model.ScalingPolicy) error {
	if p.LastScaledAt != nil && time.Since(*p.LastScaledAt) < time.Duration(p.CooldownSeconds)*time.Second {
		return nil
	}

	svc, err := c.store.Service(ctx, p.TenantID, p.ServiceID)
	if err != nil {
		return err
	}
	cpu, memBytes, running, err := c.store.ServiceMetrics(ctx, p.ServiceID)
	if err != nil {
		return err
	}
	if running == 0 {
		return nil
	}

	def, err := c.store.TaskDefinition(ctx, p.TenantID, svc.TaskDefinitionID)
	if err != nil {
		return err
	}

	var observed float64
	switch p.Metric {
	case model.MetricCPU:
		observed = cpu
	case model.MetricMemory:
		limit := float64(def.Spec.Memory) * 1024 * 1024
		if limit <= 0 {
			return nil
		}
		observed = memBytes / limit * 100
	default:
		return fmt.Errorf("unsupported metric %q", p.Metric)
	}

	desired := TargetTrackingCount(running, observed, p.Target, p.MinCount, p.MaxCount)
	if desired == svc.DesiredCount {
		return nil
	}

	if _, err := c.store.UpdateService(ctx, p.TenantID, svc.ID, desired, svc.TaskDefinitionID); err != nil {
		return err
	}
	if err := c.store.MarkScaled(ctx, p.ID); err != nil {
		return err
	}
	c.event(ctx, p.TenantID, "SERVICE_SCALED", svc.ID,
		fmt.Sprintf("%s at %.1f%% against target %.1f%%: %d -> %d replicas",
			p.Metric, observed, p.Target, svc.DesiredCount, desired))
	return nil
}

func TargetTrackingCount(running int, observed, target float64, min, max int) int {
	if target <= 0 || running <= 0 {
		return clamp(running, min, max)
	}
	desired := int(math.Ceil(float64(running) * observed / target))
	if desired < 1 {
		desired = 1
	}
	return clamp(desired, min, max)
}

func clamp(v, min, max int) int {
	if v < min {
		return min
	}
	if max > 0 && v > max {
		return max
	}
	return v
}

func (c *Controller) RunScheduled(ctx context.Context) error {
	due, err := c.store.DueScheduledTasks(ctx)
	if err != nil {
		return fmt.Errorf("due tasks: %w", err)
	}
	for _, st := range due {
		if err := c.runScheduled(ctx, st); err != nil {
			c.log.Warn("scheduled task", "task", st.ID, "err", err)
		}
	}
	return nil
}

func (c *Controller) runScheduled(ctx context.Context, st model.ScheduledTask) error {
	def, err := c.store.TaskDefinition(ctx, st.TenantID, st.TaskDefinitionID)
	if err != nil {
		return err
	}
	if _, err := c.RunTask(ctx, st.TenantID, def); err != nil {
		return err
	}
	if err := c.store.MarkScheduledRun(ctx, st.ID, st.EverySeconds); err != nil {
		return err
	}
	c.event(ctx, st.TenantID, "SCHEDULED_TASK_RUN", st.ID, "launched "+def.Ref())
	return nil
}

func (c *Controller) RunTask(ctx context.Context, tenantID string, def model.TaskDefinition) (model.Task, error) {
	if err := c.admit(ctx, tenantID, def); err != nil {
		c.event(ctx, tenantID, "QUOTA_EXCEEDED", def.ID, err.Error())
		return model.Task{}, err
	}
	nodes, err := c.store.ActiveNodes(ctx)
	if err != nil {
		return model.Task{}, err
	}
	node, err := Place(nodes, def.Spec)
	if err != nil {
		c.event(ctx, tenantID, "PLACEMENT_FAILED", def.ID, err.Error())
		return model.Task{}, err
	}

	task := model.Task{
		ID:               newID("task"),
		TenantID:         tenantID,
		TaskDefinitionID: def.ID,
		NodeID:           node.ID,
		State:            model.TaskProvisioning,
		DesiredState:     model.TaskRunning,
	}
	task, err = c.store.CreateTask(ctx, task)
	if err != nil {
		return task, err
	}
	c.event(ctx, tenantID, "TASK_CREATED", task.ID, "standalone run of "+def.Ref())
	return task, nil
}
