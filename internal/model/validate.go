package model

import (
	"fmt"
	"strings"
)

type ValidationError struct {
	Field   string
	Message string
}

func (e ValidationError) Error() string { return e.Field + ": " + e.Message }

type ValidationErrors []ValidationError

func (e ValidationErrors) Error() string {
	parts := make([]string, len(e))
	for i, v := range e {
		parts[i] = v.Error()
	}
	return strings.Join(parts, "; ")
}

func (e ValidationErrors) OrNil() error {
	if len(e) == 0 {
		return nil
	}
	return e
}

func ValidateTaskDefinition(s TaskDefinitionSpec) error {
	var errs ValidationErrors

	if s.Family == "" {
		errs = append(errs, ValidationError{"family", "required"})
	}
	switch s.LaunchType {
	case LaunchKata, LaunchRunc:
	case "":
		errs = append(errs, ValidationError{"launchType", "required"})
	default:
		errs = append(errs, ValidationError{"launchType", "must be kata or runc"})
	}
	if s.CPU <= 0 {
		errs = append(errs, ValidationError{"cpu", "must be greater than zero"})
	}
	if s.Memory <= 0 {
		errs = append(errs, ValidationError{"memory", "must be greater than zero"})
	}
	if len(s.Containers) == 0 {
		errs = append(errs, ValidationError{"containers", "at least one container is required"})
		return errs.OrNil()
	}

	volNames := map[string]bool{}
	for i, v := range s.Volumes {
		field := fmt.Sprintf("volumes[%d]", i)
		if v.Name == "" {
			errs = append(errs, ValidationError{field + ".name", "required"})
			continue
		}
		if volNames[v.Name] {
			errs = append(errs, ValidationError{field + ".name", "duplicate volume name " + v.Name})
		}
		volNames[v.Name] = true
		switch v.Type {
		case VolumeBlock:
			if v.SizeGiB <= 0 {
				errs = append(errs, ValidationError{field + ".sizeGiB", "block volumes require a size"})
			}
		case VolumeVirtioFS:
		default:
			errs = append(errs, ValidationError{field + ".type", "must be block or virtiofs"})
		}
	}

	names := map[string]bool{}
	ports := map[int]string{}
	blockUsers := map[string][]string{}
	essential := 0
	totalCPU, totalMem := 0, 0

	for i, c := range s.Containers {
		field := fmt.Sprintf("containers[%d]", i)
		if c.Name == "" {
			errs = append(errs, ValidationError{field + ".name", "required"})
		} else if names[c.Name] {
			errs = append(errs, ValidationError{field + ".name", "duplicate container name " + c.Name})
		}
		names[c.Name] = true

		if c.Image == "" {
			errs = append(errs, ValidationError{field + ".image", "required"})
		}
		if c.Essential {
			essential++
		}
		totalCPU += c.CPU
		totalMem += c.Memory

		for _, p := range c.PortMappings {
			if p.ContainerPort <= 0 || p.ContainerPort > 65535 {
				errs = append(errs, ValidationError{field + ".portMappings", fmt.Sprintf("invalid port %d", p.ContainerPort)})
				continue
			}
			if owner, taken := ports[p.ContainerPort]; taken {
				errs = append(errs, ValidationError{
					field + ".portMappings",
					fmt.Sprintf("port %d already bound by container %q; containers in a task share one network namespace", p.ContainerPort, owner),
				})
				continue
			}
			ports[p.ContainerPort] = c.Name
		}

		seenPaths := map[string]bool{}
		for _, m := range c.MountPoints {
			v, ok := s.Volume(m.SourceVolume)
			if !ok {
				errs = append(errs, ValidationError{field + ".mountPoints", "unknown volume " + m.SourceVolume})
				continue
			}
			if m.ContainerPath == "" {
				errs = append(errs, ValidationError{field + ".mountPoints", "containerPath required for volume " + m.SourceVolume})
				continue
			}
			if seenPaths[m.ContainerPath] {
				errs = append(errs, ValidationError{field + ".mountPoints", "duplicate containerPath " + m.ContainerPath})
			}
			seenPaths[m.ContainerPath] = true
			if v.Type == VolumeBlock {
				blockUsers[v.Name] = append(blockUsers[v.Name], c.Name)
			}
		}
	}

	for name, users := range blockUsers {
		if len(users) > 1 {
			errs = append(errs, ValidationError{
				"volumes",
				fmt.Sprintf("block volume %q is mounted by %s; a block device has a single writer, use a virtiofs volume to share", name, strings.Join(users, ", ")),
			})
		}
	}

	if essential == 0 {
		errs = append(errs, ValidationError{"containers", "at least one container must be essential"})
	}
	if totalCPU > s.CPU {
		errs = append(errs, ValidationError{"cpu", fmt.Sprintf("container cpu total %d exceeds task cpu %d", totalCPU, s.CPU)})
	}
	if totalMem > s.Memory {
		errs = append(errs, ValidationError{"memory", fmt.Sprintf("container memory total %d exceeds task memory %d", totalMem, s.Memory)})
	}

	errs = append(errs, validateDependencies(s.Containers, names)...)
	return errs.OrNil()
}

