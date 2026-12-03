#!/usr/bin/env bash
# Install the three control-plane units plus the ingress proxy.
set -euo pipefail

BIN_DIR="${BIN_DIR:-/usr/local/bin}"
NODE="${NODE:-$(hostname)}"
DSN="${DATABASE_URL:?set DATABASE_URL}"
MASTER_KEY="${ECS_MASTER_KEY:?set ECS_MASTER_KEY}"

log() { echo "==> $*"; }

id -u ecs >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin ecs

write_unit() {
  local name="$1" desc="$2" exec="$3" user="${4:-ecs}"
  cat > "/etc/systemd/system/${name}.service" <<EOF
[Unit]
Description=${desc}
After=network-online.target containerd.service
Wants=network-online.target

[Service]
Type=simple
User=${user}
Environment=DATABASE_URL=${DSN}
Environment=ECS_MASTER_KEY=${MASTER_KEY}
ExecStart=${exec}
Restart=always
RestartSec=2
LimitNOFILE=1048576
# 450 tasks means ~900 processes: one shim plus one VMM each.
TasksMax=infinity

[Install]
WantedBy=multi-user.target
EOF
}

write_unit ecs-apiserver "ECS API server"  "${BIN_DIR}/apiserver -dsn \${DATABASE_URL} -addr :8080 -ui /var/lib/ecs/ui"
write_unit ecs-controller "ECS controller" "${BIN_DIR}/controller -dsn \${DATABASE_URL} -interval 2s"
write_unit ecs-proxy     "ECS ingress"     "${BIN_DIR}/proxy -dsn \${DATABASE_URL} -http :80 -https :443 -acme"
# the agent needs root for containerd, CNI, nftables and LVM
write_unit ecs-agent     "ECS node agent"  "${BIN_DIR}/agent -dsn \${DATABASE_URL} -node ${NODE} -runtime containerd -network cni -volumes lvm" root

log "enabling units"
systemctl daemon-reload
systemctl enable --now ecs-apiserver ecs-controller ecs-agent ecs-proxy
sleep 2
systemctl --no-pager --lines=0 status ecs-apiserver ecs-controller ecs-agent ecs-proxy || true

log "done"
