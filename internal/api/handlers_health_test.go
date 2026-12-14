package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
)

func TestHealthExportWindowAndTransitions(t *testing.T) {
	h := newAPITestHarness(t)
	ac, _, _, _ := bootstrapAdminAndOperator(t, h)
	ob, _ := events.New(h.store, events.Config{})
	svc, _ := healthsvc.New(healthsvc.Config{Store: h.store, Audit: h.audit, Outbox: ob})
	h.server.deps.Health = svc
	_, err := svc.Create(context.Background(), "test", healthsvc.MonitorInput{ID: "export-1", Name: "Export", Kind: "tcp", Target: "sentinel.invalid:443", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, state := range []string{"up", "up", "down", "degraded", "up"} {
		ts := time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC).Format(time.RFC3339)
		if _, err := h.store.WriterDB().Exec(`INSERT INTO health_probe_samples(monitor_id,ts,state,latency_ms,http_status,error_class) VALUES(?,?,?,0,0,'')`, "export-1", ts, state); err != nil {
			t.Fatal(err)
		}
	}
	for _, format := range []string{"json", "csv"} {
		r := h.doJSON(t, "GET", "/api/v2/health/export?from=2026-01-01T01:00:00Z&to=2026-01-01T04:00:00Z&format="+format, nil, ac, nil)
		if r.Code != 200 || strings.Contains(r.Body.String(), "sentinel.invalid") {
			t.Fatalf("%d %s", r.Code, r.Body.String())
		}
		if format == "json" {
			var out struct {
				Availability []healthExportAvailability
				Transitions  []healthExportTransition
			}
			if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Transitions) != 2 || len(out.Availability) != 1 || out.Availability[0].Samples != 3 || *out.Availability[0].Ratio != 2.0/3 {
				t.Fatalf("%+v", out)
			}
		} else if !strings.Contains(r.Body.String(), "0.666667") {
			t.Fatal(r.Body.String())
		}
	}
	// Endpoint and SQL failures are safe and keep the shadow envelope.
	h.server.deps.Health = nil
	if r := h.doJSON(t, "GET", "/api/v2/health/monitors", nil, ac, nil); r.Code != 503 {
		t.Fatal(r.Code)
	}
}

