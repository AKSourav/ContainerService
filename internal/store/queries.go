package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/aksourav/ecs/internal/model"
)

func (s *Store) CreateTenant(ctx context.Context, t model.Tenant, q model.Quota) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, t.ID, t.Name)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO quotas (tenant_id, max_cpu, max_memory, max_tasks, max_volume_gib)
		 VALUES ($1, $2, $3, $4, $5)`,
		t.ID, q.MaxCPU, q.MaxMemory, q.MaxTasks, q.MaxVolumeGiB)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) Quota(ctx context.Context, tenantID string) (model.Quota, error) {
	var q model.Quota
	err := s.pool.QueryRow(ctx,
		`SELECT tenant_id, max_cpu, max_memory, max_tasks, max_volume_gib
		 FROM quotas WHERE tenant_id = $1`, tenantID).
		Scan(&q.TenantID, &q.MaxCPU, &q.MaxMemory, &q.MaxTasks, &q.MaxVolumeGiB)
	return q, norm(err)
}

func (s *Store) UpsertNode(ctx context.Context, n model.Node) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO nodes (id, cpu_capacity, memory_capacity, cpu_allocatable, memory_allocatable, status, address, heartbeat_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, now())
		 ON CONFLICT (id) DO UPDATE SET
		   cpu_capacity = EXCLUDED.cpu_capacity,
		   memory_capacity = EXCLUDED.memory_capacity,
		   cpu_allocatable = EXCLUDED.cpu_allocatable,
		   memory_allocatable = EXCLUDED.memory_allocatable,
		   status = EXCLUDED.status,
		   address = EXCLUDED.address,
		   heartbeat_at = now()`,
		n.ID, n.CPUCapacity, n.MemoryCapacity, n.CPUAllocatable, n.MemoryAllocatable, status(n.Status), n.Address)
	return err
}

func status(s string) string {
	if s == "" {
		return "ACTIVE"
	}
	return s
}

func (s *Store) Heartbeat(ctx context.Context, nodeID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE nodes SET heartbeat_at = now() WHERE id = $1`, nodeID)
	return err
}

func (s *Store) NodeAddress(ctx context.Context, nodeID string) (string, error) {
	var addr string
	err := s.pool.QueryRow(ctx, `SELECT address FROM nodes WHERE id = $1`, nodeID).Scan(&addr)
	return addr, norm(err)
}

func (s *Store) AllNodes(ctx context.Context) ([]model.Node, error) {
	return s.queryNodes(ctx,
		`SELECT id, cpu_capacity, memory_capacity, cpu_allocatable, memory_allocatable, status, address, heartbeat_at
		 FROM nodes ORDER BY id`)
}

func (s *Store) queryNodes(ctx context.Context, q string, args ...any) ([]model.Node, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Node
	for rows.Next() {
		var n model.Node
		if err := rows.Scan(&n.ID, &n.CPUCapacity, &n.MemoryCapacity,
			&n.CPUAllocatable, &n.MemoryAllocatable, &n.Status, &n.Address, &n.HeartbeatAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) ActiveNodes(ctx context.Context) ([]model.Node, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, cpu_capacity, memory_capacity, cpu_allocatable, memory_allocatable, status, address, heartbeat_at
		 FROM nodes WHERE status = 'ACTIVE' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Node
	for rows.Next() {
		var n model.Node
		if err := rows.Scan(&n.ID, &n.CPUCapacity, &n.MemoryCapacity,
			&n.CPUAllocatable, &n.MemoryAllocatable, &n.Status, &n.Address, &n.HeartbeatAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) RegisterTaskDefinition(ctx context.Context, tenantID, id string, spec model.TaskDefinitionSpec) (model.TaskDefinition, error) {
	body, err := json.Marshal(spec)
	if err != nil {
		return model.TaskDefinition{}, err
	}

	var d model.TaskDefinition
	err = s.pool.QueryRow(ctx,
		`INSERT INTO task_definitions (id, tenant_id, family, revision, spec)
		 VALUES ($1, $2, $3,
		         (SELECT COALESCE(MAX(revision), 0) + 1 FROM task_definitions WHERE tenant_id = $2 AND family = $3),
		         $4)
		 RETURNING id, tenant_id, family, revision, created_at`,
		id, tenantID, spec.Family, body).
		Scan(&d.ID, &d.TenantID, &d.Family, &d.Revision, &d.CreatedAt)
	if err != nil {
		return model.TaskDefinition{}, err
	}
	d.Spec = spec
	return d, nil
}

func (s *Store) TaskDefinition(ctx context.Context, tenantID, id string) (model.TaskDefinition, error) {
	var d model.TaskDefinition
	var body []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, family, revision, spec, created_at
		 FROM task_definitions WHERE tenant_id = $1 AND id = $2`, tenantID, id).
		Scan(&d.ID, &d.TenantID, &d.Family, &d.Revision, &body, &d.CreatedAt)
	if err != nil {
		return d, norm(err)
	}
	return d, json.Unmarshal(body, &d.Spec)
}

