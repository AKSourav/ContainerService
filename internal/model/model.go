package model

import "time"

type LaunchType string

const (
	LaunchKata LaunchType = "kata"
	LaunchRunc LaunchType = "runc"
)

type VolumeType string

const (
	VolumeBlock    VolumeType = "block"
	VolumeVirtioFS VolumeType = "virtiofs"
)

type TaskState string

const (
	TaskProvisioning TaskState = "PROVISIONING"
	TaskPending      TaskState = "PENDING"
	TaskActivating   TaskState = "ACTIVATING"
	TaskRunning      TaskState = "RUNNING"
	TaskDeactivating TaskState = "DEACTIVATING"
	TaskStopping     TaskState = "STOPPING"
	TaskStopped      TaskState = "STOPPED"
)

func (s TaskState) Terminal() bool { return s == TaskStopped }

func (s TaskState) Active() bool { return s != TaskStopped }

type Health string

const (
	HealthUnknown   Health = "UNKNOWN"
	HealthHealthy   Health = "HEALTHY"
	HealthUnhealthy Health = "UNHEALTHY"
)

type DependCondition string

const (
	DependStart   DependCondition = "START"
	DependComplete DependCondition = "COMPLETE"
	DependSuccess DependCondition = "SUCCESS"
	DependHealthy DependCondition = "HEALTHY"
)

type PortMapping struct {
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol,omitempty"`
}

type MountPoint struct {
	SourceVolume  string `json:"sourceVolume"`
	ContainerPath string `json:"containerPath"`
	ReadOnly      bool   `json:"readOnly,omitempty"`
}

type DependsOn struct {
	ContainerName string          `json:"containerName"`
	Condition     DependCondition `json:"condition"`
}

type HealthCheck struct {
	Command     []string `json:"command"`
	Interval    int      `json:"interval,omitempty"`
	Timeout     int      `json:"timeout,omitempty"`
	Retries     int      `json:"retries,omitempty"`
	StartPeriod int      `json:"startPeriod,omitempty"`
}

type Container struct {
	Name         string            `json:"name"`
	Image        string            `json:"image"`
	Command      []string          `json:"command,omitempty"`
	Environment  map[string]string `json:"environment,omitempty"`
	Secrets      map[string]string `json:"secrets,omitempty"`
	PortMappings []PortMapping     `json:"portMappings,omitempty"`
	MountPoints  []MountPoint      `json:"mountPoints,omitempty"`
	DependsOn    []DependsOn       `json:"dependsOn,omitempty"`
	HealthCheck  *HealthCheck      `json:"healthCheck,omitempty"`
	Essential    bool              `json:"essential"`
	CPU          int               `json:"cpu,omitempty"`
	Memory       int               `json:"memory,omitempty"`
	StopTimeout  int               `json:"stopTimeout,omitempty"`
}

type VolumeSpec struct {
	Name    string     `json:"name"`
	Type    VolumeType `json:"type"`
	SizeGiB int        `json:"sizeGiB,omitempty"`
}

type TaskDefinitionSpec struct {
	Family     string       `json:"family"`
	LaunchType LaunchType   `json:"launchType"`
	CPU        int          `json:"cpu"`
	Memory     int          `json:"memory"`
	Volumes    []VolumeSpec `json:"volumes,omitempty"`
	Containers []Container  `json:"containers"`
}

func (s TaskDefinitionSpec) Volume(name string) (VolumeSpec, bool) {
	for _, v := range s.Volumes {
		if v.Name == name {
			return v, true
		}
	}
	return VolumeSpec{}, false
}

type TaskDefinition struct {
	ID        string             `json:"id"`
	TenantID  string             `json:"tenantId"`
	Family    string             `json:"family"`
	Revision  int                `json:"revision"`
	Spec      TaskDefinitionSpec `json:"spec"`
	CreatedAt time.Time          `json:"createdAt"`
}

func (d TaskDefinition) Ref() string { return d.Family + ":" + itoa(d.Revision) }

type DeploymentConfig struct {
	MinimumHealthyPercent   int  `json:"minimumHealthyPercent"`
	MaximumPercent          int  `json:"maximumPercent"`
	CircuitBreakerEnabled   bool `json:"circuitBreakerEnabled"`
	CircuitBreakerThreshold int  `json:"circuitBreakerThreshold"`
}

func DefaultDeploymentConfig() DeploymentConfig {
	return DeploymentConfig{
		MinimumHealthyPercent:   100,
		MaximumPercent:          200,
		CircuitBreakerEnabled:   true,
		CircuitBreakerThreshold: 3,
	}
}

type Service struct {
	ID               string           `json:"id"`
	TenantID         string           `json:"tenantId"`
	Name             string           `json:"name"`
	TaskDefinitionID string           `json:"taskDefinitionId"`
	DesiredCount     int              `json:"desiredCount"`
	Deployment       DeploymentConfig `json:"deployment"`
	CreatedAt        time.Time        `json:"createdAt"`
	UpdatedAt        time.Time        `json:"updatedAt"`
}

type ContainerStatus struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Healthy  bool   `json:"healthy"`
}

