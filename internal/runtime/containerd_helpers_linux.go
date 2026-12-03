//go:build linux

package runtime

import (
	"strings"
	"time"

	"github.com/containerd/cgroups/v3/cgroup2/stats"
	"github.com/containerd/containerd/v2/core/remotes"
	"github.com/containerd/containerd/v2/core/remotes/docker"
	"github.com/containerd/typeurl/v2"
	v1 "github.com/containerd/cgroups/v3/cgroup1/stats"
	"github.com/containerd/containerd/api/types"
)

func (c *Containerd) resolverFor(spec SandboxSpec, ref string) (remotes.Resolver, bool) {
	host := registryHost(ref)
	for _, a := range spec.Auths {
		if a.Registry != host {
			continue
		}
		auth := a
		return docker.NewResolver(docker.ResolverOptions{
			Hosts: docker.ConfigureDefaultRegistries(
				docker.WithAuthorizer(docker.NewDockerAuthorizer(
					docker.WithAuthCreds(func(string) (string, string, error) {
						return auth.Username, auth.Password, nil
					}),
				)),
			),
		}), true
	}
	return nil, false
}

func registryHost(ref string) string {
	host, _, found := strings.Cut(ref, "/")
	if !found || (!strings.Contains(host, ".") && !strings.Contains(host, ":") && host != "localhost") {
		return "docker.io"
	}
	return host
}

type cpuSample struct {
	usec int64
	at   time.Time
}

func decodeMetrics(m *types.Metric) (cpuPercent float64, memoryBytes int64) {
	if m == nil || m.Data == nil {
		return 0, 0
	}
	v, err := typeurl.UnmarshalAny(m.Data)
	if err != nil {
		return 0, 0
	}
	switch d := v.(type) {
	case *stats.Metrics:
		if d.Memory != nil {
			memoryBytes = int64(d.Memory.Usage)
		}
		if d.CPU != nil {
			cpuPercent = float64(d.CPU.UsageUsec)
		}
	case *v1.Metrics:
		if d.Memory != nil && d.Memory.Usage != nil {
			memoryBytes = int64(d.Memory.Usage.Usage)
		}
		if d.CPU != nil && d.CPU.Usage != nil {
			cpuPercent = float64(d.CPU.Usage.Total) / 1000
		}
	}
	return cpuPercent, memoryBytes
}
