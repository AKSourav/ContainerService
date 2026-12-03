# Single-Node Multi-Tenant Container PaaS ("ECS-like")

## Context

We have a bare-metal EC2 `.metal` instance with attached EBS volumes and want to turn it into a
commercial, multi-tenant container platform — an ECS-shaped product we sell to customers.

`AWS-ECS.md` in this repo is the feature reference we are working from. It describes a distributed,
multi-AZ managed service. We are building a meaningful subset of it on one box. The purpose of this
plan is to name exactly which subset, how it is built, and what we can honestly promise.

The repo is currently empty apart from `AWS-ECS.md`. This is greenfield.

**Intended outcome:** a sellable v1 — customers get an API key, push an image, register a task
definition, create a service, and get a TLS-terminated public URL, with logs, metrics, quotas, and
metered usage. Workloads run in hardware-virtualized microVMs so tenants cannot reach each other
through the kernel.

### Decisions already made

| Decision | Choice | Why |
|---|---|---|
| Delivery model | Hosted multi-tenant PaaS | We run the box; customers get an API |
| Control surface | REST API + CLI, ECS-shaped verbs | Scriptable, CI-friendly, familiar |
| Language / runtime | Go + containerd (native client, not CRI) | Single static binary; containerd is the right layer |
| Isolation | Kata Containers + **Cloud Hypervisor** | `.metal` gives `/dev/kvm`; clh adds virtio-fs, memory hotplug, VFIO path |
| Node topology | **Design for multi-node, run on one** | Avoids a 3–4 month rewrite later |
| State store | **Self-hosted Postgres on the box** | No extra AWS cost; same code as RDS later |
| HA posture at launch | One node, **99.5% SLA**, maintenance windows excluded | Honest; a single instance's AWS SLA is 99.5% |
| V1 must-haves | Ingress+TLS, quotas, logs/metrics, metering+billing | All four are required to charge money |

---

## Development environment — verified on this machine

### What is actually here

| | Found |
|---|---|
| Hardware | Apple **M4**, arm64, 10 cores, **16 GiB** RAM, 259 GiB free |
| OS | macOS **26.5.1** (build 25F80) |
| Go | **1.26.4** darwin/arm64 ✅ |
| PostgreSQL | **18.4** (Homebrew) ✅ — the control-plane store runs natively |
| git / make / brew | 2.54.0 / GNU Make 3.81 / Homebrew 7.0.13 ✅ |
| Docker | CLI 29.5.3 installed, **daemon not running** |
| Missing | `lima`, `colima`, `protoc`, `qemu` |

**Cross-compilation verified by actually running it:**

```
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build   → ELF 64-bit x86-64, statically linked ✅
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build   → ELF 64-bit aarch64, statically linked ✅
```

Static Linux binaries build from this Mac with no toolchain work. Deployment to the node is `scp`.

### The hard constraint

**Kata, Cloud Hypervisor, containerd, KVM, nftables, LVM/devmapper, and CNI are Linux kernel
features. None of them run on macOS.** There is no `/dev/kvm` on a Mac and there never will be.
This is not a tooling gap to work around — roughly 35–40% of this system is Linux-kernel code by
nature.

(M4 + macOS 26 *does* support nested virtualization in Virtualization.framework, so a Linux VM can
expose KVM to its guest. But that is **arm64** KVM on a 16 GiB machine, against an x86 `.metal`
production target. Useful for some work, not a substitute for the real node.)

### What develops natively here vs. what needs Linux

| Package | On this Mac | How |
|---|---|---|
| `internal/api`, `auth`, `store`, `model` | ✅ fully | native Go + local Postgres 18.4 |
| `internal/controller` — reconcile, placement, quota, deployments, autoscale | ✅ fully | pure logic over Postgres |
| `internal/proxy` — routing, ACME, weighted upstreams | ✅ fully | native Go HTTP |
| `internal/secrets`, `meter`, `events`, `logs` (query side) | ✅ fully | native Go |
| `cmd/ecsctl` | ✅ fully | native Go |
| `internal/runtime` — containerd + Kata | ❌ Linux | build-tagged, cross-compiled, tested on the node |
| `internal/net` — CNI, nftables | ❌ Linux | same |
| `internal/volume` — devmapper, LVM, virtio | ❌ Linux | same |
| `internal/agent` — ties the above together | ❌ Linux | same |