func validateDependencies(containers []Container, names map[string]bool) ValidationErrors {
	var errs ValidationErrors
	graph := map[string][]string{}

	for i, c := range containers {
		field := fmt.Sprintf("containers[%d].dependsOn", i)
		for _, d := range c.DependsOn {
			if d.ContainerName == c.Name {
				errs = append(errs, ValidationError{field, "container cannot depend on itself"})
				continue
			}
			if !names[d.ContainerName] {
				errs = append(errs, ValidationError{field, "unknown container " + d.ContainerName})
				continue
			}
			switch d.Condition {
			case DependStart, DependComplete, DependSuccess, DependHealthy:
			default:
				errs = append(errs, ValidationError{field, "invalid condition " + string(d.Condition)})
				continue
			}
			graph[c.Name] = append(graph[c.Name], d.ContainerName)
		}
	}

	if cycle := findCycle(graph); cycle != "" {
		errs = append(errs, ValidationError{"containers.dependsOn", "dependency cycle involving " + cycle})
	}
	return errs
}

func findCycle(graph map[string][]string) string {
	const (
		white = 0
		grey  = 1
		black = 2
	)
	color := map[string]int{}

	var visit func(string) string
	visit = func(n string) string {
		color[n] = grey
		for _, next := range graph[n] {
			switch color[next] {
			case grey:
				return next
			case white:
				if c := visit(next); c != "" {
					return c
				}
			}
		}
		color[n] = black
		return ""
	}

	for n := range graph {
		if color[n] == white {
			if c := visit(n); c != "" {
				return c
			}
		}
	}
	return ""
}

func ValidateDeploymentConfig(d DeploymentConfig) error {
	var errs ValidationErrors

	if d.MinimumHealthyPercent < 0 || d.MinimumHealthyPercent > 100 {
		errs = append(errs, ValidationError{"minimumHealthyPercent", "must be between 0 and 100"})
	}
	if d.MaximumPercent < 100 {
		errs = append(errs, ValidationError{"maximumPercent", "must be at least 100"})
	}
	if d.MinimumHealthyPercent == 100 && d.MaximumPercent == 100 {
		errs = append(errs, ValidationError{
			"deployment",
			"minimumHealthyPercent 100 with maximumPercent 100 deadlocks a rolling deployment: no task can be stopped and no task can be added",
		})
	}
	if d.CircuitBreakerEnabled && d.CircuitBreakerThreshold <= 0 {
		errs = append(errs, ValidationError{"circuitBreakerThreshold", "must be greater than zero when the circuit breaker is enabled"})
	}
	return errs.OrNil()
}

func ValidateServiceName(name string) error {
	if name == "" {
		return ValidationError{"name", "required"}
	}
	if len(name) > 63 {
		return ValidationError{"name", "must be 63 characters or fewer"}
	}
	for _, r := range name {
		ok := r == '-' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !ok {
			return ValidationError{"name", "must contain only lowercase letters, digits and hyphens"}
		}
	}
	return nil
}
