#!/usr/bin/env bash
# End-to-end example: sign a tenant up and deploy a real workload through the API.
#
# Walks the whole product: signup -> secrets -> task definition -> service ->
# public route -> autoscaling -> new revision -> rolling deploy -> rollback.
# Everything here is exactly what the UI does.
set -euo pipefail

API="${API:-http://localhost:8080}"
EMAIL="${EMAIL:-demo@acme.test}"
PASSWORD="${PASSWORD:-demo12345}"
ORG="${ORG:-Acme Inc}"
DOMAIN="${DOMAIN:-acme.ecs.local}"
JAR="$(mktemp)"
trap 'rm -f "$JAR"' EXIT

j() { python3 -c "import sys,json;d=json.load(sys.stdin);$1"; }
step() { printf '\n\033[1m== %s\033[0m\n' "$*"; }

api() {
  local method="$1" path="$2" body="${3:-}"
  if [[ -n "$body" ]]; then
    curl -sS -b "$JAR" -c "$JAR" -X "$method" "$API$path" \
      -H 'Content-Type: application/json' -d "$body"
  else
    curl -sS -b "$JAR" -c "$JAR" -X "$method" "$API$path"
  fi
}

step "1. Sign up — creates an isolated tenant, a quota and an API key"
if ! api POST /auth/signup \
  "{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\",\"org\":\"$ORG\"}" \
  | j "print('   tenant:', d['account']['tenantId'])" 2>/dev/null; then
  echo "   account exists, signing in instead"
  api POST /auth/login "{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\"}" \
    | j "print('   tenant:', d['account']['tenantId'])"
fi

step "2. Store a secret — AES-256-GCM at rest, injected as an env var, never readable back"
api PUT /v1/secrets '{"name":"DATABASE_PASSWORD","value":"s3cr3t-rotate-me"}' >/dev/null
api PUT /v1/secrets '{"name":"REDIS_URL","value":"redis://localhost:6379"}' >/dev/null
api GET /v1/secrets | j "print('   stored:', ', '.join(s['name'] for s in d['secrets']))"

step "3. Register task definition v1 — three containers, three volumes, one microVM"
TD1=$(api POST /v1/task-definitions "$(cat "$(dirname "$0")/acme-api.json")" | j "print(d['id'])")
echo "   $TD1"
api GET /v1/task-definitions | j "
for x in d['taskDefinitions']:
    c = ', '.join(y['name'] for y in x['spec']['containers'])
    print(f\"   {x['family']}:{x['revision']}  [{c}]\")"

step "4. Create the service — desiredCount 3 means THREE separate microVMs"
SVC=$(api POST /v1/services \
  "{\"name\":\"api\",\"taskDefinitionId\":\"$TD1\",\"desiredCount\":3}" \
  | j "print(d.get('id',''))")
if [[ -z "$SVC" ]]; then
  echo "   service 'api' exists, reusing it"
  SVC=$(api GET /v1/services | j "print(d['services'][0]['service']['id'])")
  api PATCH "/v1/services/$SVC" "{\"desiredCount\":3,\"taskDefinitionId\":\"$TD1\"}" >/dev/null
fi
echo "   $SVC"

echo "   waiting for convergence…"
for _ in $(seq 1 20); do
  n=$(api GET /v1/services | j "print(d['services'][0]['runningCount'])")
  [[ "$n" == "3" ]] && break
  sleep 1
done
api GET "/v1/services/$SVC" | j "
print(f\"   running {sum(1 for t in d['tasks'] if t['state']=='RUNNING')}/{d['service']['desiredCount']}\")
for t in d['tasks']:
    cs = ', '.join(f\"{c['name']}={c['state']}\" for c in (t.get('containers') or []))
    print(f\"   {t['id'][:22]} {t['state']:<9} ip={t.get('ip') or '-':<12} [{cs}]\")"

step "5. Publish a public route — the proxy picks upstreams by task-set weight"
api PUT /v1/routes \
  "{\"serviceId\":\"$SVC\",\"hostname\":\"$DOMAIN\",\"pathPrefix\":\"/\",\"containerPort\":8080}" \
  | j "print(f\"   {d['hostname']}{d['pathPrefix']} -> port {d['containerPort']}\")"

step "6. Attach an autoscaling policy — target tracking on CPU"
api PUT "/v1/services/$SVC/scaling" \
  '{"metric":"cpu","target":60,"minCount":2,"maxCount":8,"cooldownSeconds":30}' \
  | j "print(f\"   {d['metric']} target={d['target']}% range={d['minCount']}-{d['maxCount']}\")"

step "7. Register v2 — a new immutable revision, which is what makes rollback free"
V2_SPEC=$(sed 's|:1\.0\.0|:2.0.0|g' "$(dirname "$0")/acme-api.json")
TD2=$(api POST /v1/task-definitions "$V2_SPEC" | j "print(d['id'])")
echo "   $TD2  (api image now :2.0.0)"

step "8. Rolling deploy to v2 — min 100% / max 200%, circuit breaker armed"
api POST "/v1/services/$SVC/deploy" "{\"taskDefinitionId\":\"$TD2\"}" \
  | j "print(f\"   deployment {d['id']} {d['state']} rollbackTarget={d['rollbackTarget'][:18]}\")"

echo "   watching…"
for _ in $(seq 1 30); do
  state=$(api GET "/v1/services/$SVC" | j "print(d['deployments'][0]['state'])")
  [[ "$state" != "IN_PROGRESS" ]] && break
  sleep 1
done
api GET "/v1/services/$SVC" | j "
print(f\"   now serving {d['taskDefinition']['family']}:{d['taskDefinition']['revision']}\")
print(f\"   image      {d['taskDefinition']['spec']['containers'][0]['image']}\")
print(f\"   deployment {d['deployments'][0]['state']} failures={d['deployments'][0]['failureCount']}\")"

step "9. Logs and exec"
TASK=$(api GET "/v1/services/$SVC" | j "print(d['tasks'][0]['id'])")
api GET "/v1/logs?taskId=$TASK&limit=5" | j "
for l in d['lines'][:5]: print(f\"   [{l['container']}] {l['line']}\")"
api POST "/v1/tasks/$TASK/exec" '{"container":"worker","command":["/bin/sh","-c","echo hello from worker"]}' \
  | j "print('   exec exit', d.get('exitCode'), '-', (d.get('stdout') or d.get('error','')).strip())"

step "10. Usage and quota"
api GET /v1/me | j "
q,u = d['quota'], d['usage']
print(f\"   cpu    {u['cpu']}/{q['maxCpu']}\")
print(f\"   memory {u['memory']}/{q['maxMemory']} MiB\")
print(f\"   tasks  {u['tasks']}/{q['maxTasks']}\")"
api GET '/v1/usage?days=7' | j "
if not d['usage']: print('   (metering rolls up every 60s)')
for r in d['usage']: print(f\"   {r['day']}  {r['metric']:<18} {r['quantity']:.1f}\")"

step "Done"
cat <<EOF
   Sign in at $API with $EMAIL / $PASSWORD

   The service is routed at http://$DOMAIN — start the proxy to serve it:
     ./bin/proxy -dsn "\$DATABASE_URL" -http :8000
     curl -H 'Host: $DOMAIN' http://localhost:8000/
EOF
