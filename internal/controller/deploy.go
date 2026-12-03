package controller

import (
	"context"
	"fmt"

	"github.com/aksourav/ecs/internal/model"
)

func (c *Controller) StartDeployment(ctx context.Context, svc model.Service, newTaskDefID string) (model.Deployment, error) {
	d := model.Deployment{
		ID:               newID("dep"),
		ServiceID:        svc.ID,
		TaskDefinitionID: newTaskDefID,
		State:            model.DeploymentInProgress,
		RollbackTarget:   svc.TaskDefinitionID,
		DesiredCount:     svc.DesiredCount,
	}
	d, err := c.store.CreateDeployment(ctx, d)
	if err != nil {
		return d, fmt.Errorf("create deployment: %w", err)
	}

	if _, err := c.store.CreateTaskSet(ctx, model.TaskSet{
		ID: newID("ts"), DeploymentID: d.ID, Weight: 0, Status: "ACTIVE",
	}); err != nil {
		return d, fmt.Errorf("create task set: %w", err)
	}

	c.event(ctx, svc.TenantID, "DEPLOYMENT_STARTED", d.ID,
		fmt.Sprintf("rolling out, min %d%% / max %d%%",
			svc.Deployment.MinimumHealthyPercent, svc.Deployment.MaximumPercent))
	return d, nil
}

func (c *Controller) advanceDeployment(ctx context.Context, svc model.Service, d model.Deployment) error {
	sets, err := c.store.TaskSetsForDeployment(ctx, d.ID)
	if err != nil {
		return fmt.Errorf("task sets: %w", err)
	}
	if len(sets) == 0 {
		return c.store.SetDeploymentState(ctx, d.ID, model.DeploymentFailed)
	}
	green := sets[0]

	greenTasks, err := c.store.TasksForTaskSet(ctx, green.ID)
	if err != nil {
		return fmt.Errorf("green tasks: %w", err)
	}
	allTasks, err := c.store.TasksForService(ctx, svc.ID)
	if err != nil {
		return fmt.Errorf("service tasks: %w", err)
	}

	var blue []model.Task
	for _, t := range allTasks {
		if t.TaskSetID != green.ID && t.DesiredState != model.TaskStopped {
			blue = append(blue, t)
		}
	}

	greenFailed, err := c.store.FailedTaskCount(ctx, green.ID)
	if err != nil {
		return fmt.Errorf("failed task count: %w", err)
	}
	greenReady := countReady(greenTasks)
	blueReady := countReady(blue)

	cfg := svc.Deployment
	if greenFailed > 0 && cfg.CircuitBreakerEnabled {
		if err := c.store.SetDeploymentFailures(ctx, d.ID, greenFailed); err != nil {
			return err
		}
		if greenFailed >= cfg.CircuitBreakerThreshold {
			return c.rollback(ctx, svc, d, green.ID, greenTasks, greenFailed)
		}
	}

	if greenReady >= d.DesiredCount {
		return c.promote(ctx, svc, d, green.ID, blue)
	}

	maxTotal := percentOf(d.DesiredCount, cfg.MaximumPercent)
	minHealthy := percentOf(d.DesiredCount, cfg.MinimumHealthyPercent)

	inFlight := len(greenTasks) + len(blue)
	headroom := maxTotal - inFlight
	want := d.DesiredCount - len(greenTasks)
	if want > headroom {
		want = headroom
	}
	if want > 0 {
		return c.launchTasks(ctx, svc, d.TaskDefinitionID, green.ID, want)
	}

	surplus := (blueReady + greenReady) - minHealthy
	if surplus > 0 && len(blue) > 0 {
		drain := surplus
		if drain > len(blue) {
			drain = len(blue)
		}
		return c.stopTasks(ctx, svc.TenantID, blue[:drain],
			fmt.Sprintf("drained to make room for deployment %s", d.ID))
	}
	return nil
}

func (c *Controller) promote(ctx context.Context, svc model.Service, d model.Deployment, taskSetID string, blue []model.Task) error {
	if err := c.store.SetTaskSetWeight(ctx, taskSetID, 100); err != nil {
		return fmt.Errorf("shift traffic: %w", err)
	}
	if svc.TaskDefinitionID != d.TaskDefinitionID {
		if _, err := c.store.UpdateService(ctx, svc.TenantID, svc.ID, svc.DesiredCount, d.TaskDefinitionID); err != nil {
			return fmt.Errorf("point service at deployed revision: %w", err)
		}
	}
	if len(blue) > 0 {
		if err := c.stopTasks(ctx, svc.TenantID, blue, "replaced by deployment "+d.ID); err != nil {
			return err
		}
		return nil
	}
	if err := c.store.SetDeploymentState(ctx, d.ID, model.DeploymentCompleted); err != nil {
		return err
	}
	if err := c.store.SetPrimaryDeployment(ctx, svc.ID, d.ID); err != nil {
		return err
	}
	c.event(ctx, svc.TenantID, "DEPLOYMENT_COMPLETED", d.ID, "all replicas healthy, traffic shifted")
	return nil
}

func (c *Controller) rollback(ctx context.Context, svc model.Service, d model.Deployment, taskSetID string, greenTasks []model.Task, failures int) error {
	if err := c.store.SetTaskSetWeight(ctx, taskSetID, 0); err != nil {
		return err
	}
	if err := c.stopTasks(ctx, svc.TenantID, greenTasks, "deployment circuit breaker tripped"); err != nil {
		return err
	}
	if err := c.store.SetDeploymentState(ctx, d.ID, model.DeploymentRolledBack); err != nil {
		return err
	}
	if d.RollbackTarget != "" && d.RollbackTarget != svc.TaskDefinitionID {
		if _, err := c.store.UpdateService(ctx, svc.TenantID, svc.ID, svc.DesiredCount, d.RollbackTarget); err != nil {
			return fmt.Errorf("restore previous revision: %w", err)
		}
	}
	c.event(ctx, svc.TenantID, "DEPLOYMENT_ROLLED_BACK", d.ID,
		fmt.Sprintf("%d task launch failures reached the circuit breaker threshold; traffic never shifted", failures))
	return nil
}

func countReady(tasks []model.Task) int {
	n := 0
	for _, t := range tasks {
		if t.State == model.TaskRunning && t.Health != model.HealthUnhealthy {
			n++
		}
	}
	return n
}

func percentOf(count, percent int) int {
	return count * percent / 100
}
