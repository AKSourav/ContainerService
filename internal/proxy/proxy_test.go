package proxy

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aksourav/ecs/internal/store"
)

func up(host, taskSet, ip string, weight int) store.Upstream {
	return store.Upstream{
		Hostname: host, PathPrefix: "/", TaskSetID: taskSet,
		Weight: weight, IP: ip, ContainerPort: 8080,
	}
}

func TestPicksOnlyKnownHosts(t *testing.T) {
	tb := NewTable()
	tb.Replace([]store.Upstream{up("api.acme.test", "", "10.0.0.1", 100)})

	if _, ok := tb.Pick("api.acme.test", "/"); !ok {
		t.Fatal("expected a backend for a configured host")
	}
	if _, ok := tb.Pick("nope.acme.test", "/"); ok {
		t.Fatal("unconfigured hosts must not resolve")
	}
	if !tb.Knows("api.acme.test:443") {
		t.Fatal("host matching must ignore the port")
	}
}

func TestRoundRobinAcrossReplicas(t *testing.T) {
	tb := NewTable()
	tb.Replace([]store.Upstream{
		up("api.acme.test", "ts-1", "10.0.0.1", 100),
		up("api.acme.test", "ts-1", "10.0.0.2", 100),
		up("api.acme.test", "ts-1", "10.0.0.3", 100),
	})

	seen := map[string]int{}
	for i := 0; i < 300; i++ {
		b, ok := tb.Pick("api.acme.test", "/")
		if !ok {
			t.Fatal("expected a backend")
		}
		seen[b.Address]++
	}
	if len(seen) != 3 {
		t.Fatalf("expected all 3 replicas to receive traffic, got %v", seen)
	}
	for addr, n := range seen {
		if n != 100 {
			t.Errorf("%s got %d requests, want an even 100", addr, n)
		}
	}
}

func TestTrafficShiftingHonoursTaskSetWeights(t *testing.T) {
	tb := NewTable()
	tb.Replace([]store.Upstream{
		up("api.acme.test", "blue", "10.0.0.1", 90),
		up("api.acme.test", "green", "10.0.0.2", 10),
	})

	counts := map[string]int{}
	for i := 0; i < 4000; i++ {
		b, _ := tb.Pick("api.acme.test", "/")
		counts[b.TaskSetID]++
	}
	ratio := float64(counts["green"]) / 4000
	if ratio < 0.05 || ratio > 0.16 {
		t.Fatalf("green should receive roughly 10%% of traffic, got %.1f%% (%v)", ratio*100, counts)
	}
}

func TestZeroWeightTaskSetReceivesNothing(t *testing.T) {
	tb := NewTable()
	tb.Replace([]store.Upstream{
		up("api.acme.test", "blue", "10.0.0.1", 100),
		up("api.acme.test", "green", "10.0.0.2", 0),
	})

	for i := 0; i < 500; i++ {
		b, _ := tb.Pick("api.acme.test", "/")
		if b.TaskSetID == "green" {
			t.Fatal("a task set at weight 0 must never receive traffic — this is what makes a failed deploy a non-event")
		}
	}
}

func TestLongestPathPrefixWins(t *testing.T) {
	tb := NewTable()
	tb.Replace([]store.Upstream{
		{Hostname: "acme.test", PathPrefix: "/", TaskSetID: "root", Weight: 100, IP: "10.0.0.1", ContainerPort: 80},
		{Hostname: "acme.test", PathPrefix: "/api", TaskSetID: "api", Weight: 100, IP: "10.0.0.2", ContainerPort: 80},
	})

	if b, _ := tb.Pick("acme.test", "/api/users"); b.TaskSetID != "api" {
		t.Fatalf("/api/users should route to the api set, got %s", b.TaskSetID)
	}
	if b, _ := tb.Pick("acme.test", "/other"); b.TaskSetID != "root" {
		t.Fatalf("/other should fall back to the root set, got %s", b.TaskSetID)
	}
}

func TestUnhealthyBackendsAreNotRouted(t *testing.T) {
	tb := NewTable()
	tb.Replace([]store.Upstream{up("api.acme.test", "ts", "10.0.0.1", 100)})
	tb.Replace(nil)

	if _, ok := tb.Pick("api.acme.test", "/"); ok {
		t.Fatal("after the routing table drains, nothing should resolve")
	}
}

func TestEndToEndProxying(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("served by backend for host " + r.Host))
	}))
	defer backend.Close()

	addr := strings.TrimPrefix(backend.URL, "http://")
	host, port, _ := strings.Cut(addr, ":")

	p := New(nil, testLogger(), Config{})
	p.table.Replace([]store.Upstream{{
		Hostname: "api.acme.test", PathPrefix: "/", TaskSetID: "ts",
		Weight: 100, IP: host, ContainerPort: atoiTest(port),
	}})

	front := httptest.NewServer(p.Handler())
	defer front.Close()

	req, _ := http.NewRequest("GET", front.URL+"/hello", nil)
	req.Host = "api.acme.test"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("expected 200, got %d", res.StatusCode)
	}

	req2, _ := http.NewRequest("GET", front.URL+"/hello", nil)
	req2.Host = "unknown.acme.test"
	res2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != 404 {
		t.Fatalf("unknown host should 404, got %d", res2.StatusCode)
	}
}

func atoiTest(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
