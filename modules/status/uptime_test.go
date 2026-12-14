package status

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func uptimeFixture() []UptimeDay {
	days := make([]UptimeDay, 30)
	start := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	for i := range days {
		days[i].Date = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	return days
}

func TestSnapshotUptimeValidation(t *testing.T) {
	pointer := func(v float64) *float64 { return &v }
	cases := []struct {
		name   string
		change func(*SnapshotComponentInput)
	}{
		{"short window", func(c *SnapshotComponentInput) { c.Uptime = c.Uptime[:29] }},
		{"invalid date", func(c *SnapshotComponentInput) { c.Uptime[0].Date = "not-a-date" }},
		{"date gap", func(c *SnapshotComponentInput) { c.Uptime[1].Date = "2026-11-17" }},
		{"negative day", func(c *SnapshotComponentInput) { c.Uptime[0].Ratio = pointer(-0.1) }},
		{"large total", func(c *SnapshotComponentInput) { c.Uptime30D = pointer(1.1) }},
		{"nan", func(c *SnapshotComponentInput) { c.Uptime30D = pointer(math.NaN()) }},
		{"infinity", func(c *SnapshotComponentInput) { c.Uptime[0].Ratio = pointer(math.Inf(1)) }},
		{"ratio without days", func(c *SnapshotComponentInput) { c.Uptime = nil; c.Uptime30D = pointer(1) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := SnapshotComponentInput{ID: "one", Name: "One", State: StateOperational, Uptime: uptimeFixture()}
			tc.change(&c)
			req := SnapshotRequest{Page: SnapshotPage{Slug: "main", Title: "Main"}, Components: []SnapshotComponentInput{c}}
			if _, err := BuildSnapshot(req, time.Time{}); err == nil {
				t.Fatal("invalid uptime accepted")
			}
		})
	}
}

func TestSnapshotUptimeSanitizationAndHash(t *testing.T) {
	raw := `{"page":{"slug":"main","title":"Main"},"components":[{"id":"component","name":"Service","state":"operational","source_ref":"monitor-secret","host":"private.invalid"}]}`
	var req SnapshotRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	req.Components[0].Uptime = uptimeFixture()
	ratio := 0.5
	req.Components[0].Uptime[0].Ratio = &ratio
	req.Components[0].Uptime30D = &ratio
	first, err := BuildSnapshot(req, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	second, err := BuildSnapshot(req, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if first.ContentHash != second.ContentHash {
		t.Fatal("generation time changed hash")
	}
	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"source_ref", "monitor-secret", "private.invalid", "host"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("leak: %s", secret)
		}
	}
	if len(first.Components[0].Uptime) != 30 || *first.Components[0].Uptime30D != 0.5 || first.Components[0].Uptime[1].Ratio != nil {
		t.Fatalf("lost uptime: %s", encoded)
	}
	changed := 1.0
	req.Components[0].Uptime[0].Ratio = &changed
	third, err := BuildSnapshot(req, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if first.ContentHash == third.ContentHash {
		t.Fatal("changed bucket did not change hash")
	}
}
