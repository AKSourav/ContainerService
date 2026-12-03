package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/aksourav/ecs/internal/api"
	"github.com/aksourav/ecs/internal/auth"
	"github.com/aksourav/ecs/internal/secrets"
	"github.com/aksourav/ecs/internal/store"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	migrate := flag.Bool("migrate", true, "apply migrations on start")
	uiDir := flag.String("ui", os.Getenv("ECS_UI_DIR"), "directory of built UI assets to serve")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if *dsn == "" {
		log.Error("missing DSN: set -dsn or DATABASE_URL")
		os.Exit(1)
	}

	box, err := secrets.FromPassphrase(masterKey())
	if err != nil {
		log.Error("secrets key", "err", err)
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
	st.SetCrypto(box)

	if *migrate {
		if err := st.Migrate(ctx); err != nil {
			log.Error("migrate", "err", err)
			os.Exit(1)
		}
	}

	server := api.New(st, auth.New(st.Pool()), log)
	if *uiDir != "" {
		server.SetUI(spaHandler(*uiDir))
		log.Info("serving UI", "dir", *uiDir)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		srv.Shutdown(shutdown)
	}()

	log.Info("apiserver listening", "addr", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}

func spaHandler(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Join(dir, filepath.Clean(r.URL.Path))
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			files.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, "index.html"))
	})
}

func masterKey() string {
	if k := os.Getenv("ECS_MASTER_KEY"); k != "" {
		return k
	}
	return "development-master-key-change-me"
}
