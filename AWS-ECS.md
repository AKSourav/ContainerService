# AWS ECS (Elastic Container Service) — What It Provides

A detailed reference of everything Amazon ECS gives you as a managed container orchestration service.

---

## 1. What ECS Is

Amazon ECS is a fully managed container orchestration service. AWS runs the control plane (scheduling, state management, API) for free; you pay only for the compute and other resources your containers consume.

It answers three questions for you:

| Question | ECS component |
|---|---|
| What should run? | Task Definition |
| How many copies, and keep them alive? | Service + Scheduler |
| Where does it physically run? | Capacity provider (Fargate / EC2 / ECS Anywhere) |

ECS is AWS-proprietary (not Kubernetes). It trades Kubernetes' flexibility for far less operational surface area and deep native AWS integration.

---

## 2. Core Building Blocks

### 2.1 Cluster
A logical grouping and namespace boundary for services, tasks, and capacity.

- Holds zero or more capacity providers (Fargate, Fargate Spot, EC2 Auto Scaling Groups).
- Default capacity provider strategy can be set at cluster level.
- Provides cluster-level CloudWatch Container Insights metrics.
- Supports ECS Managed Storage and cluster-level tagging for cost allocation.
- A cluster costs nothing by itself.

### 2.2 Task Definition
An immutable, versioned JSON blueprint (family + revision, e.g. `my-app:14`).

What it declares:
- **Container definitions**: image URI, command/entrypoint, environment variables, secrets (from Secrets Manager / SSM Parameter Store), port mappings, mount points, ulimits, user, working directory.
- **Resources**: task-level CPU/memory, plus per-container `cpu`, `memory` (hard limit) and `memoryReservation` (soft limit).
- **Launch compatibility**: `FARGATE`, `EC2`, `EXTERNAL`.
- **Network mode**: `awsvpc`, `bridge`, `host`, `none`.
- **IAM roles**: task role (what your app can call) and execution role (what the ECS agent can call — pull images, write logs, read secrets).
- **Logging**: `awslogs`, `awsfirelens`, `splunk`, `fluentd`, etc.
- **Volumes**: EFS, FSx for Windows/NetApp ONTAP, bind mounts, Docker volumes, EBS (Fargate task-attached volumes).
- **Health check** per container (command, interval, timeout, retries, start period).
- **Container dependencies and ordering** (`dependsOn` with `START`, `COMPLETE`, `SUCCESS`, `HEALTHY`).
- **Essential flag**: if an essential container exits, the whole task stops.
- **Linux/Windows parameters**: capabilities, devices, tmpfs, init process, shared memory, `pidMode`, `ipcMode`.
- **Runtime platform**: OS family and CPU architecture (X86_64 or ARM64/Graviton).
- **Ephemeral storage** size (Fargate: 20 GiB default, up to 200 GiB).
- **Proxy configuration** for App Mesh / service mesh sidecars.

Revisions are immutable — every change creates a new revision, which gives you free rollback.

### 2.3 Task
A running instantiation of a task definition — one or more containers co-scheduled on the same host, sharing a network namespace (in `awsvpc` mode) and able to share volumes.

- Has its own lifecycle: `PROVISIONING → PENDING → ACTIVATING → RUNNING → DEACTIVATING → STOPPING → DEPROVISIONING → STOPPED`.
- Exposes a **stopped reason** and per-container exit codes for debugging.
- Can be run standalone (`RunTask`) for batch/one-off jobs.

### 2.4 Service
A long-running controller that maintains N healthy copies of a task definition.

Provides:
- **Desired count** reconciliation — replaces failed/unhealthy tasks automatically.
- **Deployment orchestration** (rolling, blue/green, external).
- **Load balancer registration/deregistration**.
- **Service Discovery** and **Service Connect**.
- **Auto scaling** via Application Auto Scaling.
- **Placement strategies and constraints** (EC2 launch type).
- **Deployment circuit breaker** with automatic rollback.
- **Service-managed tags** propagated to tasks.

Scheduling strategies:
- `REPLICA` — maintain N copies, spread across AZs.
- `DAEMON` — one task per eligible container instance (EC2 only); ideal for log/metrics agents.

---

## 3. Compute Options (Launch Types / Capacity Providers)

