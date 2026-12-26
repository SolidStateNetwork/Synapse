package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/archive"
)

type inProcArchiveCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
	override  func(path string, reqBody, dst any) (bool, error)
}

func newInProcArchiveCaller(t *testing.T, nowFn func() time.Time) *inProcArchiveCaller {
	t.Helper()
	const tok = "inproc-archive-module-token"
	eng, err := archive.New(archive.Config{Version: archive.ModuleVersion, ModuleToken: tok, Clock: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcArchiveCaller{available: true, token: tok, handler: eng.Handler()}
}

func (c *inProcArchiveCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcArchiveCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcArchiveCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	c.mu.Lock()
	ov := c.override
	c.mu.Unlock()
	if ov != nil {
		if handled, err := ov(path, reqBody, dst); handled {
			return err
		}
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://archive.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type archiveAPITestEnv struct {
	h      *apiTestHarness
	vault  *vault.Vault
	caller *inProcArchiveCaller
	svc    *archivesvc.Service
}

func newArchiveAPITestEnv(t *testing.T) *archiveAPITestEnv {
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
	caller := newInProcArchiveCaller(t, func() time.Time { return h.now })
	svc, err := archivesvc.New(archivesvc.Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       ob,
		ModuleCaller: caller,
		Secrets:      v,
		Subkeys:      v,
		DataDir:      h.store.DataDir(),
		Now:          func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Archive = svc
	h.server.deps.DataDir = h.store.DataDir()
	return &archiveAPITestEnv{h: h, vault: v, caller: caller, svc: svc}
}

func synthArchiveSecret(label string) string {
	return strings.Join([]string{"syn", "arch", "test", label, "9f8e7d6c5b4a"}, "_")
}

func TestArchiveHandlersAuthRBACCSRFMethodsAndEmptyLists(t *testing.T) {
	env := newArchiveAPITestEnv(t)
	adminC, adminCSRF, opC, opCSRF := bootstrapAdminAndOperator(t, env.h)

	// Unauthenticated -> 401 with shadow marker and no-store.
	for _, path := range []string{"/api/v2/archive", "/api/v2/archive/status", "/api/v2/archive/policies"} {
		r := env.h.doJSON(t, http.MethodGet, path, nil, nil, nil)
		if r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), `"mode":"shadow"`) || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unauth GET %s = %d %s cc=%q", path, r.Code, r.Body.String(), r.Header().Get("Cache-Control"))
		}
	}

	// MCP / Bearer header -> 401 even with valid admin session cookie.
	bearerHdr := map[string]string{"Authorization": "Bearer " + strings.Join([]string{"syn", "mcp", "denied"}, "_")}
	for _, path := range []string{"/api/v2/archive", "/api/v2/archive/policies", "/api/v2/archive/snapshots/s1/export"} {
		r := env.h.doJSON(t, http.MethodGet, path, nil, adminC, bearerHdr)
		if r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("bearer GET %s = %d %s, want 401 shadow", path, r.Code, r.Body.String())
		}
	}

	// Exact /api/v2/archive and /status GET work for operator; POST -> 405 Allow: GET.
	for _, path := range []string{"/api/v2/archive", "/api/v2/archive/status"} {
		r := env.h.doJSON(t, http.MethodGet, path, nil, opC, nil)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"shadow"`) || !strings.Contains(r.Body.String(), `"module_available":true`) {
			t.Fatalf("op GET %s = %d %s", path, r.Code, r.Body.String())
		}
		rPost := env.h.doJSON(t, http.MethodPost, path, map[string]any{}, adminC, map[string]string{auth.CSRFHeaderName: adminCSRF})
		if rPost.Code != http.StatusMethodNotAllowed || rPost.Header().Get("Allow") != http.MethodGet {
			t.Fatalf("POST %s = %d Allow=%q, want 405 GET", path, rPost.Code, rPost.Header().Get("Allow"))
		}
	}

	// Empty lists emit non-nil [] arrays.
	for _, tc := range []struct{ path, key string }{
		{"/api/v2/archive/policies", `"policies":[]`},
		{"/api/v2/archive/rollups", `"rollups":[]`},
		{"/api/v2/archive/snapshots", `"snapshots":[]`},
		{"/api/v2/archive/reports", `"reports":[]`},
	} {
		r := env.h.doJSON(t, http.MethodGet, tc.path, nil, opC, nil)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), tc.key) || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("op GET %s = %d %s, want %s", tc.path, r.Code, r.Body.String(), tc.key)
		}
	}

	// Operator receives 403 on all mutations.
	opHdrs := map[string]string{auth.CSRFHeaderName: opCSRF}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/archive/policies"},
		{http.MethodPost, "/api/v2/archive/policies/prune"},
		{http.MethodPatch, "/api/v2/archive/policies/p1"},
		{http.MethodDelete, "/api/v2/archive/policies/p1"},
		{http.MethodPost, "/api/v2/archive/rollups/compact"},
		{http.MethodDelete, "/api/v2/archive/rollups/r1"},
		{http.MethodPost, "/api/v2/archive/snapshots/seal"},
		{http.MethodPost, "/api/v2/archive/snapshots/s1/verify"},
		{http.MethodDelete, "/api/v2/archive/snapshots/s1"},
		{http.MethodPost, "/api/v2/archive/reports/generate"},
		{http.MethodDelete, "/api/v2/archive/reports/rep1"},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, opC, opHdrs)
		if r.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d %s, want 403", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// CSRF and Same-Origin enforced for admin mutations.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/policies/prune", map[string]any{}, adminC, nil); r.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/policies/prune", map[string]any{}, adminC, map[string]string{
		auth.CSRFHeaderName: adminCSRF,
		"Origin":            "https://cross-origin.example",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin mutation = %d, want 403", r.Code)
	}

	// Method-not-allowed Allow headers across subpaths.
	adminHdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}
	for _, tc := range []struct {
		method, path, allow string
	}{
		{http.MethodDelete, "/api/v2/archive/policies", "GET, POST"},
		{http.MethodGet, "/api/v2/archive/policies/prune", http.MethodPost},
		{http.MethodPost, "/api/v2/archive/policies/p1", "GET, PATCH, DELETE"},
		{http.MethodPost, "/api/v2/archive/rollups", http.MethodGet},
		{http.MethodGet, "/api/v2/archive/rollups/compact", http.MethodPost},
		{http.MethodDelete, "/api/v2/archive/rollups/compact", http.MethodPost},
		{http.MethodGet, "/api/v2/archive/rollups/r1", http.MethodDelete},
		{http.MethodPost, "/api/v2/archive/snapshots", http.MethodGet},
		{http.MethodGet, "/api/v2/archive/snapshots/seal", http.MethodPost},
		{http.MethodGet, "/api/v2/archive/snapshots/s1", http.MethodDelete},
		{http.MethodGet, "/api/v2/archive/snapshots/s1/verify", http.MethodPost},
		{http.MethodPost, "/api/v2/archive/snapshots/s1/export", http.MethodGet},
		{http.MethodPost, "/api/v2/archive/reports", http.MethodGet},
		{http.MethodGet, "/api/v2/archive/reports/generate", http.MethodPost},
		{http.MethodPost, "/api/v2/archive/reports/rep1", "GET, DELETE"},
		{http.MethodPost, "/api/v2/archive/reports/rep1/export", http.MethodGet},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, adminC, adminHdrs)
		if r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != tc.allow {
			t.Fatalf("%s %s = %d Allow=%q, want 405 %q", tc.method, tc.path, r.Code, r.Header().Get("Allow"), tc.allow)
		}
	}

	// Trailing slash / empty segment / unknown subpath -> 401 unauth, 404 authed.
	for _, path := range []string{"/api/v2/archive/", "/api/v2/archive/policies/", "/api/v2/archive/unknown"} {
		if r := env.h.doJSON(t, http.MethodGet, path, nil, nil, nil); r.Code != http.StatusUnauthorized {
			t.Fatalf("unauth GET %s = %d, want 401", path, r.Code)
		}
		if r := env.h.doJSON(t, http.MethodGet, path, nil, opC, nil); r.Code != http.StatusNotFound {
			t.Fatalf("authed GET %s = %d, want 404", path, r.Code)
		}
	}
}

func TestArchiveHandlersFullCRUDExportVerifyAndReportFlow(t *testing.T) {
	env := newArchiveAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	adminHdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// 1. Policy CRUD + conflict + prune.
	polBody := map[string]any{
		"id": "pol-1", "project_id": "proj-1", "node_id": "local-node",
		"name": "CPU Retention", "metric_kind": "cpu_pct", "window_kind": "hourly",
		"retention_days": 30, "enabled": true,
	}
	r := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/policies", polBody, adminC, adminHdrs)
	if r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), `"id":"pol-1"`) {
		t.Fatalf("create policy = %d %s", r.Code, r.Body.String())
	}
	if dup := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/policies", polBody, adminC, adminHdrs); dup.Code != http.StatusConflict {
		t.Fatalf("duplicate policy = %d %s, want 409", dup.Code, dup.Body.String())
	}
	if g := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/policies/pol-1", nil, opC, nil); g.Code != http.StatusOK || !strings.Contains(g.Body.String(), `"CPU Retention"`) {
		t.Fatalf("get policy = %d %s", g.Code, g.Body.String())
	}
	newDays := 60
	if p := env.h.doJSON(t, http.MethodPatch, "/api/v2/archive/policies/pol-1", map[string]any{"retention_days": newDays}, adminC, adminHdrs); p.Code != http.StatusOK || !strings.Contains(p.Body.String(), `"retention_days":60`) {
		t.Fatalf("patch policy = %d %s", p.Code, p.Body.String())
	}
	if l := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/policies?tenant_id=default&project_id=proj-1&limit=10", nil, opC, nil); l.Code != http.StatusOK || !strings.Contains(l.Body.String(), `"pol-1"`) {
		t.Fatalf("list policies = %d %s", l.Code, l.Body.String())
	}
	if pr := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/policies/prune", map[string]any{"policy_id": "pol-1"}, adminC, adminHdrs); pr.Code != http.StatusOK || !strings.Contains(pr.Body.String(), `"policies_pruned":1`) {
		t.Fatalf("prune policy = %d %s", pr.Code, pr.Body.String())
	}

	// 2. Rollup compact, list, delete.
	rlResp := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/rollups/compact", map[string]any{
		"id": "rl-1", "project_id": "proj-1", "node_id": "local-node", "policy_id": "pol-1",
		"metric_kind": "cpu_pct", "window_kind": "hourly",
		"bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z",
		"samples": []map[string]any{{"value": 12.5}, {"value": 37.5}, {"value": 50.0}},
	}, adminC, adminHdrs)
	if rlResp.Code != http.StatusCreated || !strings.Contains(rlResp.Body.String(), `"id":"rl-1"`) {
		t.Fatalf("compact rollup = %d %s", rlResp.Code, rlResp.Body.String())
	}
	if rlList := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/rollups?tenant_id=default&project_id=proj-1&node_id=local-node&metric_kind=cpu_pct&window_kind=hourly&limit=5", nil, opC, nil); rlList.Code != http.StatusOK || !strings.Contains(rlList.Body.String(), `"rl-1"`) {
		t.Fatalf("list rollups = %d %s", rlList.Code, rlList.Body.String())
	}

	// 3. Seed audit entries, seal snapshot (from clean seq after auth IP entries), raw export (NO mode:shadow), verify stored + tampered.
	seeded, err := env.h.audit.Append(context.Background(), audit.EntryInput{
		Timestamp: env.h.now, Actor: "system", Action: "archive.test", Target: "proj-1", Status: "success", Summary: "seeded audit",
	})
	if err != nil {
		t.Fatal(err)
	}
	snapResp := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{
		"snapshot_id": "snap-1", "project_id": "proj-1", "policy_id": "pol-1", "from_seq": seeded.Seq,
	}, adminC, adminHdrs)
	if snapResp.Code != http.StatusCreated || !strings.Contains(snapResp.Body.String(), `"id":"snap-1"`) {
		t.Fatalf("seal snapshot = %d %s", snapResp.Code, snapResp.Body.String())
	}
	if snapList := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/snapshots?tenant_id=default&project_id=proj-1&limit=10", nil, opC, nil); snapList.Code != http.StatusOK || !strings.Contains(snapList.Body.String(), `"snap-1"`) {
		t.Fatalf("list snapshots = %d %s", snapList.Code, snapList.Body.String())
	}

	if opExp := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/snapshots/snap-1/export", nil, opC, nil); opExp.Code != http.StatusForbidden {
		t.Fatalf("operator export snapshot = %d %s, want 403", opExp.Code, opExp.Body.String())
	}
	expResp := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/snapshots/snap-1/export", nil, adminC, nil)
	if expResp.Code != http.StatusOK {
		t.Fatalf("admin export snapshot = %d %s", expResp.Code, expResp.Body.String())
	}
	if ct := expResp.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("export snapshot Content-Type = %q", ct)
	}
	if cd := expResp.Header().Get("Content-Disposition"); cd != `attachment; filename="snap-1.AuditSnapshot.json"` {
		t.Fatalf("export snapshot Content-Disposition = %q", cd)
	}
	if expResp.Header().Get("Cache-Control") != "no-store" || expResp.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("export snapshot missing security headers: %v", expResp.Header())
	}
	if strings.Contains(expResp.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("raw snapshot export MUST NOT contain mode:shadow: %s", expResp.Body.String())
	}
	var exported archivesvc.SealedAuditSnapshot
	if err := strictUnmarshal(expResp.Body.Bytes(), &exported); err != nil {
		t.Fatalf("exported snapshot failed strict DisallowUnknownFields decode: %v", err)
	}

	// Verify stored snapshot (empty JSON object).
	verOK := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-1/verify", map[string]any{}, adminC, adminHdrs)
	if verOK.Code != http.StatusOK || !strings.Contains(verOK.Body.String(), `"valid":true`) {
		t.Fatalf("verify stored snapshot = %d %s", verOK.Code, verOK.Body.String())
	}
	// Verify caller-supplied valid snapshot.
	verSup := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-1/verify", map[string]any{"snapshot": exported}, adminC, adminHdrs)
	if verSup.Code != http.StatusOK || !strings.Contains(verSup.Body.String(), `"valid":true`) {
		t.Fatalf("verify supplied snapshot = %d %s", verSup.Code, verSup.Body.String())
	}
	// Tampered signature -> 422 (NEVER 401) with safe verification flags.
	tampered := exported
	tampered.SignatureHMACSHA256 = strings.Repeat("0", 64)
	verBad := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/snapshots/snap-1/verify", map[string]any{"snapshot": tampered}, adminC, adminHdrs)
	if verBad.Code != http.StatusUnprocessableEntity || !strings.Contains(verBad.Body.String(), `"signature_valid":false`) || !strings.Contains(verBad.Body.String(), `"valid":false`) || !strings.Contains(verBad.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("tampered snapshot verify = %d %s, want 422", verBad.Code, verBad.Body.String())
	}

	// 4. Compliance report generate (secret scrubbed), get, list, export json + markdown.
	secretNote := synthArchiveSecret("notes")
	repResp := env.h.doJSON(t, http.MethodPost, "/api/v2/archive/reports/generate", map[string]any{
		"report_id": "rep-1", "project_id": "proj-1", "policy_id": "pol-1",
		"period_label": "2026-Q4", "notes": "operator note " + secretNote,
	}, adminC, adminHdrs)
	if repResp.Code != http.StatusCreated || !strings.Contains(repResp.Body.String(), "[REDACTED_SECRET]") || strings.Contains(repResp.Body.String(), secretNote) {
		t.Fatalf("generate report = %d %s", repResp.Code, repResp.Body.String())
	}
	if repGet := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/reports/rep-1", nil, opC, nil); repGet.Code != http.StatusOK || strings.Contains(repGet.Body.String(), secretNote) {
		t.Fatalf("get report = %d %s", repGet.Code, repGet.Body.String())
	}
	if repList := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/reports?tenant_id=default&project_id=proj-1&limit=10", nil, opC, nil); repList.Code != http.StatusOK || !strings.Contains(repList.Body.String(), `"rep-1"`) {
		t.Fatalf("list reports = %d %s", repList.Code, repList.Body.String())
	}
	repJSON := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/reports/rep-1/export", nil, opC, nil)
	if repJSON.Code != http.StatusOK || repJSON.Header().Get("Content-Type") != "application/json; charset=utf-8" ||
		repJSON.Header().Get("Content-Disposition") != `attachment; filename="rep-1.compliance.json"` ||
		strings.Contains(repJSON.Body.String(), `"mode":"shadow"`) || strings.Contains(repJSON.Body.String(), secretNote) {
		t.Fatalf("export report json = %d headers=%v body=%s", repJSON.Code, repJSON.Header(), repJSON.Body.String())
	}
	repMD := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/reports/rep-1/export?format=markdown", nil, opC, nil)
	if repMD.Code != http.StatusOK || repMD.Header().Get("Content-Type") != "text/markdown; charset=utf-8" ||
		repMD.Header().Get("Content-Disposition") != `attachment; filename="rep-1.compliance.md"` ||
		repMD.Header().Get("X-Content-Type-Options") != "nosniff" || repMD.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(repMD.Body.String(), "[REDACTED_SECRET]") || strings.Contains(repMD.Body.String(), secretNote) {
		t.Fatalf("export report markdown = %d headers=%v body=%s", repMD.Code, repMD.Header(), repMD.Body.String())
	}

	// 5. Cleanup deletes.
	for _, path := range []string{
		"/api/v2/archive/reports/rep-1",
		"/api/v2/archive/snapshots/snap-1",
		"/api/v2/archive/rollups/rl-1",
		"/api/v2/archive/policies/pol-1",
	} {
		if del := env.h.doJSON(t, http.MethodDelete, path, nil, adminC, adminHdrs); del.Code != http.StatusOK || !strings.Contains(del.Body.String(), `"deleted":`) {
			t.Fatalf("DELETE %s = %d %s", path, del.Code, del.Body.String())
		}
	}
	if g := env.h.doJSON(t, http.MethodGet, "/api/v2/archive/policies/pol-1", nil, opC, nil); g.Code != http.StatusNotFound {
		t.Fatalf("GET deleted policy = %d, want 404", g.Code)
	}
}
