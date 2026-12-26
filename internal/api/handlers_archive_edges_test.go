package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

func TestArchiveHandlersStrictQueryJSONLimitsAndReservedIDs(t *testing.T) {
	env := newArchiveAPITestEnv(t)
	adminC, adminCSRF, opC, opCSRF := bootstrapAdminAndOperator(t, env.h)
	adminHdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Strict query validation: malformed, duplicate, unknown, invalid limit, invalid format.
	for _, path := range []string{
		"/api/v2/archive?unknown=1",
		"/api/v2/archive/status?foo=bar",
		"/api/v2/archive/policies?bogus=1",
		"/api/v2/archive/policies?limit=0",
		"/api/v2/archive/policies?limit=501",
		"/api/v2/archive/policies?limit=abc",
		"/api/v2/archive/policies?limit=5&limit=6",
		"/api/v2/archive/policies?%ZZ",
		"/api/v2/archive/rollups?extra=1",
		"/api/v2/archive/snapshots?extra=1",
		"/api/v2/archive/reports?extra=1",
		"/api/v2/archive/reports/rep-1/export?format=xml",
		"/api/v2/archive/reports/rep-1/export?extra=1",
		"/api/v2/archive/policies?",
		"/api/v2/archive/policies/pol-1?foo=1",
		"/api/v2/archive/policies?project_id=a%E2%80%8Bb",
		"/api/v2/archive/policies?project_id=" + strings.Repeat("a", 65),
		"/api/v2/archive/reports/rep-1/export?",
	} {
		r := env.h.doJSON(t, http.MethodGet, path, nil, opC, nil)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("GET %s = %d %s, want 400 shadow", path, r.Code, r.Body.String())
		}
	}
	for _, path := range []string{"/api/v2/archive/snapshots/snap-1/export?", "/api/v2/archive/snapshots/snap-1/export?format=json"} {
		r := env.h.doJSON(t, http.MethodGet, path, nil, adminC, nil)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("admin GET %s = %d %s, want 400 shadow", path, r.Code, r.Body.String())
		}
	}
	// Unexpected query params on mutations -> 400.
	for _, tc := range []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPost, "/api/v2/archive/policies/prune?policy_id=p1", map[string]any{}},
		{http.MethodPost, "/api/v2/archive/policies/prune?", map[string]any{}},
		{http.MethodPatch, "/api/v2/archive/policies/p1?x=1", map[string]any{"name": "A"}},
		{http.MethodDelete, "/api/v2/archive/policies/p1?x=1", nil},
		{http.MethodPost, "/api/v2/archive/policies/prune", map[string]any{"policy_id": "   "}},
		{http.MethodPost, "/api/v2/archive/policies/prune", map[string]any{"policy_id": "prune"}},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, tc.body, adminC, adminHdrs)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("%s %s = %d %s, want 400 shadow", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// DisallowUnknownFields rejects spoofed actor, signing_key_b64, known_secrets, ignore_dup, path IDs.
	for _, tc := range []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPost, "/api/v2/archive/policies", map[string]any{"id": "p1", "project_id": "proj-1", "name": "A", "metric_kind": "cpu_pct", "window_kind": "hourly", "retention_days": 7, "actor": "spoof"}},
		{http.MethodPatch, "/api/v2/archive/policies/p1", map[string]any{"id": "p2"}},
		{http.MethodPost, "/api/v2/archive/rollups/compact", map[string]any{"project_id": "proj-1", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []any{}, "actor": "spoof"}},
		{http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{"snapshot_id": "s1", "signing_key_b64": "AAAA"}},
		{http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{"snapshot_id": "s1", "known_secrets": []string{"x"}}},
		{http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{"snapshot_id": "s1", "entries": []any{}}},
		{http.MethodPost, "/api/v2/archive/snapshots/s1/verify", map[string]any{"snapshot_id": "s2"}},
		{http.MethodPost, "/api/v2/archive/snapshots/s1/verify", map[string]any{"signing_key_b64": "AAAA"}},
		{http.MethodPost, "/api/v2/archive/reports/generate", map[string]any{"project_id": "proj-1", "period_label": "Q4", "ignore_dup": true}},
		{http.MethodPost, "/api/v2/archive/reports/generate", map[string]any{"project_id": "proj-1", "period_label": "Q4", "known_secrets": []string{"x"}}},
		{http.MethodPost, "/api/v2/archive/reports/generate", map[string]any{"project_id": "proj-1", "period_label": "Q4", "sla_rollups": []any{}}},
		// Reserved IDs rejected with 400.
		{http.MethodPost, "/api/v2/archive/policies", map[string]any{"id": "prune", "project_id": "proj-1", "name": "Bad", "metric_kind": "cpu_pct", "window_kind": "hourly", "retention_days": 7, "enabled": true}},
		{http.MethodPatch, "/api/v2/archive/policies/prune", map[string]any{"name": "Bad"}},
		{http.MethodDelete, "/api/v2/archive/policies/prune", map[string]any{}},
		{http.MethodPost, "/api/v2/archive/rollups/compact", map[string]any{"id": "compact", "project_id": "proj-1", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []map[string]any{{"value": 1}}}},
		{http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{"snapshot_id": "seal", "project_id": "proj-1"}},
		{http.MethodPost, "/api/v2/archive/reports/generate", map[string]any{"report_id": "generate", "project_id": "proj-1", "period_label": "Q4"}},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, tc.body, adminC, adminHdrs)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("%s %s body=%v -> %d %s, want 400", tc.method, tc.path, tc.body, r.Code, r.Body.String())
		}
	}

	// Null body, empty required body, trailing JSON token -> 400.
	rawPost := func(raw string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/archive/policies", bytes.NewBufferString(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(auth.CSRFHeaderName, adminCSRF)
		req.AddCookie(adminC)
		rec := httptest.NewRecorder()
		env.h.server.Handler().ServeHTTP(rec, req)
		return rec
	}
	for _, raw := range []string{"", "null", `{"id":"a"}{"id":"b"}`} {
		if r := rawPost(raw); r.Code != http.StatusBadRequest {
			t.Fatalf("raw body %q = %d %s, want 400", raw, r.Code, r.Body.String())
		}
	}

	// Body > 1 MiB -> 413 "request body too large".
	oversized := `{"id":"big","project_id":"proj-1","name":"` + strings.Repeat("a", maxJSONBytes+64) + `"}`
	if r := rawPost(oversized); r.Code != http.StatusRequestEntityTooLarge || !strings.Contains(r.Body.String(), "request body too large") {
		t.Fatalf("oversized body = %d %s, want 413", r.Code, r.Body.String())
	}

	// Invalid slug on export paths returns 400 with mode:shadow.
	for _, path := range []string{
		"/api/v2/archive/snapshots/bad..id/export",
		"/api/v2/archive/reports/bad..id/export",
	} {
		r := env.h.doJSON(t, http.MethodGet, path, nil, adminC, nil)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("invalid slug GET %s = %d %s, want 400 shadow", path, r.Code, r.Body.String())
		}
	}

	// PATCH/DELETE /policies/prune auth matrix.
	bearerHdr := map[string]string{"Authorization": "Bearer " + strings.Join([]string{"syn", "mcp", "prune"}, "_")}
	for _, m := range []string{http.MethodPatch, http.MethodDelete} {
		if r := env.h.doJSON(t, m, "/api/v2/archive/policies/prune", map[string]any{}, nil, nil); r.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s /policies/prune = %d, want 401", m, r.Code)
		}
		if r := env.h.doJSON(t, m, "/api/v2/archive/policies/prune", map[string]any{}, adminC, bearerHdr); r.Code != http.StatusUnauthorized {
			t.Fatalf("bearer %s /policies/prune = %d, want 401", m, r.Code)
		}
		if r := env.h.doJSON(t, m, "/api/v2/archive/policies/prune", map[string]any{}, opC, map[string]string{auth.CSRFHeaderName: opCSRF}); r.Code != http.StatusForbidden {
			t.Fatalf("operator %s /policies/prune = %d, want 403", m, r.Code)
		}
		if r := env.h.doJSON(t, m, "/api/v2/archive/policies/prune", map[string]any{}, adminC, nil); r.Code != http.StatusForbidden {
			t.Fatalf("missing csrf %s /policies/prune = %d, want 403", m, r.Code)
		}
	}

	// 404 on missing PATCH/DELETE IDs.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPatch, "/api/v2/archive/policies/missing-id", map[string]any{"name": "X"}},
		{http.MethodDelete, "/api/v2/archive/policies/missing-id", nil},
		{http.MethodDelete, "/api/v2/archive/rollups/missing-id", nil},
		{http.MethodDelete, "/api/v2/archive/snapshots/missing-id", nil},
		{http.MethodDelete, "/api/v2/archive/reports/missing-id", nil},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, tc.body, adminC, adminHdrs); r.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d %s, want 404", tc.method, tc.path, r.Code, r.Body.String())
		}
	}
}