### 3.1 AWS Fargate — serverless
- No EC2 instances to patch, scale, or secure.
- Per-task VM-level isolation (Firecracker microVMs).
- Billed per-second on vCPU + memory (+ ephemeral storage above 20 GiB).
- CPU/memory combinations from 0.25 vCPU / 0.5 GB up to 16 vCPU / 120 GB.
- ARM64 (Graviton) support for ~20% better price/performance.
- Windows containers supported.
- **Fargate Spot**: up to ~70% discount; tasks can be interrupted with a 2-minute SIGTERM warning. Linux/X86 only.
- No daemon scheduling, no privileged mode, no host networking, no GPU.

### 3.2 EC2 launch type — you own the instances
- Full control over instance type, AMI, kernel, GPU, Inferentia/Trainium, local NVMe, placement groups.
- Bin-packing many small tasks onto one instance is cheaper at steady high utilization.
- Supports privileged containers, host/bridge networking, daemon services, custom Docker runtime flags.
- Requires running the ECS agent (ECS-optimized AMI includes it), patching, and capacity management.
- Works with Spot Instances, Savings Plans, Reserved Instances.

### 3.3 ECS Anywhere (`EXTERNAL`)
- Run and manage containers on your own on-premises servers or VMs using the same ECS control plane.
- Registered via SSM Agent + ECS agent; billed per managed instance-hour.
- Useful for hybrid, edge, data-residency, and migration scenarios.

### 3.4 Capacity Providers & Managed Scaling
- Attach one or more capacity providers to a cluster with a **strategy**: weights and a base count (e.g. base 2 on `FARGATE`, then weight 1 FARGATE / weight 4 FARGATE_SPOT).
- **Managed scaling** for EC2 ASGs: ECS publishes a `CapacityProviderReservation` CloudWatch metric and scales the ASG to keep spare capacity at your target, so pending tasks get instances automatically.
- **Managed termination protection**: prevents scale-in from killing instances that still have running tasks.
- **Managed draining**: tasks are gracefully drained on instance termination/Spot interruption.

---

## 4. Networking

### 4.1 Network modes
| Mode | Description | Notes |
|---|---|---|
| `awsvpc` | Each task gets its own ENI, private IP, and security groups | Required for Fargate; best isolation; counts against ENI limits on EC2 (mitigated by ENI trunking) |
| `bridge` | Docker's default virtual bridge | Dynamic port mapping; ALB target-group port `0` |
| `host` | Container uses the host network stack directly | Lowest overhead, no port remapping, port conflicts possible |
| `none` | No external connectivity | Isolated batch processing |

### 4.2 Load balancing
- **Application Load Balancer (ALB)**: HTTP/HTTPS, path/host routing, dynamic port mapping, gRPC, WebSockets, slow start, sticky sessions.
- **Network Load Balancer (NLB)**: TCP/UDP/TLS, ultra-low latency, static IPs.
- **Multiple target groups per service** — expose several container ports from one service.
- Automatic target registration/deregistration on task start/stop, honoring deregistration delay.
- Health-check grace period so slow-booting apps aren't killed prematurely.

### 4.3 Service Discovery (AWS Cloud Map)
- Auto-creates/updates DNS records (A/SRV) in a private Route 53 hosted zone as tasks come and go.
- Clients resolve `service.namespace` with no load balancer required.

### 4.4 ECS Service Connect
The modern, recommended service-to-service networking layer:
- Injects a managed Envoy proxy sidecar automatically.
- Logical service names resolvable cluster-wide and cross-cluster within a namespace.
- Automatic client-side load balancing, retries, outlier detection.
- Rich per-call metrics (request count, HTTP status, latency percentiles) in CloudWatch without app changes.
- Decouples clients from IPs, ports, and deployments.

### 4.5 Other networking features
- **VPC Lattice** integration for cross-VPC/account service networking.
- **App Mesh** (legacy path) for full service mesh control.
- **Dual-stack IPv6** support.
- **VPC endpoints (PrivateLink)** so tasks in private subnets reach ECS, ECR, Secrets Manager, CloudWatch without a NAT gateway.
- **ENI trunking** to raise per-instance task density in `awsvpc` mode.

---

## 5. Deployments

### 5.1 Rolling update (ECS deployment controller)
- Controlled by `minimumHealthyPercent` and `maximumPercent`.
- Example: min 100 / max 200 = full-capacity blue/green-ish rollout; min 50 / max 100 = in-place rollout without extra capacity.
- **Deployment circuit breaker**: detects repeated task launch failures and can **automatically roll back** to the last known-good deployment.
- **Deployment alarms**: tie rollback to CloudWatch alarms (error rate, latency) rather than just task health.