**~60–65% of the codebase develops and tests entirely on this Mac.**

### The seam that makes this work

Define **one** interface, `NodeRuntime`, in `internal/runtime`. It is the only boundary between
portable and Linux-only code. Two implementations:

- `runtime_linux.go` — `//go:build linux` — containerd client, Kata handler, CNI, volumes.
- `runtime_fake.go` — any OS — in-memory tasks that transition states on command.

With the fake runtime, the apiserver + controller + proxy run against local Postgres and the
**entire control-plane behaviour is testable on macOS with zero Linux**: reconciliation, rolling
deploys, circuit-breaker rollback, quota admission, blue/green weight shifting, autoscaling,
metering rollups. That is the bulk of the product's logic and all of its subtle bugs.

Keep this seam narrow and honest. If Linux-only concepts leak above it, the Mac workflow dies.

### Where the Linux work happens

1. **The `.metal` box itself — required for anything touching Kata, Cloud Hypervisor, or KVM.**
   It is the production target and already paid for. Iterate with `rsync` + cross-compiled binaries,
   or VS Code Remote-SSH. **Phase 0's gate test can only be done here — there is no local substitute.**
2. **Lima VM locally** (`brew install lima`, `limactl start --vm-type=vz`) — gives containerd, runc,
   CNI, nftables, and LVM on arm64 for fast iteration without SSH latency. Good for Phases 1–3 agent
   work. Not a Kata/clh environment.
3. Optionally a cheap `c6i.xlarge` Linux dev instance (~$0.17/hr) for non-Kata agent work, reserving
   the `.metal` for microVM testing.

**Recommendation: 1 + 2.** Lima for the fast loop on containerd/CNI/nftables/LVM; the `.metal` box
for everything virtualization-related.

### Setup commands

```bash
brew install lima protobuf
brew services start postgresql@18        # psql 18.4 already installed
limactl start --vm-type=vz --name=ecsdev
# Docker Desktop is optional — containerd work happens inside Lima
```

**Verdict: yes, this machine is a viable primary dev box** for the control plane, CLI, and proxy —
which is most of the work. The node agent is cross-compiled from here and tested on Linux, and the
microVM layer is developed against the `.metal` instance directly.

---

## Architecture

### System overview

```
 CUSTOMER SIDE
 ┌─────────────────────────────────────────────────────────────────┐
 │  ecsctl CLI ──┐                                                 │
 │               ├──► CONTROL PLANE API   (HTTPS + API key)        │
 │  CI pipeline ─┘    RegisterTaskDefinition → CreateService → ... │
 │                                                                 │
 │  End users ───────► https://myapp.acme.yourplatform.com         │
 └──────────────────────────┬──────────────────────┬───────────────┘
                control plane│          data plane │
 ════════════════════════════▼══════════════════════▼══════════════
 ONE EC2 .metal INSTANCE  (/dev/kvm available)
 ┌─────────────────────────────────────────────────────────────────┐
 │   apiserver ──► Postgres ──► controller ──► agent ──► containerd│
 │   (validate)    (desired     (decide)       (execute)      │    │
 │                  state)                                    ▼    │
 │                                            ┌────────────────────┐│
 │   proxy ◄── routes table                   │ Kata microVMs      ││
 │   (TLS, routing, weights)  ───────────────►│ one guest kernel   ││
 │                                            │ per tenant task    ││
 │                                            └────────────────────┘│
 └─────────────────────────────────────────────────────────────────┘
```

### Component responsibilities

Three components with hard contracts between them. All three run on this one box today; the
contracts are what make node 2 a deployment change rather than a rewrite.

