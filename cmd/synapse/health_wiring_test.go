package main

import (
	"context"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"io"
	"testing"
)

func TestHealthDispatchAndDomainLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runModuleSubcommand(ctx, []string{"health", "--listen", "127.0.0.1:0"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	ctx = context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, _ := audit.New(st)
	ob, _ := events.New(st, events.Config{})
	for _, enabled := range []string{"echo", "echo,health"} {
		domain, err := initDomainServices(ctx, enabled, nil, st, aud, ob)
		if err != nil {
			t.Fatal(err)
		}
		if domain.health == nil {
			t.Fatal("health reads require service even when disabled")
		}
		domain.stop()
		domain.stop()
	}
	v, err := vault.NewFromDataDir(t.TempDir(), st)
	if err != nil {
		t.Fatal(err)
	}
	sup, err := initSupervisorAndModules(ctx, t.TempDir(), "echo,health", st, v, aud, ob)
	if err != nil {
		t.Fatal(err)
	}
	defer sup.Shutdown(ctx)
	m, err := sup.GetModule(ctx, "health")
	if err != nil || m.Status != "healthy" {
		t.Fatalf("health: %+v %v", m, err)
	}
}