func (s *Store) TaskDefinitionByRef(ctx context.Context, tenantID, family string, revision int) (model.TaskDefinition, error) {
	var d model.TaskDefinition
	var body []byte
	q := `SELECT id, tenant_id, family, revision, spec, created_at
	      FROM task_definitions WHERE tenant_id = $1 AND family = $2 AND revision = $3`
	args := []any{tenantID, family, revision}
	if revision == 0 {
		q = `SELECT id, tenant_id, family, revision, spec, created_at
		     FROM task_definitions WHERE tenant_id = $1 AND family = $2
		     ORDER BY revision DESC LIMIT 1`
		args = args[:2]
	}
	err := s.pool.QueryRow(ctx, q, args...).
		Scan(&d.ID, &d.TenantID, &d.Family, &d.Revision, &body, &d.CreatedAt)
	if err != nil {
		return d, norm(err)
	}
	return d, json.Unmarshal(body, &d.Spec)
}

func (s *Store) ListTaskDefinitions(ctx context.Context, tenantID string) ([]model.TaskDefinition, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, family, revision, spec, created_at
		 FROM task_definitions WHERE tenant_id = $1 ORDER BY family, revision`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.TaskDefinition
	for rows.Next() {
		var d model.TaskDefinition
		var body []byte
		if err := rows.Scan(&d.ID, &d.TenantID, &d.Family, &d.Revision, &body, &d.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &d.Spec); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) CreateService(ctx context.Context, svc model.Service) (model.Service, error) {
	body, err := json.Marshal(svc.Deployment)
	if err != nil {
		return svc, err
	}
	err = s.pool.QueryRow(ctx,
		`INSERT INTO services (id, tenant_id, name, task_definition_id, desired_count, deployment)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING created_at, updated_at`,
		svc.ID, svc.TenantID, svc.Name, svc.TaskDefinitionID, svc.DesiredCount, body).
		Scan(&svc.CreatedAt, &svc.UpdatedAt)
	return svc, err
}

func (s *Store) UpdateService(ctx context.Context, tenantID, id string, desired int, taskDefID string) (model.Service, error) {
	var svc model.Service
	var body []byte
	err := s.pool.QueryRow(ctx,
		`UPDATE services
		 SET desired_count = $3, task_definition_id = $4, updated_at = now()
		 WHERE tenant_id = $1 AND id = $2
		 RETURNING id, tenant_id, name, task_definition_id, desired_count, deployment, created_at, updated_at`,
		tenantID, id, desired, taskDefID).
		Scan(&svc.ID, &svc.TenantID, &svc.Name, &svc.TaskDefinitionID, &svc.DesiredCount, &body, &svc.CreatedAt, &svc.UpdatedAt)
	if err != nil {
		return svc, norm(err)
	}
	return svc, json.Unmarshal(body, &svc.Deployment)
}

func (s *Store) Service(ctx context.Context, tenantID, id string) (model.Service, error) {
	var svc model.Service
	var body []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, name, task_definition_id, desired_count, deployment, created_at, updated_at
		 FROM services WHERE tenant_id = $1 AND id = $2`, tenantID, id).
		Scan(&svc.ID, &svc.TenantID, &svc.Name, &svc.TaskDefinitionID, &svc.DesiredCount, &body, &svc.CreatedAt, &svc.UpdatedAt)
	if err != nil {
		return svc, norm(err)
	}
	return svc, json.Unmarshal(body, &svc.Deployment)
}

