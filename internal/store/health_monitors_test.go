package store

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func healthMonitorFixture(id string) HealthMonitorRecord {
	return HealthMonitorRecord{ID: id, Name: "Service", Kind: "tcp", Target: "127.0.0.1:80", ExpectedStatus: 200,
		TimeoutMS: 3000, IntervalS: 60, FailureThreshold: 3, RecoveryThreshold: 1,
		CertWarnDays: []int{14, 7, 3, 1}, Enabled: true, CreatedAt: "2026-12-14T00:00:00Z", UpdatedAt: "2026-12-14T00:00:00Z"}
}

func TestHealthMonitorCRUD(t *testing.T) {
	st, err := OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	empty, err := st.ListHealthMonitors(ctx)
	if err != nil || len(empty) != 0 || empty == nil {
		t.Fatalf("empty: %v, %v", empty, err)
	}
	rec := healthMonitorFixture("monitor-a")
	if err := st.InsertHealthMonitor(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertHealthMonitor(ctx, rec); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	got, err := st.GetHealthMonitor(ctx, rec.ID)
	rec.TenantID = "default"
	if err != nil || !reflect.DeepEqual(rec, got) {
		t.Fatalf("roundtrip: %+v, %v", got, err)
	}
	if _, err := st.WriterDB().Exec(`UPDATE health_monitors SET state='down',consecutive_failures=3 WHERE id=?`, rec.ID); err != nil {
		t.Fatal(err)
	}
	rec.Name = "Renamed"
	rec.TenantID = "other"
	rec.CreatedAt = "changed"
	rec.UpdatedAt = "2026-12-14T01:00:00Z"
	rec.Enabled = false
	if err := st.UpdateHealthMonitor(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetHealthMonitor(ctx, rec.ID)
	if err != nil || got.Name != rec.Name || got.Enabled || got.TenantID != "default" || got.CreatedAt != "2026-12-14T00:00:00Z" {
		t.Fatalf("updated: %+v, %v", got, err)
	}
	var state string
	var failures int
	if err := st.ReaderDB().QueryRow(`SELECT state,consecutive_failures FROM health_monitors WHERE id=?`, rec.ID).Scan(&state, &failures); err != nil || state != "down" || failures != 3 {
		t.Fatalf("configuration overwrote observation: %s %d %v", state, failures, err)
	}
	all, err := st.ListHealthMonitors(ctx)
	if err != nil || len(all) != 1 || !reflect.DeepEqual(all[0], got) {
		t.Fatalf("list: %+v, %v", all, err)
	}
	if err := st.DeleteHealthMonitor(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetHealthMonitor(ctx, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if err := st.UpdateHealthMonitor(ctx, rec); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	if err := st.DeleteHealthMonitor(ctx, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
	rec = healthMonitorFixture("invalid")
	rec.Kind = "icmp"
	if err := st.InsertHealthMonitor(ctx, rec); err == nil {
		t.Fatal("invalid insert accepted")
	}
	rec = healthMonitorFixture("monitor-b")
	if err := st.InsertHealthMonitor(ctx, rec); err != nil {
		t.Fatal(err)
	}
	rec.Kind = "icmp"
	if err := st.UpdateHealthMonitor(ctx, rec); err == nil {
		t.Fatal("invalid update accepted")
	}
}

func TestHealthMonitorCapacity(t *testing.T) {
	st, err := OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for i := range 199 {
		id := fmt.Sprintf("monitor-%03d", i)
		if err := st.InsertHealthMonitor(t.Context(), healthMonitorFixture(id)); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			results <- st.InsertHealthMonitor(t.Context(), healthMonitorFixture(fmt.Sprintf("concurrent-%d", i)))
		})
	}
	wg.Wait()
	close(results)
	var inserted, capped int
	for err := range results {
		if err == nil {
			inserted++
		} else if errors.Is(err, ErrCapacityExceeded) {
			capped++
		} else {
			t.Fatal(err)
		}
	}
	if inserted != 1 || capped != 7 {
		t.Fatalf("capacity race: inserted=%d capped=%d", inserted, capped)
	}
	if err := st.InsertHealthMonitor(t.Context(), healthMonitorFixture("overflow")); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("capacity: %v", err)
	}
}

func TestHealthMonitorClosedAndCorruptRows(t *testing.T) {
	st, err := OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := healthMonitorFixture("monitor-a")
	if err := st.InsertHealthMonitor(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriterDB().Exec(`UPDATE health_monitors SET cert_warn_days_json='invalid'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetHealthMonitor(t.Context(), rec.ID); err == nil {
		t.Fatal("corrupt JSON accepted")
	}
	if _, err := st.ListHealthMonitors(t.Context()); err == nil {
		t.Fatal("corrupt list accepted")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertHealthMonitor(t.Context(), rec); err == nil {
		t.Fatal("closed insert")
	}
	if err := st.UpdateHealthMonitor(t.Context(), rec); err == nil {
		t.Fatal("closed update")
	}
	if err := st.DeleteHealthMonitor(t.Context(), rec.ID); err == nil {
		t.Fatal("closed delete")
	}
	if _, err := st.GetHealthMonitor(t.Context(), rec.ID); err == nil {
		t.Fatal("closed get")
	}
	if _, err := st.ListHealthMonitors(t.Context()); err == nil {
		t.Fatal("closed list")
	}
}