type Task struct {
	ID               string            `json:"id"`
	TenantID         string            `json:"tenantId"`
	ServiceID        string            `json:"serviceId,omitempty"`
	TaskDefinitionID string            `json:"taskDefinitionId"`
	NodeID           string            `json:"nodeId"`
	TaskSetID        string            `json:"taskSetId,omitempty"`
	State            TaskState         `json:"state"`
	DesiredState     TaskState         `json:"desiredState"`
	Health           Health            `json:"health"`
	IP               string            `json:"ip,omitempty"`
	Containers       []ContainerStatus `json:"containers,omitempty"`
	StoppedReason    string            `json:"stoppedReason,omitempty"`
	StartedAt        *time.Time        `json:"startedAt,omitempty"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}

type Secret struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenantId"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

type RegistryCredential struct {
	Registry string `json:"registry"`
	Username string `json:"username"`
	Password string `json:"-"`
}

type Route struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenantId"`
	ServiceID     string    `json:"serviceId"`
	Hostname      string    `json:"hostname"`
	PathPrefix    string    `json:"pathPrefix"`
	ContainerPort int       `json:"containerPort"`
	CreatedAt     time.Time `json:"createdAt"`
}

type DeploymentState string

const (
	DeploymentInProgress DeploymentState = "IN_PROGRESS"
	DeploymentCompleted  DeploymentState = "COMPLETED"
	DeploymentFailed     DeploymentState = "FAILED"
	DeploymentRolledBack DeploymentState = "ROLLED_BACK"
)

type Deployment struct {
	ID               string          `json:"id"`
	ServiceID        string          `json:"serviceId"`
	TaskDefinitionID string          `json:"taskDefinitionId"`
	State            DeploymentState `json:"state"`
	FailureCount     int             `json:"failureCount"`
	RollbackTarget   string          `json:"rollbackTarget,omitempty"`
	DesiredCount     int             `json:"desiredCount"`
	CreatedAt        time.Time       `json:"createdAt"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

type TaskSet struct {
	ID           string    `json:"id"`
	DeploymentID string    `json:"deploymentId"`
	Weight       int       `json:"weight"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"createdAt"`
}

type ScalingPolicy struct {
	ID              string     `json:"id"`
	TenantID        string     `json:"tenantId"`
	ServiceID       string     `json:"serviceId"`
	Metric          string     `json:"metric"`
	Target          float64    `json:"target"`
	MinCount        int        `json:"minCount"`
	MaxCount        int        `json:"maxCount"`
	CooldownSeconds int        `json:"cooldownSeconds"`
	LastScaledAt    *time.Time `json:"lastScaledAt,omitempty"`
}

const (
	MetricCPU    = "cpu"
	MetricMemory = "memory"
)

type ScheduledTask struct {
	ID               string     `json:"id"`
	TenantID         string     `json:"tenantId"`
	Name             string     `json:"name"`
	TaskDefinitionID string     `json:"taskDefinitionId"`
	EverySeconds     int        `json:"everySeconds"`
	LastRunAt        *time.Time `json:"lastRunAt,omitempty"`
	NextRunAt        time.Time  `json:"nextRunAt"`
}

type TaskMetrics struct {
	TaskID      string    `json:"taskId"`
	CPUPercent  float64   `json:"cpuPercent"`
	MemoryBytes int64     `json:"memoryBytes"`
	RxBytes     int64     `json:"rxBytes"`
	TxBytes     int64     `json:"txBytes"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type UsageRollup struct {
	TenantID string  `json:"tenantId"`
	Metric   string  `json:"metric"`
	Day      string  `json:"day"`
	Quantity float64 `json:"quantity"`
}

const (
	UsageVCPUSeconds = "vcpu_seconds"
	UsageGiBSeconds  = "gib_seconds"
	UsageVolumeGiBHr = "volume_gib_hours"
	UsageEgressBytes = "egress_bytes"
	UsageLogLines    = "log_lines"
)

type AuditEntry struct {
	ID        int64     `json:"id"`
	TenantID  string    `json:"tenantId"`
	KeyID     string    `json:"keyId"`
	Action    string    `json:"action"`
	Resource  string    `json:"resource"`
	Status    int       `json:"status"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type LogLine struct {
	ID        int64     `json:"id"`
	TaskID    string    `json:"taskId"`
	Container string    `json:"container"`
	Stream    string    `json:"stream"`
	Line      string    `json:"line"`
	At        time.Time `json:"at"`
}

type Node struct {
	ID                string    `json:"id"`
	CPUCapacity       int       `json:"cpuCapacity"`
	MemoryCapacity    int       `json:"memoryCapacity"`
	CPUAllocatable    int       `json:"cpuAllocatable"`
	MemoryAllocatable int       `json:"memoryAllocatable"`
	Status            string    `json:"status"`
	Address           string    `json:"address"`
	HeartbeatAt       time.Time `json:"heartbeatAt"`
}

type Quota struct {
	TenantID    string `json:"tenantId"`
	MaxCPU      int    `json:"maxCpu"`
	MaxMemory   int    `json:"maxMemory"`
	MaxTasks    int    `json:"maxTasks"`
	MaxVolumeGiB int   `json:"maxVolumeGiB"`
}

type Tenant struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

type Volume struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenantId"`
	TaskID       string     `json:"taskId"`
	NodeID       string     `json:"nodeId"`
	Name         string     `json:"name"`
	Type         VolumeType `json:"type"`
	SizeGiB      int        `json:"sizeGiB"`
	DevicePath   string     `json:"devicePath,omitempty"`
	HostPath     string     `json:"hostPath,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
}

type Event struct {
	ID        int64     `json:"id"`
	TenantID  string    `json:"tenantId"`
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
