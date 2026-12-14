package store

import (
	"context"
	"testing"
	"time"
)

func TestHealthDailyAvailability(t *testing.T) {
	s := openTestStore(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("offset", 7200))
	days, ratio, err := s.HealthDailyAvailability(context.Background(), "missing", now)
	if err != nil || len(days) != 30 || ratio != nil {
		t.Fatalf("empty: %v %v %v", days, ratio, err)
	}
	if days[0].Date != "2026-11-15" || days[29].Date != "2026-12-14" {
		t.Fatalf("UTC window: %+v", days)
	}
	for _, d := range days {
		if d.Ratio != nil {
			t.Fatal("missing data must remain null")
		}
	}
	if err := s.InsertHealthMonitor(t.Context(), healthMonitorFixture("monitor-a")); err != nil {
		t.Fatal(err)
	}
	samples := []struct{ ts, state string }{
		{"2026-11-14T23:59:59Z", "up"},
		{"2026-11-15T00:00:00Z", "down"},
		{"2026-12-13T23:30:00-01:00", "up"},
		{"2026-12-14T01:00:00Z", "degraded"},
		{"2026-12-14T10:00:00Z", "down"},
		{"2026-12-14T10:00:01Z", "up"},
	}
	for _, v := range samples {
		if _, err := s.WriterDB().Exec(`INSERT INTO health_probe_samples(monitor_id,ts,state,latency_ms,http_status,error_class) VALUES('monitor-a',?,?,0,0,'')`, v.ts, v.state); err != nil {
			t.Fatal(err)
		}
	}
	days, ratio, err = s.HealthDailyAvailability(t.Context(), "monitor-a", now)
	if err != nil || ratio == nil || *ratio != 0.5 || days[0].Ratio == nil || *days[0].Ratio != 0 || days[29].Ratio == nil || *days[29].Ratio != 2.0/3.0 {
		t.Fatalf("buckets: %+v ratio %v err %v", days, ratio, err)
	}
	if days[28].Ratio != nil {
		t.Fatal("offset sample assigned to wrong UTC day")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.HealthDailyAvailability(t.Context(), "monitor-a", now); err == nil {
		t.Fatal("closed database succeeded")
	}
}