func TestArchiveHandlersVerifyEdgesOfflineChainBrokenAndErrorMap(t *testing.T) {
	env := newArchiveAPITestEnv(t)
	env.h.server.archiveMutationTimeoutOverride = 5 * time.Second
	adminC, adminCSRF, _, _ := bootstrapAdminAndOperator(t, env.h)
	adminHdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Explicitly append an audit entry carrying an RFC 5737 IP literal to verify 422 clean-room violation mapping.
	ipEntry, err := env.h.audit.Append(context.Background(), audit.EntryInput{
		Timestamp: env.h.now, Actor: "system", Action: "archive.raw_ip_fixture", Target: "proj-1", Status: "ok", Summary: "clean-room fixture",
		Details: map[string]any{"ip": strings.Join([]string{"198", "51", "100", "9"}, ".")},
	})
	if err != nil {
		t.Fatal(err)
	}
	cr := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{
		"snapshot_id": "snap-cr", "project_id": "proj-1", "from_seq": ipEntry.Seq,
	}, adminC, adminHdrs)
	if cr.Code != http.StatusUnprocessableEntity || !strings.Contains(cr.Body.String(), "archive clean-room policy violation") {
		t.Fatalf("seal with IP audit entry = %d %s, want 422 clean-room violation", cr.Code, cr.Body.String())
	}

	seeded, err := env.h.audit.Append(context.Background(), audit.EntryInput{
		Timestamp: env.h.now, Actor: "system", Action: "archive.edge", Target: "proj-1", Status: "success", Summary: "edge test",
	})
	if err != nil {
		t.Fatal(err)
	}
	seal := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{
		"snapshot_id": "snap-edge", "project_id": "proj-1", "from_seq": seeded.Seq,
	}, adminC, adminHdrs)
	if seal.Code != http.StatusCreated {
		t.Fatalf("seal snapshot = %d %s", seal.Code, seal.Body.String())
	}
	exp := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/snapshots/snap-edge/export", nil, adminC, nil)
	var snap archivesvc.SealedAuditSnapshot
	if err := strictUnmarshal(exp.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}

	// Missing stored snapshot when body.Snapshot != nil -> 404.
	miss := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/missing-snap/verify", map[string]any{"snapshot": snap}, adminC, adminHdrs)
	if miss.Code != http.StatusNotFound {
		t.Fatalf("verify missing snapshot = %d %s, want 404", miss.Code, miss.Body.String())
	}
	// Mismatched body.Snapshot.SnapshotID, ProjectID, or TenantID != stored -> 400.
	other := snap
	other.SnapshotID = "other-snap"
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-edge/verify", map[string]any{"snapshot": other}, adminC, adminHdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("verify mismatched snapshot ID = %d %s, want 400", r.Code, r.Body.String())
	}
	otherProj := snap
	otherProj.ProjectID = "other-proj"
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-edge/verify", map[string]any{"snapshot": otherProj}, adminC, adminHdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("verify mismatched project ID = %d %s, want 400", r.Code, r.Body.String())
	}
	otherTenant := snap
	otherTenant.TenantID = "other-tenant"
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-edge/verify", map[string]any{"snapshot": otherTenant}, adminC, adminHdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("verify mismatched tenant ID = %d %s, want 400", r.Code, r.Body.String())
	}
	// Mismatched expected digests -> 422 (NEVER 401).
	badDigest := strings.Repeat("f", 64)
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-edge/verify", map[string]any{"snapshot": snap, "expected_snapshot_sha256": badDigest}, adminC, adminHdrs); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("verify mismatched expected_snapshot_sha256 = %d %s, want 422", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-edge/verify", map[string]any{"snapshot": snap, "expected_prev_snapshot_sha256": badDigest}, adminC, adminHdrs); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("verify mismatched expected_prev_snapshot_sha256 = %d %s, want 422", r.Code, r.Body.String())
	}

	// Chain-broken response from module -> 422 (NEVER 401) with safe fields including broken_at_seq.
	env.caller.override = func(path string, _, dst any) (bool, error) {
		if path != "/v1/verify-audit-snapshot" {
			return false, nil
		}
		out := dst.(*archivesvc.VerifyAuditSnapshotResponse)
		*out = archivesvc.VerifyAuditSnapshotResponse{
			OK: true, Valid: false, SignatureValid: true, ChainValid: false,
			SnapshotID: "snap-edge", ErrorClass: "chain_broken", BrokenAtSeq: 2,
		}
		return true, nil
	}
	chainBad := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-edge/verify", map[string]any{}, adminC, adminHdrs)
	if chainBad.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(chainBad.Body.String(), `"chain_valid":false`) ||
		!strings.Contains(chainBad.Body.String(), `"broken_at_seq":2`) ||
		!strings.Contains(chainBad.Body.String(), `"error_class":"chain_broken"`) {
		t.Fatalf("chain-broken verify = %d %s, want 422", chainBad.Code, chainBad.Body.String())
	}
	env.caller.override = nil

	// Offline module -> 503.
	env.caller.setAvailable(false)
	off := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/rollups/compact", map[string]any{
		"project_id": "proj-1", "metric_kind": "cpu_pct", "window_kind": "hourly",
		"bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z",
		"samples": []map[string]any{{"value": 10}},
	}, adminC, adminHdrs)
	if off.Code != http.StatusServiceUnavailable || !strings.Contains(off.Body.String(), "archive module unavailable") {
		t.Fatalf("offline compact = %d %s, want 503", off.Code, off.Body.String())
	}

	// Nil service -> 503 on exact, subpath, export, and reserved prune PATCH/DELETE.
	env.h.server.deps.Archive = nil
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/archive"},
		{http.MethodGet, "/api/v2/archive/policies"},
		{http.MethodGet, "/api/v2/archive/snapshots/snap-edge/export"},
		{http.MethodPatch, "/api/v2/archive/policies/prune"},
		{http.MethodDelete, "/api/v2/archive/policies/prune"},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, adminC, adminHdrs)
		if r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("nil service %s %s = %d %s, want 503 shadow", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// Static zero-leak error mapping matrix.
	for _, tc := range []struct {
		err  error
		code int
		msg  string
	}{
		{errArchiveBodyTooLarge, http.StatusRequestEntityTooLarge, "request body too large"},
		{archivesvc.ErrPayloadTooLarge, http.StatusRequestEntityTooLarge, "request body too large"},
		{archivesvc.ErrSignatureInvalid, http.StatusUnprocessableEntity, "archive audit snapshot signature verification failed"},
		{archivesvc.ErrChainBroken, http.StatusUnprocessableEntity, "archive audit snapshot chain integrity failed"},
		{archivesvc.ErrCleanRoomViolation, http.StatusUnprocessableEntity, "archive clean-room policy violation"},
		{archivesvc.ErrPathViolation, http.StatusUnprocessableEntity, "archive path policy violation"},
		{archivesvc.ErrValidationFailed, http.StatusUnprocessableEntity, "archive validation failed"},
		{archivesvc.ErrInvalidInput, http.StatusBadRequest, "invalid archive request input"},
		{archivesvc.ErrNotFound, http.StatusNotFound, "archive resource not found"},
		{archivesvc.ErrConflict, http.StatusConflict, "archive resource conflict"},
		{archivesvc.ErrCapacityExceeded, http.StatusConflict, "archive resource limit reached"},
		{archivesvc.ErrModuleUnavailable, http.StatusServiceUnavailable, "archive module unavailable"},
		{archivesvc.ErrSecretsUnavailable, http.StatusServiceUnavailable, "archive vault unavailable"},
		{archivesvc.ErrSubkeyUnavailable, http.StatusServiceUnavailable, "archive vault unavailable"},
		{errors.New("sensitive internal detail"), http.StatusInternalServerError, "internal server error"},
	} {
		rec := httptest.NewRecorder()
		writeArchiveError(healthResponseWriter{rec}, tc.err)
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.msg) || strings.Contains(rec.Body.String(), "sensitive internal detail") {
			t.Fatalf("writeArchiveError(%v) = %d %s, want %d %q", tc.err, rec.Code, rec.Body.String(), tc.code, tc.msg)
		}
	}
}
