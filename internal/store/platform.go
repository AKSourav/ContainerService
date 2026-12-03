package store

import (
	"context"
	"time"

	"github.com/aksourav/ecs/internal/model"
	"github.com/jackc/pgx/v5"
)

type Crypto interface {
	Seal(plaintext string) (nonce, ciphertext []byte, err error)
	Open(nonce, ciphertext []byte) (string, error)
}

func (s *Store) SetCrypto(c Crypto) { s.crypto = c }

func (s *Store) PutSecret(ctx context.Context, tenantID, id, name, value string) error {
	nonce, ct, err := s.crypto.Seal(value)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO secrets (id, tenant_id, name, nonce, ciphertext)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (tenant_id, name) DO UPDATE SET nonce = EXCLUDED.nonce, ciphertext = EXCLUDED.ciphertext`,
		id, tenantID, name, nonce, ct)
	return err
}

func (s *Store) DeleteSecret(ctx context.Context, tenantID, name string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM secrets WHERE tenant_id = $1 AND name = $2`, tenantID, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListSecrets(ctx context.Context, tenantID string) ([]model.Secret, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, name, created_at FROM secrets WHERE tenant_id = $1 ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Secret
	for rows.Next() {
		var x model.Secret
		if err := rows.Scan(&x.ID, &x.TenantID, &x.Name, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) SecretValues(ctx context.Context, tenantID string, names []string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT name, nonce, ciphertext FROM secrets WHERE tenant_id = $1 AND name = ANY($2)`, tenantID, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]string{}
	for rows.Next() {
		var name string
		var nonce, ct []byte
		if err := rows.Scan(&name, &nonce, &ct); err != nil {
			return nil, err
		}
		v, err := s.crypto.Open(nonce, ct)
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, rows.Err()
}

func (s *Store) PutRegistryAuth(ctx context.Context, tenantID, id, registry, username, password string) error {
	nonce, ct, err := s.crypto.Seal(password)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO registry_credentials (id, tenant_id, registry, username, nonce, ciphertext)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (tenant_id, registry) DO UPDATE
		 SET username = EXCLUDED.username, nonce = EXCLUDED.nonce, ciphertext = EXCLUDED.ciphertext`,
		id, tenantID, registry, username, nonce, ct)
	return err
}

func (s *Store) RegistryAuths(ctx context.Context, tenantID string) ([]model.RegistryCredential, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT registry, username, nonce, ciphertext FROM registry_credentials WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.RegistryCredential
	for rows.Next() {
		var x model.RegistryCredential
		var nonce, ct []byte
		if err := rows.Scan(&x.Registry, &x.Username, &nonce, &ct); err != nil {
			return nil, err
		}
		pw, err := s.crypto.Open(nonce, ct)
		if err != nil {
			return nil, err
		}
		x.Password = pw
		out = append(out, x)
	}
	return out, rows.Err()
}

type LogRecord struct {
	TenantID  string
	TaskID    string
	Container string
	Stream    string
	Line      string
	At        time.Time
}

func (s *Store) AppendLogs(ctx context.Context, records []LogRecord) error {
	if len(records) == 0 {
		return nil
	}
	rows := make([][]any, len(records))
	for i, r := range records {
		at := r.At
		if at.IsZero() {
			at = time.Now().UTC()
		}
		rows[i] = []any{r.TenantID, r.TaskID, r.Container, r.Stream, r.Line, at}
	}
	_, err := s.pool.CopyFrom(ctx,
		pgx.Identifier{"log_lines"},
		[]string{"tenant_id", "task_id", "container", "stream", "line", "at"},
		pgx.CopyFromRows(rows))
	return err
}

func (s *Store) QueryLogs(ctx context.Context, tenantID, taskID, container string, sinceID int64, limit int) ([]model.LogLine, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, task_id, container, stream, line, at
		 FROM log_lines
		 WHERE tenant_id = $1
		   AND ($2 = '' OR task_id = $2)
		   AND ($3 = '' OR container = $3)
		   AND id > $4
		 ORDER BY id ASC LIMIT $5`,
		tenantID, taskID, container, sinceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.LogLine
	for rows.Next() {
		var l model.LogLine
		if err := rows.Scan(&l.ID, &l.TaskID, &l.Container, &l.Stream, &l.Line, &l.At); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) PruneLogs(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM log_lines WHERE at < now() - $1::interval`,
		olderThan.String())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *Store) RecordTaskMetrics(ctx context.Context, taskID string, cpu float64, mem, rx, tx int64) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO task_metrics (task_id, cpu_percent, memory_bytes, rx_bytes, tx_bytes, updated_at)
		 VALUES ($1, $2, $3, $4, $5, now())
		 ON CONFLICT (task_id) DO UPDATE SET
		   cpu_percent = EXCLUDED.cpu_percent, memory_bytes = EXCLUDED.memory_bytes,
		   rx_bytes = EXCLUDED.rx_bytes, tx_bytes = EXCLUDED.tx_bytes, updated_at = now()`,
		taskID, cpu, mem, rx, tx)
	return err
}

func (s *Store) ServiceMetrics(ctx context.Context, serviceID string) (cpu float64, mem float64, n int, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT COALESCE(AVG(m.cpu_percent), 0), COALESCE(AVG(m.memory_bytes), 0), COUNT(*)
		 FROM task_metrics m JOIN tasks t ON t.id = m.task_id
		 WHERE t.service_id = $1 AND t.state = 'RUNNING'`, serviceID).
		Scan(&cpu, &mem, &n)
	return
}

