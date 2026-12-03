package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aksourav/ecs/internal/agent"
	"github.com/aksourav/ecs/internal/model"
	"github.com/aksourav/ecs/internal/secrets"
	"github.com/aksourav/ecs/internal/store"
)

func main() {
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	nodeID := flag.String("node", hostnameOr("node-1"), "node identifier")
	listen := flag.String("listen", "127.0.0.1:8081", "agent exec listen address")
	interval := flag.Duration("interval", time.Second, "converge interval")
	cpu := flag.Int("cpu", 8000, "allocatable cpu units")
	memory := flag.Int("memory", 16384, "allocatable memory MiB")
	driver := flag.String("runtime", defaultDriver, "runtime driver: fake or containerd")
	netDriver := flag.String("network", "fake", "network driver: fake or cni")
	volDriver := flag.String("volumes", "dir", "volume driver: dir or lvm")
	volumeRoot := flag.String("volume-root", "/var/lib/ecs/volumes", "virtiofs volume root")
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

	rt, err := newRuntime(*driver, log)
	if err != nil {
		log.Error("open runtime", "driver", *driver, "err", err)
		os.Exit(1)
	}
	defer rt.Close()

	if err := st.UpsertNode(ctx, model.Node{
		ID:                *nodeID,
		CPUCapacity:       *cpu,
		MemoryCapacity:    *memory,
		CPUAllocatable:    *cpu,
		MemoryAllocatable: *memory,
		Status:            "ACTIVE",
		Address:           advertised(*listen),
	}); err != nil {
		log.Error("register node", "err", err)
		os.Exit(1)
	}

	network, err := newNetwork(*netDriver, log)
	if err != nil {
		log.Error("open network driver", "driver", *netDriver, "err", err)
		os.Exit(1)
	}
	defer network.Close()

	vols, err := newVolumes(*volDriver, log, *volumeRoot)
	if err != nil {
		log.Error("open volume driver", "driver", *volDriver, "err", err)
		os.Exit(1)
	}
	defer vols.Close()

	a := agent.New(agent.Config{
		NodeID:     *nodeID,
		Interval:   *interval,
		VolumeRoot: *volumeRoot,
		Volumes:    vols,
		Network:    network,
		SigningKey: []byte(masterKey()),
	}, st, rt, log)

	execSrv := &http.Server{
		Addr:              *listen,
		Handler:           a.ExecHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := execSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("exec server", "err", err)
		}
	}()
	go func() {
		<-ctx.Done()
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		execSrv.Shutdown(shutdown)
	}()

	log.Info("agent starting", "node", *nodeID, "runtime", *driver,
		"network", *netDriver, "volumes", *volDriver, "exec", *listen)
	if err := a.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("agent stopped", "err", err)
		os.Exit(1)
	}
}

func advertised(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func hostnameOr(fallback string) string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return fallback
}

func masterKey() string {
	if k := os.Getenv("ECS_MASTER_KEY"); k != "" {
		return k
	}
	return "development-master-key-change-me"
}
