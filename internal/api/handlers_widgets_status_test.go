package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/statussvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/widgetsvc"
	"github.com/SolidStateNetwork/Synapse/modules/status"
)

// fakeModuleRuntime emulates the supervisor for widgets probes (always online) and status snapshots
// (computed by the real modules/status BuildSnapshot so the sanitizer and hashing are exercised).
type fakeModuleRuntime struct {
	mu        sync.Mutex
	available bool
	probes    int
}

func (f *fakeModuleRuntime) setAvailable(v bool) {
	f.mu.Lock()
	f.available = v
	f.mu.Unlock()
}

func (f *fakeModuleRuntime) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.available {
		return store.ModuleStateRecord{Name: name, Status: "stopped", CircuitState: "closed"}, nil
	}
	return store.ModuleStateRecord{Name: name, Status: "healthy", CircuitState: "closed"}, nil
}

func (f *fakeModuleRuntime) CallJSONWithTimeout(ctx context.Context, name, method, path string, reqBody, dst any, _ time.Duration) error {
	return f.CallJSON(ctx, name, method, path, reqBody, dst)
}

func (f *fakeModuleRuntime) CallJSON(_ context.Context, _, _, path string, reqBody, dst any) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	var out any
	switch path {
	case "/v1/probe":
		var req struct {
			Targets []struct {
				ID string `json:"id"`
			} `json:"targets"`
		}
		_ = json.Unmarshal(raw, &req)
		results := make([]map[string]any, 0, len(req.Targets))
		for _, tg := range req.Targets {
			results = append(results, map[string]any{
				"id": tg.ID, "state": "online", "http_status": 200, "latency_ms": 7,
				"error_class": "", "checked_at": time.Now().UTC().Format(time.RFC3339),
			})
		}
		f.mu.Lock()
		f.probes += len(results)
		f.mu.Unlock()
		out = map[string]any{"ok": true, "results": results}
	case "/v1/snapshot":
		var req status.SnapshotRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		snap, buildErr := status.BuildSnapshot(req, time.Now().UTC())
		if buildErr != nil {
			return buildErr
		}
		out = map[string]any{"ok": true, "snapshot": snap}
	default:
		return errors.New("unexpected module path")
	}
	encoded, _ := json.Marshal(out)
	return json.Unmarshal(encoded, dst)
}

func (f *fakeModuleRuntime) DeliverEvent(_ context.Context, _ string, env modulecontract.EventEnvelope) (modulecontract.EventAckResponse, error) {
	return modulecontract.EventAckResponse{OK: true, Acked: true, EventID: env.EventID, IdempotencyKey: env.IdempotencyKey}, nil
}