```
 ┌───────────────┐  stateless. authenticates the API key → tenant,
 │   apiserver   │  validates the request, writes DESIRED state.
 └───────┬───────┘  Never touches containerd. Never decides anything.
         │ writes
         ▼
 ┌───────────────┐  the single source of truth:
 │   Postgres    │  task_definitions · services · deployments ·
 │  (on-box)     │  task_sets · tasks · nodes · quotas · routes ·
 └───────┬───────┘  secrets · volumes · events · usage_events
         │ LISTEN/NOTIFY
         ▼
 ┌───────────────┐  leader-elected. The ONLY component that decides.
 │  controller   │  • quota admission   • placement (assigns node_id)
 └───────┬───────┘  • reconcile desired vs actual  • deployments
         │          • circuit breaker / rollback   • autoscaling
         │ gRPC + tasks WHERE node_id = me
         ▼
 ┌───────────────┐  dumb executor, one per host. Converges ITS node.
 │     agent     │  pulls images, wires CNI + nftables, mounts volumes,
 └───────┬───────┘  injects secrets, starts tasks, captures logs/stats.
         │          ***never decides where anything runs***
         ▼
 ┌───────────────┐  runtime handler per task:
 │  containerd   │  io.containerd.kata.v2 (clh) → tenant code
 └───────────────┘  io.containerd.runc.v2      → internal only

 ┌───────────────┐  reads the routes table. TLS (ACME), host/path
 │  proxy        │  routing, WEIGHTED upstreams ← this is what makes
 └───────────────┘  blue/green traffic shifting work.
```

### Isolation stack (why `.metal` matters)

```
   tenant A task        tenant B task        tenant C task
 ┌──────────────┐     ┌──────────────┐     ┌──────────────┐
 │ their code   │     │ their code   │     │ their code   │
 ├──────────────┤     ├──────────────┤     ├──────────────┤
 │ GUEST KERNEL │     │ GUEST KERNEL │     │ GUEST KERNEL │  ← separate
 ├──────────────┤     ├──────────────┤     ├──────────────┤    kernels
 │ kata-agent   │     │ kata-agent   │     │ kata-agent   │
 └──────┬───────┘     └──────┬───────┘     └──────┬───────┘
        │                    │                    │
 ┌──────▼────────────────────▼────────────────────▼───────┐
 │  Cloud Hypervisor (one VMM process per task)           │
 ├────────────────────────────────────────────────────────┤
 │  KVM  /dev/kvm        ← only exists because .metal     │
 ├────────────────────────────────────────────────────────┤
 │  HOST KERNEL                                           │
 ├────────────────────────────────────────────────────────┤
 │  EC2 .metal hardware                                   │
 └────────────────────────────────────────────────────────┘

 A kernel CVE inside tenant A's guest reaches nothing else.
 Cost: ~120-200 MiB and ~250-400ms cold start per task.
```

### Deploy sequence

```
 customer   apiserver   Postgres   controller      agent        proxy
    │           │           │           │            │            │
    │ CreateService(n=3)    │           │            │            │
    ├──────────►│           │           │            │            │
    │           │ write services+deployment          │            │
    │           ├──────────►│           │            │            │
    │  202 Accepted         │ NOTIFY    │            │            │
    │◄──────────┤           ├──────────►│            │            │
    │           │           │     ┌─────┴─────┐      │            │
    │           │           │     │ 1 quota?  │      │            │
    │           │           │     │ 2 capacity│      │            │
    │           │           │     │ 3 node_id │      │            │
    │           │           │     └─────┬─────┘      │            │
    │           │           │ 3 tasks, PROVISIONING  │            │
    │           │           │◄──────────┤            │            │
    │           │           │     tasks WHERE node_id = me        │
    │           │           ├────────────────────────►│           │
    │           │           │                   ┌─────┴─────┐     │
    │           │           │                   │ pull image│     │
    │           │           │                   │ CNI + nft │     │
    │           │           │                   │ volumes   │     │
    │           │           │                   │ secrets   │     │
    │           │           │                   │ boot µVM  │     │
    │           │           │                   └─────┬─────┘     │
    │           │           │  RUNNING + health OK    │           │
    │           │           │◄────────────────────────┤           │
    │           │   write routes (task IPs, weight)   │           │
    │           │           │◄──────────┤             │           │
    │           │           ├─────────────────────────────────────►│
    │  traffic served at myapp.acme.yourplatform.com ◄─────────────┤
```

### Safe deploy + automatic rollback

