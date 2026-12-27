package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

func TestCockpitAPIEdgeValidationAndMethods(t *testing.T) {
	h, _, _, adm, admCSRF, op, opCSRF := newCockpitAPIHarness(t, true)
	csrfHdr := map[string]string{auth.CSRFHeaderName: admCSRF}
	opCSRFDict := map[string]string{auth.CSRFHeaderName: opCSRF}

	// Method-not-allowed & unknown subpaths across services/upgrades/gateways.
	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPut, "/api/v2/cockpit/services", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/services/svc-1", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/services/svc-1/action", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/services/svc-1/action/extra", http.StatusNotFound},
		{http.MethodPut, "/api/v2/cockpit/upgrades", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/upgrades/upg-1", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/upgrades/upg-1/apply", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/upgrades/upg-1/apply/extra", http.StatusNotFound},
		{http.MethodPut, "/api/v2/cockpit/gateways", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/gateways/gw-1", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/gateways/gw-1/probe", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v2/cockpit/gateways/gw-1/probe/extra", http.StatusNotFound},
		{http.MethodDelete, "/api/v2/usage-export", http.StatusMethodNotAllowed},
	} {
		rec := h.doJSON(t, tc.method, tc.path, nil, adm, csrfHdr)
		if rec.Code != tc.want {
			t.Fatalf("%s %s: expected %d, got %d", tc.method, tc.path, tc.want, rec.Code)
		}
	}

	// Query rejection on list/overview/status/mutation routes & unknown params.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v2/cockpit?x=1", nil},
		{http.MethodGet, "/api/v2/cockpit/status?x=1", nil},
		{http.MethodGet, "/api/v2/cockpit/charts?unknown=1", nil},
		{http.MethodGet, "/api/v2/cockpit/services?unknown=1", nil},
		{http.MethodGet, "/api/v2/cockpit/upgrades?unknown=1", nil},
		{http.MethodGet, "/api/v2/cockpit/upgrades?limit=0", nil},
		{http.MethodGet, "/api/v2/cockpit/gateways?unknown=1", nil},
		{http.MethodGet, "/api/v2/cockpit/gateways?check_limit=999", nil},
		{http.MethodGet, "/api/v2/usage-export?unknown=1", nil},
		{http.MethodGet, "/api/v2/usage-export?limit=bad", nil},
		{http.MethodGet, "/api/v2/usage-export/download?unknown=1", nil},
		{http.MethodGet, "/api/v2/usage-export/download?format=json&period_start=bad&period_end=2026-12-20T00:00:00Z", nil},
		{http.MethodGet, "/api/v2/usage-export/download?format=json&period_start=2026-12-20T00:00:00Z&period_end=bad", nil},
		{http.MethodGet, "/api/v2/usage-export/download?format=xml&period_start=2026-12-19T00:00:00Z&period_end=2026-12-20T00:00:00Z", nil},
		{http.MethodPost, "/api/v2/cockpit/services?x=1", map[string]any{}},
		{http.MethodDelete, "/api/v2/cockpit/services/svc-1?x=1", nil},
		{http.MethodPost, "/api/v2/cockpit/services/svc-1/action?x=1", map[string]any{}},
		{http.MethodPost, "/api/v2/cockpit/upgrades?x=1", map[string]any{}},
		{http.MethodDelete, "/api/v2/cockpit/upgrades/upg-1?x=1", nil},
		{http.MethodPost, "/api/v2/cockpit/upgrades/upg-1/apply?x=1", map[string]any{}},
		{http.MethodPost, "/api/v2/cockpit/gateways?x=1", map[string]any{}},
		{http.MethodPatch, "/api/v2/cockpit/gateways/gw-1?x=1", map[string]any{}},
		{http.MethodDelete, "/api/v2/cockpit/gateways/gw-1?x=1", nil},
		{http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe?x=1", map[string]any{}},
		{http.MethodPost, "/api/v2/usage-export?x=1", map[string]any{}},
	} {
		rec := h.doJSON(t, tc.method, tc.path, tc.body, adm, csrfHdr)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s %s: expected 400, got %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Bad JSON payloads & probe timeout bounds.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v2/cockpit/services", "null"},
		{http.MethodPost, "/api/v2/cockpit/services", ""},
		{http.MethodPost, "/api/v2/cockpit/services/svc-1/action", "{bad"},
		{http.MethodPost, "/api/v2/cockpit/upgrades", "{bad"},
		{http.MethodPost, "/api/v2/cockpit/upgrades/upg-1/apply", "{bad"},
		{http.MethodPost, "/api/v2/cockpit/gateways", "{bad"},
		{http.MethodPatch, "/api/v2/cockpit/gateways/gw-1", "{bad"},
		{http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe", `{"timeout_ms":100}`},
		{http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe", `{"timeout_ms":99999}`},
		{http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe", "{bad"},
		{http.MethodPost, "/api/v2/usage-export", "{bad"},
		{http.MethodPost, "/api/v2/usage-export", `{"period_start":"bad","period_end":"2026-12-20T00:00:00Z","format":"json"}`},
		{http.MethodPost, "/api/v2/usage-export", `{"period_start":"2026-12-20T00:00:00Z","period_end":"bad","format":"json"}`},
		{http.MethodPost, "/api/v2/usage-export", `{"period_start":"2026-12-20T00:00:00Z","period_end":"2026-12-19T00:00:00Z","format":"json"}`},
	} {
		rec := h.doJSON(t, tc.method, tc.path, tc.body, adm, csrfHdr)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s %s body=%q: expected 400, got %d %s", tc.method, tc.path, tc.body, rec.Code, rec.Body.String())
		}
	}

	// Not found mutations & bad service/upgrade creation input.
	for _, tc := range []struct {
		method string
		path   string
		body   any
		want   int
	}{
		{http.MethodDelete, "/api/v2/cockpit/services/missing", nil, http.StatusNotFound},
		{http.MethodPost, "/api/v2/cockpit/services/missing/action", map[string]any{"action": "reload"}, http.StatusNotFound},
		{http.MethodDelete, "/api/v2/cockpit/upgrades/missing", nil, http.StatusNotFound},
		{http.MethodPost, "/api/v2/cockpit/upgrades/missing/apply", map[string]any{}, http.StatusNotFound},
		{http.MethodPatch, "/api/v2/cockpit/gateways/missing", map[string]any{"display_name": "X"}, http.StatusNotFound},
		{http.MethodDelete, "/api/v2/cockpit/gateways/missing", nil, http.StatusNotFound},
		{http.MethodPost, "/api/v2/cockpit/gateways/missing/probe", nil, http.StatusNotFound},
		{http.MethodPost, "/api/v2/cockpit/services", map[string]any{"project_id": "BAD"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/cockpit/upgrades", map[string]any{"project_id": "BAD"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/cockpit/gateways", map[string]any{"kind": "bad"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/usage-export", map[string]any{"tenant_id": "default", "period_start": "2026-12-19T00:00:00Z", "period_end": "2026-12-20T00:00:00Z", "format": "xml"}, http.StatusBadRequest},
	} {
		rec := h.doJSON(t, tc.method, tc.path, tc.body, adm, csrfHdr)
		if rec.Code != tc.want {
			t.Fatalf("%s %s: expected %d, got %d %s", tc.method, tc.path, tc.want, rec.Code, rec.Body.String())
		}
	}

	// Operator forbidden on mutating routes; control chars in query rejected.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/usage-export", map[string]any{}, op, opCSRFDict); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST usage-export: expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/charts?metric=cpu_percent%00&window=1h", nil, op, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("control char query: expected 400, got %d", rec.Code)
	}
	// Bearer auth on subpath & helper edge checks.
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/services", nil, adm, map[string]string{"Authorization": "Bearer xyz"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bearer subpath: expected 401, got %d", rec.Code)
	}
	if !hasCockpitControlOrFormat(string([]byte{0xff, 0xfe})) || !hasCockpitControlOrFormat("\u200b") {
		t.Fatal("hasCockpitControlOrFormat failed on invalid UTF-8 / Cf")
	}
	if cockpitActor(nil) != "cockpit:operator" {
		t.Fatal("cockpitActor(nil) mismatch")
	}
	if _, err := parseCockpitTimestamp(time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("parseCockpitTimestamp RFC3339Nano failed: %v", err)
	}
	if _, err := parseCockpitTimestamp(""); err == nil {
		t.Fatal("expected empty timestamp error")
	}
	reqEmpty := httptest.NewRequest(http.MethodPost, "/x", nil)
	if err := decodeCockpitJSON(reqEmpty, &struct{}{}, false); err == nil {
		t.Fatal("expected error for nil body when allowEmpty=false")
	}
	if err := decodeCockpitJSON(reqEmpty, &struct{}{}, true); err != nil {
		t.Fatalf("expected nil for nil body when allowEmpty=true, got %v", err)
	}
	reqTooBig := httptest.NewRequest(http.MethodPost, "/x", bytes.NewBufferString(strings.Repeat("x", maxJSONBytes+4)))
	if err := decodeCockpitJSON(reqTooBig, &struct{}{}, false); err == nil {
		t.Fatal("expected oversized error")
	}
	// Unavailable service on all remaining mutating endpoints -> 503.
	hNil, _, _, admNil, csrfNil, _, _ := newCockpitAPIHarness(t, false)
	nilCSRF := map[string]string{auth.CSRFHeaderName: csrfNil}
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodDelete, "/api/v2/cockpit/services/svc-1"},
		{http.MethodPost, "/api/v2/cockpit/services/svc-1/action"},
		{http.MethodPost, "/api/v2/cockpit/upgrades"},
		{http.MethodDelete, "/api/v2/cockpit/upgrades/upg-1"},
		{http.MethodPost, "/api/v2/cockpit/upgrades/upg-1/apply"},
		{http.MethodPost, "/api/v2/cockpit/gateways"},
		{http.MethodPatch, "/api/v2/cockpit/gateways/gw-1"},
		{http.MethodDelete, "/api/v2/cockpit/gateways/gw-1"},
		{http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe"},
		{http.MethodPost, "/api/v2/usage-export"},
		{http.MethodGet, "/api/v2/usage-export/download"},
	} {
		rec := hNil.doJSON(t, tc.method, tc.path, map[string]any{}, admNil, nilCSRF)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil service %s %s: expected 503, got %d", tc.method, tc.path, rec.Code)
		}
	}
	h.server.cockpitMutationTimeoutOverride = 5 * time.Second
	recW := httptest.NewRecorder()
	_, cancel := h.server.beginCockpitMutation(t.Context(), recW)
	cancel()
}
