package proxy

import (
	"math/rand"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/aksourav/ecs/internal/store"
)

type Backend struct {
	TaskSetID string
	Address   string
}

type routeKey struct {
	host string
	path string
}

type target struct {
	weight   int
	backends []Backend
	next     atomic.Uint64
}

type route struct {
	path    string
	sets    []*target
	totalWt int
}

type Table struct {
	mu     sync.RWMutex
	routes map[string][]*route
	hosts  map[string]bool
}

func NewTable() *Table {
	return &Table{routes: map[string][]*route{}, hosts: map[string]bool{}}
}

func (t *Table) Replace(upstreams []store.Upstream) {
	grouped := map[routeKey]map[string][]Backend{}
	weights := map[routeKey]map[string]int{}

	for _, u := range upstreams {
		if u.IP == "" || u.ContainerPort <= 0 {
			continue
		}
		key := routeKey{host: strings.ToLower(u.Hostname), path: normalizePath(u.PathPrefix)}
		if grouped[key] == nil {
			grouped[key] = map[string][]Backend{}
			weights[key] = map[string]int{}
		}
		grouped[key][u.TaskSetID] = append(grouped[key][u.TaskSetID], Backend{
			TaskSetID: u.TaskSetID,
			Address:   hostPort(u.IP, u.ContainerPort),
		})
		weights[key][u.TaskSetID] = u.Weight
	}

	routes := map[string][]*route{}
	hosts := map[string]bool{}

	for key, sets := range grouped {
		r := &route{path: key.path}
		ids := make([]string, 0, len(sets))
		for id := range sets {
			ids = append(ids, id)
		}
		sort.Strings(ids)

		for _, id := range ids {
			w := weights[key][id]
			if w <= 0 {
				continue
			}
			r.sets = append(r.sets, &target{weight: w, backends: sets[id]})
			r.totalWt += w
		}
		if r.totalWt == 0 {
			continue
		}
		routes[key.host] = append(routes[key.host], r)
		hosts[key.host] = true
	}

	for host := range routes {
		sort.Slice(routes[host], func(i, j int) bool {
			return len(routes[host][i].path) > len(routes[host][j].path)
		})
	}

	t.mu.Lock()
	t.routes = routes
	t.hosts = hosts
	t.mu.Unlock()
}

func (t *Table) Pick(host, path string) (Backend, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	candidates, ok := t.routes[hostOnly(host)]
	if !ok {
		return Backend{}, false
	}
	for _, r := range candidates {
		if !strings.HasPrefix(normalizePath(path), r.path) && r.path != "/" {
			continue
		}
		set := pickSet(r)
		if set == nil || len(set.backends) == 0 {
			continue
		}
		idx := set.next.Add(1) - 1
		return set.backends[idx%uint64(len(set.backends))], true
	}
	return Backend{}, false
}

func (t *Table) Knows(host string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.hosts[hostOnly(host)]
}

func (t *Table) Hosts() []string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]string, 0, len(t.hosts))
	for h := range t.hosts {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

func pickSet(r *route) *target {
	if len(r.sets) == 1 {
		return r.sets[0]
	}
	n := rand.Intn(r.totalWt)
	for _, s := range r.sets {
		if n < s.weight {
			return s
		}
		n -= s.weight
	}
	return r.sets[len(r.sets)-1]
}

func normalizePath(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

func hostOnly(host string) string {
	h, _, found := strings.Cut(host, ":")
	if !found {
		return strings.ToLower(host)
	}
	return strings.ToLower(h)
}

func hostPort(ip string, port int) string {
	return ip + ":" + itoa(port)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