### 5.2 Blue/Green (AWS CodeDeploy controller)
- Stands up a replacement task set behind a test listener.
- Traffic shifting: all-at-once, canary (e.g. 10% then 100%), or linear (10% every minute).
- Validation hooks (Lambda) at `BeforeInstall`, `AfterAllowTestTraffic`, `AfterAllowTraffic`, etc.
- Instant rollback by flipping the listener back.
- Bake time before terminating the old task set.

### 5.3 External deployment controller
- You manage **task sets** yourself via the API — build custom strategies (shadow traffic, A/B, progressive multi-dimension rollouts) or integrate third-party tooling (Spinnaker, Argo-style controllers).

### 5.4 Supporting features
- **Force new deployment** to pick up a mutable tag or re-pull an image.
- **Deployment state and events** surfaced on the service, plus EventBridge events.
- **Software version consistency**: Fargate pins the resolved image digest across all tasks in a deployment so every replica runs the exact same bits.

---

## 6. Scaling

### 6.1 Service Auto Scaling (Application Auto Scaling)
- **Target tracking**: keep `ECSServiceAverageCPUUtilization`, `ECSServiceAverageMemoryUtilization`, or `ALBRequestCountPerTarget` at a target value. Simplest and most used.
- **Step scaling**: CloudWatch alarm thresholds mapped to scaling steps.
- **Scheduled scaling**: scale by cron/rate for predictable traffic (business hours, batch windows).
- Custom metrics (e.g. SQS queue depth per task) via target tracking on a custom CloudWatch metric.
- Cooldown periods and scale-in protection.
- **Task scale-in protection API** — a task can protect itself while processing a long job.

### 6.2 Cluster/infrastructure scaling
- Capacity provider managed scaling for EC2 ASGs (see §3.4).
- Fargate requires no cluster scaling at all.

### 6.3 Predictive / proactive patterns
- Warm pools on EC2 ASGs for faster scale-out.
- Pre-scaling via scheduled actions before known spikes.

---

## 7. Security & IAM

- **Task Role**: scoped IAM credentials delivered to the container via the task metadata endpoint — per-task least privilege, no instance-wide credentials.
- **Task Execution Role**: used by the ECS agent to pull from ECR, fetch secrets, and push logs.
- **Instance Role** (EC2 only): for the agent on the container instance.
- **Security groups per task** in `awsvpc` mode — firewall rules at task granularity.
- **Secrets injection** from AWS Secrets Manager and SSM Parameter Store as env vars or file mounts; never baked into images.
- **Encryption**: TLS in transit to the API; EBS/EFS/ephemeral storage encryption at rest (Fargate ephemeral storage is always encrypted with AES-256); KMS CMK support for ECS Managed Storage and Exec.
- **ECS Exec**: `aws ecs execute-command` gives an interactive shell into a running container over SSM — no SSH, no bastion, fully IAM-authorized and auditable to CloudWatch/S3.
- **Image security**: ECR private registries, image scanning (basic and enhanced via Inspector), pull-through cache, immutable tags, signature verification patterns.
- **Compliance**: HIPAA, PCI DSS, SOC 1/2/3, FedRAMP, ISO, IRAP eligible.
- **Fargate isolation**: each task runs in its own microVM; no kernel sharing between tasks.
- **GuardDuty ECS Runtime Monitoring** for runtime threat detection in Fargate and EC2 tasks.
- Resource-level IAM permissions, condition keys, and tag-based access control (ABAC).

---

## 8. Storage

| Option | Launch types | Use case |
|---|---|---|
| Ephemeral task storage | Fargate, EC2 | Scratch space; 20–200 GiB on Fargate |
| Amazon EFS | Fargate, EC2 | Shared, persistent, multi-AZ POSIX filesystem; IAM + TLS mounts |
| Amazon EBS (task-attached) | Fargate, EC2 | High-performance per-task block storage, provisioned at task launch |
| FSx for Windows File Server | EC2 (Windows) | SMB shares for Windows workloads |
| FSx for NetApp ONTAP | EC2 | Enterprise NAS features |
| Bind mounts / Docker volumes | EC2 | Sidecar data sharing, host paths, custom volume drivers |

Volumes can be shared between containers in the same task (`volumesFrom`, shared mount points) — the standard pattern for sidecars.

---

## 9. Observability

