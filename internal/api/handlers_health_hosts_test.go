package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestHealthHostsReadOnlyShadowAPIAuthRolesLimitsAndErrors(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	ob, err := events.New(h.store, events.Config{})
	if err != nil {
		t.Fatalf("open outbox: %v", err)
	}
	caller := &healthTestCaller{fakeModuleRuntime: fakeModuleRuntime{available: true}}
	svc, err := healthsvc.New(healthsvc.Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       ob,
		ModuleCaller: caller,
	})
	if err != nil {
		t.Fatalf("new healthsvc: %v", err)
	}
	h.server.deps.Health = svc

	// 1. Unauthenticated requests receive 401 with shadow mode marker.
	for _, p := range []string{"/api/v2/health/hosts", "/api/v2/health/hosts/node-a/metrics"} {
		res := h.doJSON(t, http.MethodGet, p, nil, nil, nil)
		if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("unauthenticated GET %s = %d %s, want 401 shadow", p, res.Code, res.Body.String())
		}
	}

	// 2. Empty state returns [] (never null) for both admin and operator, with module_available.
	for _, cookie := range []*http.Cookie{adminCookie, opCookie} {
		res := h.doJSON(t, http.MethodGet, "/api/v2/health/hosts", nil, cookie, nil)
		if res.Code != http.StatusOK {
			t.Fatalf("empty GET /hosts = %d %s", res.Code, res.Body.String())
		}
		raw := res.Body.String()
		if !strings.Contains(raw, `"hosts":[]`) || !strings.Contains(raw, `"mode":"shadow"`) || !strings.Contains(raw, `"module_available":true`) {
			t.Fatalf("expected non-null empty hosts array + shadow + module_available=true, got %s", raw)
		}

		mRes := h.doJSON(t, http.MethodGet, "/api/v2/health/hosts/node-empty/metrics", nil, cookie, nil)
		if mRes.Code != http.StatusOK || !strings.Contains(mRes.Body.String(), `"metrics":[]`) || !strings.Contains(mRes.Body.String(), `"node_id":"node-empty"`) || !strings.Contains(mRes.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("empty GET /hosts/node-empty/metrics = %d %s", mRes.Code, mRes.Body.String())
		}
	}

	// 3. Seed 105 rows for node-a and 1 row for node-b to verify deterministic ordering and default limit=100.
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for i := range 105 {
		ts := base.Add(time.Duration(i) * 30 * time.Second).Format(time.RFC3339)
		if _, err := h.store.InsertHostMetric(context.Background(), store.HostMetric{
			NodeID:            "node-a",
			TS:                ts,
			Online:            true,
			CPUPercent:        float64(i % 100),
			RAMPercent:        45.5,
			RAMUsedBytes:      2048,
			RAMTotalBytes:     4096,
			DiskPercent:       30.0,
			DiskUsedBytes:     3000,
			DiskTotalBytes:    10000,
			ServicesTotal:     3,
			ServicesHealthy:   3,
			ContainersTotal:   2,
			ContainersHealthy: 2,
			OSArch:            "linux/amd64",
			Hostname:          "fleet-a",
		}); err != nil {
			t.Fatalf("insert metric %d: %v", i, err)
		}
	}
	if _, err := h.store.InsertHostMetric(context.Background(), store.HostMetric{
		NodeID:     "node-b",
		TS:         base.Format(time.RFC3339),
		Online:     false,
		CPUPercent: 5.0,
		RAMPercent: 15.0,
		OSArch:     "linux/arm64",
		Hostname:   "fleet-b",
	}); err != nil {
		t.Fatalf("insert node-b metric: %v", err)
	}

	// Module offline still serves 200 from SQLite with module_available: false.
	caller.available = false
	for _, cookie := range []*http.Cookie{adminCookie, opCookie} {
		res := h.doJSON(t, http.MethodGet, "/api/v2/health/hosts", nil, cookie, nil)
		if res.Code != http.StatusOK {
			t.Fatalf("GET /hosts = %d %s", res.Code, res.Body.String())
		}
		var payload struct {
			OK              bool                   `json:"ok"`
			Mode            string                 `json:"mode"`
			ModuleAvailable bool                   `json:"module_available"`
			Hosts           []healthsvc.HostMetric `json:"hosts"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode /hosts: %v", err)
		}
		if !payload.OK || payload.Mode != "shadow" || payload.ModuleAvailable || len(payload.Hosts) != 2 {
			t.Fatalf("unexpected /hosts payload: %+v", payload)
		}
		if payload.Hosts[0].NodeID != "node-a" || payload.Hosts[1].NodeID != "node-b" {
			t.Fatalf("expected deterministic node_id ASC order, got %+v", payload.Hosts)
		}

		// Default limit=100 returns newest 100 rows newest-first.
		mRes := h.doJSON(t, http.MethodGet, "/api/v2/health/hosts/node-a/metrics", nil, cookie, nil)
		if mRes.Code != http.StatusOK {
			t.Fatalf("GET /hosts/node-a/metrics = %d %s", mRes.Code, mRes.Body.String())
		}
		var mPayload struct {
			OK      bool                   `json:"ok"`
			Mode    string                 `json:"mode"`
			NodeID  string                 `json:"node_id"`
			Metrics []healthsvc.HostMetric `json:"metrics"`
		}
		if err := json.Unmarshal(mRes.Body.Bytes(), &mPayload); err != nil {
			t.Fatalf("decode /metrics: %v", err)
		}
		if !mPayload.OK || mPayload.Mode != "shadow" || mPayload.NodeID != "node-a" || len(mPayload.Metrics) != 100 {
			t.Fatalf("expected default limit=100 shadow payload, got ok=%v mode=%q node=%q len=%d", mPayload.OK, mPayload.Mode, mPayload.NodeID, len(mPayload.Metrics))
		}
		newestWant := base.Add(104 * 30 * time.Second).Format(time.RFC3339)
		if mPayload.Metrics[0].TS != newestWant {
			t.Fatalf("expected newest-first TS %s, got %s", newestWant, mPayload.Metrics[0].TS)
		}
	}

	// Explicit valid limit=2 and limit=500.
	for _, tc := range []struct {
		limit   int
		wantLen int
	}{
		{1, 1},
		{2, 2},
		{500, 105},
	} {
		res := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v2/health/hosts/node-a/metrics?limit=%d", tc.limit), nil, opCookie, nil)
		if res.Code != http.StatusOK {
			t.Fatalf("limit=%d got %d %s", tc.limit, res.Code, res.Body.String())
		}
		var out struct {
			Metrics []healthsvc.HostMetric `json:"metrics"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || len(out.Metrics) != tc.wantLen {
			t.Fatalf("limit=%d len=%d err=%v, want %d", tc.limit, len(out.Metrics), err, tc.wantLen)
		}
	}

	// 4. Invalid limits and invalid node_id return 400; non-GET returns 405; unknown subpaths return 404.
	badRequests := []string{
		"/api/v2/health/hosts/node-a/metrics?limit=0",
		"/api/v2/health/hosts/node-a/metrics?limit=-1",
		"/api/v2/health/hosts/node-a/metrics?limit=501",
		"/api/v2/health/hosts/node-a/metrics?limit=abc",
		"/api/v2/health/hosts/-invalid/metrics",
		"/api/v2/health/hosts/node..bad/metrics",
		"/api/v2/health/hosts/bad$id/metrics",
	}
	for _, p := range badRequests {
		res := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("GET %s = %d %s, want 400 shadow", p, res.Code, res.Body.String())
		}
	}

	methodCases := []struct {
		method  string
		path    string
		cookie  *http.Cookie
		headers map[string]string
	}{
		{http.MethodPost, "/api/v2/health/hosts", adminCookie, adminHeaders},
		{http.MethodDelete, "/api/v2/health/hosts", adminCookie, adminHeaders},
		{http.MethodPut, "/api/v2/health/hosts/node-a/metrics", opCookie, opHeaders},
		{http.MethodPost, "/api/v2/health/hosts/node-a/metrics", adminCookie, adminHeaders},
	}
	for _, tc := range methodCases {
		res := h.doJSON(t, tc.method, tc.path, nil, tc.cookie, tc.headers)
		if res.Code != http.StatusMethodNotAllowed || !strings.Contains(res.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("%s %s = %d %s, want 405 shadow", tc.method, tc.path, res.Code, res.Body.String())
		}
	}

	notFoundPaths := []string{
		"/api/v2/health/hosts/node-a",
		"/api/v2/health/hosts/node-a/unknown",
		"/api/v2/health/hosts//metrics",
	}
	for _, p := range notFoundPaths {
		res := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil)
		if res.Code != http.StatusNotFound || !strings.Contains(res.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("GET %s = %d %s, want 404 shadow", p, res.Code, res.Body.String())
		}
	}

	// 5. Nil Health service returns 503 shadow error, and closed DB returns safe 500 shadow error.
	h.server.deps.Health = nil
	nilRes := h.doJSON(t, http.MethodGet, "/api/v2/health/hosts", nil, adminCookie, nil)
	if nilRes.Code != http.StatusServiceUnavailable || !strings.Contains(nilRes.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("nil Health GET /hosts = %d %s, want 503 shadow", nilRes.Code, nilRes.Body.String())
	}
	h.server.deps.Health = svc

	sess, err := h.auth.AuthenticateSession(context.Background(), adminCookie.Value)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	if err := h.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	for _, tc := range []struct {
		target string
		path   string
		parts  []string
	}{
		{"/api/v2/health/hosts", "hosts", []string{"hosts"}},
		{"/api/v2/health/hosts/node-a/metrics", "hosts/node-a/metrics", []string{"hosts", "node-a", "metrics"}},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		h.server.serveHealth(healthResponseWriter{rec}, req, sess, tc.path, tc.parts)
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) || strings.Contains(rec.Body.String(), "SQL") {
			t.Fatalf("closed DB %s = %d %s", tc.target, rec.Code, rec.Body.String())
		}
	}
}
