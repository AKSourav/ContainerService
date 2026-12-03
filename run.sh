#!/usr/bin/env bash
set -euo pipefail

export DATABASE_URL="${DATABASE_URL:-postgres://$(whoami)@localhost:5432/ecs?sslmode=disable}"
export ECS_MASTER_KEY="${ECS_MASTER_KEY:-dev-master-key-local}"
NODE="${NODE:-node-1}"

createdb ecs 2>/dev/null || true

echo "building…"
make build >/dev/null
npm --prefix ui run build >/dev/null 2>&1

pkill -f 'bin/(apiserver|controller|agent|proxy)' 2>/dev/null || true
sleep 1

mkdir -p .run
./bin/apiserver  -dsn "$DATABASE_URL" -addr :8080 -ui ui/dist > .run/apiserver.log 2>&1 &
sleep 2
./bin/controller -dsn "$DATABASE_URL" -interval 1s > .run/controller.log 2>&1 &
./bin/agent -dsn "$DATABASE_URL" -node "$NODE" -runtime fake -interval 1s \
  -listen 127.0.0.1:8081 -cpu 8000 -memory 16384 \
  -network fake -volumes dir -volume-root /tmp/ecs-volumes > .run/agent.log 2>&1 &
./bin/proxy -dsn "$DATABASE_URL" -http :8000 -dns 127.0.0.1:15353 -zone ecs.local > .run/proxy.log 2>&1 &

sleep 3
echo
echo "  apiserver   http://localhost:8080   (UI + API)"
echo "  ingress     http://localhost:8000   (host-routed, weighted)"
echo "  dns         127.0.0.1:15353          (svc.tenant.ecs.local)"
echo "  agent exec  http://localhost:8081"
echo "  logs        .run/*.log"
echo
echo "open http://localhost:8080 and sign up."
echo "stop with: pkill -f 'bin/(apiserver|controller|agent|proxy)'"
