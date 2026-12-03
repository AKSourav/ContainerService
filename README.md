# ecs — a multi-tenant container PaaS on one bare-metal box

An ECS-shaped control plane with a React UI. Sign up, register a task definition, create a service,
and get N replicas — each replica a hardware-virtualized microVM with its own guest kernel, so
tenants never share a kernel.

See [IMPLEMENTATION.md](IMPLEMENTATION.md) for the design and `AWS-ECS.md` for the AWS feature
reference it is drawn from.

## Run it

```bash
brew services run postgresql@18
./run.sh
```

Then open **http://localhost:8080** and sign up. Stop with
`pkill -f 'bin/(apiserver|controller|agent|proxy)'`.

`run.sh` builds the Go binaries and the UI, then starts four processes:

| Process | Port | Role |
|---|---|---|
| `apiserver` | 8080 | REST API + serves the UI. Validates, writes desired state. Decides nothing. |
| `controller` | — | Leader-elected. Quota admission, placement, reconcile, deployments, autoscaling, metering. |
| `agent` | 8081 | Converges `tasks WHERE node_id = me`. Provisions volumes and networking. Serves exec and the task metadata/credentials endpoint. |
| `proxy` | 8000 | Host-routed ingress with task-set traffic weights, ACME TLS, and internal DNS on 15353. |

For UI development with hot reload, run `npm --prefix ui run dev` (port 5173, proxies to 8080).

## The flow in the UI

1. **Sign up** — creates an isolated tenant, a quota, and an API key.
2. **Task definitions** — paste a JSON spec. Server-side validation rejects port collisions across
   containers, block volumes mounted by more than one container, dependency cycles, and deploy
   deadlocks. Every registration is a new immutable revision.
3. **Services** — create one with a desired count. Each replica is a separate microVM.
4. **Service detail** — scale, deploy a new revision (rolling, with circuit-breaker rollback),
   watch deployment history.
5. **Task detail** — see all containers in the microVM, stream logs, exec into a named container,
   read CPU/memory.
6. **Settings** — rotate the API key, manage secrets, view quota.

The CLI drives the same API: `ECS_TOKEN=key:secret ./bin/ecsctl services`.

## Example tenant deployment

```bash
./examples/seed-tenant.sh
```

Signs a tenant up and walks the whole product: secrets → task definition →
service at 3 replicas → public route → autoscaling policy → new revision →
rolling deploy → logs → exec → usage. Idempotent; re-run it freely.

Then sign in at http://localhost:8080 with `demo@acme.test` / `demo12345`.

## Status

All nine phases of the plan have code. Verified against a running stack on macOS with the fake
runtime; the Linux microVM path compiles and cross-compiles but **has never executed**.

| Phase | State |
|---|---|
| 0 — Foundations | schema, migrations, auth, leader election, LISTEN/NOTIFY, node eviction, `deploy/` host setup scripts ✅ · **gate never run** ❌ |
| 1 — Core orchestration | task definitions, services, reconcile, 7-state lifecycle, health checks, `dependsOn` conditions, RunTask, events ✅ |
| 2 — Deployments | rolling min/max %, task sets, traffic weights, circuit breaker + rollback ✅ |
| 3 — Networking | ingress proxy (host routing, weighted task sets, ACME), internal DNS, per-task netns/IP, CNI + nftables for Linux ✅ |
| 4 — Storage | per-replica block volumes, shared virtiofs volumes, LVM thin-pool provisioner for Linux ✅ |
| 5 — Tenancy | quotas, isolation, AES-256-GCM secrets, registry creds, audit log, task-role credentials ✅ · egress rate limits ❌ |
| 6 — Observability | log pipeline + query + retention, metrics, exec API, deploy history ✅ |
| 7 — Autoscaling | target tracking on CPU/memory, cooldown, scheduled tasks ✅ |
| 8 — Metering | vCPU-seconds, GiB-seconds, volume GiB-hours, daily rollups, usage API ✅ · Stripe ❌ |

### Verified by running it

