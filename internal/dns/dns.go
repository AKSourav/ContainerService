package dns

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/aksourav/ecs/internal/store"
)

type Config struct {
	Addr    string
	Zone    string
	Refresh time.Duration
}

type Resolver struct {
	store *store.Store
	log   *slog.Logger
	cfg   Config

	mu      sync.RWMutex
	records map[string][]net.IP
}

func New(s *store.Store, log *slog.Logger, cfg Config) *Resolver {
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:5353"
	}
	if cfg.Zone == "" {
		cfg.Zone = "ecs.local"
	}
	if cfg.Refresh <= 0 {
		cfg.Refresh = 2 * time.Second
	}
	return &Resolver{store: s, log: log, cfg: cfg, records: map[string][]net.IP{}}
}

func (r *Resolver) Refresh(ctx context.Context) error {
	entries, err := r.store.ServiceEndpoints(ctx)
	if err != nil {
		return err
	}
	next := map[string][]net.IP{}
	for _, e := range entries {
		ip := net.ParseIP(e.IP)
		if ip == nil {
			continue
		}
		name := strings.ToLower(e.ServiceName + "." + e.TenantID + "." + r.cfg.Zone + ".")
		next[name] = append(next[name], ip)
	}
	r.mu.Lock()
	r.records = next
	r.mu.Unlock()
	return nil
}

func (r *Resolver) Lookup(name string) []net.IP {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.records[strings.ToLower(ensureDot(name))]
}

func (r *Resolver) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.records))
	for n := range r.records {
		out = append(out, n)
	}
	return out
}

func (r *Resolver) Run(ctx context.Context) error {
	if err := r.Refresh(ctx); err != nil {
		r.log.Warn("initial dns refresh failed", "err", err)
	}

	conn, err := net.ListenPacket("udp", r.cfg.Addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	r.log.Info("internal dns listening", "addr", r.cfg.Addr, "zone", r.cfg.Zone)

	go func() {
		ticker := time.NewTicker(r.cfg.Refresh)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				conn.Close()
				return
			case <-ticker.C:
				if err := r.Refresh(ctx); err != nil && !errors.Is(err, context.Canceled) {
					r.log.Warn("dns refresh failed", "err", err)
				}
			}
		}
	}()

	buf := make([]byte, 512)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		reply := r.answer(buf[:n])
		if reply != nil {
			conn.WriteTo(reply, addr)
		}
	}
}

func ensureDot(name string) string {
	if strings.HasSuffix(name, ".") {
		return name
	}
	return name + "."
}
