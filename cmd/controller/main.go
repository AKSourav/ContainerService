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

	"github.com/aksourav/ecs/internal/controller"
	"github.com/aksourav/ecs/internal/secrets"
	"github.com/aksourav/ecs/internal/store"
)

func main() {
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	interval := flag.Duration("interval", 2*time.Second, "reconcile interval")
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

	box, err := secrets.FromPassphrase(masterKey())
	if err != nil {
		log.Error("secrets key", "err", err)
		os.Exit(1)
	}
	st.SetCrypto(box)

	log.Info("controller starting", "interval", *interval)
	if err := controller.New(st, log, *interval).Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("controller stopped", "err", err)
		os.Exit(1)
	}
}

func masterKey() string {
	if k := os.Getenv("ECS_MASTER_KEY"); k != "" {
		return k
	}
	return "development-master-key-change-me"
}