func (s *Store) TaskMetrics(ctx context.Context, tenantID, taskID string) (model.TaskMetrics, error) {
	var m model.TaskMetrics
	err := s.pool.QueryRow(ctx,
		`SELECT m.task_id, m.cpu_percent, m.memory_bytes, m.rx_bytes, m.tx_bytes, m.updated_at
		 FROM task_metrics m JOIN tasks t ON t.id = m.task_id
		 WHERE t.tenant_id = $1 AND m.task_id = $2`, tenantID, taskID).
		Scan(&m.TaskID, &m.CPUPercent, &m.MemoryBytes, &m.RxBytes, &m.TxBytes, &m.UpdatedAt)
	return m, norm(err)
}

func (s *Store) Audit(ctx context.Context, e model.AuditEntry) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO audit_log (tenant_id, key_id, action, resource, status, detail)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		e.TenantID, e.KeyID, e.Action, e.Resource, e.Status, e.Detail)
	return err
}

func (s *Store) ListAudit(ctx context.Context, tenantID string, limit int) ([]model.AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, key_id, action, resource, status, detail, created_at
		 FROM audit_log WHERE tenant_id = $1 ORDER BY id DESC LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.AuditEntry
	for rows.Next() {
		var e model.AuditEntry
		if err := rows.Scan(&e.ID, &e.TenantID, &e.KeyID, &e.Action, &e.Resource,
			&e.Status, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) PutRoute(ctx context.Context, r model.Route) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO routes (id, tenant_id, service_id, hostname, path_prefix, container_port)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (hostname) DO UPDATE SET
		   service_id = EXCLUDED.service_id, path_prefix = EXCLUDED.path_prefix,
		   container_port = EXCLUDED.container_port`,
		r.ID, r.TenantID, r.ServiceID, r.Hostname, r.PathPrefix, r.ContainerPort)
	return err
}

func (s *Store) ListRoutes(ctx context.Context, tenantID string) ([]model.Route, error) {
	return s.queryRoutes(ctx,
		`SELECT id, tenant_id, service_id, hostname, path_prefix, container_port, created_at
		 FROM routes WHERE tenant_id = $1 ORDER BY hostname`, tenantID)
}

func (s *Store) AllRoutes(ctx context.Context) ([]model.Route, error) {
	return s.queryRoutes(ctx,
		`SELECT id, tenant_id, service_id, hostname, path_prefix, container_port, created_at
		 FROM routes ORDER BY hostname`)
}

func (s *Store) queryRoutes(ctx context.Context, q string, args ...any) ([]model.Route, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Route
	for rows.Next() {
		var r model.Route
		if err := rows.Scan(&r.ID, &r.TenantID, &r.ServiceID, &r.Hostname,
			&r.PathPrefix, &r.ContainerPort, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRoute(ctx context.Context, tenantID, hostname string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM routes WHERE tenant_id = $1 AND hostname = $2`, tenantID, hostname)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type Upstream struct {
	Hostname      string
	PathPrefix    string
	ServiceID     string
	TaskSetID     string
	Weight        int
	IP            string
	ContainerPort int
}

func (s *Store) RoutingTable(ctx context.Context) ([]Upstream, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT r.hostname, r.path_prefix, r.service_id,
		        COALESCE(t.task_set_id, ''), COALESCE(ts.weight, 100),
		        t.ip, r.container_port
		 FROM routes r
		 JOIN tasks t ON t.service_id = r.service_id
		 LEFT JOIN task_sets ts ON ts.id = t.task_set_id
		 WHERE t.state = 'RUNNING' AND t.ip <> '' AND t.health <> 'UNHEALTHY'
		 ORDER BY r.hostname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Upstream
	for rows.Next() {
		var u Upstream
		if err := rows.Scan(&u.Hostname, &u.PathPrefix, &u.ServiceID,
			&u.TaskSetID, &u.Weight, &u.IP, &u.ContainerPort); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) PutScalingPolicy(ctx context.Context, p model.ScalingPolicy) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO scaling_policies (id, tenant_id, service_id, metric, target, min_count, max_count, cooldown_seconds)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 ON CONFLICT (service_id, metric) DO UPDATE SET
		   target = EXCLUDED.target, min_count = EXCLUDED.min_count,
		   max_count = EXCLUDED.max_count, cooldown_seconds = EXCLUDED.cooldown_seconds`,
		p.ID, p.TenantID, p.ServiceID, p.Metric, p.Target, p.MinCount, p.MaxCount, p.CooldownSeconds)
	return err
}

func (s *Store) ScalingPolicies(ctx context.Context) ([]model.ScalingPolicy, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, service_id, metric, target, min_count, max_count, cooldown_seconds, last_scaled_at
		 FROM scaling_policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.ScalingPolicy
	for rows.Next() {
		var p model.ScalingPolicy
		if err := rows.Scan(&p.ID, &p.TenantID, &p.ServiceID, &p.Metric, &p.Target,
			&p.MinCount, &p.MaxCount, &p.CooldownSeconds, &p.LastScaledAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) MarkScaled(ctx context.Context, policyID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE scaling_policies SET last_scaled_at = now() WHERE id = $1`, policyID)
	return err
}

