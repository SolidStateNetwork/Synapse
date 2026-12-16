package healthsvc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type stubHostSource struct {
	mu        sync.Mutex
	calls     int
	snapshots []HostSnapshot
	err       error
}

func (s *stubHostSource) FetchHostSnapshots(_ context.Context) ([]HostSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	out := make([]HostSnapshot, len(s.snapshots))
	copy(out, s.snapshots)
	return out, nil
}

func (s *stubHostSource) setSnapshots(snaps []HostSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshots = snaps
	s.err = err
}

func (s *stubHostSource) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func newHostTestService(t *testing.T, src HostSnapshotSource, now *time.Time) (*Service, *store.Store) {
	t.Helper()
	st, err := store.OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatalf("open outbox: %v", err)
	}
	svc, err := New(Config{
		Store:      st,
		Audit:      &fakeAudit{},
		Outbox:     ob,
		HostSource: src,
		Clock:      func() time.Time { return *now },
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return svc, st
}

func TestRunHostPollDedupeErrorResilienceOfflineReadsAndRetention(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	ctx := t.Context()

	// Nil HostSource is completely safe and reads still work from SQLite even with ModuleCaller == nil.
	nilSvc, nilStore := newHostTestService(t, nil, &now)
	if n, err := nilSvc.RunHostPoll(ctx); err != nil || n != 0 {
		t.Fatalf("nil HostSource RunHostPoll = %d, %v; want 0, nil", n, err)
	}
	if _, err := nilStore.InsertHostMetric(ctx, store.HostMetric{
		NodeID:     "offline-node",
		TS:         "2026-12-16T11:59:00Z",
		Online:     false,
		CPUPercent: 4.5,
		RAMPercent: 25.0,
	}); err != nil {
		t.Fatalf("seed offline metric: %v", err)
	}
	hosts, err := nilSvc.LatestHosts(ctx)
	if err != nil || len(hosts) != 1 || hosts[0].NodeID != "offline-node" {
		t.Fatalf("LatestHosts without HostSource/ModuleCaller = %+v, %v", hosts, err)
	}
	history, err := nilSvc.HostMetrics(ctx, "offline-node", 100)
	if err != nil || len(history) != 1 || history[0].CPUPercent != 4.5 {
		t.Fatalf("HostMetrics without HostSource/ModuleCaller = %+v, %v", history, err)
	}

	// Active HostSource: idempotent duplicate timestamps, error resilience, and daily 30-day UTC retention.
	src := &stubHostSource{
		snapshots: []HostSnapshot{
			{
				NodeID:            "fleet-host-a",
				TS:                "2026-12-16T12:00:00Z",
				Online:            true,
				CPUPercent:        18.2,
				RAMPercent:        64.0,
				RAMUsedBytes:      4000,
				RAMTotalBytes:     8000,
				DiskPercent:       41.5,
				DiskUsedBytes:     41500,
				DiskTotalBytes:    100000,
				ServicesTotal:     3,
				ServicesHealthy:   3,
				ContainersTotal:   2,
				ContainersHealthy: 1,
				OSArch:            "linux/amd64",
				Hostname:          "fleet-a",
			},
		},
	}
	svc, st := newHostTestService(t, src, &now)

	// Seed 31-day-old (should be pruned) and exact 30-day cutoff (must be retained).
	expiredTS := stamp(now.Add(-31 * 24 * time.Hour))
	cutoffTS := stamp(now.Add(-30 * 24 * time.Hour))
	for _, ts := range []string{expiredTS, cutoffTS} {
		if _, err := st.InsertHostMetric(ctx, store.HostMetric{
			NodeID:     "fleet-host-a",
			TS:         ts,
			Online:     true,
			CPUPercent: 9.0,
		}); err != nil {
			t.Fatalf("seed historical row %s: %v", ts, err)
		}
	}

	inserted, err := svc.RunHostPoll(ctx)
	if err != nil || inserted != 1 {
		t.Fatalf("first RunHostPoll = %d, %v; want 1, nil", inserted, err)
	}

	// Re-polling the identical heartbeat timestamp inserts 0 rows idempotently.
	inserted, err = svc.RunHostPoll(ctx)
	if err != nil || inserted != 0 {
		t.Fatalf("duplicate RunHostPoll = %d, %v; want 0, nil", inserted, err)
	}

	// Verify 31-day row was pruned while exact 30-day cutoff and fresh row remain.
	metrics, err := svc.HostMetrics(ctx, "fleet-host-a", 10)
	if err != nil || len(metrics) != 2 || metrics[0].TS != "2026-12-16T12:00:00Z" || metrics[1].TS != cutoffTS {
		t.Fatalf("expected fresh + exact cutoff rows, got %+v (%v)", metrics, err)
	}

	// Retention runs at most once per UTC day.
	sameDayOld := stamp(now.Add(-32 * 24 * time.Hour))
	if _, err := st.InsertHostMetric(ctx, store.HostMetric{NodeID: "fleet-host-a", TS: sameDayOld}); err != nil {
		t.Fatalf("seed sameDayOld: %v", err)
	}
	if _, err := svc.RunHostPoll(ctx); err != nil {
		t.Fatalf("same-day RunHostPoll: %v", err)
	}
	metrics, _ = svc.HostMetrics(ctx, "fleet-host-a", 10)
	if len(metrics) != 3 {
		t.Fatalf("expected daily retention skipped on same UTC day, got %d rows", len(metrics))
	}

	// Next UTC day prunes both sameDayOld and the old cutoffTS.
	now = now.Add(24 * time.Hour)
	if _, err := svc.RunHostPoll(ctx); err != nil {
		t.Fatalf("next-day RunHostPoll: %v", err)
	}
	metrics, _ = svc.HostMetrics(ctx, "fleet-host-a", 10)
	if len(metrics) != 1 || metrics[0].TS != "2026-12-16T12:00:00Z" {
		t.Fatalf("expected next-day retention to prune expired rows, got %+v", metrics)
	}

	// Gateway offline error returns cleanly without crashing or writing synthetic rows.
	gwOffline := errors.New("gateway offline")
	src.setSnapshots(nil, gwOffline)
	if n, err := svc.RunHostPoll(ctx); !errors.Is(err, gwOffline) || n != 0 {
		t.Fatalf("offline RunHostPoll = %d, %v; want 0, gwOffline", n, err)
	}
	metrics, _ = svc.HostMetrics(ctx, "fleet-host-a", 10)
	if len(metrics) != 1 {
		t.Fatalf("offline error must not write synthetic rows, got %+v", metrics)
	}
}

func TestHostMetricsInputValidation(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	svc, _ := newHostTestService(t, nil, &now)
	ctx := t.Context()

	badNodeIDs := []string{
		"",
		"   ",
		"-leading-dash",
		".leading-dot",
		"..",
		"node..double",
		"node/slash",
		"node space",
		"node\nctrl",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", // 129 chars
	}
	for _, id := range badNodeIDs {
		if _, err := svc.HostMetrics(ctx, id, 100); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("HostMetrics(%q, 100) err = %v, want ErrInvalidInput", id, err)
		}
	}

	for _, badLimit := range []int{-5, 0, 501, 1000} {
		if _, err := svc.HostMetrics(ctx, "valid-node_01.local", badLimit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("HostMetrics(valid, %d) err = %v, want ErrInvalidInput", badLimit, err)
		}
	}

	// Valid node ID with 0 stored metrics returns empty non-nil slice and nil error.
	got, err := svc.HostMetrics(ctx, "valid-node_01.local", 1)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("HostMetrics valid empty = %#v, %v", got, err)
	}
}