func TestHealthExportDatabaseFailure(t *testing.T) {
	h := newAPITestHarness(t)
	ac, _, _, _ := bootstrapAdminAndOperator(t, h)
	ob, _ := events.New(h.store, events.Config{})
	svc, _ := healthsvc.New(healthsvc.Config{Store: h.store, Audit: h.audit, Outbox: ob})
	h.server.deps.Health = svc
	sess, err := h.auth.AuthenticateSession(context.Background(), ac.Value)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v2/health/export?from=2026-01-01T00:00:00Z&to=2027-01-01T00:00:00Z", nil)
	req.AddCookie(ac)
	s := h.server
	s.serveHealth(r, req, sess, "export", []string{"export"})
	if r.Code != 500 || !strings.Contains(r.Body.String(), "health request failed") || strings.Contains(r.Body.String(), "SQL") {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
}

type healthTestCaller struct{ fakeModuleRuntime }

func (f *healthTestCaller) CallJSONWithTimeout(_ context.Context, _ string, _ string, _ string, body, dst any, _ time.Duration) error {
	req := body.(healthsvc.ProbeRequest)
	response := dst.(*healthsvc.ProbeResponse)
	response.OK = true
	response.Results = []healthsvc.ProbeResult{}
	for _, tg := range req.Targets {
		response.Results = append(response.Results, healthsvc.ProbeResult{ID: tg.ID, State: "up", CheckedAt: "2026-12-14T12:00:00Z"})
	}
	return nil
}
func TestHealthAPIRefreshAndLimits(t *testing.T) {
	h := newAPITestHarness(t)
	ac, csrf, oc, opcsrf := bootstrapAdminAndOperator(t, h)
	ob, _ := events.New(h.store, events.Config{})
	caller := &healthTestCaller{fakeModuleRuntime: fakeModuleRuntime{available: true}}
	svc, _ := healthsvc.New(healthsvc.Config{Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller, Clock: func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }})
	h.server.deps.Health = svc
	_, err := svc.Create(context.Background(), "test", healthsvc.MonitorInput{ID: "refresh-1", Name: "Refresh", Kind: "tcp", Target: "sentinel.invalid:443", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{auth.CSRFHeaderName: opcsrf}
	for i := 0; i < 2; i++ {
		r := h.doJSON(t, "POST", "/api/v2/health/refresh", nil, oc, headers)
		if r.Code != 200 || (i == 0 && !strings.Contains(r.Body.String(), `"probed":1`)) || (i == 1 && !strings.Contains(r.Body.String(), `"coalesced":true`)) {
			t.Fatalf("%d %s", r.Code, r.Body.String())
		}
	}
	if r := h.doJSON(t, "POST", "/api/v2/health/refresh", nil, ac, nil); r.Code != 403 {
		t.Fatal(r.Code)
	}
	// Fixed export limit must fail, not silently truncate.
	_, err = h.store.WriterDB().Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<10001) INSERT INTO health_probe_samples(monitor_id,ts,state,latency_ms,http_status,error_class) SELECT 'refresh-1',strftime('%Y-%m-%dT%H:%M:%SZ','2026-01-01','+'||x||' seconds'),CASE WHEN x%2=0 THEN 'up' ELSE 'down' END,0,0,'' FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	r := h.doJSON(t, "GET", "/api/v2/health/export?from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z", nil, ac, nil)
	if r.Code != 413 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	for _, path := range []string{"monitors/refresh-1/samples?limit=0", "monitors/refresh-1/samples?limit=-1"} {
		if r := h.doJSON(t, "GET", "/api/v2/health/"+path, nil, ac, nil); r.Code != 400 {
			t.Fatal(r.Code)
		}
	}
	_ = csrf
}

func TestHealthAPIIntegration(t *testing.T) {
	h := newAPITestHarness(t)
	ac, csrf, oc, opcsrf := bootstrapAdminAndOperator(t, h)
	ah := map[string]string{auth.CSRFHeaderName: csrf}
	oh := map[string]string{auth.CSRFHeaderName: opcsrf}
	ob, _ := events.New(h.store, events.Config{})
	svc, err := healthsvc.New(healthsvc.Config{Store: h.store, Audit: h.audit, Outbox: ob})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Health = svc
	base := "/api/v2/health"
	paths := []string{"/monitors", "/monitors/check-1", "/monitors/check-1/samples", "/incidents", "/export?from=2026-01-01T00:00:00Z&to=2027-01-01T00:00:00Z", "/refresh", "/unknown"}
	for _, p := range paths {
		if r := h.doJSON(t, "GET", base+p, nil, nil, nil); r.Code != 401 {
			t.Fatalf("unauth %s: %d", p, r.Code)
		}
	}
	input := map[string]any{"id": "check-1", "name": "Check", "kind": "tcp", "target": "sentinel.invalid:443", "enabled": true}
	for _, tc := range []struct {
		method, path string
		body         any
		cookie       *http.Cookie
		headers      map[string]string
		want         int
	}{
		{"POST", "/monitors", input, ac, nil, 403}, {"POST", "/monitors", input, oc, oh, 403},
		{"POST", "/monitors", input, ac, ah, 201}, {"POST", "/monitors", input, ac, ah, 409},
		{"PATCH", "/monitors/check-1", map[string]any{"name": "Renamed"}, ac, ah, 200},
		{"PATCH", "/monitors/check-1", map[string]any{"id": "other"}, ac, ah, 400},
		{"PATCH", "/monitors/check-1", map[string]any{"kind": "http"}, ac, ah, 400},
		{"PATCH", "/monitors/check-1", map[string]any{"extra": true}, ac, ah, 400},
		{"POST", "/monitors", "null", ac, ah, 400}, {"POST", "/monitors", "{} {}", ac, ah, 400},
		{"GET", "/monitors", nil, oc, nil, 200}, {"GET", "/monitors/check-1", nil, oc, nil, 200},
		{"GET", "/monitors/check-1/samples?limit=500", nil, oc, nil, 200},
		{"GET", "/monitors/check-1/samples?limit=501", nil, oc, nil, 400},
		{"GET", "/monitors/check-1/samples?limit=bad", nil, oc, nil, 400},
		{"GET", "/incidents", nil, oc, nil, 200}, {"POST", "/refresh", nil, oc, oh, 503},
		{"GET", "/refresh", nil, ac, nil, 405}, {"PUT", "/monitors", nil, ac, ah, 405},
		{"GET", "/unknown", nil, ac, nil, 404}, {"GET", "/monitors/missing", nil, ac, nil, 404},
		{"GET", "/export?from=bad&to=bad", nil, ac, nil, 400},
		{"GET", "/export?from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z", nil, ac, nil, 400},
		{"GET", "/export?from=2026-01-01T00:00:00Z&to=2027-01-01T00:00:00Z&format=xml", nil, ac, nil, 400},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			r := h.doJSON(t, tc.method, base+tc.path, tc.body, tc.cookie, tc.headers)
			if r.Code != tc.want {
				t.Fatalf("want %d got %d: %s", tc.want, r.Code, r.Body.String())
			}
			if !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
				t.Fatalf("missing shadow: %s", r.Body.String())
			}
			if strings.Contains(r.Body.String(), "sentinel.invalid") {
				t.Fatal("target leaked")
			}
		})
	}
	for _, format := range []string{"json", "csv"} {
		r := h.doJSON(t, "GET", base+"/export?from=2026-01-01T00:00:00Z&to=2027-01-01T00:00:00Z&format="+format, nil, oc, nil)
		if r.Code != 200 || strings.Contains(r.Body.String(), "sentinel.invalid") || !strings.Contains(r.Body.String(), "check-1") {
			t.Fatalf("export: %d %s", r.Code, r.Body.String())
		}
	}
	r := h.doJSON(t, "GET", base+"/monitors/check-1", nil, ac, nil)
	if !strings.Contains(r.Body.String(), "Renamed") || !strings.Contains(r.Body.String(), `"kind":"tcp"`) {
		t.Fatal(r.Body.String())
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		if r := h.doJSON(t, method, base+"/monitors/check-1", map[string]any{}, oc, oh); r.Code != 403 {
			t.Fatal(r.Code)
		}
	}
	if r := h.doJSON(t, "DELETE", base+"/monitors/check-1", nil, ac, ah); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
}
