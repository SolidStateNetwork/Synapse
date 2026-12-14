package healthsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

func TestThresholdsEventsAndRollback(t *testing.T) {
	s, st, c, _, now, out := fixture(t)
	ctx := t.Context()
	in := input("monitor-a")
	in.FailureThreshold = 2
	in.RecoveryThreshold = 2
	if _, err := s.Create(ctx, "admin", in); err != nil {
		t.Fatal(err)
	}
	state := "down"
	c.result = func(target ProbeTarget) ProbeResult {
		return ProbeResult{ID: target.ID, State: state, ErrorClass: map[bool]string{true: "connect"}[state == "down"], CheckedAt: stamp(*now), LatencyMS: 2}
	}
	tick := func() {
		t.Helper()
		if err := s.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	tick()
	m, _ := s.Get(ctx, in.ID)
	if m.State == "down" || m.Observation.ConsecutiveFailures != 1 {
		t.Fatal(m)
	}
	out.fail = true
	if err := s.RunDue(ctx); err == nil {
		t.Fatal("outbox failure accepted")
	}
	m, _ = s.Get(ctx, in.ID)
	if m.Observation.ConsecutiveFailures != 1 {
		t.Fatal("partial commit", m)
	}
	out.fail = false
	tick()
	m, _ = s.Get(ctx, in.ID)
	if m.State != "down" {
		t.Fatal(m)
	}
	incidents, err := s.Incidents(ctx)
	if err != nil || len(incidents) != 1 || incidents[0].ResolvedAt != "" {
		t.Fatal(incidents, err)
	}
	tick()
	state = "up"
	tick()
	m, _ = s.Get(ctx, in.ID)
	if m.State != "down" || m.Observation.ConsecutiveSuccesses != 1 {
		t.Fatal(m)
	}
	tick()
	m, _ = s.Get(ctx, in.ID)
	if m.State != "up" || m.Availability24H == nil || *m.Availability24H != 0.4 {
		t.Fatal(m)
	}
	incidents, _ = s.Incidents(ctx)
	if incidents[0].ResolvedAt == "" {
		t.Fatal(incidents)
	}
	rows, err := st.ReaderDB().Query(`SELECT topic,idempotency_key,payload_json FROM events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	topics := []string{}
	for rows.Next() {
		var topic, key, raw string
		if err := rows.Scan(&topic, &key, &raw); err != nil {
			t.Fatal(err)
		}
		topics = append(topics, topic)
		var p TransitionPayload
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		if p.MonitorID != in.ID || p.Name != "Service" || p.CheckedAt == "" || key == "" {
			t.Fatal(p, key)
		}
	}
	if fmt.Sprint(topics) != "[health.check.down health.check.recovered]" {
		t.Fatal(topics)
	}
}
func TestDueBatchBudgetUnavailableAndRetention(t *testing.T) {
	s, st, c, _, now, _ := fixture(t)
	ctx := t.Context()
	for i := range 51 {
		v := input(fmt.Sprintf("monitor-%03d", i))
		v.TimeoutMS = 10000
		if _, err := s.Create(ctx, "admin", v); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(c.batch) != "[50 1]" || c.budget != 12*time.Second {
		t.Fatal(c.batch, c.budget)
	}
	if err := s.RunDue(ctx); err != nil || c.calls != 2 {
		t.Fatal(c.calls, err)
	}
	c.state = "open"
	*now = now.Add(time.Minute)
	if err := s.RunDue(ctx); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatal(err)
	}
	m, _ := s.Get(ctx, "monitor-000")
	if m.State != "unknown" || m.Observation.State != "up" || c.calls != 2 {
		t.Fatal(m, c.calls)
	}
	c.state = "closed"
	c.err = errors.New("breaker")
	if err := s.RunDue(ctx); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatal(err)
	}
	m, _ = s.Get(ctx, "monitor-000")
	if m.Observation.ConsecutiveFailures != 0 {
		t.Fatal(m)
	}
	c.err = nil
	// Expired samples are deleted once per UTC day, retaining exact cutoff.
	old := stamp(now.Add(-31 * 24 * time.Hour))
	cutoff := stamp(now.Add(-30 * 24 * time.Hour))
	for _, ts := range []string{old, cutoff} {
		if _, err := st.WriterDB().Exec(`INSERT INTO health_probe_samples(monitor_id,ts,state) VALUES('monitor-000',?,'up')`, ts); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RunDue(ctx); err != nil {
		t.Fatal(err)
	} // already maintained today
	var count int
	st.ReaderDB().QueryRow(`SELECT count(*) FROM health_probe_samples WHERE ts=?`, old).Scan(&count)
	if count != 1 {
		t.Fatal("retention ran twice")
	}
	*now = now.Add(24 * time.Hour)
	if err := s.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	st.ReaderDB().QueryRow(`SELECT count(*) FROM health_probe_samples WHERE ts IN (?,?)`, old, cutoff).Scan(&count)
	if count != 0 {
		t.Fatal(count)
	}
}
func TestCertificateThresholdDedupRealNotAfter(t *testing.T) {
	s, st, c, _, now, out := fixture(t)
	in := input("tls-monitor")
	in.Kind = "tls"
	if _, err := s.Create(t.Context(), "admin", in); err != nil {
		t.Fatal(err)
	}
	expiry := now.Add(72*time.Hour + time.Hour)
	days := 3
	c.result = func(target ProbeTarget) ProbeResult {
		return ProbeResult{ID: target.ID, State: "degraded", CheckedAt: stamp(*now), CertDaysLeft: &days, NotAfter: stamp(expiry)}
	}
	out.fail = true
	if err := s.RunDue(t.Context()); err == nil {
		t.Fatal("missing rollback")
	}
	out.fail = false
	for range 2 {
		if err := s.RunDue(t.Context()); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	var n int
	st.ReaderDB().QueryRow(`SELECT count(*) FROM events WHERE topic='health.cert.expiring'`).Scan(&n)
	if n != 2 {
		t.Fatalf("thresholds %d", n)
	}
	var raw string
	st.ReaderDB().QueryRow(`SELECT payload_json FROM events WHERE topic='health.cert.expiring' LIMIT 1`).Scan(&raw)
	var p CertificatePayload
	json.Unmarshal([]byte(raw), &p)
	if p.NotAfter != stamp(expiry) || p.DaysLeft != 3 {
		t.Fatal(p)
	}
	expiry = expiry.Add(time.Second)
	*now = now.Add(time.Minute)
	if err := s.RunDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	st.ReaderDB().QueryRow(`SELECT count(*) FROM events WHERE topic='health.cert.expiring'`).Scan(&n)
	if n != 4 {
		t.Fatal(n)
	}
}
func TestSchedulerLifecycleAndRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, c, _, _, _ := fixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		s.Stop()
		s.Stop()
		if _, err := s.Create(ctx, "admin", input("monitor-a")); err != nil {
			t.Fatal(err)
		}
		r, err := s.Refresh(ctx)
		if err != nil || r.Coalesced || r.Probed != 1 {
			t.Fatal(r, err)
		}
		r, err = s.Refresh(ctx)
		if err != nil || !r.Coalesced || c.calls != 1 {
			t.Fatal(r, err, c.calls)
		}
		cancel()
		if err := s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s.Stop()
	})
}
