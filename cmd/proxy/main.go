package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aksourav/ecs/internal/dns"
	"github.com/aksourav/ecs/internal/proxy"
	"github.com/aksourav/ecs/internal/store"
)

func main() {
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	httpAddr := flag.String("http", ":8000", "http listen address")
	httpsAddr := flag.String("https", ":8443", "https listen address (acme only)")
	acme := flag.Bool("acme", false, "enable automatic TLS via Let's Encrypt")
	email := flag.String("acme-email", os.Getenv("ACME_EMAIL"), "contact email for ACME")
	cache := flag.String("acme-cache", "/var/lib/ecs/acme", "certificate cache directory")
	dnsAddr := flag.String("dns", "127.0.0.1:5353", "internal service-discovery DNS address (empty to disable)")
	zone := flag.String("zone", "ecs.local", "internal DNS zone")
	refresh := flag.Duration("refresh", 2*time.Second, "routing table refresh interval")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if *dsn == "" {
		log.Error("missing DSN: set -dsn or DATABASE_URL")
		os.Exit(1)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	st, err := store.Open(ctx, *dsn)
	if err != nil {
		log.Error("open store", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	if *dnsAddr != "" {
		resolver := dns.New(st, log, dns.Config{Addr: *dnsAddr, Zone: *zone, Refresh: *refresh})
		go func() {
			if err := resolver.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("dns stopped", "err", err)
			}
		}()
	}

	p := proxy.New(st, log, proxy.Config{
		HTTPAddr:     *httpAddr,
		HTTPSAddr:    *httpsAddr,
		RefreshEvery: *refresh,
		ACMEEnabled:  *acme,
		ACMEEmail:    *email,
		ACMECache:    *cache,
	})

	if err := p.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("proxy stopped", "err", err)
		os.Exit(1)
	}
}
