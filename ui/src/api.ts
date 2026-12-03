const BASE = import.meta.env.VITE_API_BASE ?? "";

export class ApiError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(BASE + path, {
    ...init,
    credentials: "include",
    headers: {
      ...(init.body ? { "Content-Type": "application/json" } : {}),
      ...(init.headers ?? {}),
    },
  });

  const text = await res.text();
  const body = text ? JSON.parse(text) : null;

  if (!res.ok) {
    throw new ApiError(body?.error ?? res.statusText, res.status);
  }
  return body as T;
}

export const api = {
  signup: (email: string, password: string, org: string) =>
    request<Session>("/auth/signup", {
      method: "POST",
      body: JSON.stringify({ email, password, org }),
    }),

  login: (email: string, password: string) =>
    request<Session>("/auth/login", {
      method: "POST",
      body: JSON.stringify({ email, password }),
    }),

  logout: () => request<void>("/auth/logout", { method: "POST" }),

  me: () => request<Me>("/v1/me"),

  rotateKey: () => request<{ token: string }>("/v1/api-key/rotate", { method: "POST" }),

  listTaskDefinitions: () =>
    request<{ taskDefinitions: TaskDefinition[] }>("/v1/task-definitions"),

  registerTaskDefinition: (spec: unknown) =>
    request<TaskDefinition>("/v1/task-definitions", {
      method: "POST",
      body: JSON.stringify(spec),
    }),

  listServices: () => request<{ services: ServiceRow[] }>("/v1/services"),

  getService: (id: string) => request<ServiceDetail>(`/v1/services/${id}`),

  createService: (name: string, taskDefinitionId: string, desiredCount: number) =>
    request<Service>("/v1/services", {
      method: "POST",
      body: JSON.stringify({ name, taskDefinitionId, desiredCount }),
    }),

  scaleService: (id: string, desiredCount: number) =>
    request<Service>(`/v1/services/${id}`, {
      method: "PATCH",
      body: JSON.stringify({ desiredCount }),
    }),

  deployService: (id: string, taskDefinitionId: string) =>
    request<Deployment>(`/v1/services/${id}/deploy`, {
      method: "POST",
      body: JSON.stringify({ taskDefinitionId }),
    }),

  deleteService: (id: string) =>
    request<void>(`/v1/services/${id}`, { method: "DELETE" }),

  putScaling: (id: string, policy: Record<string, unknown>) =>
    request<unknown>(`/v1/services/${id}/scaling`, {
      method: "PUT",
      body: JSON.stringify(policy),
    }),

  listTasks: () => request<{ tasks: Task[] }>("/v1/tasks"),

  getTask: (id: string) => request<TaskDetail>(`/v1/tasks/${id}`),

  runTask: (taskDefinitionId: string) =>
    request<Task>("/v1/tasks", {
      method: "POST",
      body: JSON.stringify({ taskDefinitionId }),
    }),

  stopTask: (id: string) => request<void>(`/v1/tasks/${id}/stop`, { method: "POST" }),

  exec: (id: string, container: string, command: string[]) =>
    request<ExecResult>(`/v1/tasks/${id}/exec`, {
      method: "POST",
      body: JSON.stringify({ container, command }),
    }),

  logs: (taskId: string, sinceId = 0) =>
    request<{ lines: LogLine[] }>(
      `/v1/logs?taskId=${encodeURIComponent(taskId)}&sinceId=${sinceId}&limit=500`,
    ),

  events: () => request<{ events: EventRow[] }>("/v1/events?limit=50"),

  nodes: () => request<{ nodes: Node[] }>("/v1/nodes"),

  usage: () => request<{ usage: UsageRow[] }>("/v1/usage?days=7"),

  listSecrets: () => request<{ secrets: Secret[] }>("/v1/secrets"),

  putSecret: (name: string, value: string) =>
    request<unknown>("/v1/secrets", {
      method: "PUT",
      body: JSON.stringify({ name, value }),
    }),

  deleteSecret: (name: string) =>
    request<void>(`/v1/secrets/${encodeURIComponent(name)}`, { method: "DELETE" }),
};

export interface Account {
  id: string;
  tenantId: string;
  email: string;
  org: string;
}

export interface Session {
  token: string;
  account: Account;
}

export interface Me {
  account: Account;
  quota: { maxCpu: number; maxMemory: number; maxTasks: number; maxVolumeGiB: number };
  usage: { cpu: number; memory: number; tasks: number };
  apiKeyId: string;
}

export interface Container {
  name: string;
  image: string;
  essential: boolean;
  memory?: number;
  portMappings?: { containerPort: number }[];
  mountPoints?: { sourceVolume: string; containerPath: string; readOnly?: boolean }[];
  dependsOn?: { containerName: string; condition: string }[];
}

export interface TaskDefinition {
  id: string;
  family: string;
  revision: number;
  createdAt: string;
  spec: {
    family: string;
    launchType: string;
    cpu: number;
    memory: number;
    volumes?: { name: string; type: string; sizeGiB?: number }[];
    containers: Container[];
  };
}

export interface Service {
  id: string;
  name: string;
  taskDefinitionId: string;
  desiredCount: number;
  deployment: {
    minimumHealthyPercent: number;
    maximumPercent: number;
    circuitBreakerEnabled: boolean;
    circuitBreakerThreshold: number;
  };
}

export interface ServiceRow {
  service: Service;
  runningCount: number;
}

export interface ContainerStatus {
  name: string;
  state: string;
  exitCode?: number;
  healthy: boolean;
}

export interface Task {
  id: string;
  serviceId?: string;
  taskDefinitionId: string;
  nodeId: string;
  state: string;
  desiredState: string;
  health: string;
  ip?: string;
  containers?: ContainerStatus[];
  stoppedReason?: string;
  createdAt: string;
}

export interface Deployment {
  id: string;
  taskDefinitionId: string;
  state: string;
  failureCount: number;
  desiredCount: number;
  createdAt: string;
}

export interface ServiceDetail {
  service: Service;
  taskDefinition: TaskDefinition;
  tasks: Task[];
  deployments: Deployment[];
}

export interface TaskDetail {
  task: Task;
  taskDefinition: TaskDefinition;
  metrics: { cpuPercent: number; memoryBytes: number };
}

export interface LogLine {
  id: number;
  taskId: string;
  container: string;
  stream: string;
  line: string;
  at: string;
}

export interface EventRow {
  id: number;
  kind: string;
  subject: string;
  message: string;
  createdAt: string;
}

export interface Node {
  id: string;
  cpuAllocatable: number;
  memoryAllocatable: number;
  status: string;
  address: string;
  heartbeatAt: string;
}

export interface UsageRow {
  metric: string;
  day: string;
  quantity: number;
}

export interface Secret {
  id: string;
  name: string;
  createdAt: string;
}

export interface ExecResult {
  exitCode: number;
  stdout: string;
  stderr: string;
  error?: string;
}
