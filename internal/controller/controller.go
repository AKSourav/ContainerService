package controller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/aksourav/ecs/internal/model"
	"github.com/aksourav/ecs/internal/store"
)

type Controller struct {
	store    *store.Store
	log      *slog.Logger
	interval time.Duration

	NodeTimeout   time.Duration
	LogRetention  time.Duration
	MeterInterval time.Duration

	lastMeter time.Time
}

func New(s *store.Store, log *slog.Logger, interval time.Duration) *Controller {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &Controller{
		store:         s,
		log:           log,
		interval:      interval,
		NodeTimeout:   60 * time.Second,
		LogRetention:  30 * 24 * time.Hour,
		MeterInterval: 60 * time.Second,
	}
}

func (c *Controller) Run(ctx context.Context) error {
	lease, err := c.store.WaitForLeadership(ctx, 2*time.Second)
	if err != nil {
		return err
	}
	defer lease.Release(context.Background())
	c.log.Info("controller acquired leadership")

	wake := make(chan struct{}, 1)
	go func() {
		err := c.store.Listen(ctx, "ecs_reconcile", func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			c.log.Warn("listen stopped, falling back to polling", "err", err)
		}
	}()

	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	for {
		if !lease.Alive(ctx) {
			return errors.New("lost controller leadership")
		}
		if err := c.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
			c.log.Error("tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-ticker.C:
		}
	}
}

func (c *Controller) Tick(ctx context.Context) error {
	if err := c.evictStaleNodes(ctx); err != nil {
		c.log.Error("evict stale nodes failed", "err", err)
	}
	if err := c.ReconcileAll(ctx); err != nil {
		return err
	}
	if err := c.Autoscale(ctx); err != nil {
		c.log.Error("autoscale failed", "err", err)
	}
	if err := c.RunScheduled(ctx); err != nil {
		c.log.Error("scheduled tasks failed", "err", err)
	}
	c.maybeMeter(ctx)
	return nil
}

func (c *Controller) ReconcileAll(ctx context.Context) error {
	services, err := c.store.AllServices(ctx)
	if err != nil {
		return fmt.Errorf("list services: %w", err)
	}
	for _, svc := range services {
		if err := c.ReconcileService(ctx, svc); err != nil {
			c.log.Warn("service reconcile", "service", svc.ID, "err", err)
		}
	}
	return nil
}

func (c *Controller) ReconcileService(ctx context.Context, svc model.Service) error {
	deployments, err := c.store.ActiveDeployments(ctx, svc.ID)
	if err != nil {
		return fmt.Errorf("deployments: %w", err)
	}
	if len(deployments) == 0 {
		return c.reconcileSteadyState(ctx, svc)
	}
	for _, d := range deployments {
		if err := c.advanceDeployment(ctx, svc, d); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) reconcileSteadyState(ctx context.Context, svc model.Service) error {
	tasks, err := c.store.TasksForService(ctx, svc.ID)
	if err != nil {
		return fmt.Errorf("list tasks: %w", err)
	}

	var live []model.Task
	var stale []model.Task
	for _, t := range tasks {
		if t.DesiredState == model.TaskStopped {
			continue
		}
		if t.TaskDefinitionID != svc.TaskDefinitionID {
			stale = append(stale, t)
			continue
		}
		live = append(live, t)
	}

	if len(stale) > 0 && len(live) >= svc.DesiredCount {
		return c.stopTasks(ctx, svc.TenantID, stale, "superseded by a newer task definition")
	}

	switch {
	case len(live) < svc.DesiredCount:
		return c.launchTasks(ctx, svc, svc.TaskDefinitionID, "", svc.DesiredCount-len(live))
	case len(live) > svc.DesiredCount:
		return c.stopTasks(ctx, svc.TenantID, live[svc.DesiredCount:], "scaled in to desired count")
	}
	return nil
}

func (c *Controller) launchTasks(ctx context.Context, svc model.Service, taskDefID, taskSetID string, n int) error {
	def, err := c.store.TaskDefinition(ctx, svc.TenantID, taskDefID)
	if err != nil {
		return fmt.Errorf("task definition: %w", err)
	}
	nodes, err := c.store.ActiveNodes(ctx)
	if err != nil {
		return fmt.Errorf("list nodes: %w", err)
	}

	for i := 0; i < n; i++ {
		if err := c.admit(ctx, svc.TenantID, def); err != nil {
			c.event(ctx, svc.TenantID, "QUOTA_EXCEEDED", svc.ID, err.Error())
			return err
		}
		node, err := Place(nodes, def.Spec)
		if err != nil {
			c.event(ctx, svc.TenantID, "PLACEMENT_FAILED", svc.ID, err.Error())
			return err
		}

		task := model.Task{
			ID:               newID("task"),
			TenantID:         svc.TenantID,
			ServiceID:        svc.ID,
			TaskSetID:        taskSetID,
			TaskDefinitionID: def.ID,
			NodeID:           node.ID,
			State:            model.TaskProvisioning,
			DesiredState:     model.TaskRunning,
		}
		if _, err := c.store.CreateTask(ctx, task); err != nil {
			return fmt.Errorf("create task: %w", err)
		}
		c.event(ctx, svc.TenantID, "TASK_CREATED", task.ID,
			fmt.Sprintf("placed %s on node %s", def.Ref(), node.ID))
	}
	return nil
}

func (c *Controller) stopTasks(ctx context.Context, tenantID string, tasks []model.Task, reason string) error {
	for _, t := range tasks {
		if err := c.store.SetDesiredState(ctx, t.ID, model.TaskStopped); err != nil {
			return fmt.Errorf("stop task %s: %w", t.ID, err)
		}
		c.event(ctx, tenantID, "TASK_STOPPING", t.ID, reason)
	}
	return nil
}

func (c *Controller) admit(ctx context.Context, tenantID string, def model.TaskDefinition) error {
	quota, err := c.store.Quota(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("quota: %w", err)
	}
	cpu, memory, count, err := c.store.RunningTaskSpend(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("current spend: %w", err)
	}
	return Admit(quota, Spend{CPU: cpu, Memory: memory, Tasks: count}, def.Spec)
}

func (c *Controller) evictStaleNodes(ctx context.Context) error {
	stale, err := c.store.StaleNodes(ctx, c.NodeTimeout)
	if err != nil {
		return err
	}
	for _, id := range stale {
		n, err := c.store.EvictNode(ctx, id, "node heartbeat went stale")
		if err != nil {
			return err
		}
		c.log.Warn("evicted stale node", "node", id, "tasks", n)
	}
	return nil
}

func (c *Controller) maybeMeter(ctx context.Context) {
	if time.Since(c.lastMeter) < c.MeterInterval {
		return
	}
	window := c.MeterInterval
	if c.lastMeter.IsZero() {
		window = c.MeterInterval
	}
	c.lastMeter = time.Now()

	if err := c.Meter(ctx, window); err != nil {
		c.log.Error("meter failed", "err", err)
	}
	if _, err := c.store.PruneLogs(ctx, c.LogRetention); err != nil {
		c.log.Warn("prune logs failed", "err", err)
	}
}

func (c *Controller) event(ctx context.Context, tenantID, kind, subject, message string) {
	err := c.store.AppendEvent(ctx, model.Event{
		TenantID: tenantID, Kind: kind, Subject: subject, Message: message,
	})
	if err != nil {
		c.log.Warn("append event failed", "err", err)
	}
}

func newID(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}
