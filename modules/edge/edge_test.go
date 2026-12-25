package edge

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestNewAndManifest(t *testing.T) {
	t.Parallel()

	t.Run("defaults applied", func(t *testing.T) {
		t.Parallel()
		eng, err := New(Config{})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		m := eng.Manifest()
		if err := modulecontract.ValidateManifest(m, ModuleName, modulecontract.CurrentContractMajor); err != nil {
			t.Fatalf("ValidateManifest error = %v", err)
		}
		if m.Name != "edge" || m.Version != ModuleVersion || m.ContractVersion != modulecontract.ContractV1 {
			t.Fatalf("unexpected manifest header: %+v", m)
		}
		if len(m.Rights) != 0 || m.Rights == nil {
			t.Fatalf("expected non-nil empty rights, got %#v", m.Rights)
		}
		if len(m.UIEntries) != 1 || m.UIEntries[0].ID != "edge" || m.UIEntries[0].Title != "Edge & DNS" || m.UIEntries[0].Route != "/modules/edge" {
			t.Fatalf("unexpected UIEntries: %+v", m.UIEntries)
		}
		if got := eng.clock(); got.IsZero() {
			t.Fatal("expected non-zero default clock")
		}
		if eng.lookup == nil {
			t.Fatal("expected non-nil default lookup")
		}
	})

	t.Run("custom version and clock", func(t *testing.T) {
		t.Parallel()
		fixed := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
		eng, err := New(Config{
			Version:     "0.2.0",
			ModuleToken: "tok-123",
			Clock:       func() time.Time { return fixed },
		})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		if got := eng.Manifest().Version; got != "0.2.0" {
			t.Fatalf("version = %q, want 0.2.0", got)
		}
		if !eng.clock().Equal(fixed) {
			t.Fatalf("clock = %v, want %v", eng.clock(), fixed)
		}
	})

	t.Run("rejects control char and invalid utf8 in version", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"0.1.0\nbad", "0.1.0\x00", string([]byte{0xff, 0xfe})} {
			if _, err := New(Config{Version: bad}); err == nil {
				t.Fatalf("expected error for version %q, got nil", bad)
			}
		}
	})
}

func TestHandlerCoreContractsAndErrors(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{ModuleToken: "edge-secret-token"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	handler := eng.Handler()

	t.Run("unauthorized returns 401 JSON with no-store", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/manifest", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("Content-Type = %q, want JSON", ct)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if body["ok"] != false {
			t.Fatalf("ok = %v, want false", body["ok"])
		}
	})

	t.Run("GET /manifest and /healthz return 200 with no-store", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{"/manifest", "/healthz"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set(modulecontract.ModuleTokenHeader, "edge-secret-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", path, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s Cache-Control = %q, want no-store", path, got)
			}
		}
	})

	t.Run("unknown routes including /v1/events return JSON 404 with no-store", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			method string
			path   string
		}{
			{method: http.MethodPost, path: "/v1/events"},
			{method: http.MethodGet, path: "/does-not-exist"},
			{method: http.MethodPost, path: "/v1/unknown"},
		} {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set(modulecontract.ModuleTokenHeader, "edge-secret-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s status = %d, want 404", tc.method, tc.path, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want JSON", ct)
			}
			var body struct {
				OK    bool   `json:"ok"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal 404 JSON: %v", err)
			}
			if body.OK || body.Error != "not found" {
				t.Fatalf("unexpected 404 body: %+v", body)
			}
		}
	})

	t.Run("method not allowed returns 405 with Allow and JSON body", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			method string
			path   string
			allow  string
		}{
			{method: http.MethodPost, path: "/manifest", allow: http.MethodGet},
			{method: http.MethodPost, path: "/healthz", allow: http.MethodGet},
			{method: http.MethodGet, path: "/v1/plan-route", allow: http.MethodPost},
			{method: http.MethodGet, path: "/v1/plan-dns", allow: http.MethodPost},
			{method: http.MethodGet, path: "/v1/adapter-status", allow: http.MethodPost},
			{method: http.MethodGet, path: "/v1/evaluate-certificates", allow: http.MethodPost},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set(modulecontract.ModuleTokenHeader, "edge-secret-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s status = %d, want 405", tc.method, tc.path, rec.Code)
			}
			if got := rec.Header().Get("Allow"); got != tc.allow {
				t.Fatalf("%s %s Allow = %q, want %q", tc.method, tc.path, got, tc.allow)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s %s Cache-Control = %q, want no-store", tc.method, tc.path, got)
			}
			var body struct {
				OK    bool   `json:"ok"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal 405 JSON: %v", err)
			}
			if body.OK || body.Error != "method not allowed" {
				t.Fatalf("unexpected 405 body: %+v", body)
			}
		}
	})

	t.Run("strict JSON rejects unknown field, trailing tokens, and >1 MiB body", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			body []byte
			want int
		}{
			{
				name: "unknown field",
				body: []byte(`{"route_id":"r1","extra_field":true}`),
				want: http.StatusBadRequest,
			},
			{
				name: "trailing token",
				body: []byte(`{"route_id":"r1"}{"route_id":"r2"}`),
				want: http.StatusBadRequest,
			},
			{
				name: "invalid JSON syntax",
				body: []byte(`{"route_id":`),
				want: http.StatusBadRequest,
			},
			{
				name: "oversized body",
				body: append([]byte(`{"route_id":"`), append(bytes.Repeat([]byte("a"), MaxRequestBytes), []byte(`"}`)...)...),
				want: http.StatusRequestEntityTooLarge,
			},
			{
				name: "oversized trailing bytes",
				body: append([]byte(`{"route_id":"r1"}`), bytes.Repeat([]byte(" "), MaxRequestBytes)...),
				want: http.StatusRequestEntityTooLarge,
			},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodPost, "/v1/plan-route", bytes.NewReader(tc.body))
			req.Header.Set(modulecontract.ModuleTokenHeader, "edge-secret-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s status = %d, want %d (body=%s)", tc.name, rec.Code, tc.want, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s Cache-Control = %q, want no-store", tc.name, got)
			}
		}
	})
}
