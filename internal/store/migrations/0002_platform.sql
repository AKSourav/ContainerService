ALTER TABLE tasks ADD COLUMN health TEXT NOT NULL DEFAULT 'UNKNOWN';
ALTER TABLE tasks ADD COLUMN started_at TIMESTAMPTZ;

ALTER TABLE task_sets ADD COLUMN status TEXT NOT NULL DEFAULT 'ACTIVE';
ALTER TABLE deployments ADD COLUMN desired_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE services ADD COLUMN primary_deployment_id TEXT;

CREATE TABLE secrets (
    id         TEXT PRIMARY KEY,
    tenant_id  TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    nonce      BYTEA NOT NULL,
    ciphertext BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE registry_credentials (
    id         TEXT PRIMARY KEY,
    tenant_id  TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    registry   TEXT NOT NULL,
    username   TEXT NOT NULL,
    nonce      BYTEA NOT NULL,
    ciphertext BYTEA NOT NULL,
    UNIQUE (tenant_id, registry)
);

CREATE TABLE audit_log (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  TEXT NOT NULL DEFAULT '',
    key_id     TEXT NOT NULL DEFAULT '',
    action     TEXT NOT NULL,
    resource   TEXT NOT NULL,
    status     INTEGER NOT NULL,
    detail     TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX audit_log_tenant_idx ON audit_log (tenant_id, id DESC);

CREATE TABLE routes (
    id             TEXT PRIMARY KEY,
    tenant_id      TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    service_id     TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
    hostname       TEXT NOT NULL UNIQUE,
    path_prefix    TEXT NOT NULL DEFAULT '/',
    container_port INTEGER NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX routes_service_idx ON routes (service_id);

CREATE TABLE task_metrics (
    task_id      TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    cpu_percent  DOUBLE PRECISION NOT NULL DEFAULT 0,
    memory_bytes BIGINT NOT NULL DEFAULT 0,
    rx_bytes     BIGINT NOT NULL DEFAULT 0,
    tx_bytes     BIGINT NOT NULL DEFAULT 0,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE log_lines (
    id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    task_id   TEXT NOT NULL,
    container TEXT NOT NULL,
    stream    TEXT NOT NULL,
    line      TEXT NOT NULL,
    at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX log_lines_lookup_idx ON log_lines (tenant_id, task_id, id DESC);
CREATE INDEX log_lines_age_idx ON log_lines (at);

CREATE TABLE scaling_policies (
    id               TEXT PRIMARY KEY,
    tenant_id        TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    service_id       TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
    metric           TEXT NOT NULL,
    target           DOUBLE PRECISION NOT NULL,
    min_count        INTEGER NOT NULL,
    max_count        INTEGER NOT NULL,
    cooldown_seconds INTEGER NOT NULL DEFAULT 60,
    last_scaled_at   TIMESTAMPTZ,
    UNIQUE (service_id, metric)
);

CREATE TABLE scheduled_tasks (
    id                 TEXT PRIMARY KEY,
    tenant_id          TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    name               TEXT NOT NULL,
    task_definition_id TEXT NOT NULL REFERENCES task_definitions(id),
    every_seconds      INTEGER NOT NULL,
    last_run_at        TIMESTAMPTZ,
    next_run_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE usage_events (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id    TEXT NOT NULL,
    task_id      TEXT NOT NULL DEFAULT '',
    metric       TEXT NOT NULL,
    quantity     DOUBLE PRECISION NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    window_end   TIMESTAMPTZ NOT NULL
);

CREATE INDEX usage_events_tenant_idx ON usage_events (tenant_id, window_end);

CREATE TABLE usage_rollups (
    tenant_id TEXT NOT NULL,
    metric    TEXT NOT NULL,
    day       DATE NOT NULL,
    quantity  DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (tenant_id, metric, day)
);