```
 UpdateService(:v2)
        │
        ▼
 ┌─────────────────┐   ┌─────────────────┐
 │ task_set BLUE   │   │ task_set GREEN  │
 │ rev :v1         │   │ rev :v2         │
 │ 3 tasks RUNNING │   │ 0 → 3 tasks     │
 │ proxy weight 100│   │ proxy weight 0  │
 └────────┬────────┘   └────────┬────────┘
          │                     │ launch within min/max percent
          │                     ▼
          │            ┌─────────────────────────┐
          │            │ do new tasks pass        │
          │            │ health checks?           │
          │            └──┬──────────────────┬────┘
          │          YES  │                  │  NO (N consecutive fails)
          │               ▼                  ▼
          │      shift weight 100→0    ┌──────────────────┐
          │      green 0→100           │ CIRCUIT BREAKER  │
          │      (canary / linear)     │ weights unchanged│
          ▼               │            │ kill GREEN       │
   drain: deregister      │            │ BLUE still 100%  │
   → wait drain delay     │            │ alert + event    │
   → SIGTERM              │            └──────────────────┘
   → stopTimeout          │
   → SIGKILL              ▼
                    GREEN is now live
```

Task definitions are immutable revisions, so rollback is pointing at the previous revision — no
rebuild, no guesswork.

### Network path

```
 Internet
    │ :443
    ▼
 ┌──────────────────────────────────────────────┐
 │ proxy — TLS terminate, match Host header,    │
 │ pick upstream by task_set WEIGHT             │
 └──────────────┬───────────────────────────────┘
                │ plain HTTP to task IP
   ┌────────────┴───────────┐
   ▼                        ▼
 ┌─────────────────┐   ┌─────────────────┐
 │ tenant-A bridge │   │ tenant-B bridge │   one bridge per tenant
 │  10.80.1.0/24   │   │  10.80.2.0/24   │
 └────────┬────────┘   └────────┬────────┘
          │ veth → netns        │
          ▼                     ▼
   ┌─────────────┐        ┌─────────────┐
   │ task netns  │        │ task netns  │
   │ + nftables  │        │ + nftables  │  ← the "security group"
   │  virtio-net │        │  virtio-net │
   │      ↓      │        │      ↓      │
   │   microVM   │        │   microVM   │
   └─────────────┘        └─────────────┘

   nftables DROPs A→B. Internal DNS resolves svc.tenant.local so
   services reach each other without going through the proxy.
```

### EBS layout

```
 EBS vol 1  ──► OS root                                       (host)
 EBS vol 2  ──► devmapper thin pool    ──► task ROOTFS as virtio-blk
                (required — Kata cannot use overlayfs)
 EBS vol 3  ──► LVM thin pool          ──► per-task PERSISTENT volumes
                                           (virtio-blk, one task)
                                       ──► SHARED volumes via virtio-fs
                                           (many tasks — needs clh,
                                            impossible on Firecracker)
 EBS vol 4  ──► Postgres data  ──► WAL archive + base backup ──► S3
                                   (state lives on the box, so this is
                                    the only thing between a dead host
                                    and total loss)
```

**The invariant that protects multi-node:** the agent never makes a placement decision. It reads
tasks `WHERE node_id = me` and converges. If an agent ever decides *where* something runs,
multi-node is a rewrite. Enforce this in review.

Supporting the invariant from day one, even with one node:
- Every `tasks` row carries `node_id`.
- A `nodes` table with registration + heartbeat, one row today. Stale heartbeat → controller
  reschedules that node's tasks. A no-op now; the HA story later.
- Leader election via Postgres advisory lock around the controller loop.
- agent↔controller is versioned gRPC, never direct function calls, even in-process.

### State durability (mitigating the self-hosted Postgres choice)

State lives on the box, so the host dying loses it unless we plan for it:
- WAL archiving to S3 continuously (`wal-g` or `pgBackRest`), plus nightly base backup.
- Daily EBS snapshots of the data volume.
- `internal/store` takes a **DSN only** — no RDS-specific or local-specific code anywhere. Moving to
  RDS Multi-AZ is a connection-string change.
- A documented, *rehearsed* restore procedure. Untested backups are not backups.

---

## Host setup (`deploy/`)

Scripted and idempotent — this is the one piece that cannot be reproduced from source alone.

