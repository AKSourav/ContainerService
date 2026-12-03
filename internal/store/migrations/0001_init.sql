CREATE TABLE tenants (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE api_keys (
    id          TEXT PRIMARY KEY,
    tenant_id   TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    secret_hash BYTEA NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at  TIMESTAMPTZ
);

CREATE INDEX api_keys_tenant_idx ON api_keys (tenant_id);

CREATE TABLE quotas (
    tenant_id      TEXT PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    max_cpu        INTEGER NOT NULL,
    max_memory     INTEGER NOT NULL,
    max_tasks      INTEGER NOT NULL,
    max_volume_gib INTEGER NOT NULL
);

CREATE TABLE nodes (
    id                 TEXT PRIMARY KEY,
    cpu_capacity       INTEGER NOT NULL,
    memory_capacity    INTEGER NOT NULL,
    cpu_allocatable    INTEGER NOT NULL,
    memory_allocatable INTEGER NOT NULL,
    status             TEXT NOT NULL DEFAULT 'ACTIVE',
    heartbeat_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE task_definitions (
    id         TEXT PRIMARY KEY,
    tenant_id  TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    family     TEXT NOT NULL,
    revision   INTEGER NOT NULL,
    spec       JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, family, revision)
);

CREATE TABLE services (
    id                 TEXT PRIMARY KEY,
    tenant_id          TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    name               TEXT NOT NULL,
    task_definition_id TEXT NOT NULL REFERENCES task_definitions(id),
    desired_count      INTEGER NOT NULL CHECK (desired_count >= 0),
    deployment         JSONB NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);

CREATE TABLE deployments (
    id                 TEXT PRIMARY KEY,
    service_id         TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
    task_definition_id TEXT NOT NULL REFERENCES task_definitions(id),
    state              TEXT NOT NULL,
    failure_count      INTEGER NOT NULL DEFAULT 0,
    rollback_target    TEXT REFERENCES task_definitions(id),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX deployments_service_idx ON deployments (service_id);

CREATE TABLE task_sets (
    id            TEXT PRIMARY KEY,
    deployment_id TEXT NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    weight        INTEGER NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE tasks (
    id                 TEXT PRIMARY KEY,
    tenant_id          TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    service_id         TEXT REFERENCES services(id) ON DELETE CASCADE,
    task_set_id        TEXT REFERENCES task_sets(id) ON DELETE SET NULL,
    task_definition_id TEXT NOT NULL REFERENCES task_definitions(id),
    node_id            TEXT NOT NULL REFERENCES nodes(id),
    state              TEXT NOT NULL,
    desired_state      TEXT NOT NULL,
    ip                 TEXT NOT NULL DEFAULT '',
    containers         JSONB NOT NULL DEFAULT '[]'::jsonb,
    stopped_reason     TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX tasks_node_idx ON tasks (node_id) WHERE state <> 'STOPPED';
CREATE INDEX tasks_service_idx ON tasks (service_id) WHERE state <> 'STOPPED';
CREATE INDEX tasks_tenant_idx ON tasks (tenant_id);

CREATE TABLE volumes (
    id          TEXT PRIMARY KEY,
    tenant_id   TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    task_id     TEXT REFERENCES tasks(id) ON DELETE SET NULL,
    node_id     TEXT NOT NULL REFERENCES nodes(id),
    name        TEXT NOT NULL,
    type        TEXT NOT NULL,
    size_gib    INTEGER NOT NULL DEFAULT 0,
    device_path TEXT NOT NULL DEFAULT '',
    host_path   TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX volumes_task_idx ON volumes (task_id);

CREATE TABLE events (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL,
    subject    TEXT NOT NULL,
    message    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX events_tenant_idx ON events (tenant_id, id DESC);