- **CloudWatch Container Insights** (and Container Insights with enhanced observability): cluster, service, task, and container-level CPU, memory, network, storage metrics, plus performance logs and automatic dashboards.
- **CloudWatch Logs** via the `awslogs` driver, with log group/stream prefixes per task.
- **FireLens** (Fluent Bit / Fluentd sidecar) to route logs to OpenSearch, Kinesis Data Firehose, S3, Datadog, Splunk, New Relic, and others.
- **AWS X-Ray** distributed tracing via sidecar daemon or ADOT collector.
- **AWS Distro for OpenTelemetry (ADOT)** sidecar for metrics/traces to CloudWatch, Prometheus, or third parties.
- **Amazon Managed Service for Prometheus / Grafana** integration.
- **Service Connect metrics** — per-service request/latency/error metrics without instrumenting code.
- **ECS Events to EventBridge**: task state changes, service action events, deployment events — drive automation and alerting.
- **CloudTrail** for every ECS API call.
- **Task metadata endpoint v4** (`ECS_CONTAINER_METADATA_URI_V4`) for in-container introspection and stats.
- Deployment and service events visible in the console and API for troubleshooting (`PRIMARY`/`ACTIVE` deployments, stopped-task reasons).

---

## 10. Scheduling & Placement (EC2 launch type)

**Placement strategies** (can be chained):
- `spread` — across `attribute:ecs.availability-zone`, `instanceId`, or any custom attribute (high availability).
- `binpack` — by `cpu` or `memory` (cost efficiency, fewest instances).
- `random`.

**Placement constraints**:
- `distinctInstance` — never two tasks of this service on the same instance.
- `memberOf` with a **Cluster Query Language** expression, e.g. `attribute:ecs.instance-type =~ c5.*`, `attribute:ecs.os-type == linux`, custom attributes you set on instances.

**Other scheduling capabilities**:
- `RunTask` for one-off/batch tasks.
- **EventBridge Scheduler / rules** to run tasks on a cron or in response to events.
- **AWS Batch on ECS** for queued, dependency-aware batch computing.
- **Step Functions** `ecs:runTask.sync` integration for orchestrated workflows.
- **Daemon scheduling** for per-instance agents.

---

## 11. Integrations Across AWS

- **ECR** — private image registry, lifecycle policies, replication, scanning, pull-through cache.
- **CodePipeline / CodeBuild / CodeDeploy** — native CI/CD with ECS deploy actions.
- **AWS Copilot CLI** — opinionated, production-ready ECS environments from a single command.
- **AWS CDK / CloudFormation / Terraform / Pulumi** — full IaC coverage (`ecs-patterns` CDK constructs are especially fast).
- **AWS App Runner** — a higher-level abstraction built on similar primitives when you want even less control.
- **AWS Proton**, **Service Catalog** — platform-team templating.
- **Application Load Balancer / API Gateway (via VPC Link + NLB)** — ingress.
- **Secrets Manager, SSM Parameter Store, KMS** — configuration and secrets.
- **Route 53, Cloud Map, VPC Lattice, App Mesh** — discovery and mesh.
- **Auto Scaling, Compute Optimizer, Cost Explorer, Savings Plans** — capacity and cost.
- **EventBridge, Step Functions, SQS, SNS, Lambda** — event-driven architectures.
- **AWS Backup** for EFS/EBS data used by tasks.
- **Fault Injection Service (FIS)** for chaos experiments on ECS tasks.

---

## 12. Cost Model

- **ECS control plane: free.** You pay for underlying resources.
- **Fargate**: per-second billing (1-minute minimum) on vCPU-hours + GB-hours + ephemeral storage over 20 GiB. Fargate Spot up to ~70% cheaper. Compute Savings Plans apply.
- **EC2**: standard instance pricing; Spot, Savings Plans, and RIs all apply. Cheapest at sustained high utilization with good bin-packing.
- **ECS Anywhere**: per external instance-hour.
- Additional costs: ALB/NLB hours + LCUs, NAT gateway data, CloudWatch logs/metrics, ECR storage and data transfer, EFS/EBS storage.

**Cost levers**: Graviton (ARM64) tasks, Fargate Spot for fault-tolerant workloads, right-sizing task CPU/memory from Container Insights data, binpack placement on EC2, scheduled scale-down of non-prod, VPC endpoints instead of NAT gateways, log retention policies.

---

## 13. Resilience & High Availability