func (s *Store) ListServices(ctx context.Context, tenantID string) ([]model.Service, error) {
	return s.queryServices(ctx,
		`SELECT id, tenant_id, name, task_definition_id, desired_count, deployment, created_at, updated_at
		 FROM services WHERE tenant_id = $1 ORDER BY name`, tenantID)
}

func (s *Store) AllServices(ctx context.Context) ([]model.Service, error) {
	return s.queryServices(ctx,
		`SELECT id, tenant_id, name, task_definition_id, desired_count, deployment, created_at, updated_at
		 FROM services ORDER BY id`)
}

func (s *Store) queryServices(ctx context.Context, q string, args ...any) ([]model.Service, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Service
	for rows.Next() {
		var svc model.Service
		var body []byte
		if err := rows.Scan(&svc.ID, &svc.TenantID, &svc.Name, &svc.TaskDefinitionID,
			&svc.DesiredCount, &body, &svc.CreatedAt, &svc.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &svc.Deployment); err != nil {
			return nil, err
		}
		out = append(out, svc)
	}
	return out, rows.Err()
}

func (s *Store) DeleteService(ctx context.Context, tenantID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM services WHERE tenant_id = $1 AND id = $2`, tenantID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateTask(ctx context.Context, t model.Task) (model.Task, error) {
	body, err := json.Marshal(t.Containers)
	if err != nil {
		return t, err
	}
	if t.Containers == nil {
		body = []byte("[]")
	}
	err = s.pool.QueryRow(ctx,
		`INSERT INTO tasks (id, tenant_id, service_id, task_set_id, task_definition_id, node_id,
		                    state, desired_state, ip, containers)
		 VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6, $7, $8, $9, $10)
		 RETURNING created_at, updated_at`,
		t.ID, t.TenantID, t.ServiceID, t.TaskSetID, t.TaskDefinitionID, t.NodeID,
		string(t.State), string(t.DesiredState), t.IP, body).
		Scan(&t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (s *Store) MarkTaskRunning(ctx context.Context, id string, containers []model.ContainerStatus, ip string) error {
	body, err := json.Marshal(containers)
	if err != nil {
		return err
	}
	if containers == nil {
		body = []byte("[]")
	}
	_, err = s.pool.Exec(ctx,
		`UPDATE tasks SET state = 'RUNNING', containers = $2,
		                  ip = COALESCE(NULLIF($3, ''), ip),
		                  started_at = COALESCE(started_at, now()), updated_at = now()
		 WHERE id = $1`, id, body, ip)
	return err
}

func (s *Store) UpdateTaskObservation(ctx context.Context, id string, containers []model.ContainerStatus, health model.Health) error {
	body, err := json.Marshal(containers)
	if err != nil {
		return err
	}
	if containers == nil {
		body = []byte("[]")
	}
	_, err = s.pool.Exec(ctx,
		`UPDATE tasks SET containers = $2, health = $3, updated_at = now() WHERE id = $1`,
		id, body, string(health))
	return err
}

func (s *Store) AssignTaskIP(ctx context.Context, id, ip string) error {
	_, err := s.pool.Exec(ctx, `UPDATE tasks SET ip = $2, updated_at = now() WHERE id = $1`, id, ip)
	return err
}

func (s *Store) StaleNodes(ctx context.Context, after time.Duration) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id FROM nodes WHERE status = 'ACTIVE' AND heartbeat_at < now() - $1::interval`,
		after.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) EvictNode(ctx context.Context, nodeID, reason string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE tasks SET state = 'STOPPED', desired_state = 'STOPPED',
		                  stopped_reason = $2, updated_at = now()
		 WHERE node_id = $1 AND state <> 'STOPPED'`, nodeID, reason)
	if err != nil {
		return 0, err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE nodes SET status = 'DRAINED' WHERE id = $1`, nodeID); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *Store) UpdateTaskState(ctx context.Context, id string, state model.TaskState, containers []model.ContainerStatus, stoppedReason, ip string) error {
	body, err := json.Marshal(containers)
	if err != nil {
		return err
	}
	if containers == nil {
		body = []byte("[]")
	}
	_, err = s.pool.Exec(ctx,
		`UPDATE tasks SET state = $2, containers = $3, stopped_reason = $4,
		                  ip = COALESCE(NULLIF($5, ''), ip), updated_at = now()
		 WHERE id = $1`,
		id, string(state), body, stoppedReason, ip)
	return err
}