func TestWidgetsAndStatusAPIRBACCSRFRoutingAndShadowSnapshot(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHdr := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHdr := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Unconfigured services -> 503.
	for _, path := range []string{"/api/v2/widgets", "/api/v2/status/pages"} {
		if rec := h.doJSON(t, http.MethodGet, path, nil, adminCookie, nil); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("unconfigured GET %s expected 503, got %d", path, rec.Code)
		}
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/widgets"}, {http.MethodPatch, "/api/v2/widgets/a1"}, {http.MethodDelete, "/api/v2/widgets/a1"},
		{http.MethodPost, "/api/v2/widgets/import"}, {http.MethodPost, "/api/v2/widgets/refresh"},
		{http.MethodPost, "/api/v2/status/pages"},
	} {
		if rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, adminHdr); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("unconfigured %s %s expected 503, got %d", tc.method, tc.path, rec.Code)
		}
	}

	rt := &fakeModuleRuntime{available: true}
	outbox, err := events.New(h.store, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	wsvc, err := widgetsvc.New(widgetsvc.Config{Store: h.store, Audit: h.audit, Events: outbox, Runtime: rt})
	if err != nil {
		t.Fatal(err)
	}
	ssvc, err := statussvc.New(statussvc.Config{Store: h.store, Audit: h.audit, Events: outbox, Runtime: rt})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Dependencies{Store: h.store, Audit: h.audit, Auth: h.auth, NodeHub: h.nodeHub, Widgets: wsvc, Status: ssvc})
	if err != nil {
		t.Fatal(err)
	}
	h.server = srv

	// 2. Unauthenticated -> 401 everywhere (incl. unknown nested paths).
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/widgets"}, {http.MethodPost, "/api/v2/widgets"}, {http.MethodPost, "/api/v2/widgets/refresh"},
		{http.MethodPatch, "/api/v2/widgets/a1"}, {http.MethodGet, "/api/v2/widgets/a/b"},
		{http.MethodGet, "/api/v2/status/pages"}, {http.MethodGet, "/api/v2/status/pages/main/snapshot"},
		{http.MethodGet, "/api/v2/status/unknown"}, {http.MethodGet, "/api/v2/status/"},
	} {
		if rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s expected 401, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// 3. Admin CRUD round-trip for widgets + strict decoding + reserved IDs + CSRF.
	tile := map[string]any{
		"id": "grafana", "title": "Grafana", "url": "https://grafana.example.com/", "icon": "chart", "category": "observability",
		"status_check": map[string]any{"kind": "http", "url": "https://grafana.example.com/api/health"},
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets", tile, adminCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets", tile, opCookie, opHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets", tile, adminCookie, adminHdr); rec.Code != http.StatusCreated {
		t.Fatalf("admin POST expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets", tile, adminCookie, adminHdr); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate POST expected 409, got %d", rec.Code)
	}
	for _, bad := range []any{
		map[string]any{"id": "x1", "title": "X", "url": "https://x.example.com", "password": "nope"},
		map[string]any{"id": "refresh", "title": "X", "url": "https://x.example.com"},
		map[string]any{"id": "x2", "title": "X", "url": "https://user:pass@x.example.com"},
		"{broken", `{"id":"x3","title":"X","url":"https://x.example.com"} {"trailing":true}`,
	} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets", bad, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST %v expected 400, got %d: %s", bad, rec.Code, rec.Body.String())
		}
	}
	adminOnly := map[string]any{"id": "pve", "title": "Hypervisor", "url": "https://pve.example.com:8006/", "roles": []string{"admin"}}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets", adminOnly, adminCookie, adminHdr); rec.Code != http.StatusCreated {
		t.Fatalf("admin-only tile expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	opList := h.doJSON(t, http.MethodGet, "/api/v2/widgets", nil, opCookie, nil)
	if opList.Code != http.StatusOK || strings.Contains(opList.Body.String(), "pve.example.com") || !strings.Contains(opList.Body.String(), "grafana") {
		t.Fatalf("operator list must hide admin-only tile: %d %s", opList.Code, opList.Body.String())
	}
	adminList := h.doJSON(t, http.MethodGet, "/api/v2/widgets", nil, adminCookie, nil)
	if adminList.Code != http.StatusOK || !strings.Contains(adminList.Body.String(), "pve.example.com") || !strings.Contains(adminList.Body.String(), `"module_available":true`) {
		t.Fatalf("admin list must include all tiles: %d %s", adminList.Code, adminList.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/widgets/grafana", map[string]any{"title": "Grafana Prod"}, adminCookie, adminHdr); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Grafana Prod") {
		t.Fatalf("PATCH expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/widgets/missing", map[string]any{"title": "Nope"}, adminCookie, adminHdr); rec.Code != http.StatusNotFound {
		t.Fatalf("PATCH unknown expected 404, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/widgets/grafana", map[string]any{"cookie": "x"}, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH unknown field expected 400, got %d", rec.Code)
	}

	// Refresh (operator allowed) probes visible tiles; a second refresh within 5 s is coalesced.
	refresh := h.doJSON(t, http.MethodPost, "/api/v2/widgets/refresh", nil, opCookie, opHdr)
	if refresh.Code != http.StatusOK || !strings.Contains(refresh.Body.String(), `"state":"online"`) {
		t.Fatalf("operator refresh expected 200 online, got %d: %s", refresh.Code, refresh.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets/refresh", nil, opCookie, opHdr); !strings.Contains(rec.Body.String(), `"coalesced":true`) {
		t.Fatalf("second refresh expected coalesced, got %s", rec.Body.String())
	}

	// Import: atomic array form and wrapper form.
	badImport := []map[string]any{{"id": "imp-a", "title": "A", "url": "https://a.example.com"}, {"id": "imp-b", "title": "", "url": "https://b.example.com"}}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets/import", badImport, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid import expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/widgets", nil, adminCookie, nil); strings.Contains(rec.Body.String(), "imp-a") {
		t.Fatal("failed import must not persist any item")
	}
	for _, body := range []any{
		[]map[string]any{{"id": "imp-a", "title": "A", "url": "https://a.example.com"}},
		map[string]any{"items": []map[string]any{{"id": "imp-b", "title": "B", "url": "https://b.example.com"}}},
	} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets/import", body, adminCookie, adminHdr); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"imported":1`) {
			t.Fatalf("import expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
	}
	for _, body := range []any{map[string]any{}, `[{"id":"refresh","title":"R","url":"https://r.example.com"}]`, "{bad"} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets/import", body, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad import %v expected 400, got %d", body, rec.Code)
		}
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets/import", []any{}, opCookie, opHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("operator import expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/widgets/imp-a", nil, adminCookie, adminHdr); rec.Code != http.StatusOK {
		t.Fatalf("DELETE expected 200, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/widgets/imp-a", nil, adminCookie, adminHdr); rec.Code != http.StatusNotFound {
		t.Fatalf("second DELETE expected 404, got %d", rec.Code)
	}

	// 4. Status pages, components, incidents, and leak-free shadow snapshot preview.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/status/pages", map[string]any{"slug": "main", "title": "Main"}, opCookie, opHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("operator page create expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/status/pages", map[string]any{"slug": "main", "title": "Main Services"}, adminCookie, adminHdr); rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("page create expected 201 shadow, got %d: %s", rec.Code, rec.Body.String())
	}
	for _, bad := range []any{
		map[string]any{"slug": "main", "title": "Dup"},
		map[string]any{"slug": "bad slug", "title": "X"},
		map[string]any{"slug": "leak", "title": "See https://internal.invalid"},
		map[string]any{"slug": "x9", "title": "X", "extra": true},
	} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/status/pages", bad, adminCookie, adminHdr); rec.Code != http.StatusBadRequest && rec.Code != http.StatusConflict {
			t.Fatalf("invalid page %v expected 400/409, got %d", bad, rec.Code)
		}
	}
	compManual := h.doJSON(t, http.MethodPost, "/api/v2/status/pages/main/components", map[string]any{"name": "API", "sort_order": 1, "manual_state": "degraded"}, adminCookie, adminHdr)
	compWidget := h.doJSON(t, http.MethodPost, "/api/v2/status/pages/main/components", map[string]any{"name": "Dashboards", "sort_order": 2, "source_kind": "widget", "source_ref": "grafana"}, adminCookie, adminHdr)
	if compManual.Code != http.StatusCreated || compWidget.Code != http.StatusCreated {
		t.Fatalf("component create expected 201, got %d/%d: %s %s", compManual.Code, compWidget.Code, compManual.Body.String(), compWidget.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/status/pages/main/components", map[string]any{"name": "Node 192.0.2.9"}, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("component with IP literal expected 400, got %d", rec.Code)
	}
	var manual struct {
		Component struct {
			ID string `json:"id"`
		} `json:"component"`
	}
	_ = json.Unmarshal(compManual.Body.Bytes(), &manual)
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/status/pages/main/components/"+manual.Component.ID, map[string]any{"manual_state": "major_outage"}, adminCookie, adminHdr); rec.Code != http.StatusOK {
		t.Fatalf("component patch expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	incRec := h.doJSON(t, http.MethodPost, "/api/v2/status/pages/main/incidents", map[string]any{"title": "API outage", "body": "Investigating elevated errors.", "severity": "major"}, adminCookie, adminHdr)
	if incRec.Code != http.StatusCreated {
		t.Fatalf("incident create expected 201, got %d: %s", incRec.Code, incRec.Body.String())
	}
	var inc struct {
		Incident struct {
			ID string `json:"id"`
		} `json:"incident"`
	}
	_ = json.Unmarshal(incRec.Body.Bytes(), &inc)
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/status/pages/main/incidents/"+inc.Incident.ID, map[string]any{"state": "resolved"}, adminCookie, adminHdr); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"resolved"`) {
		t.Fatalf("incident resolve expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	opPage := h.doJSON(t, http.MethodGet, "/api/v2/status/pages/main", nil, opCookie, nil)
	if opPage.Code != http.StatusOK || strings.Contains(opPage.Body.String(), `"source_ref"`) || !strings.Contains(opPage.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("operator page view must hide source_ref: %d %s", opPage.Code, opPage.Body.String())
	}
	adminPage := h.doJSON(t, http.MethodGet, "/api/v2/status/pages/main", nil, adminCookie, nil)
	if !strings.Contains(adminPage.Body.String(), `"source_ref":"grafana"`) || !strings.Contains(adminPage.Body.String(), `"state":"operational"`) {
		t.Fatalf("admin page view must resolve widget state and show source_ref: %s", adminPage.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/status/pages", nil, opCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"component_count":2`) {
		t.Fatalf("page list expected component_count 2: %d %s", rec.Code, rec.Body.String())
	}

	snap := h.doJSON(t, http.MethodGet, "/api/v2/status/pages/main/snapshot", nil, opCookie, nil)
	body := snap.Body.String()
	if snap.Code != http.StatusOK || !strings.Contains(body, `"mode":"shadow"`) || !strings.Contains(body, `"overall":"major_outage"`) {
		t.Fatalf("snapshot expected 200 shadow major_outage, got %d: %s", snap.Code, body)
	}
	for _, leak := range []string{"source_ref", "source_kind", "grafana", "example.com", "://"} {
		if strings.Contains(body, leak) {
			t.Fatalf("snapshot leaked %q: %s", leak, body)
		}
	}

	// 5. Module offline -> 503 for snapshot and refresh, reads keep working.
	rt.setAvailable(false)
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/status/pages/main/snapshot", nil, adminCookie, nil); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "module not running") {
		t.Fatalf("snapshot with module offline expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/widgets/refresh", nil, adminCookie, adminHdr); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "module not running") {
		t.Fatalf("refresh with module offline expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/widgets", nil, adminCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "module_unavailable") {
		t.Fatalf("list with module offline expected 200 + module_unavailable note, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. 405 / 404 routing matrix.
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPut, "/api/v2/widgets", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/widgets/import", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/widgets/refresh", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/widgets/grafana", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/widgets/a/b", http.StatusNotFound},
		{http.MethodPut, "/api/v2/status/pages", http.StatusMethodNotAllowed},
		{http.MethodPut, "/api/v2/status/pages/main", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v2/status/pages/main/snapshot", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/status/pages/main/components", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/status/pages/main/incidents/x", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/status/pages/main/other", http.StatusNotFound},
		{http.MethodGet, "/api/v2/status/pages/main/other/x", http.StatusNotFound},
		{http.MethodGet, "/api/v2/status/pages/main/components/x/y", http.StatusNotFound},
		{http.MethodGet, "/api/v2/status/other", http.StatusNotFound},
		{http.MethodGet, "/api/v2/status/pages//x", http.StatusNotFound},
		{http.MethodGet, "/api/v2/status/pages/missing", http.StatusNotFound},
		{http.MethodPatch, "/api/v2/status/pages/missing", http.StatusBadRequest},
	} {
		var reqBody any
		if tc.method == http.MethodPatch {
			reqBody = "{bad"
		}
		if rec := h.doJSON(t, tc.method, tc.path, reqBody, adminCookie, adminHdr); rec.Code != tc.want {
			t.Fatalf("%s %s expected %d, got %d: %s", tc.method, tc.path, tc.want, rec.Code, rec.Body.String())
		}
	}

	// 7. Admin deletes + page rename + cascade.
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/status/pages/main", map[string]any{"title": "Main Renamed"}, adminCookie, adminHdr); rec.Code != http.StatusOK {
		t.Fatalf("page rename expected 200, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/status/pages/main/components/"+manual.Component.ID, nil, adminCookie, adminHdr); rec.Code != http.StatusOK {
		t.Fatalf("component delete expected 200, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/status/pages/main", nil, opCookie, opHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("operator page delete expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/status/pages/main", nil, adminCookie, adminHdr); rec.Code != http.StatusOK {
		t.Fatalf("page delete expected 200, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/status/pages/main", nil, adminCookie, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted page expected 404, got %d", rec.Code)
	}

	// Audit chain stays valid and never stores tile URLs.
	recAudit := h.doJSON(t, http.MethodGet, "/api/v2/audit?limit=200", nil, adminCookie, nil)
	if recAudit.Code != http.StatusOK || !strings.Contains(recAudit.Body.String(), `"valid":true`) || strings.Contains(recAudit.Body.String(), "grafana.example.com") {
		t.Fatalf("audit invalid or leaked tile URL: %d %s", recAudit.Code, recAudit.Body.String())
	}
}