func TestPeriodicHostPollingInStartAndConcurrentStopSafety(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		src := &stubHostSource{
			snapshots: []HostSnapshot{
				{NodeID: "n1", TS: "2026-12-16T12:00:00Z", Online: true, CPUPercent: 10},
			},
		}
		svc, _ := newHostTestService(t, src, &now)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		if err := svc.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		synctest.Wait()
		if src.callCount() != 1 {
			t.Fatalf("expected initial host poll on Start, got %d calls", src.callCount())
		}

		// After 25s (5 ticks of 5s), second 30s host poll has not fired yet.
		time.Sleep(25 * time.Second)
		synctest.Wait()
		if src.callCount() != 1 {
			t.Fatalf("expected 1 call before 30s cadence, got %d", src.callCount())
		}

		// At 30s (6th tick), second host poll fires and persists updated snapshot.
		src.setSnapshots([]HostSnapshot{
			{NodeID: "n1", TS: "2026-12-16T12:00:30Z", Online: true, CPUPercent: 20},
		}, nil)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if src.callCount() != 2 {
			t.Fatalf("expected 2 calls at 30s cadence, got %d", src.callCount())
		}

		items, err := svc.HostMetrics(ctx, "n1", 10)
		if err != nil || len(items) != 2 || items[0].CPUPercent != 20 {
			t.Fatalf("unexpected persisted host metrics after 30s cadence: %+v (%v)", items, err)
		}

		svc.Stop()
	})

	// Concurrent Start/Stop/RunHostPoll stress check.
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	src := &stubHostSource{
		snapshots: []HostSnapshot{
			{NodeID: "race-node", TS: "2026-12-16T12:00:00Z", Online: true, CPUPercent: 12.5},
		},
	}
	svc, _ := newHostTestService(t, src, &now)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = svc.Start(t.Context())
			_, _ = svc.RunHostPoll(t.Context())
			_, _ = svc.LatestHosts(t.Context())
			svc.Stop()
		}()
	}
	wg.Wait()
	svc.Stop()
}
