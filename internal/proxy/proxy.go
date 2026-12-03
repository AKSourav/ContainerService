package proxy

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/aksourav/ecs/internal/store"
	"golang.org/x/crypto/acme/autocert"
)

type Config struct {
	HTTPAddr    string
	HTTPSAddr   string
	RefreshEvery time.Duration
	ACMEEnabled bool
	ACMEEmail   string
	ACMECache   string
}

type Proxy struct {
	store *store.Store
	log   *slog.Logger
	cfg   Config
	table *Table

	requests atomic.Uint64
	errors   atomic.Uint64
}

func New(s *store.Store, log *slog.Logger, cfg Config) *Proxy {
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = ":8000"
	}
	if cfg.RefreshEvery <= 0 {
		cfg.RefreshEvery = 2 * time.Second
	}
	if cfg.ACMECache == "" {
		cfg.ACMECache = "/var/lib/ecs/acme"
	}
	return &Proxy{store: s, log: log, cfg: cfg, table: NewTable()}
}

func (p *Proxy) Table() *Table { return p.table }

func (p *Proxy) Refresh(ctx context.Context) error {
	upstreams, err := p.store.RoutingTable(ctx)
	if err != nil {
		return err
	}
	p.table.Replace(upstreams)
	return nil
}

func (p *Proxy) Run(ctx context.Context) error {
	if err := p.Refresh(ctx); err != nil {
		p.log.Warn("initial routing table load failed", "err", err)
	}

	go p.watch(ctx)

	handler := p.Handler()
	servers := []*http.Server{}

	if p.cfg.ACMEEnabled {
		mgr := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			Email:      p.cfg.ACMEEmail,
			Cache:      autocert.DirCache(p.cfg.ACMECache),
			HostPolicy: p.hostPolicy,
		}
		https := &http.Server{
			Addr:              p.cfg.HTTPSAddr,
			Handler:           handler,
			TLSConfig:         mgr.TLSConfig(),
			ReadHeaderTimeout: 10 * time.Second,
		}
		servers = append(servers, https)
		go func() {
			p.log.Info("proxy listening (https)", "addr", p.cfg.HTTPSAddr)
			if err := https.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
				p.log.Error("https serve", "err", err)
			}
		}()

		httpSrv := &http.Server{
			Addr:              p.cfg.HTTPAddr,
			Handler:           mgr.HTTPHandler(handler),
			ReadHeaderTimeout: 10 * time.Second,
		}
		servers = append(servers, httpSrv)
		go func() {
			p.log.Info("proxy listening (http, acme challenge)", "addr", p.cfg.HTTPAddr)
			if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				p.log.Error("http serve", "err", err)
			}
		}()
	} else {
		httpSrv := &http.Server{
			Addr:              p.cfg.HTTPAddr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		}
		servers = append(servers, httpSrv)
		go func() {
			p.log.Info("proxy listening (http)", "addr", p.cfg.HTTPAddr)
			if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				p.log.Error("http serve", "err", err)
			}
		}()
	}

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		s.Shutdown(shutdown)
	}
	return ctx.Err()
}

func (p *Proxy) watch(ctx context.Context) {
	ticker := time.NewTicker(p.cfg.RefreshEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := p.Refresh(ctx); err != nil && !errors.Is(err, context.Canceled) {
				p.log.Warn("routing table refresh failed", "err", err)
			}
		}
	}
}

func (p *Proxy) hostPolicy(_ context.Context, host string) error {
	if p.table.Knows(host) {
		return nil
	}
	return errors.New("proxy: no route configured for host " + host)
}

func (p *Proxy) Handler() http.Handler {
	reverse := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			backend, _ := r.Out.Context().Value(backendKey{}).(Backend)
			target := &url.URL{Scheme: "http", Host: backend.Address}
			r.SetURL(target)
			r.Out.Host = r.In.Host
			r.SetXForwarded()
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.errors.Add(1)
			p.log.Warn("upstream error", "host", r.Host, "err", err)
			http.Error(w, "502 upstream unavailable", http.StatusBadGateway)
		},
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			MaxIdleConnsPerHost: 64,
			IdleConnTimeout:     60 * time.Second,
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/_ecs/health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("/_ecs/routes", func(w http.ResponseWriter, r *http.Request) {
		for _, h := range p.table.Hosts() {
			w.Write([]byte(h + "\n"))
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p.requests.Add(1)
		backend, ok := p.table.Pick(r.Host, r.URL.Path)
		if !ok {
			p.errors.Add(1)
			http.Error(w, "404 no service is routed to "+hostOnly(r.Host), http.StatusNotFound)
			return
		}
		ctx := context.WithValue(r.Context(), backendKey{}, backend)
		reverse.ServeHTTP(w, r.WithContext(ctx))
	})
	return mux
}

type backendKey struct{}

func (p *Proxy) Stats() (requests, errs uint64) {
	return p.requests.Load(), p.errors.Load()
}