- Multi-AZ by default when the cluster subnets span AZs; `spread` placement across AZs.
- Automatic replacement of unhealthy tasks (ECS health check, container health check, or load balancer health check).
- Deployment circuit breaker + CloudWatch alarm rollback.
- Graceful shutdown: SIGTERM, then `stopTimeout` (up to 120s on Fargate) before SIGKILL — pair with ALB deregistration delay for zero-dropped-connection deploys.
- Spot interruption handling with a 2-minute warning and managed draining.
- Multi-region active/active patterns with Route 53 health checks and per-region clusters.

---

## 14. ECS vs. Alternatives (quick orientation)

| | ECS | EKS (Kubernetes) | App Runner | Lambda |
|---|---|---|---|---|
| Control plane cost | Free | ~$0.10/hr per cluster | Included | Included |
| Operational burden | Low | High | Very low | Very low |
| Flexibility / ecosystem | AWS-native only | Huge CNCF ecosystem | Minimal | Event-driven only |
| Portability | AWS lock-in | Portable | Lock-in | Lock-in |
| Best for | AWS-committed teams wanting containers without K8s overhead | Multi-cloud, complex platform needs, existing K8s skills | Simple web services from source/image | Short-lived, event-driven functions |

**Pick ECS when**: you're all-in on AWS, want containers without running a Kubernetes control plane, and value IAM/VPC/CloudWatch integration being handled for you.

---

## 15. Practical Defaults for a New Service

```
Launch type:        Fargate (ARM64 if your image supports it)
Network mode:       awsvpc, private subnets, task-specific security group
Ingress:            ALB with health check on /health
Service-to-service: ECS Service Connect
Logging:            awslogs → CloudWatch Logs, 30-day retention
Secrets:            Secrets Manager via task definition `secrets`
IAM:                Distinct task role (app permissions) + execution role
Deployment:         Rolling, min 100 / max 200, circuit breaker + rollback ON
Scaling:            Target tracking on ALBRequestCountPerTarget or CPU 60–70%
Observability:      Container Insights ON, ADOT sidecar for traces
Debugging:          ECS Exec enabled (non-prod at minimum)
Capacity strategy:  FARGATE base 2 / weight 1, FARGATE_SPOT weight 3 (if tolerant)
IaC:                CDK or Terraform; images pinned by digest
```

---

## 16. Common Gotchas

- Task definitions are immutable — "updating" always means a new revision; make sure your pipeline updates the service to the new revision.
- `awsvpc` on EC2 consumes ENIs; check per-instance ENI limits or enable trunking.
- Fargate has no privileged mode, no host networking, no GPU, and no daemon scheduling.
- Tasks in private subnets need NAT or VPC endpoints to pull images and write logs — a missing endpoint shows up as `CannotPullContainerError`.
- The **execution role** (not the task role) is what fails when image pulls or secret fetches break.
- Health check grace period must cover slow application startup, or the LB will kill tasks in a loop.
- `memory` is a hard limit — exceeding it means OOM-kill (exit code 137).
- Fargate Spot interruptions are real; only use for workloads that tolerate a 2-minute termination notice.
- `maximumPercent: 100` with `minimumHealthyPercent: 100` makes a rolling deployment impossible (deadlock).
- Mutable image tags (`:latest`) plus Fargate version consistency can surprise you — prefer digests or immutable tags.

---

## 17. Summary

AWS ECS provides, in one managed package:

1. A **free, highly available control plane** for container scheduling.
2. **Two compute models** — serverless Fargate and self-managed EC2 — plus on-prem via ECS Anywhere, mixed freely through capacity providers.
3. **Declarative task definitions** with immutable versioning.
4. **Self-healing services** with desired-count reconciliation and health-based replacement.
5. **Safe deployments** — rolling, blue/green, or custom — with circuit breakers and automatic rollback.
6. **Multiple scaling dimensions** — tasks, cluster capacity, and schedule-based.
7. **Per-task IAM, security groups, and secrets injection** for genuine least privilege.
8. **Native networking**: ALB/NLB, Cloud Map discovery, Service Connect, VPC Lattice.
9. **Persistent and shared storage** via EFS, EBS, FSx.
10. **End-to-end observability** through Container Insights, CloudWatch Logs, FireLens, X-Ray, OpenTelemetry, and EventBridge.
11. **Deep integration** with the rest of AWS — ECR, CodePipeline, Step Functions, Batch, Secrets Manager, KMS, GuardDuty.
12. **Pay-only-for-what-runs pricing** with Spot, Graviton, and Savings Plans levers.
