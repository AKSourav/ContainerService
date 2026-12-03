package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"

	"github.com/aksourav/ecs/internal/auth"
	"github.com/aksourav/ecs/internal/model"
	"github.com/aksourav/ecs/internal/store"
)

func main() {
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	name := flag.String("name", "", "tenant name")
	cpu := flag.Int("cpu", 8000, "quota: cpu units")
	memory := flag.Int("memory", 16384, "quota: memory MiB")
	tasks := flag.Int("tasks", 50, "quota: max concurrent tasks")
	volume := flag.Int("volume", 500, "quota: max volume GiB per task definition")
	flag.Parse()

	if *dsn == "" {
		fail("missing DSN: set -dsn or DATABASE_URL")
	}
	if *name == "" {
		fail("usage: ecsadm -name TENANT [-cpu N] [-memory MiB] [-tasks N] [-volume GiB]")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, *dsn)
	if err != nil {
		fail("open store: " + err.Error())
	}
	defer st.Close()

	if err := st.Migrate(ctx); err != nil {
		fail("migrate: " + err.Error())
	}

	tenant := model.Tenant{ID: newID("tenant"), Name: *name}
	quota := model.Quota{
		TenantID: tenant.ID, MaxCPU: *cpu, MaxMemory: *memory,
		MaxTasks: *tasks, MaxVolumeGiB: *volume,
	}
	if err := st.CreateTenant(ctx, tenant, quota); err != nil {
		fail("create tenant: " + err.Error())
	}

	keyID, secret, err := auth.New(st.Pool()).IssueKey(ctx, tenant.ID)
	if err != nil {
		fail("issue key: " + err.Error())
	}

	fmt.Printf("tenant   %s (%s)\n", tenant.Name, tenant.ID)
	fmt.Printf("quota    cpu=%d memory=%dMiB tasks=%d volume=%dGiB\n", *cpu, *memory, *tasks, *volume)
	fmt.Printf("\nECS_TOKEN=%s:%s\n", keyID, secret)
	fmt.Fprintln(os.Stderr, "\nthe secret is shown once and stored only as a hash")
}

func newID(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "error: "+msg)
	os.Exit(1)
}
