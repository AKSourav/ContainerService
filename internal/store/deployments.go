package store

import (
	"context"

	"github.com/aksourav/ecs/internal/model"
)

func (s *Store) CreateDeployment(ctx context.Context, d model.Deployment) (model.Deployment, error) {
	err := s.pool.QueryRow(ctx,
		`INSERT INTO deployments (id, service_id, task_definition_id, state, rollback_target, desired_count)
		 VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)
		 RETURNING created_at, updated_at`,
		d.ID, d.ServiceID, d.TaskDefinitionID, string(d.State), d.RollbackTarget, d.DesiredCount).
		Scan(&d.CreatedAt, &d.UpdatedAt)
	return d, err
}

func (s *Store) SetPrimaryDeployment(ctx context.Context, serviceID, deploymentID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE services SET primary_deployment_id = $2, updated_at = now() WHERE id = $1`,
		serviceID, deploymentID)
	return err
}

func (s *Store) Deployment(ctx context.Context, id string) (model.Deployment, error) {
	ds, err := s.queryDeployments(ctx, deploymentSelect+` WHERE id = $1`, id)
	if err != nil {
		return model.Deployment{}, err
	}
	if len(ds) == 0 {
		return model.Deployment{}, ErrNotFound
	}
	return ds[0], nil
}

func (s *Store) DeploymentsForService(ctx context.Context, serviceID string) ([]model.Deployment, error) {
	return s.queryDeployments(ctx,
		deploymentSelect+` WHERE service_id = $1 ORDER BY created_at DESC`, serviceID)
}

func (s *Store) ActiveDeployments(ctx context.Context, serviceID string) ([]model.Deployment, error) {
	return s.queryDeployments(ctx,
		deploymentSelect+` WHERE service_id = $1 AND state = 'IN_PROGRESS' ORDER BY created_at`, serviceID)
}

const deploymentSelect = `SELECT id, service_id, task_definition_id, state, failure_count,
                                 COALESCE(rollback_target, ''), desired_count, created_at, updated_at
                          FROM deployments`

func (s *Store) queryDeployments(ctx context.Context, q string, args ...any) ([]model.Deployment, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Deployment
	for rows.Next() {
		var d model.Deployment
		var state string
		if err := rows.Scan(&d.ID, &d.ServiceID, &d.TaskDefinitionID, &state, &d.FailureCount,
			&d.RollbackTarget, &d.DesiredCount, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		d.State = model.DeploymentState(state)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) SetDeploymentState(ctx context.Context, id string, state model.DeploymentState) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE deployments SET state = $2, updated_at = now() WHERE id = $1`, id, string(state))
	return err
}

func (s *Store) IncrementDeploymentFailures(ctx context.Context, id string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`UPDATE deployments SET failure_count = failure_count + 1, updated_at = now()
		 WHERE id = $1 RETURNING failure_count`, id).Scan(&n)
	return n, err
}

func (s *Store) CreateTaskSet(ctx context.Context, ts model.TaskSet) (model.TaskSet, error) {
	err := s.pool.QueryRow(ctx,
		`INSERT INTO task_sets (id, deployment_id, weight, status) VALUES ($1, $2, $3, $4)
		 RETURNING created_at`,
		ts.ID, ts.DeploymentID, ts.Weight, status(ts.Status)).Scan(&ts.CreatedAt)
	return ts, err
}

func (s *Store) SetTaskSetWeight(ctx context.Context, id string, weight int) error {
	_, err := s.pool.Exec(ctx, `UPDATE task_sets SET weight = $2 WHERE id = $1`, id, weight)
	return err
}

func (s *Store) SetTaskSetStatus(ctx context.Context, id, st string) error {
	_, err := s.pool.Exec(ctx, `UPDATE task_sets SET status = $2 WHERE id = $1`, id, st)
	return err
}

func (s *Store) TaskSetsForDeployment(ctx context.Context, deploymentID string) ([]model.TaskSet, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, deployment_id, weight, status, created_at
		 FROM task_sets WHERE deployment_id = $1 ORDER BY created_at`, deploymentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.TaskSet
	for rows.Next() {
		var ts model.TaskSet
		if err := rows.Scan(&ts.ID, &ts.DeploymentID, &ts.Weight, &ts.Status, &ts.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ts)
	}
	return out, rows.Err()
}

func (s *Store) TasksForTaskSet(ctx context.Context, taskSetID string) ([]model.Task, error) {
	return s.queryTasks(ctx,
		taskSelect+` WHERE task_set_id = $1 AND state <> 'STOPPED' ORDER BY created_at`, taskSetID)
}

func (s *Store) TasksForDeployment(ctx context.Context, deploymentID string) ([]model.Task, error) {
	return s.queryTasks(ctx,
		taskSelect+` WHERE task_set_id IN (SELECT id FROM task_sets WHERE deployment_id = $1)
		             AND state <> 'STOPPED' ORDER BY created_at`, deploymentID)
}

func (s *Store) FailedTaskCount(ctx context.Context, taskSetID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM tasks
		 WHERE task_set_id = $1 AND state = 'STOPPED' AND desired_state <> 'STOPPED'`,
		taskSetID).Scan(&n)
	return n, err
}

func (s *Store) SetDeploymentFailures(ctx context.Context, id string, n int) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE deployments SET failure_count = $2, updated_at = now() WHERE id = $1`, id, n)
	return err
}
