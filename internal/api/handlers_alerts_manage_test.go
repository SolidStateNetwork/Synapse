package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/alerts"
)

type inProcessAlertsCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
	callErr   error
}

func newInProcessAlertsCaller(t *testing.T, nowFn func() time.Time) *inProcessAlertsCaller {
	t.Helper()
	const tok = "inproc-alerts-module-token"
	eng, err := alerts.New(alerts.Config{
		Version:     alerts.ModuleVersion,
		ModuleToken: tok,
		Clock:       nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcessAlertsCaller{
		available: true,
		token:     tok,
		handler:   eng.Handler(),
	}
}

func (c *inProcessAlertsCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcessAlertsCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcessAlertsCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	c.mu.Lock()
	errOverride := c.callErr
	c.mu.Unlock()
	if errOverride != nil {
		return errOverride
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://alerts.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type alertsAPITestEnv struct {
	h      *apiTestHarness
	vault  *vault.Vault
	outbox *events.Outbox
	caller *inProcessAlertsCaller
	svc    *alertsvc.Service
}

func newAlertsAPITestEnv(t *testing.T) *alertsAPITestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	caller := newInProcessAlertsCaller(t, func() time.Time { return h.now })
	svc, err := alertsvc.New(alertsvc.Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       ob,
		ModuleCaller: caller,
		Secrets:      v,
		Clock:        func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Alerts = svc
	return &alertsAPITestEnv{h: h, vault: v, outbox: ob, caller: caller, svc: svc}
}

func TestAlertsManageAuthRBACCSRFMethodAndBackwardsCompatibility(t *testing.T) {
	env := newAlertsAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. P3c GET /api/v2/alerts read-only summary and 405 POST /api/v2/alerts remain 100% unchanged.
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts", nil, opCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"read-only"`) {
		t.Fatalf("GET /api/v2/alerts regression: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts", map[string]any{"x": 1}, adminCookie, adminHeaders); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v2/alerts regression: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Unauthenticated requests return 401 across all /api/v2/alerts/* routes.
	unauthCases := []struct{ method, path string }{
		{http.MethodGet, "/api/v2/alerts/rules"},
		{http.MethodPost, "/api/v2/alerts/rules"},
		{http.MethodGet, "/api/v2/alerts/rules/r-1"},
		{http.MethodPatch, "/api/v2/alerts/rules/r-1"},
		{http.MethodDelete, "/api/v2/alerts/rules/r-1"},
		{http.MethodGet, "/api/v2/alerts/silences"},
		{http.MethodPost, "/api/v2/alerts/silences"},
		{http.MethodDelete, "/api/v2/alerts/silences/s-1"},
		{http.MethodGet, "/api/v2/alerts/channels"},
		{http.MethodPut, "/api/v2/alerts/channels/webhook"},
		{http.MethodDelete, "/api/v2/alerts/channels/webhook"},
		{http.MethodGet, "/api/v2/alerts/incidents"},
		{http.MethodPost, "/api/v2/alerts/incidents/1/ack"},
		{http.MethodGet, "/api/v2/alerts/deliveries"},
		{http.MethodGet, "/api/v2/alerts/briefings"},
		{http.MethodPost, "/api/v2/alerts/briefings"},
		{http.MethodGet, "/api/v2/alerts/unknown"},
	}
	for _, tc := range unauthCases {
		rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("unauthenticated %s %s = %d %s, want 401 shadow", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3. Unknown subpaths return 404 after authentication.
	for _, p := range []string{"/api/v2/alerts/", "/api/v2/alerts/unknown", "/api/v2/alerts/rules/r-1/extra", "/api/v2/alerts/incidents/1", "/api/v2/alerts/incidents/1/other"} {
		rec := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("GET %s = %d %s, want 404 shadow", p, rec.Code, rec.Body.String())
		}
	}

	// 4. Operator role receives 403 on all admin-only mutations even with a valid operator CSRF header.
	adminOnlyWrites := []struct{ method, path string }{
		{http.MethodPost, "/api/v2/alerts/rules"},
		{http.MethodPatch, "/api/v2/alerts/rules/r-1"},
		{http.MethodDelete, "/api/v2/alerts/rules/r-1"},
		{http.MethodPost, "/api/v2/alerts/silences"},
		{http.MethodDelete, "/api/v2/alerts/silences/s-1"},
		{http.MethodPut, "/api/v2/alerts/channels/ntfy"},
		{http.MethodDelete, "/api/v2/alerts/channels/ntfy"},
		{http.MethodPost, "/api/v2/alerts/briefings"},
	}
	for _, tc := range adminOnlyWrites {
		rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, opCookie, opHeaders)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 5. Missing or invalid CSRF token (and cross-origin Origin) returns 403 on every mutating route, including incident ack.
	csrfRoutes := append(adminOnlyWrites, struct{ method, path string }{http.MethodPost, "/api/v2/alerts/incidents/1/ack"})
	for _, tc := range csrfRoutes {
		if rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("missing CSRF %s %s = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, map[string]string{auth.CSRFHeaderName: "bad-token"}); rec.Code != http.StatusForbidden {
			t.Fatalf("invalid CSRF %s %s = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/incidents/1/ack", nil, opCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("operator ack without CSRF = %d %s, want 403", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/rules", map[string]any{}, adminCookie, map[string]string{
		auth.CSRFHeaderName: adminCSRF,
		"Origin":            "https://evil.example.invalid",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST /api/v2/alerts/rules = %d, want 403", rec.Code)
	}

	// 6. Unsupported HTTP methods return 405 Method Not Allowed.
	methodNotAllowedCases := []struct{ method, path string }{
		{http.MethodPut, "/api/v2/alerts/rules"},
		{http.MethodPost, "/api/v2/alerts/rules/r-1"},
		{http.MethodPut, "/api/v2/alerts/silences"},
		{http.MethodGet, "/api/v2/alerts/silences/s-1"},
		{http.MethodPatch, "/api/v2/alerts/silences/s-1"},
		{http.MethodPost, "/api/v2/alerts/channels"},
		{http.MethodGet, "/api/v2/alerts/channels/ntfy"},
		{http.MethodPost, "/api/v2/alerts/channels/ntfy"},
		{http.MethodPost, "/api/v2/alerts/incidents"},
		{http.MethodGet, "/api/v2/alerts/incidents/1/ack"},
		{http.MethodPost, "/api/v2/alerts/deliveries"},
		{http.MethodDelete, "/api/v2/alerts/briefings"},
	}
	for _, tc := range methodNotAllowedCases {
		rec := h.doJSON(t, tc.method, tc.path, nil, adminCookie, adminHeaders)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("unsupported %s %s = %d %s, want 405", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 7. Nil Alerts service dependency fails closed with 503.
	h.server.deps.Alerts = nil
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/rules", nil, adminCookie, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil Alerts service = %d, want 503", rec.Code)
	}
}

func TestAlertsManageRulesAndSilencesCRUDPatchMergeAndErrors(t *testing.T) {
	env := newAlertsAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// 1. Empty rules and silences return [] (never null) and module_available.
	rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/rules", nil, opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"rules":[]`) || !strings.Contains(rec.Body.String(), `"module_available":true`) || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("GET empty rules = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.doJSON(t, http.MethodGet, "/api/v2/alerts/silences", nil, opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"silences":[]`) {
		t.Fatalf("GET empty silences = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Create rule (201), duplicate (409), invalid payloads (400), GetRule (200/404/400).
	createPayload := map[string]any{
		"id":            "core-down-rule",
		"name":          "Core Down",
		"enabled":       true,
		"event_types":   []string{"health.check.down"},
		"severities":    []string{"critical"},
		"entity_filter": "monitor:mon-1",
		"channels":      []string{"webhook"},
		"quiet_hours": map[string]any{
			"start":             "22:00",
			"end":               "06:00",
			"bypass_severities": []string{"critical"},
		},
		"escalation": []map[string]any{
			{"step": 1, "escalate_after_s": 300, "channels": []string{"ntfy"}},
		},
	}
	rec = h.doJSON(t, http.MethodPost, "/api/v2/alerts/rules", createPayload, adminCookie, adminHeaders)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"core-down-rule"`) {
		t.Fatalf("POST /rules = %d %s, want 201", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/rules", createPayload, adminCookie, adminHeaders); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate POST /rules = %d %s, want 409", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{`{invalid`, `{"id":"r1","unknown":1}`, `{"id":"BAD","name":"X","event_types":["health.check.down"]}`} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/rules", bad, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST /rules (%s) = %d, want 400", bad, rec.Code)
		}
	}

	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/rules/core-down-rule", nil, opCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"monitor:mon-1"`) {
		t.Fatalf("operator GET /rules/core-down-rule = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/rules/missing-rule", nil, adminCookie, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing GET /rules = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/rules/BAD_ID", nil, adminCookie, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid ID GET /rules = %d, want 400", rec.Code)
	}

	// 3. PATCH merge semantics: preserves untouched fields, replaces or clears quiet_hours, rejects ID change.
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/alerts/rules/core-down-rule", map[string]any{
		"name":    "Core Down Updated",
		"enabled": false,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Core Down Updated"`) ||
		!strings.Contains(rec.Body.String(), `"enabled":false`) || !strings.Contains(rec.Body.String(), `"bypass_severities":["critical"]`) {
		t.Fatalf("partial PATCH /rules failed to preserve fields: %d %s", rec.Code, rec.Body.String())
	}

	// Replace quiet_hours without bypass_severities -> old bypass_severities must NOT bleed into replacement!
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/alerts/rules/core-down-rule", map[string]any{
		"id":          "core-down-rule",
		"quiet_hours": map[string]any{"start": "23:00", "end": "05:00"},
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"23:00"`) || strings.Contains(rec.Body.String(), `"bypass_severities"`) {
		t.Fatalf("PATCH quiet_hours replacement unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Clear quiet_hours with explicit null.
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/alerts/rules/core-down-rule", `{"quiet_hours":null}`, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"quiet_hours"`) {
		t.Fatalf("PATCH quiet_hours:null expected cleared field: %d %s", rec.Code, rec.Body.String())
	}

	// Reject ID change, invalid body, and missing rule on PATCH.
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/alerts/rules/core-down-rule", map[string]any{"id": "renamed-rule"}, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH ID change = %d, want 400", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/alerts/rules/core-down-rule", `{"quiet_hours":{"bad":1}}`, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH invalid quiet_hours = %d, want 400", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/alerts/rules/missing-rule", map[string]any{"name": "X"}, adminCookie, adminHeaders); rec.Code != http.StatusNotFound {
		t.Fatalf("PATCH missing rule = %d, want 404", rec.Code)
	}

	// 4. Delete rule (200 -> 404).
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/rules/core-down-rule", nil, adminCookie, adminHeaders); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":"core-down-rule"`) {
		t.Fatalf("DELETE /rules = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/rules/core-down-rule", nil, adminCookie, adminHeaders); rec.Code != http.StatusNotFound {
		t.Fatalf("second DELETE /rules = %d, want 404", rec.Code)
	}

	// 5. Silences CRUD + ?active=true filtering + error mappings.
	activeSil := map[string]any{
		"id":        "sil-active",
		"reason":    "Active maintenance",
		"matcher":   map[string]any{"node_id": "node-1"},
		"starts_at": h.now.Add(-10 * time.Minute).Format(time.RFC3339),
		"ends_at":   h.now.Add(30 * time.Minute).Format(time.RFC3339),
	}
	expiredSil := map[string]any{
		"id":        "sil-expired",
		"reason":    "Past maintenance",
		"matcher":   map[string]any{"node_id": "node-2"},
		"starts_at": h.now.Add(-2 * time.Hour).Format(time.RFC3339),
		"ends_at":   h.now.Add(-1 * time.Hour).Format(time.RFC3339),
	}
	for _, sPayload := range []map[string]any{activeSil, expiredSil} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/silences", sPayload, adminCookie, adminHeaders); rec.Code != http.StatusCreated {
			t.Fatalf("POST /silences = %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/silences", activeSil, adminCookie, adminHeaders); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate POST /silences = %d, want 409", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/silences", `{"bad":1}`, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid POST /silences = %d, want 400", rec.Code)
	}

	allRec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/silences", nil, opCookie, nil)
	if allRec.Code != http.StatusOK || !strings.Contains(allRec.Body.String(), `"sil-active"`) || !strings.Contains(allRec.Body.String(), `"sil-expired"`) {
		t.Fatalf("GET /silences = %d %s", allRec.Code, allRec.Body.String())
	}
	actRec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/silences?active=true", nil, opCookie, nil)
	if actRec.Code != http.StatusOK || !strings.Contains(actRec.Body.String(), `"sil-active"`) || strings.Contains(actRec.Body.String(), `"sil-expired"`) {
		t.Fatalf("GET /silences?active=true = %d %s", actRec.Code, actRec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/silences?active=bogus", nil, opCookie, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /silences?active=bogus = %d, want 400", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/silences/sil-active", nil, adminCookie, adminHeaders); rec.Code != http.StatusOK {
		t.Fatalf("DELETE /silences/sil-active = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/silences/sil-active", nil, adminCookie, adminHeaders); rec.Code != http.StatusNotFound {
		t.Fatalf("second DELETE /silences = %d, want 404", rec.Code)
	}
}

func TestAlertsManageIncidentsAckDeliveriesAndBriefings(t *testing.T) {
	env := newAlertsAPITestEnv(t)
	h := env.h
	ctx := context.Background()
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Empty arrays and query parameter bounds checking.
	for _, p := range []string{"/api/v2/alerts/incidents", "/api/v2/alerts/deliveries", "/api/v2/alerts/briefings"} {
		rec := h.doJSON(t, http.MethodGet, p, nil, opCookie, nil)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), ":null") || !strings.Contains(rec.Body.String(), ":[]") {
			t.Fatalf("GET %s expected empty [] array: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	badQueries := []string{
		"/api/v2/alerts/incidents?state=invalid",
		"/api/v2/alerts/incidents?limit=0",
		"/api/v2/alerts/incidents?limit=501",
		"/api/v2/alerts/incidents?limit=abc",
		"/api/v2/alerts/deliveries?limit=0",
		"/api/v2/alerts/deliveries?limit=501",
		"/api/v2/alerts/briefings?limit=0",
		"/api/v2/alerts/briefings?limit=101",
	}
	for _, q := range badQueries {
		if rec := h.doJSON(t, http.MethodGet, q, nil, opCookie, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", q, rec.Code, rec.Body.String())
		}
	}

	// 2. Drive two real incidents through alertsvc + modules/alerts; test Ack for both admin and operator, plus 404/409/400.
	if _, err := env.svc.CreateRule(ctx, "user:admin", alertsvc.RuleInput{
		ID:         "inc-rule",
		Name:       "Incident Rule",
		Enabled:    true,
		EventTypes: []string{alertsvc.EventHealthCheckDown, alertsvc.EventHealthCheckRecovered},
		Channels:   []string{alertsvc.ChannelNtfy},
	}); err != nil {
		t.Fatal(err)
	}
	res1, err := env.svc.HandleEvent(ctx, alertsvc.EventInput{Type: alertsvc.EventHealthCheckDown, MonitorID: "mon-a", Severity: alertsvc.SeverityCritical})
	if err != nil || len(res1.Decisions) != 1 || res1.Decisions[0].Incident == nil {
		t.Fatalf("HandleEvent mon-a: %+v %v", res1, err)
	}
	res2, err := env.svc.HandleEvent(ctx, alertsvc.EventInput{Type: alertsvc.EventHealthCheckDown, MonitorID: "mon-b", Severity: alertsvc.SeverityCritical})
	if err != nil || len(res2.Decisions) != 1 || res2.Decisions[0].Incident == nil {
		t.Fatalf("HandleEvent mon-b: %+v %v", res2, err)
	}
	id1 := strconv.FormatInt(res1.Decisions[0].Incident.ID, 10)
	id2 := strconv.FormatInt(res2.Decisions[0].Incident.ID, 10)

	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/incidents/"+id1+"/ack", nil, adminCookie, adminHeaders); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"acknowledged"`) {
		t.Fatalf("admin ack = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/incidents/"+id2+"/ack", map[string]any{}, opCookie, opHeaders); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"acknowledged"`) {
		t.Fatalf("operator ack = %d %s", rec.Code, rec.Body.String())
	}
	for _, badAck := range []string{"/api/v2/alerts/incidents/0/ack", "/api/v2/alerts/incidents/-5/ack", "/api/v2/alerts/incidents/abc/ack"} {
		if rec := h.doJSON(t, http.MethodPost, badAck, nil, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
			t.Fatalf("POST %s = %d, want 400", badAck, rec.Code)
		}
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/incidents/"+id1+"/ack", `{"unexpected":true}`, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("ack with unknown JSON field = %d, want 400", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/incidents/99999/ack", nil, adminCookie, adminHeaders); rec.Code != http.StatusNotFound {
		t.Fatalf("missing incident ack = %d, want 404", rec.Code)
	}

	// Resolve mon-a and verify acknowledging a resolved incident returns 409 Conflict.
	if _, err := env.svc.HandleEvent(ctx, alertsvc.EventInput{Type: alertsvc.EventHealthCheckRecovered, MonitorID: "mon-a", Resolved: true}); err != nil {
		t.Fatal(err)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/incidents/"+id1+"/ack", nil, adminCookie, adminHeaders); rec.Code != http.StatusConflict {
		t.Fatalf("resolved incident ack = %d %s, want 409", rec.Code, rec.Body.String())
	}

	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/incidents?state=acknowledged&limit=10", nil, opCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mon-b"`) {
		t.Fatalf("GET acknowledged incidents = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/deliveries?limit=10", nil, opCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"channel":"ntfy"`) {
		t.Fatalf("GET deliveries = %d %s", rec.Code, rec.Body.String())
	}

	// 3. Briefings: 201 with explicit and default window_hours, 400 on invalid input, 503 when module unavailable while GET stays 200.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/briefings", map[string]any{"window_hours": 24}, adminCookie, adminHeaders); rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "(mon-b)") {
		t.Fatalf("POST /briefings = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/briefings", nil, adminCookie, adminHeaders); rec.Code != http.StatusCreated {
		t.Fatalf("POST /briefings empty body = %d %s", rec.Code, rec.Body.String())
	}
	for _, badBr := range []string{`{"window_hours":0}`, `{"window_hours":200}`, `{"unknown":1}`, `{bad`} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/briefings", badBr, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /briefings (%s) = %d, want 400", badBr, rec.Code)
		}
	}

	env.caller.setAvailable(false)
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/briefings", map[string]any{"window_hours": 24}, adminCookie, adminHeaders); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /briefings with module unavailable = %d, want 503", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/briefings?limit=10", nil, opCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "(mon-b)") {
		t.Fatalf("GET /briefings while module unavailable = %d %s", rec.Code, rec.Body.String())
	}
}