func (s *Store) SetDesiredState(ctx context.Context, id string, state model.TaskState) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE tasks SET desired_state = $2, updated_at = now() WHERE id = $1`, id, string(state))
	return err
}

func (s *Store) Task(ctx context.Context, tenantID, id string) (model.Task, error) {
	tasks, err := s.queryTasks(ctx, taskSelect+` WHERE tenant_id = $1 AND id = $2`, tenantID, id)
	if err != nil {
		return model.Task{}, err
	}
	if len(tasks) == 0 {
		return model.Task{}, ErrNotFound
	}
	return tasks[0], nil
}

func (s *Store) ListTasks(ctx context.Context, tenantID string) ([]model.Task, error) {
	return s.queryTasks(ctx, taskSelect+` WHERE tenant_id = $1 ORDER BY created_at`, tenantID)
}

func (s *Store) TasksForService(ctx context.Context, serviceID string) ([]model.Task, error) {
	return s.queryTasks(ctx,
		taskSelect+` WHERE service_id = $1 AND state <> 'STOPPED' ORDER BY created_at`, serviceID)
}

func (s *Store) TasksForNode(ctx context.Context, nodeID string) ([]model.Task, error) {
	return s.queryTasks(ctx,
		taskSelect+` WHERE node_id = $1 AND state <> 'STOPPED' ORDER BY created_at`, nodeID)
}

func (s *Store) RunningTaskSpend(ctx context.Context, tenantID string) (cpu, memory, count int, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT COALESCE(SUM((d.spec->>'cpu')::int), 0),
		        COALESCE(SUM((d.spec->>'memory')::int), 0),
		        COUNT(*)
		 FROM tasks t JOIN task_definitions d ON d.id = t.task_definition_id
		 WHERE t.tenant_id = $1 AND t.state <> 'STOPPED'`, tenantID).
		Scan(&cpu, &memory, &count)
	return
}

const taskSelect = `SELECT id, tenant_id, COALESCE(service_id, ''), COALESCE(task_set_id, ''),
                           task_definition_id, node_id, state, desired_state, health, ip,
                           containers, stopped_reason, started_at, created_at, updated_at
                    FROM tasks`

func (s *Store) queryTasks(ctx context.Context, q string, args ...any) ([]model.Task, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Task
	for rows.Next() {
		var t model.Task
		var body []byte
		var state, desired, health string
		if err := rows.Scan(&t.ID, &t.TenantID, &t.ServiceID, &t.TaskSetID, &t.TaskDefinitionID,
			&t.NodeID, &state, &desired, &health, &t.IP, &body, &t.StoppedReason,
			&t.StartedAt, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		t.State = model.TaskState(state)
		t.DesiredState = model.TaskState(desired)
		t.Health = model.Health(health)
		if err := json.Unmarshal(body, &t.Containers); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) AppendEvent(ctx context.Context, e model.Event) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO events (tenant_id, kind, subject, message) VALUES ($1, $2, $3, $4)`,
		e.TenantID, e.Kind, e.Subject, e.Message)
	return err
}

func (s *Store) ListEvents(ctx context.Context, tenantID string, limit int) ([]model.Event, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, kind, subject, message, created_at
		 FROM events WHERE tenant_id = $1 ORDER BY id DESC LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Event
	for rows.Next() {
		var e model.Event
		if err := rows.Scan(&e.ID, &e.TenantID, &e.Kind, &e.Subject, &e.Message, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
