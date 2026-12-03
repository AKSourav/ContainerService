package model

import (
	"strings"
	"testing"
)

func threeContainerSpec() TaskDefinitionSpec {
	return TaskDefinitionSpec{
		Family:     "acme-api",
		LaunchType: LaunchKata,
		CPU:        2048,
		Memory:     4096,
		Volumes: []VolumeSpec{
			{Name: "api-data", Type: VolumeBlock, SizeGiB: 20},
			{Name: "worker-data", Type: VolumeBlock, SizeGiB: 50},
			{Name: "shared-tmp", Type: VolumeVirtioFS},
		},
		Containers: []Container{
			{
				Name:         "api",
				Image:        "registry/api@sha256:aa",
				Essential:    true,
				PortMappings: []PortMapping{{ContainerPort: 8080}},
				MountPoints: []MountPoint{
					{SourceVolume: "api-data", ContainerPath: "/var/lib/api"},
					{SourceVolume: "shared-tmp", ContainerPath: "/shared"},
				},
			},
			{
				Name:      "worker",
				Image:     "registry/worker@sha256:bb",
				DependsOn: []DependsOn{{ContainerName: "api", Condition: DependHealthy}},
				MountPoints: []MountPoint{
					{SourceVolume: "worker-data", ContainerPath: "/var/lib/worker"},
					{SourceVolume: "shared-tmp", ContainerPath: "/shared", ReadOnly: true},
				},
			},
			{
				Name:         "cache",
				Image:        "redis@sha256:cc",
				PortMappings: []PortMapping{{ContainerPort: 6379}},
			},
		},
	}
}

func TestValidTaskDefinition(t *testing.T) {
	if err := ValidateTaskDefinition(threeContainerSpec()); err != nil {
		t.Fatalf("expected valid spec, got: %v", err)
	}
}

func TestPortConflictAcrossContainers(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[2].PortMappings = []PortMapping{{ContainerPort: 8080}}

	err := ValidateTaskDefinition(spec)
	if err == nil {
		t.Fatal("expected a port conflict: containers in a task share one network namespace")
	}
	if !strings.Contains(err.Error(), "8080") {
		t.Fatalf("error should name the conflicting port, got: %v", err)
	}
}

func TestBlockVolumeCannotBeSharedBetweenContainers(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[2].MountPoints = []MountPoint{
		{SourceVolume: "api-data", ContainerPath: "/data"},
	}

	err := ValidateTaskDefinition(spec)
	if err == nil {
		t.Fatal("expected rejection: a block device has a single writer")
	}
	if !strings.Contains(err.Error(), "api-data") {
		t.Fatalf("error should name the volume, got: %v", err)
	}
}

func TestVirtioFSVolumeMayBeShared(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[2].MountPoints = []MountPoint{
		{SourceVolume: "shared-tmp", ContainerPath: "/shared"},
	}
	if err := ValidateTaskDefinition(spec); err != nil {
		t.Fatalf("virtiofs volumes are shareable, got: %v", err)
	}
}

func TestUnknownVolumeReference(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[0].MountPoints[0].SourceVolume = "nope"

	if err := ValidateTaskDefinition(spec); err == nil {
		t.Fatal("expected rejection of unknown volume reference")
	}
}

func TestBlockVolumeRequiresSize(t *testing.T) {
	spec := threeContainerSpec()
	spec.Volumes[0].SizeGiB = 0

	if err := ValidateTaskDefinition(spec); err == nil {
		t.Fatal("expected rejection: block volumes require a size")
	}
}

func TestEssentialContainerRequired(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[0].Essential = false

	if err := ValidateTaskDefinition(spec); err == nil {
		t.Fatal("expected rejection: a task needs at least one essential container")
	}
}

func TestDependencyCycleRejected(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[0].DependsOn = []DependsOn{{ContainerName: "worker", Condition: DependStart}}

	err := ValidateTaskDefinition(spec)
	if err == nil {
		t.Fatal("expected rejection of dependency cycle")
	}
	if !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("error should mention a cycle, got: %v", err)
	}
}

func TestDependsOnUnknownContainer(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[1].DependsOn = []DependsOn{{ContainerName: "ghost", Condition: DependStart}}

	if err := ValidateTaskDefinition(spec); err == nil {
		t.Fatal("expected rejection of unknown dependency target")
	}
}

func TestContainerResourcesCannotExceedTask(t *testing.T) {
	spec := threeContainerSpec()
	spec.Containers[0].Memory = 4096
	spec.Containers[1].Memory = 4096

	if err := ValidateTaskDefinition(spec); err == nil {
		t.Fatal("expected rejection: container memory exceeds task memory")
	}
}

func TestDeploymentDeadlockRejected(t *testing.T) {
	err := ValidateDeploymentConfig(DeploymentConfig{
		MinimumHealthyPercent: 100,
		MaximumPercent:        100,
	})
	if err == nil {
		t.Fatal("min 100 / max 100 deadlocks a rolling deployment and must be rejected")
	}
	if !strings.Contains(err.Error(), "deadlock") {
		t.Fatalf("error should explain the deadlock, got: %v", err)
	}
}

func TestDefaultDeploymentConfigIsValid(t *testing.T) {
	if err := ValidateDeploymentConfig(DefaultDeploymentConfig()); err != nil {
		t.Fatalf("default deployment config must be valid, got: %v", err)
	}
}

func TestServiceNameRules(t *testing.T) {
	for _, bad := range []string{"", "Has-Upper", "under_score", "trailing space"} {
		if err := ValidateServiceName(bad); err == nil {
			t.Errorf("expected %q to be rejected", bad)
		}
	}
	if err := ValidateServiceName("acme-api-1"); err != nil {
		t.Errorf("expected acme-api-1 to be valid, got: %v", err)
	}
}
