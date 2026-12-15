package statussvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/modules"
)

func TestModuleAvailable(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	cases := []struct {
		name    string
		status  string
		circuit string
		err     error
		want    bool
	}{
		{"healthy", modules.StatusHealthy, "closed", nil, true},
		{"degraded", modules.StatusDegraded, "half_open", nil, true},
		{"stopped", "stopped", "closed", nil, false},
		{"circuit open", modules.StatusHealthy, "open", nil, false},
		{"lookup error", modules.StatusHealthy, "closed", errors.New("missing"), false},
	}
	for _, tc := range cases {
		env.runtime.mu.Lock()
		env.runtime.module.Status, env.runtime.module.CircuitState, env.runtime.moduleErr = tc.status, tc.circuit, tc.err
		env.runtime.mu.Unlock()
		if got := env.svc.ModuleAvailable(ctx); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
	env.runtime.mu.Lock()
	env.runtime.module.Status = "failed"
	env.runtime.mu.Unlock()
	_, err := env.svc.Snapshot(ctx, "main")
	wantErr(t, err, ErrModuleUnavailable)
	noRuntime := env.withService(t, func(c *Config) { c.Runtime = nil })
	_, err = noRuntime.Snapshot(ctx, "main")
	wantErr(t, err, ErrModuleUnavailable)
}

func TestSnapshotRequestDoesNotLeakSources(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	env.seedWidget(t, "tile-a", "offline")
	env.mustComponent(t, "main", ComponentInput{Name: "Health", SourceKind: "health", SourceRef: "secret-host.invalid"})
	env.mustComponent(t, "main", ComponentInput{Name: "Web", SortOrder: 1, SourceKind: "widget", SourceRef: "tile-a"})
	env.mustComponent(t, "main", ComponentInput{Name: "Manual", SortOrder: 2, ManualState: "maintenance"})
	if _, err := env.svc.CreateIncident(ctx, testActor, "main", IncidentInput{Title: "Degraded web", Severity: "minor"}); err != nil {
		t.Fatal(err)
	}
	snap, err := env.svc.Snapshot(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	raw := string(env.runtime.lastRequest(t))
	for _, forbidden := range []string{"secret-host.invalid", "source_ref", "source_kind", "tile-a", "http_status", "latency", "checked_at"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("snapshot request leaks %q: %s", forbidden, raw)
		}
	}
	var req snapshotRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	if req.Page.Slug != "main" || req.Page.Title != "Main" || req.GeneratedAt == "" || len(req.Incidents) != 1 {
		t.Fatalf("request: %+v", req)
	}
	wantStates := []string{"unknown", "major_outage", "maintenance"}
	for i, c := range req.Components {
		if i == 0 && (len(c.Uptime) != 30 || c.Uptime30D != nil) {
			t.Fatalf("health without samples needs 30 null days: %+v", c)
		}
		if i != 0 && len(c.Uptime) != 0 {
			t.Fatal("non-health component received uptime")
		}
		if c.State != wantStates[i] || c.SortOrder != i {
			t.Fatalf("component %d: %+v", i, c)
		}
	}
	if snap.Slug != "main" || snap.ContentHash != "sha256:aaaa" || len(snap.Components) != 3 {
		t.Fatalf("snapshot: %+v", snap)
	}
}

func TestSnapshotErrorMapping(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	_, err := env.svc.Snapshot(ctx, "missing")
	wantErr(t, err, ErrNotFound)
	cases := []struct {
		err  error
		want error
	}{
		{fmt.Errorf("call: %w", modules.ErrModuleNotRunning), ErrModuleUnavailable},
		{fmt.Errorf("call: %w", modules.ErrCircuitOpen), ErrModuleUnavailable},
	}
	for _, tc := range cases {
		env.runtime.callErr = tc.err
		_, err := env.svc.Snapshot(ctx, "main")
		wantErr(t, err, tc.want)
	}
	boom := errors.New("boom")
	env.runtime.callErr = boom
	_, err = env.svc.Snapshot(ctx, "main")
	if !errors.Is(err, boom) || errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("generic error must be wrapped: %v", err)
	}
	env.runtime.callErr = nil
	env.runtime.notOK = true
	if _, err := env.svc.Snapshot(ctx, "main"); err == nil {
		t.Fatal("ok=false must fail")
	}
	if rows := env.eventRows(t); len(rows) != 0 {
		t.Fatalf("no events expected on failures: %+v", rows)
	}
}

func TestSnapshotPublishesOnHashChange(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	page := env.mustPage(t, "main", "Main")
	for i := 0; i < 2; i++ {
		if _, err := env.svc.Snapshot(ctx, "main"); err != nil {
			t.Fatal(err)
		}
	}
	rows := env.eventRows(t)
	if len(rows) != 1 || rows[0].Topic != TopicSnapshotPublished || rows[0].Key != "status:"+page.ID+":sha256:aaaa" {
		t.Fatalf("same hash twice must publish once: %+v", rows)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(rows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["page_id"] != page.ID || payload["slug"] != "main" || payload["overall"] != "operational" ||
		payload["content_hash"] != "sha256:aaaa" || len(payload) != 4 {
		t.Fatalf("payload: %+v", payload)
	}
	env.runtime.hash = "sha256:bbbb"
	if _, err := env.svc.Snapshot(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if rows := env.eventRows(t); len(rows) != 2 || rows[1].Key != "status:"+page.ID+":sha256:bbbb" {
		t.Fatalf("changed hash must publish again: %+v", rows)
	}
	env.runtime.hash = ""
	env.runtime.nilSlices = true
	snap, err := env.svc.Snapshot(ctx, "main")
	if err != nil || snap.Components == nil || snap.Incidents == nil {
		t.Fatalf("nil slices must be normalized: %+v %v", snap, err)
	}
	if rows := env.eventRows(t); len(rows) != 2 {
		t.Fatalf("empty hash must not publish: %+v", rows)
	}
}

func TestSnapshotPublisherVariants(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	noEvents := env.withService(t, func(c *Config) { c.Events = nil })
	if _, err := noEvents.Snapshot(ctx, "main"); err != nil {
		t.Fatalf("nil events must still render: %v", err)
	}
	failing := env.withService(t, func(c *Config) { c.Events = failingPublisher{} })
	if _, err := failing.Snapshot(ctx, "main"); err == nil {
		t.Fatal("publish failure must surface")
	}
	if len(failing.lastHash) != 0 {
		t.Fatal("hash must not be remembered when publishing fails")
	}
	if err := failing.DeletePage(ctx, testActor, "main"); err != nil {
		t.Fatal(err)
	}
}
