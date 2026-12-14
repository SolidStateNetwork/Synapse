package status

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func baseRequest() SnapshotRequest {
	return SnapshotRequest{
		Page: SnapshotPage{Slug: "public-status", Title: "Public Status"},
		Components: []SnapshotComponentInput{
			{ID: "c-api", Name: "API", SortOrder: 1, State: StateOperational},
			{ID: "c-web", Name: "Web", SortOrder: 2, State: StateDegraded},
			{ID: "c-db", Name: "Database", SortOrder: 1, State: StateOperational},
		},
		Incidents: []SnapshotIncident{
			{ID: "i-1", Title: "Slow pages", Body: "Investigating since 10:30.", Severity: "minor", State: "resolved",
				StartedAt: "2026-01-01T10:30:00Z", ResolvedAt: "2026-01-01T11:00:00Z"},
			{ID: "i-2", Title: "Planned work", Body: "Upgrade to 1.2.3", Severity: "maintenance", State: "open",
				StartedAt: "2026-01-02T08:00:00+02:00"},
		},
	}
}

func postSnapshot(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/snapshot", strings.NewReader(body)))
	return rec
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestStateRankAndOverall(t *testing.T) {
	ranks := map[string]int{
		StateMajorOutage: 5, StatePartialOutage: 4, StateDegraded: 3,
		StateMaintenance: 2, StateUnknown: 1, StateOperational: 0, "bogus": -1, "": -1,
	}
	for state, want := range ranks {
		if got := StateRank(state); got != want {
			t.Fatalf("StateRank(%q) = %d, want %d", state, got, want)
		}
	}
	for _, tc := range []struct {
		name   string
		states []string
		want   string
	}{
		{"empty", nil, StateUnknown},
		{"all unknown", []string{StateUnknown, StateUnknown}, StateUnknown},
		{"unknown and operational", []string{StateUnknown, StateOperational}, StateUnknown},
		{"all operational", []string{StateOperational, StateOperational}, StateOperational},
		{"maintenance vs degraded", []string{StateMaintenance, StateDegraded}, StateDegraded},
		{"maintenance vs operational", []string{StateOperational, StateMaintenance}, StateMaintenance},
		{"major wins", []string{StateDegraded, StateMajorOutage, StatePartialOutage, StateMaintenance}, StateMajorOutage},
		{"partial beats degraded", []string{StateDegraded, StatePartialOutage}, StatePartialOutage},
		{"invalid only", []string{"bogus"}, StateUnknown},
	} {
		if got := OverallState(tc.states); got != tc.want {
			t.Fatalf("%s: OverallState(%v) = %q, want %q", tc.name, tc.states, got, tc.want)
		}
	}
}

func TestBuildSnapshotSortingOverallAndGeneratedAt(t *testing.T) {
	snap, err := BuildSnapshot(baseRequest(), fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	var compIDs, incIDs []string
	for _, c := range snap.Components {
		compIDs = append(compIDs, c.ID)
	}
	for _, i := range snap.Incidents {
		incIDs = append(incIDs, i.ID)
	}
	if got := strings.Join(compIDs, ","); got != "c-api,c-db,c-web" {
		t.Fatalf("component order = %s", got)
	}
	// i-2 started 2026-01-02T06:00Z which is after i-1 (2026-01-01T10:30Z).
	if got := strings.Join(incIDs, ","); got != "i-2,i-1" {
		t.Fatalf("incident order = %s", got)
	}
	if snap.Overall != StateDegraded || snap.GeneratedAt != "2026-01-02T03:04:05Z" || len(snap.ContentHash) != 64 {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}

	// Ties: same sort_order and name fall back to id; same started_at falls back to id.
	req := baseRequest()
	req.Components = []SnapshotComponentInput{
		{ID: "z", Name: "Same", SortOrder: 0, State: StateOperational},
		{ID: "a", Name: "Same", SortOrder: 0, State: StateOperational},
		{ID: "m", Name: "Alpha", SortOrder: 0, State: StateOperational},
		{ID: "first", Name: "Zeta", SortOrder: -1, State: StateOperational},
	}
	req.Incidents = []SnapshotIncident{
		{ID: "b", Title: "T", Severity: "major", State: "open", StartedAt: "not-a-time"},
		{ID: "a", Title: "T", Severity: "major", State: "open", StartedAt: "not-a-time"},
	}
	req.GeneratedAt = "2025-12-31T23:59:59Z"
	snap, err = BuildSnapshot(req, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Components) != 4 || snap.Components[0].ID != "first" ||
		snap.Components[1].ID != "m" || snap.Components[2].ID != "a" || snap.Components[3].ID != "z" {
		t.Fatalf("tie-break order wrong: %+v", snap.Components)
	}
	if snap.Incidents[0].ID != "a" || snap.GeneratedAt != "2025-12-31T23:59:59Z" || snap.Overall != StateOperational {
		t.Fatalf("unexpected tie snapshot: %+v", snap)
	}

	// No components at all → unknown and JSON arrays (not null).
	snap, err = BuildSnapshot(SnapshotRequest{Page: SnapshotPage{Slug: "p1", Title: "P"}}, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, snap); snap.Overall != StateUnknown || !strings.Contains(got, `"components":[],"incidents":[]`) {
		t.Fatalf("empty snapshot = %s", got)
	}
}

func TestContentHashDeterminism(t *testing.T) {
	base, err := BuildSnapshot(baseRequest(), fixedNow)
	if err != nil {
		t.Fatal(err)
	}

	shuffled := baseRequest()
	c := shuffled.Components
	c[0], c[1], c[2] = c[2], c[0], c[1]
	shuffled.Incidents[0], shuffled.Incidents[1] = shuffled.Incidents[1], shuffled.Incidents[0]
	got, err := BuildSnapshot(shuffled, fixedNow.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.ContentHash != base.ContentHash || got.GeneratedAt == base.GeneratedAt {
		t.Fatalf("shuffled hash %s != %s (or generated_at unchanged)", got.ContentHash, base.ContentHash)
	}

	explicit := baseRequest()
	explicit.GeneratedAt = "2030-01-01T00:00:00Z"
	if got, _ := BuildSnapshot(explicit, fixedNow); got.ContentHash != base.ContentHash {
		t.Fatal("generated_at must not affect content_hash")
	}

	changed := baseRequest()
	changed.Components[1].State = StateMajorOutage
	if got, _ := BuildSnapshot(changed, fixedNow); got.ContentHash == base.ContentHash {
		t.Fatal("state change must change content_hash")
	}

	changedIncident := baseRequest()
	changedIncident.Incidents[0].State = "open"
	if got, _ := BuildSnapshot(changedIncident, fixedNow); got.ContentHash == base.ContentHash {
		t.Fatal("incident change must change content_hash")
	}
}

func TestContainsForbiddenReference(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"https://status.example.com", true},
		{"see ftp://files.invalid/x", true},
		{"scheme://", true},
		{"Server 192.0.2.9 is down", true},
		{"192.0.2.9", true},
		{"(198.51.100.7).", true},
		{"node203.0.113.4", true},
		{"203.0.113.4:8443", true},
		{"2001:db8::1", true},
		{"::1", true},
		{"::", true},
		{"[2001:db8::1]", true},
		{"[2001:db8::1]:443", true},
		{"addr=2001:db8:0:0:0:0:0:1,", true},
		{"2001:db8::1%eth0", true},
		{"::ffff:192.0.2.1", true},
		{"gateway 2001:db8::1: unreachable", true},
		{"Investigating since 10:30", false},
		{"Window 10:30-11:45:00", false},
		{"Upgrade to 1.2.3", false},
		{"Version 1.2", false},
		{"192.0.2.999", false},
		{"1..2.3.4", false},
		{"Plain words only", false},
		{"a:b", false},
		{"cafe:beef", false},
		{"Ratio 3:2 and 4:3", false},
		{"Deadbeef", false},
		{"", false},
		{"Ellipsis... done.", false},
		{"Café: naïve résumé", false},
	} {
		if got := ContainsForbiddenReference(tc.in); got != tc.want {
			t.Fatalf("ContainsForbiddenReference(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestSnapshotHandlerDropsUnknownFieldsAndLeaksNothing(t *testing.T) {
	h := New(Config{Now: func() time.Time { return fixedNow }}).Handler()
	body := `{
		"page":{"slug":"public-status","title":"Public Status","source_ref":"secret-host.invalid","url":"https://secret-host.invalid/x"},
		"components":[{"id":"c1","name":"API","sort_order":1,"state":"operational",
			"source_ref":"192.0.2.9","source_kind":"http","url":"https://secret-host.invalid/x"}],
		"incidents":[{"id":"i1","title":"Latency","body":"Resolved.","severity":"minor","state":"resolved",
			"started_at":"2026-01-01T00:00:00Z","resolved_at":"2026-01-01T01:00:00Z","source_ref":"secret-host.invalid"}],
		"source_ref":"secret-host.invalid","url":"https://secret-host.invalid/x","target":"192.0.2.9"
	}`
	rec := postSnapshot(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	for _, forbidden := range []string{"secret-host", "192.0.2.9", "source_ref", "source_kind", "://", "url", "sort_order"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("snapshot output leaks %q: %s", forbidden, out)
		}
	}
	var resp SnapshotResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Snapshot.Slug != "public-status" || resp.Snapshot.Overall != StateOperational ||
		resp.Snapshot.GeneratedAt != "2026-01-02T03:04:05Z" || len(resp.Snapshot.Incidents) != 1 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var generic struct {
		Snapshot map[string]json.RawMessage `json:"snapshot"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &generic); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0)
	for k := range generic.Snapshot {
		keys = append(keys, k)
	}
	if len(keys) != 7 {
		t.Fatalf("snapshot must have exactly 7 keys, got %v", keys)
	}
}

func TestSnapshotValidationRejects(t *testing.T) {
	h := New(Config{}).Handler()
	mutate := func(fn func(*SnapshotRequest)) string {
		req := baseRequest()
		fn(&req)
		return mustJSON(t, req)
	}
	manyComponents := func(r *SnapshotRequest) {
		r.Components = nil
		for i := 0; i <= MaxComponents; i++ {
			r.Components = append(r.Components, SnapshotComponentInput{ID: fmt.Sprintf("c%d", i), Name: "N", State: StateUnknown})
		}
	}
	manyIncidents := func(r *SnapshotRequest) {
		r.Incidents = nil
		for i := 0; i <= MaxIncidents; i++ {
			r.Incidents = append(r.Incidents, SnapshotIncident{ID: fmt.Sprintf("i%d", i), Title: "T", Severity: "minor", State: "open"})
		}
	}
	cases := map[string]string{
		"invalid json":         `{"page":`,
		"not an object":        `[1,2]`,
		"slug uppercase":       mutate(func(r *SnapshotRequest) { r.Page.Slug = "Public" }),
		"slug too short":       mutate(func(r *SnapshotRequest) { r.Page.Slug = "a" }),
		"slug leading dash":    mutate(func(r *SnapshotRequest) { r.Page.Slug = "-abc" }),
		"slug too long":        mutate(func(r *SnapshotRequest) { r.Page.Slug = strings.Repeat("a", 49) }),
		"title empty":          mutate(func(r *SnapshotRequest) { r.Page.Title = "  " }),
		"title 81 runes":       mutate(func(r *SnapshotRequest) { r.Page.Title = strings.Repeat("ä", 81) }),
		"title url":            mutate(func(r *SnapshotRequest) { r.Page.Title = "https://example.com" }),
		"too many components":  mutate(manyComponents),
		"too many incidents":   mutate(manyIncidents),
		"generated_at long":    mutate(func(r *SnapshotRequest) { r.GeneratedAt = strings.Repeat("1", 65) }),
		"component id empty":   mutate(func(r *SnapshotRequest) { r.Components[0].ID = "" }),
		"component id long":    mutate(func(r *SnapshotRequest) { r.Components[0].ID = strings.Repeat("x", 65) }),
		"component id dup":     mutate(func(r *SnapshotRequest) { r.Components[1].ID = r.Components[0].ID }),
		"component name empty": mutate(func(r *SnapshotRequest) { r.Components[0].Name = "" }),
		"component name 81":    mutate(func(r *SnapshotRequest) { r.Components[0].Name = strings.Repeat("n", 81) }),
		"component name ip":    mutate(func(r *SnapshotRequest) { r.Components[0].Name = "Edge 2001:db8::1" }),
		"component bad state":  mutate(func(r *SnapshotRequest) { r.Components[0].State = "down" }),
		"incident id empty":    mutate(func(r *SnapshotRequest) { r.Incidents[0].ID = " " }),
		"incident id long":     mutate(func(r *SnapshotRequest) { r.Incidents[0].ID = strings.Repeat("x", 65) }),
		"incident id dup":      mutate(func(r *SnapshotRequest) { r.Incidents[1].ID = r.Incidents[0].ID }),
		"incident title empty": mutate(func(r *SnapshotRequest) { r.Incidents[0].Title = "" }),
		"incident title 81":    mutate(func(r *SnapshotRequest) { r.Incidents[0].Title = strings.Repeat("t", 81) }),
		"incident title ip":    mutate(func(r *SnapshotRequest) { r.Incidents[0].Title = "Host 192.0.2.9" }),
		"incident body 2001":   mutate(func(r *SnapshotRequest) { r.Incidents[0].Body = strings.Repeat("b", 2001) }),
		"incident body url":    mutate(func(r *SnapshotRequest) { r.Incidents[0].Body = "See https://secret-host.invalid/x" }),
		"incident severity":    mutate(func(r *SnapshotRequest) { r.Incidents[0].Severity = "critical" }),
		"incident state":       mutate(func(r *SnapshotRequest) { r.Incidents[0].State = "closed" }),
		"incident started_at":  mutate(func(r *SnapshotRequest) { r.Incidents[0].StartedAt = strings.Repeat("2", 65) }),
		"incident resolved_at": mutate(func(r *SnapshotRequest) { r.Incidents[0].ResolvedAt = strings.Repeat("2", 65) }),
	}
	for name, body := range cases {
		rec := postSnapshot(t, h, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d: %s", name, rec.Code, rec.Body.String())
		}
		assertErrorEnvelope(t, rec)
		for _, leak := range []string{"secret-host", "192.0.2.9", "2001:db8", "://"} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Fatalf("%s: error message echoes offending value: %s", name, rec.Body.String())
			}
		}
	}

	// Boundary values are accepted: 80-rune title, 2000-rune body, 200 components, 100 incidents, 48-char slug.
	ok := mutate(func(r *SnapshotRequest) {
		r.Page.Slug = strings.Repeat("a", 48)
		r.Page.Title = strings.Repeat("ä", 80)
		r.Incidents[0].Body = strings.Repeat("b", 2000)
	})
	if rec := postSnapshot(t, h, ok); rec.Code != http.StatusOK {
		t.Fatalf("boundary request expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	full := mutate(func(r *SnapshotRequest) {
		manyComponents(r)
		r.Components = r.Components[:MaxComponents]
		manyIncidents(r)
		r.Incidents = r.Incidents[:MaxIncidents]
	})
	if rec := postSnapshot(t, h, full); rec.Code != http.StatusOK {
		t.Fatalf("max-size request expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSnapshotBodyLimit(t *testing.T) {
	h := New(Config{}).Handler()
	huge := `{"page":{"slug":"public","title":"` + strings.Repeat("x", 1<<20) + `"}}`
	rec := postSnapshot(t, h, huge)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for body > 1 MiB, got %d", rec.Code)
	}
	assertErrorEnvelope(t, rec)
}
