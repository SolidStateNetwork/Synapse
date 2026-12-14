package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestHealthResultsAtomic(t *testing.T) {
	st, err := OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	rec := healthMonitorFixture("monitor-a")
	if err := st.InsertHealthMonitor(ctx, rec); err != nil {
		t.Fatal(err)
	}
	rec, err = st.GetHealthMonitor(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	prev, err := st.GetHealthObservation(ctx, rec.ID)
	if err != nil || prev.State != "unknown" {
		t.Fatalf("initial %+v %v", prev, err)
	}
	next := prev
	next.State = "down"
	next.CheckedAt = "2026-12-14T01:00:00Z"
	next.ConsecutiveFailures = 3
	next.LastChangeAt = next.CheckedAt
	in := HealthResultMutation{Monitor: rec, Previous: prev, Observation: next, Sample: HealthSample{MonitorID: rec.ID, TS: next.CheckedAt, State: "down", ErrorClass: "connect"}, OpenIncident: &HealthIncident{ID: "incident-a", MonitorID: rec.ID, StartedAt: next.CheckedAt, LastErrorClass: "connect"}, Notifications: []HealthCertNotification{{MonitorID: rec.ID, Threshold: 14, NotAfter: "2026-12-20T00:00:00Z"}}}
	failed := errors.New("outbox unavailable")
	if err := st.CommitHealthResult(ctx, in, func(context.Context, *sql.Tx, []HealthCertNotification) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	got, _ := st.GetHealthObservation(ctx, rec.ID)
	if got != prev {
		t.Fatalf("rollback %+v", got)
	}
	samples, err := st.ListHealthSamples(ctx, rec.ID, 500)
	if err != nil || len(samples) != 0 {
		t.Fatalf("rollback samples %+v %v", samples, err)
	}
	calls := 0
	if err := st.CommitHealthResult(ctx, in, func(_ context.Context, _ *sql.Tx, keys []HealthCertNotification) error {
		calls++
		if len(keys) != 1 {
			t.Fatal(keys)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	if err := st.CommitHealthResult(ctx, in, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale %v", err)
	}
	incidents, err := st.ListHealthIncidents(ctx)
	if err != nil || len(incidents) != 1 || incidents[0].ResolvedAt != "" {
		t.Fatalf("incidents %+v %v", incidents, err)
	}
	in.Previous = next
	next.State = "up"
	next.CheckedAt = "2026-12-14T02:00:00Z"
	in.Observation = next
	in.Sample.TS = next.CheckedAt
	in.Sample.State = "up"
	in.OpenIncident = nil
	in.CloseIncident = true
	if err := st.CommitHealthResult(ctx, in, func(_ context.Context, _ *sql.Tx, keys []HealthCertNotification) error {
		if len(keys) != 0 {
			t.Fatal("duplicate cert", keys)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	incidents, err = st.ListHealthIncidents(ctx)
	if err != nil || incidents[0].ResolvedAt != next.CheckedAt {
		t.Fatalf("closed %+v %v", incidents, err)
	}
	ratio, err := st.HealthAvailability(ctx, rec.ID, "2026-12-14T00:00:00Z", "2026-12-15T00:00:00Z")
	if err != nil || ratio == nil || *ratio != 0.5 {
		t.Fatalf("availability %v %v", ratio, err)
	}
	samples, err = st.ListHealthSamples(ctx, rec.ID, 1)
	if err != nil || len(samples) != 1 || samples[0].State != "up" {
		t.Fatalf("samples %+v %v", samples, err)
	}
	if err := st.PruneHealthSamples(ctx, "2026-12-14T02:00:00Z"); err != nil {
		t.Fatal(err)
	}
	samples, _ = st.ListHealthSamples(ctx, rec.ID, 500)
	if len(samples) != 1 {
		t.Fatal(samples)
	}
}