1. **containerd** (v2.x), native API. We do *not* use CRI.
2. **Kata Containers** with Cloud Hypervisor: `/usr/bin/cloud-hypervisor`, config at
   `configuration-clh.toml`, plus `virtiofsd` for shared volumes.
3. **Runtime handlers** registered in containerd:
   - `io.containerd.kata.v2` with the clh config → the untrusted/default launch type.
   - `io.containerd.runc.v2` → trusted internal workloads only, never tenant code.
4. **devmapper snapshotter** on a thin pool backed by EBS. Kata needs a block-device rootfs;
   overlayfs will not work. This is a hard requirement, not a preference.
5. **LVM thin pool** on a second EBS volume for per-task persistent volumes.
6. **CNI**: bridge + `host-local` IPAM, one bridge per tenant.
7. `nftables`, `systemd` units for apiserver / controller / agent / proxy, log rotation.

Capacity planning note: Kata+clh costs roughly **120–200 MiB resident per task** (VMM + guest
kernel + `kata-agent`). Budget allocatable capacity at **~75–80% of nominal RAM**, not 95%. On a
384 GiB `m5.metal` that is ~300 GiB usable. Cold start is ~250–400 ms.

---

## Data model (Postgres, `migrations/`)

Core tables — all tenant-scoped rows carry `tenant_id`, enforced in the query layer:

- `tenants`, `api_keys` (hashed secret, shown once), `quotas`
- `nodes` (id, capacity, allocatable, heartbeat_at, status)
- `task_definitions` (family, revision, json spec) — **immutable; every change is a new revision**
- `services` (desired_count, task_def_ref, deployment config, network config)
- `deployments` (service_id, task_def_ref, state, failure_count, rollback_target)
- `task_sets` (deployment_id, weight) — blue/green and traffic shifting
- `tasks` (**node_id**, task_set_id, state, container statuses, stopped_reason, exit codes)
- `volumes` (tenant_id, lv path or virtiofs dir, size, attached_task_id)
- `secrets` (KMS envelope-encrypted ciphertext)
- `routes` (hostname, path, task_set weights) — the proxy's routing table
- `events` (append-only), `audit_log` (append-only), `usage_events` (metering)

Use `LISTEN/NOTIFY` for watch semantics and `SELECT ... FOR UPDATE SKIP LOCKED` for work queues.
Both are free here and are exactly what the multi-node version needs.

---

## API surface (`internal/api`)

ECS-shaped verbs over REST+JSON, Bearer or HMAC auth resolving to a tenant:

```
RegisterTaskDefinition / DescribeTaskDefinition / ListTaskDefinitions / DeregisterTaskDefinition
CreateService / UpdateService / DescribeServices / ListServices / DeleteService
RunTask / StopTask / DescribeTasks / ListTasks
CreateVolume / DeleteVolume / ListVolumes
PutSecret / DeleteSecret / ListSecrets          (values never readable back)
ExecuteCommand                                   (WebSocket upgrade)
GetLogs / TailLogs                               (SSE)
GetMetrics
DescribeUsage
ListEvents                                       (SSE)
```

`cmd/ecsctl` is a thin wrapper over these. Credentials in `~/.ecsctl/config`.

---

## Build phases

### Phase 0 — Foundations (3–4 wks)
Host setup scripted. Go spike proving the full data path: pull image → create Kata/clh task →
stream logs → exec → stop → clean up. Postgres schema + migrations. apiserver skeleton with API-key
auth and tenant resolution. gRPC proto for agent↔controller.

**Do not proceed until the spike works.** Everything downstream assumes this path is solid.

### Phase 1 — Core orchestration (6–8 wks)
Task definitions with immutable revisions. `RunTask` for one-offs. Services with desired-count
reconciliation. Task lifecycle state machine mirroring ECS
(`PROVISIONING → PENDING → ACTIVATING → RUNNING → DEACTIVATING → STOPPING → STOPPED`). Container
health checks, `essential` flag, `dependsOn` ordering, stopped reasons and exit codes. Event bus.
`ecsctl`.

Launch types map to runtime handlers: `kata` (default, tenant code) and `runc` (internal only).
One code path, a different handler string — this mirrors ECS's Fargate/EC2 split for free.

