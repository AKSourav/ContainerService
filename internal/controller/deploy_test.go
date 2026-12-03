package controller_test

import (
	"errors"
	"testing"

	"github.com/aksourav/ecs/internal/controller"
	"github.com/aksourav/ecs/internal/model"
	"github.com/aksourav/ecs/internal/runtime"
)

func (h *harness) registerRevision(t *testing.T, id, image string) model.TaskDefinition {
	t.Helper()
	spec := spec()
	spec.Containers[0].Image = image
	def, err := h.store.RegisterTaskDefinition(h.ctx, h.tenant, id, spec)
	if err != nil {
		t.Fatalf("register revision: %v", err)
	}
	return def
}

func TestRollingDeploymentMovesServiceToNewRevision(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 2)
	h.settle(t, 2)

	if got := len(h.running(t, svc.ID)); got != 2 {
		t.Fatalf("setup: expected 2 running tasks, got %d", got)
	}

	v2 := h.registerRevision(t, "td-2", "registry/api@sha256:v2")
	if _, err := h.ctrl.StartDeployment(h.ctx, svc, v2.ID); err != nil {
		t.Fatalf("start deployment: %v", err)
	}
	h.settle(t, 8)

	updated, err := h.store.Service(h.ctx, h.tenant, svc.ID)
	if err != nil {
		t.Fatalf("service: %v", err)
	}
	if updated.TaskDefinitionID != v2.ID {
		t.Fatalf("after a completed deployment the service must point at the new revision, got %s", updated.TaskDefinitionID)
	}

	tasks := h.running(t, svc.ID)
	if len(tasks) != 2 {
		t.Fatalf("expected 2 running tasks after deployment, got %d", len(tasks))
	}
	for _, task := range tasks {
		if task.TaskDefinitionID != v2.ID {
			t.Errorf("task %s still on the old revision %s", task.ID, task.TaskDefinitionID)
		}
	}

	deployments, err := h.store.DeploymentsForService(h.ctx, svc.ID)
	if err != nil {
		t.Fatalf("deployments: %v", err)
	}
	if len(deployments) == 0 || deployments[0].State != model.DeploymentCompleted {
		t.Fatalf("expected a COMPLETED deployment, got %+v", deployments)
	}
}

func TestCircuitBreakerRollsBackAndKeepsTrafficOnBlue(t *testing.T) {
	h := newHarness(t)
	svc := h.service(t, 2)
	h.settle(t, 2)

	before := h.running(t, svc.ID)
	if len(before) != 2 {
		t.Fatalf("setup: expected 2 running tasks, got %d", len(before))
	}
	v1 := svc.TaskDefinitionID

	bad := h.registerRevision(t, "td-bad", "registry/api@sha256:broken")
	h.rt.FailCreate = func(spec runtime.SandboxSpec) error {
		if spec.Containers[0].Image == "registry/api@sha256:broken" {
			return errors.New("CannotPullContainerError")
		}
		return nil
	}

	if _, err := h.ctrl.StartDeployment(h.ctx, svc, bad.ID); err != nil {
		t.Fatalf("start deployment: %v", err)
	}
	h.settle(t, 12)

	updated, err := h.store.Service(h.ctx, h.tenant, svc.ID)
	if err != nil {
		t.Fatalf("service: %v", err)
	}
	if updated.TaskDefinitionID != v1 {
		t.Fatalf("circuit breaker must leave the service on the previous revision, got %s", updated.TaskDefinitionID)
	}

	deployments, err := h.store.DeploymentsForService(h.ctx, svc.ID)
	if err != nil {
		t.Fatalf("deployments: %v", err)
	}
	if len(deployments) == 0 || deployments[0].State != model.DeploymentRolledBack {
		t.Fatalf("expected ROLLED_BACK, got %+v", deployments)
	}

	for _, task := range h.running(t, svc.ID) {
		if task.TaskDefinitionID == bad.ID {
			t.Fatalf("a task from the failed revision is serving: %s", task.ID)
		}
	}
}

func TestTargetTrackingScalesOnObservedLoad(t *testing.T) {
	cases := []struct {
		running  int
		observed float64
		target   float64
		min, max int
		want     int
	}{
		{running: 2, observed: 90, target: 60, min: 1, max: 10, want: 3},
		{running: 4, observed: 20, target: 60, min: 1, max: 10, want: 2},
		{running: 2, observed: 60, target: 60, min: 1, max: 10, want: 2},
		{running: 2, observed: 500, target: 60, min: 1, max: 3, want: 3},
		{running: 4, observed: 1, target: 60, min: 2, max: 10, want: 2},
	}
	for _, c := range cases {
		got := controller.TargetTrackingCount(c.running, c.observed, c.target, c.min, c.max)
		if got != c.want {
			t.Errorf("running=%d observed=%.0f target=%.0f -> got %d, want %d",
				c.running, c.observed, c.target, got, c.want)
		}
	}
}
