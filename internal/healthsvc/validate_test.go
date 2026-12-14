package healthsvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestValidationBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		change func(*MonitorInput)
	}{
		{"empty name", func(v *MonitorInput) { v.Name = " " }},
		{"long name", func(v *MonitorInput) { v.Name = strings.Repeat("a", 81) }},
		{"control", func(v *MonitorInput) { v.Name = "hello\nworld" }},
		{"invalid UTF8", func(v *MonitorInput) { v.Name = string([]byte{255}) }},
		{"kind", func(v *MonitorInput) { v.Kind = "icmp" }},
		{"target size", func(v *MonitorInput) { v.Target = strings.Repeat("x", 2049) }},
		{"status", func(v *MonitorInput) { v.ExpectedStatus = 600 }},
		{"timeout", func(v *MonitorInput) { v.TimeoutMS = 999 }},
		{"interval", func(v *MonitorInput) { v.IntervalS = 3601 }},
		{"failures", func(v *MonitorInput) { v.FailureThreshold = 11 }},
		{"recovery", func(v *MonitorInput) { v.RecoveryThreshold = 6 }},
		{"days", func(v *MonitorInput) { v.CertWarnDays = []int{0} }},
		{"day count", func(v *MonitorInput) { v.CertWarnDays = make([]int, 33) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := input("monitor-a")
			tc.change(&v)
			if _, err := normalize(v); !errors.Is(err, ErrInvalidInput) {
				t.Fatal(err)
			}
		})
	}
	for _, kind := range []string{"http", "tls", "tcp"} {
		v := input("monitor-a")
		v.Kind = kind
		if kind == "http" {
			v.Target = "https://example.com/health"
		}
		v.CertWarnDays = []int{7, 14, 7}
		m, err := normalize(v)
		if err != nil || len(m.CertWarnDays) != 2 {
			t.Fatal(m, err)
		}
	}
	var in MonitorInput
	if err := DecodeInput(strings.NewReader(strings.Repeat(" ", 1<<20+1)), &in); err == nil {
		t.Fatal("oversize accepted")
	}
}
func TestServiceErrorPaths(t *testing.T) {
	s, st, _, a, _, _ := fixture(t)
	ctx := t.Context()
	for _, cfg := range []Config{{}, {Store: st, Audit: a}, {Store: st, Outbox: s.outbox}} {
		if _, err := New(cfg); err == nil {
			t.Fatal("invalid config")
		}
	}
	other, err := New(Config{Store: st, Audit: a, Outbox: s.outbox})
	if err != nil {
		t.Fatal(err)
	}
	if other.ModuleAvailable(ctx) {
		t.Fatal("nil module available")
	}
	if _, err := other.Refresh(ctx); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "admin", "monitor-a", input("other-id")); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "admin", "monitor-a", MonitorInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "admin", "missing", input("missing")); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.Samples(ctx, "missing", 1); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, "admin", input("monitor-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "admin", "monitor-a", input("monitor-a")); err != nil {
		t.Fatal(err)
	} // frozen clock token
	a.fail = true
	if _, err := s.Create(ctx, "admin", input("audit-fail")); err == nil {
		t.Fatal("audit error lost")
	}
	if _, err := s.Update(ctx, "admin", "monitor-a", input("monitor-a")); err == nil {
		t.Fatal("audit error lost")
	}
	st.Close()
	if _, err := s.Get(ctx, "monitor-a"); err == nil {
		t.Fatal("closed read")
	}
	if _, err := s.List(ctx); err == nil {
		t.Fatal("closed list")
	}
	if err := s.RunDue(ctx); err == nil {
		t.Fatal("closed scheduler")
	}
	if _, err := s.Create(ctx, "admin", input("monitor-new")); err == nil {
		t.Fatal("closed create")
	}
	if _, err := s.Update(ctx, "admin", "monitor-a", input("monitor-a")); err == nil {
		t.Fatal("closed update")
	}
}
func TestUntrustedModuleResults(t *testing.T) {
	s, st, c, _, now, _ := fixture(t)
	in := input("monitor-a")
	if _, err := s.Create(t.Context(), "admin", in); err != nil {
		t.Fatal(err)
	}
	base := ProbeResult{ID: in.ID, State: "up", CheckedAt: stamp(*now)}
	tests := []struct {
		name   string
		change func(*ProbeResult)
	}{
		{"wrong id", func(r *ProbeResult) { r.ID = "unknown" }},
		{"bad state", func(r *ProbeResult) { r.State = "other" }},
		{"negative latency", func(r *ProbeResult) { r.LatencyMS = -1 }},
		{"bad status", func(r *ProbeResult) { r.HTTPStatus = 600 }},
		{"raw error", func(r *ProbeResult) { r.ErrorClass = "secret-host.invalid" }},
		{"bad time", func(r *ProbeResult) { r.CheckedAt = "bad" }},
		{"non TLS expiry", func(r *ProbeResult) { r.NotAfter = stamp(*now) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.change(&r)
			c.result = func(ProbeTarget) ProbeResult { return r }
			if err := s.RunDue(t.Context()); !errors.Is(err, ErrInvalidResult) {
				t.Fatal(err)
			}
		})
	}
	batch := []store.HealthMonitorRecord{{ID: "tls", Kind: "tls"}}
	days := 1
	for _, r := range []ProbeResult{{ID: "tls", State: "up", CheckedAt: stamp(*now), NotAfter: "bad", CertDaysLeft: &days}, {ID: "tls", State: "down", CheckedAt: stamp(*now), NotAfter: stamp(*now), CertDaysLeft: &days}} {
		if validResponse(batch, ProbeResponse{OK: true, Results: []ProbeResult{r}}) {
			t.Fatal("invalid TLS accepted")
		}
	}
	if validResponse(batch, ProbeResponse{}) {
		t.Fatal("missing response accepted")
	}
	c.result = func(ProbeTarget) ProbeResult { return base }
	if err := s.RunDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Force refresh at an identical timestamp must not double-count samples.
	if _, err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	samples, _ := s.Samples(t.Context(), in.ID, 10)
	if len(samples) != 1 {
		t.Fatal(samples)
	}
	c.err = context.DeadlineExceeded
	*now = now.Add(time.Minute)
	s.refreshed = false
	if _, err := s.Refresh(t.Context()); err == nil {
		t.Fatal("refresh failure lost")
	}
	st.Close()
}