Signup/login/logout, session + API-key auth, tenant isolation (a second tenant sees nothing and
gets 404 on direct IDs), validation rejections, 3-container tasks converging with per-task IPs,
`dependsOn: HEALTHY` gating on a real health probe, secrets injected as env vars and encrypted at
rest (zero plaintext rows), logs, exec routed API → agent, scaling, rolling deploy to a new
revision, circuit-breaker rollback, per-replica block volumes with a shared virtiofs volume,
ingress routing by Host header with unknown hosts 404ing, internal DNS returning one A record per
replica, task-credentials endpoint rejecting non-task callers, usage metering, audit log, log
retention pruning, and stale-node eviction.

32 Go tests pass. `go vet` clean. Cross-compiles for `linux/amd64` and `linux/arm64`.

### Deploy to the bare-metal node

```bash
sudo deploy/00-host-setup.sh    # containerd, Kata, Cloud Hypervisor, CNI
sudo deploy/01-storage.sh       # devmapper thin pool + LVM thin pool on EBS
sudo deploy/02-containerd.sh    # config + kata runtime handler
sudo deploy/03-gate.sh          # THE GATE — proves a real guest kernel boots
sudo deploy/04-systemd.sh       # install and start the four units
```

**`03-gate.sh` is the one that matters.** It boots a Kata task and compares the guest kernel to the
host's. If they match, you have a namespace rather than a microVM and the entire isolation story is
false. Nothing downstream should be trusted until it passes.

### Known gaps

- **The Phase 0 gate has never run.** The scripts and `internal/runtime/containerd_linux.go`
  compile and cross-compile, but no microVM has ever booted. This needs the `.metal` instance and
  is the single largest remaining risk.
- **Everything verified so far ran on the fake runtime** — real container execution, CNI, nftables,
  and LVM are unexercised.
- **Logs live in Postgres.** Simple and correct, wrong at scale.
- **Fake-runtime metrics report CPU 0%**, so autoscaling scales toward the minimum. The containerd
  path computes real deltas from cgroup counters.
- **Exec is request/response** — no TTY, no streaming, no stdout/stderr split.
- **No egress rate limiting**, and no Stripe export (metering data exists; billing is manual).

## Architecture

`apiserver` authenticates and writes **desired state** to Postgres. `controller` is the only
component that **decides**. `agent` is a dumb executor that converges its own host. The agent never
makes a placement decision — that single rule is what keeps adding a second node a deployment
change rather than a rewrite.

One ECS **Task** is one Kata **sandbox** is one **microVM**, containing N containers that share a
network namespace. A service with `desiredCount: 3` is three separate microVMs, each with its own
block volumes.

### The detail that decides one microVM vs three

With containerd's native API there is no CRI to group containers into a sandbox. The agent sets the
annotations itself — `internal/runtime/containerd_linux.go`:

```
io.katacontainers.pkg.oci.container_type = pod_sandbox   // first container boots the VM
io.katacontainers.pkg.oci.container_type = pod_container // the rest join it
io.katacontainers.pkg.oci.sandbox_id     = <task id>     // all of them
```

Get this wrong and a three-container task becomes three isolated microVMs. Verify the keys against
your installed Kata version before trusting the first green test.

## Develop

```bash
make check    # vet + tests + cross-compile for linux/amd64 and linux/arm64
make test     # needs TEST_DATABASE_URL or a local ecs_test database
```

~60–65% of the codebase builds and tests natively on macOS against the fake runtime. Kata, Cloud
Hypervisor, KVM, nftables, and devmapper are Linux kernel features compiled only under
`//go:build linux`.

## Layout

```
cmd/{apiserver,controller,agent,proxy,ecsctl,ecsadm}
internal/
  model/      domain types + validation
  store/      Postgres, migrations, leader election, LISTEN/NOTIFY
  controller/ reconcile, quota, placement, deployments, autoscaling, metering
  agent/      node convergence, health probes, log shipping, exec server
  runtime/    NodeRuntime seam — fake (portable) and containerd/Kata (linux)
  proxy/      ingress: routing table, task-set weights, ACME
  dns/        internal service discovery
  netns/      per-task networking — fake (portable) and CNI + nftables (linux)
  volume/     volumes — dir (portable) and LVM thin pool (linux)
  api/        REST handlers, session + API-key auth, audit
  auth/       accounts, sessions, API keys
  secrets/    AES-256-GCM envelope encryption
ui/           React + TypeScript + Vite
deploy/       host bootstrap scripts, including the Phase 0 gate
examples/     sample task definition + seed-tenant.sh walkthrough
```