### Phase 2 — Deployments (4–5 wks)
Rolling updates with `minimumHealthyPercent` / `maximumPercent`. Deployment records and state.
**Circuit breaker**: consecutive task-launch failures trip an automatic rollback to the last
known-good revision. Force-new-deployment. Blue/green via two task sets and weighted proxy routing
(all-at-once, canary, linear). Graceful shutdown: SIGTERM → `stopTimeout` → SIGKILL, paired with
proxy drain delay.

Guard against the documented deadlock: reject `maximumPercent: 100` with
`minimumHealthyPercent: 100` at validation time.

### Phase 3 — Networking + ingress (5–6 wks)
Per-task network namespace and IP via `libcni`, one bridge per tenant. Security-group equivalent as
per-task `nftables` rules. Internal DNS (`miekg/dns`) resolving `service.tenant.local` for service
discovery. **Ingress proxy**: Go `httputil.ReverseProxy` + `autocert` for ACME, wildcard
`*.yourplatform.com` plus customer CNAME domains, host/path routing, weighted upstreams (which is
what makes Phase 2's traffic shifting work), health checks, deregistration delay, and per-call
metrics.

Writing our own proxy rather than embedding Traefik/Caddy is deliberate: weighted traffic shifting
driven by our own deployment state is the core requirement, and it is simpler to own it.

### Phase 4 — Storage (3–4 wks)
LVM thin-pool volume manager. Per-task persistent volumes as **direct-assigned `virtio-blk`** block
devices — the natural fit for Kata. Shared multi-task volumes via **virtio-fs** (available because
we chose Cloud Hypervisor; this would be impossible on Firecracker). Volume snapshot and restore to
S3. Ephemeral scratch sizing per task.

### Phase 5 — Multi-tenancy hardening (5–6 wks)
- **Quota admission control** in the controller, before placement: hard caps on vCPU, memory, disk,
  task count, egress. A task that would exceed quota never gets scheduled.
- Per-tenant containerd namespaces (containerd namespaces map 1:1 onto tenants — use them).
- Image registry per tenant, or stored pull credentials for external ECR/GHCR.
- Secrets: KMS envelope encryption, injected as env vars or tmpfs files, never written to disk
  unencrypted and never readable back through the API.
- Task-role credentials: metadata endpoint on a link-local address reachable from the task netns,
  vending short-lived scoped STS credentials.
- Egress rate limits, API rate limits, audit log on every mutating call.

### Phase 6 — Observability (4–5 wks)
Log collection from containerd FIFOs → segmented files on EBS → query and tail API → S3 archive
with retention policy. Metrics from `task.Metrics()` and `kata-monitor` → Prometheus → per-service
CPU/mem/network/RPS/latency. Deploy history with one-click rollback. `ExecuteCommand` as a
WebSocket bridge to `task.Exec()` (works through `kata-agent`), fully audited.

### Phase 7 — Autoscaling + scheduling (3 wks)
Target tracking on CPU, memory, or proxy-measured RPS. Step scaling. Scheduled scaling (cron).
Scheduled/cron one-off tasks. Scale-in protection for tasks processing long jobs.

### Phase 8 — Commercial (4–5 wks)
Metering pipeline: agent samples vCPU-seconds, GiB-seconds, volume GiB-months, egress GiB, proxy
requests, log GiB ingested/retained → `usage_events` → nightly rollups → `DescribeUsage` →
Stripe. Signup and onboarding. Docs. Status page. Runbooks. **A rehearsed restore drill.**

**Total ≈ 37–46 engineer-weeks.** Earliest sellable cut is Phases 0–3 plus the quota, secrets, and
logging slices of 5–6 ≈ 24–28 weeks — but the chosen v1 scope includes metering and billing, so
plan on the full sequence.

---

## Repo layout

```
cmd/{apiserver,controller,agent,ecsctl,proxy}/
internal/
  api/        HTTP handlers, request validation
  auth/       API keys, HMAC, tenant resolution
  store/      Postgres access (DSN-only), queries
  model/      domain types shared across components
  controller/ reconcilers: service, deployment, placement, quota admission, autoscale
  agent/      node agent: converge assigned tasks, health, stats, log capture
  runtime/    containerd + Kata/clh wrapper, runtime handler selection
  net/        CNI, nftables, internal DNS
  volume/     LVM thin pool, virtio-blk assignment, virtiofs
  proxy/      ingress: routing table, ACME, weighted upstreams
  secrets/    KMS envelope encryption
  metadata/   task credential vending endpoint
  logs/       collection, segments, query, archival
  metrics/    stats collection, Prometheus exposition
  meter/      usage events, rollups
  events/     event bus, SSE, webhooks
migrations/
deploy/       host bootstrap: containerd, Kata, clh, devmapper, LVM, systemd units
```

---

## Companion documents

- `AWS-ECS.md` — the AWS ECS feature reference this subset is drawn from.
- **Architecture diagrams (hosted):** https://claude.ai/code/artifact/8eef1e52-fe27-4843-bdcb-fb305de6a5cf
  Renders every diagram in this document — system overview, component contracts, isolation stack,
  deploy sequence, blue/green rollback, network path, EBS layout, the feasibility matrix, and the
  phase timeline. Private by default; share from the page's share menu. Use it to walk stakeholders
  and prospective customers through the design.

---

## Verification

**Phase 0 gate** — before any product code:
- `ctr --runtime io.containerd.kata.v2 run` starts a microVM; `lsmod`/`uname -r` inside the guest
  differs from the host (proving a real guest kernel, not a namespace).
- Go spike performs pull → run → log stream → exec → stop with no leaked devices or snapshots.

**Per-phase integration tests**, run against a real containerd on the box, not mocks:
- Service reconciliation: kill a task out-of-band → controller restores desired count.
- Rolling deploy: new revision converges without dropping below `minimumHealthyPercent`.
- Circuit breaker: deploy a deliberately crash-looping image → automatic rollback fires.
- Network isolation: tenant A's task cannot reach tenant B's task IP (assert the nftables drop).
- Quota: request exceeding a tenant cap is rejected at admission, not after a failed launch.
- Secrets: value is retrievable in-container, never via the API, ciphertext at rest in Postgres.
- Volumes: data persists across task restarts; virtio-fs volume is visible to two tasks at once.
- Ingress: ACME cert issued, custom CNAME routes, blue/green shifts traffic by weight.
- Metering: run a known workload for a known duration → usage rollup within tolerance.

**End-to-end acceptance** (the demo that proves the product):
signup → API key → push image → `RegisterTaskDefinition` → `CreateService` → public HTTPS URL
serving traffic → tail logs → view metrics → deploy a bad revision → watch automatic rollback →
read metered usage.

**Load / soak**: 200+ concurrent Kata tasks for 24h. Watch for memory leaks in the VMM layer, thin
pool exhaustion, ENI/IP exhaustion, and FD leaks in log capture.

**DR drill**: destroy the instance, restore Postgres from S3 WAL, bring up a replacement from the
`deploy/` scripts, confirm services reconcile back to desired state. Time it — that number is your
RTO and belongs in the contract.

---

## Explicitly out of scope / not promised

Structurally impossible on one node — do not let these leak into marketing copy:
- Multi-AZ high availability. Host failure is a 100% outage for every tenant.
- Spread placement across hosts, fleet-wide daemon scheduling, cluster capacity autoscaling.
- Zero-downtime kernel or containerd upgrades (no second node to drain to).
- Any inherited AWS compliance posture. ECS's HIPAA/PCI/SOC 2 attestations are AWS's, not ours.
  Given the healthcare context, if any customer puts PHI on this we need our own BAA chain,
  end-to-end encryption, audit logging, and realistically SOC 2 Type II — a separate 6–12 month
  track with external audit cost, budgeted independently of this engineering plan.

Contractual position at launch: **99.5% monthly uptime, announced maintenance windows excluded.**
Do not sell 99.9% on a single box.

The upgrade that changes this: a second `.metal` node in a second AZ plus Postgres on RDS Multi-AZ.
Roughly doubles infrastructure cost, and because of the architecture above it is a deployment
change, not a rewrite. That is the entire payoff for the extra discipline in Phases 0–1.