func (s *Store) PutScheduledTask(ctx context.Context, t model.ScheduledTask) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO scheduled_tasks (id, tenant_id, name, task_definition_id, every_seconds, next_run_at)
		 VALUES ($1, $2, $3, $4, $5, now())
		 ON CONFLICT (tenant_id, name) DO UPDATE SET
		   task_definition_id = EXCLUDED.task_definition_id, every_seconds = EXCLUDED.every_seconds`,
		t.ID, t.TenantID, t.Name, t.TaskDefinitionID, t.EverySeconds)
	return err
}

func (s *Store) DueScheduledTasks(ctx context.Context) ([]model.ScheduledTask, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, name, task_definition_id, every_seconds, last_run_at, next_run_at
		 FROM scheduled_tasks WHERE next_run_at <= now()
		 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.ScheduledTask
	for rows.Next() {
		var t model.ScheduledTask
		if err := rows.Scan(&t.ID, &t.TenantID, &t.Name, &t.TaskDefinitionID,
			&t.EverySeconds, &t.LastRunAt, &t.NextRunAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) MarkScheduledRun(ctx context.Context, id string, every int) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE scheduled_tasks SET last_run_at = now(), next_run_at = now() + ($2 || ' seconds')::interval
		 WHERE id = $1`, id, every)
	return err
}

func (s *Store) RecordUsage(ctx context.Context, tenantID, taskID, metric string, quantity float64, start, end time.Time) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO usage_events (tenant_id, task_id, metric, quantity, window_start, window_end)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		tenantID, taskID, metric, quantity, start, end)
	return err
}

func (s *Store) RollUpUsage(ctx context.Context) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO usage_rollups (tenant_id, metric, day, quantity)
		 SELECT tenant_id, metric, window_end::date, SUM(quantity)
		 FROM usage_events GROUP BY tenant_id, metric, window_end::date
		 ON CONFLICT (tenant_id, metric, day) DO UPDATE SET quantity = EXCLUDED.quantity`)
	return err
}

func (s *Store) Usage(ctx context.Context, tenantID string, days int) ([]model.UsageRollup, error) {
	if days <= 0 {
		days = 30
	}
	rows, err := s.pool.Query(ctx,
		`SELECT tenant_id, metric, day::text, quantity
		 FROM usage_rollups
		 WHERE tenant_id = $1 AND day >= current_date - $2::int
		 ORDER BY day DESC, metric`, tenantID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.UsageRollup
	for rows.Next() {
		var u model.UsageRollup
		if err := rows.Scan(&u.TenantID, &u.Metric, &u.Day, &u.Quantity); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

type Endpoint struct {
	TenantID    string
	ServiceName string
	TaskID      string
	IP          string
}

func (s *Store) ServiceEndpoints(ctx context.Context) ([]Endpoint, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT t.tenant_id, sv.name, t.id, t.ip
		 FROM tasks t JOIN services sv ON sv.id = t.service_id
		 WHERE t.state = 'RUNNING' AND t.ip <> '' AND t.health <> 'UNHEALTHY'
		 ORDER BY sv.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Endpoint
	for rows.Next() {
		var e Endpoint
		if err := rows.Scan(&e.TenantID, &e.ServiceName, &e.TaskID, &e.IP); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) CreateVolume(ctx context.Context, v model.Volume) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO volumes (id, tenant_id, task_id, node_id, name, type, size_gib, device_path, host_path)
		 VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6, $7, $8, $9)`,
		v.ID, v.TenantID, v.TaskID, v.NodeID, v.Name, string(v.Type), v.SizeGiB, v.DevicePath, v.HostPath)
	return err
}

func (s *Store) VolumesForTask(ctx context.Context, taskID string) ([]model.Volume, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, COALESCE(task_id, ''), node_id, name, type, size_gib, device_path, host_path, created_at
		 FROM volumes WHERE task_id = $1 ORDER BY name`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Volume
	for rows.Next() {
		var v model.Volume
		var typ string
		if err := rows.Scan(&v.ID, &v.TenantID, &v.TaskID, &v.NodeID, &v.Name, &typ,
			&v.SizeGiB, &v.DevicePath, &v.HostPath, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.Type = model.VolumeType(typ)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) DeleteVolumesForTask(ctx context.Context, taskID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM volumes WHERE task_id = $1`, taskID)
	return err
}

func (s *Store) TenantVolumeUsage(ctx context.Context, tenantID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(SUM(size_gib), 0) FROM volumes WHERE tenant_id = $1`, tenantID).Scan(&n)
	return n, err
}
