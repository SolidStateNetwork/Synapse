package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestModuleStateCRUDAndConstraints(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()

	if err := st.UpsertModuleState(ctx, ModuleStateRecord{Name: "   "}); err == nil {
		t.Fatal("expected empty module name to fail")
	}
	if _, err := st.GetModuleState(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := st.DeleteModuleState(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on delete, got %v", err)
	}

	// Default fill-ins (tenant_id, status, circuit_state, updated_at)
	if err := st.UpsertModuleState(ctx, ModuleStateRecord{
		Name:    "alpha",
		Enabled: false,
	}); err != nil {
		t.Fatalf("upsert alpha: %v", err)
	}
	gotAlpha, err := st.GetModuleState(ctx, "alpha")
	if err != nil {
		t.Fatalf("get alpha: %v", err)
	}
	if gotAlpha.TenantID != "default" || gotAlpha.Status != "stopped" || gotAlpha.CircuitState != "closed" || gotAlpha.Enabled {
		t.Fatalf("unexpected alpha defaults: %+v", gotAlpha)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := st.UpsertModuleState(ctx, ModuleStateRecord{
		Name:            "echo",
		TenantID:        "default",
		Enabled:         true,
		Status:          "healthy",
		Version:         "v2.5.1",
		ContractVersion: "module.v1",
		Transport:       "unix",
		Endpoint:        "/tmp/echo.sock",
		PID:             4242,
		Rights:          []string{"events:consume", "vault:subkey:echo"},
		UIEntries:       []ModuleUIEntry{{ID: "echo", Title: "Echo", Route: "/modules/echo", Category: "system"}},
		RestartCount:    1,
		CircuitState:    "closed",
		LastHeartbeatAt: now.Format(time.RFC3339),
		StartedAt:       now.Format(time.RFC3339),
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("upsert echo: %v", err)
	}

	// Update existing module row via ON CONFLICT
	if err := st.UpsertModuleState(ctx, ModuleStateRecord{
		Name:            "echo",
		TenantID:        "default",
		Enabled:         true,
		Status:          "circuit_open",
		Version:         "v2.5.1",
		ContractVersion: "module.v1",
		Transport:       "http",
		Endpoint:        "127.0.0.1:19001",
		PID:             0,
		Rights:          []string{"events:consume"},
		UIEntries:       []ModuleUIEntry{{ID: "echo", Title: "Echo", Route: "/modules/echo"}},
		RestartCount:    3,
		CircuitState:    "open",
		LastError:       "healthz timeout",
		UpdatedAt:       now.Add(5 * time.Second),
	}); err != nil {
		t.Fatalf("update echo: %v", err)
	}

	list, err := st.ListModuleStates(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 modules, got %d (%v)", len(list), err)
	}
	if list[0].Name != "alpha" || list[1].Name != "echo" {
		t.Fatalf("unexpected list order: %+v", list)
	}
	if list[1].Status != "circuit_open" || list[1].CircuitState != "open" || list[1].RestartCount != 3 {
		t.Fatalf("unexpected updated echo record: %+v", list[1])
	}

	// Invalid status CHECK constraint must fail
	if err := st.UpsertModuleState(ctx, ModuleStateRecord{
		Name:   "invalid-status",
		Status: "bogus_status",
	}); err == nil {
		t.Fatal("expected CHECK constraint failure on invalid module status")
	}

	if err := st.DeleteModuleState(ctx, "alpha"); err != nil {
		t.Fatalf("delete alpha: %v", err)
	}
}
