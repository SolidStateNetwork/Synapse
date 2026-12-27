package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

type fakeCockpitApplier struct {
	available bool
	fail      bool
}

func (f *fakeCockpitApplier) Available() bool { return f.available }
func (f *fakeCockpitApplier) ApplyServiceAction(context.Context, cockpitsvc.ServiceActionPlan, string) error {
	if f.fail {
		return errors.New("boom")
	}
	return nil
}
func (f *fakeCockpitApplier) ApplyPackageUpgrade(context.Context, cockpitsvc.UpgradePlan, string) error {
	if f.fail {
		return errors.New("boom")
	}
	return nil
}

type fakeCockpitApprovals struct {
	accept string
}

func (f *fakeCockpitApprovals) VerifyApproval(_ context.Context, _, _, _, _, approvalID string) error {
	if approvalID != "" && approvalID == f.accept {
		return nil
	}
	return cockpitsvc.ErrApprovalRequired
}

type fakeCockpitCheckpoints struct {
	og *opsguard.Service
}

func (f *fakeCockpitCheckpoints) CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error) {
	cp, err := f.og.CreateCheckpoint(ctx, "cockpitsvc", opsguard.CreateCheckpointInput{
		ProjectID: projectID, NodeID: nodeID, Title: title, Kind: opsguard.KindManual, Summary: summary, Files: files,
	})
	if err != nil {
		return "", err
	}
	return cp.ID, nil
}

func newCockpitAPIHarness(t *testing.T, withService bool) (*apiTestHarness, *fakeCockpitApplier, *fakeCockpitApprovals, *http.Cookie, string, *http.Cookie, string) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv(vault.MasterKeyEnvVar, "")

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	outbox, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	og, err := opsguard.New(opsguard.Config{Store: st, Audit: aud, Outbox: outbox})
	if err != nil {
		t.Fatal(err)
	}
	h := &apiTestHarness{
		store:   st,
		audit:   aud,
		nodeHub: hub.NewHub(filepath.Join(dataDir, "projects")),
		now:     time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
	}
	authSvc, err := auth.NewService(ctx, st, v, aud, auth.Config{
		DataDir: dataDir,
		Argon2:  auth.Argon2Params{Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32},
		Now:     func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.auth = authSvc

	applier := &fakeCockpitApplier{available: true}
	approvals := &fakeCockpitApprovals{accept: "appr-ok"}
	var cockpitSvc *cockpitsvc.Service
	if withService {
		cockpitSvc, err = cockpitsvc.New(cockpitsvc.Config{
			Store: st, Audit: aud, Outbox: outbox, Secrets: v,
			Checkpoints: &fakeCockpitCheckpoints{og: og}, Approvals: approvals, Applier: applier,
			AllowLoopbackHTTP: true, Now: func() time.Time { return h.now },
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	srv, err := NewServer(Dependencies{
		Store: st, Audit: aud, Auth: authSvc, NodeHub: h.nodeHub, Cockpit: cockpitSvc,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server = srv

	setupTok, _, err := authSvc.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	admRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]string{
		"setup_token": setupTok,
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	}, nil, nil)
	if admRec.Code != http.StatusOK {
		t.Fatalf("setup admin failed: %d %s", admRec.Code, admRec.Body.String())
	}
	admCookie := extractSessionCookie(t, admRec)
	admCSRF := decodeMap(t, admRec)["csrf_token"].(string)

	createRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]string{
		"username": "operator",
		"password": "StrongOperPassword!2026",
		"role":     auth.RoleOperator,
	}, admCookie, map[string]string{auth.CSRFHeaderName: admCSRF})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create operator failed: %d %s", createRec.Code, createRec.Body.String())
	}
	opRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]string{
		"username": "operator",
		"password": "StrongOperPassword!2026",
	}, nil, nil)
	if opRec.Code != http.StatusOK {
		t.Fatalf("login operator failed: %d %s", opRec.Code, opRec.Body.String())
	}
	opCookie := extractSessionCookie(t, opRec)
	opCSRF := decodeMap(t, opRec)["csrf_token"].(string)

	return h, applier, approvals, admCookie, admCSRF, opCookie, opCSRF
}

func TestCockpitAPIAuthRBACValidationAndUnavailable(t *testing.T) {
	// Unavailable service -> 503.
	hNil, _, _, admNil, csrfNil, _, _ := newCockpitAPIHarness(t, false)
	for _, p := range []string{"/api/v2/cockpit", "/api/v2/cockpit/status", "/api/v2/cockpit/charts?metric=cpu_percent&window=1h", "/api/v2/cockpit/services", "/api/v2/cockpit/upgrades", "/api/v2/cockpit/gateways", "/api/v2/usage-export"} {
		rec := hNil.doJSON(t, http.MethodGet, p, nil, admNil, nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET %s with nil cockpit: expected 503, got %d", p, rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s missing no-store header", p)
		}
	}
	recPostNil := hNil.doJSON(t, http.MethodPost, "/api/v2/cockpit/services", map[string]string{}, admNil, map[string]string{auth.CSRFHeaderName: csrfNil})
	if recPostNil.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", recPostNil.Code)
	}

	h, _, _, adm, admCSRF, op, opCSRF := newCockpitAPIHarness(t, true)
	// Bearer/MCP auth header rejected with 401.
	for _, p := range []string{"/api/v2/cockpit", "/api/v2/cockpit/status", "/api/v2/usage-export", "/api/v2/usage-export/download"} {
		rec := h.doJSON(t, http.MethodGet, p, nil, adm, map[string]string{"Authorization": "Bearer fake"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s with Bearer header: expected 401, got %d", p, rec.Code)
		}
	}
	// Wrong methods -> 405, unknown subpaths -> 404.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit", nil, adm, map[string]string{auth.CSRFHeaderName: admCSRF}); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/status", nil, adm, map[string]string{auth.CSRFHeaderName: admCSRF}); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/unknown", nil, adm, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/usage-export/unknown", nil, adm, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/usage-export/download", nil, adm, map[string]string{auth.CSRFHeaderName: admCSRF}); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	// Operator cannot mutate.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services", map[string]string{}, op, map[string]string{auth.CSRFHeaderName: opCSRF}); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST services: expected 403, got %d", rec.Code)
	}
	// Query validation, ForceQuery, limit bounds, unknown JSON fields, trailing tokens, 1 MiB body -> 413.
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/services?limit=201", nil, op, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=201: expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit?", nil, op, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("ForceQuery: expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/charts?metric=bad&window=1h", nil, op, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad metric: expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services", `{"project_id":"p1","node_id":"n1","unit_name":"nginx.service","extra":1}`, adm, map[string]string{auth.CSRFHeaderName: admCSRF}); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services", `{"project_id":"p1","node_id":"n1","unit_name":"nginx.service"}{}`, adm, map[string]string{auth.CSRFHeaderName: admCSRF}); rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing token: expected 400, got %d", rec.Code)
	}
	big := `{"project_id":"` + strings.Repeat("a", maxJSONBytes+64) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v2/cockpit/services", bytes.NewBufferString(big))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeaderName, admCSRF)
	req.AddCookie(adm)
	recBig := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(recBig, req)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: expected 413, got %d", recBig.Code)
	}
	// Error map completeness check.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{cockpitsvc.ErrAntiLockout, http.StatusUnprocessableEntity},
		{cockpitsvc.ErrGatewayDisabled, http.StatusUnprocessableEntity},
		{cockpitsvc.ErrCleanRoomViolation, http.StatusUnprocessableEntity},
		{cockpitsvc.ErrOverflow, http.StatusUnprocessableEntity},
		{cockpitsvc.ErrInvalidInput, http.StatusBadRequest},
		{cockpitsvc.ErrNotFound, http.StatusNotFound},
		{cockpitsvc.ErrApprovalRequired, http.StatusConflict},
		{cockpitsvc.ErrConflict, http.StatusConflict},
		{cockpitsvc.ErrCapExceeded, http.StatusConflict},
		{cockpitsvc.ErrRuntimeUnavailable, http.StatusServiceUnavailable},
		{cockpitsvc.ErrCheckpointUnavailable, http.StatusServiceUnavailable},
		{cockpitsvc.ErrVaultUnavailable, http.StatusServiceUnavailable},
		{cockpitsvc.ErrApplierFailed, http.StatusBadGateway},
		{errors.New("other"), http.StatusInternalServerError},
	} {
		w := httptest.NewRecorder()
		writeCockpitError(w, tc.err)
		if w.Code != tc.want {
			t.Fatalf("err %v: expected %d, got %d", tc.err, tc.want, w.Code)
		}
	}
	if sanitizeDownloadSlug("ACME-1") != "acme-1" || sanitizeDownloadSlug("a\r\nb") != "default" {
		t.Fatal("sanitizeDownloadSlug failed")
	}
}

func TestCockpitAPIServicesUpgradesGatewaysAndUsageExport(t *testing.T) {
	ctx := context.Background()
	h, applier, _, adm, admCSRF, op, _ := newCockpitAPIHarness(t, true)
	csrfHdr := map[string]string{auth.CSRFHeaderName: admCSRF}

	// Seed telemetry for charts and usage export.
	ts := h.now.Add(-15 * time.Minute)
	_, err := h.store.WriterDB().ExecContext(ctx,
		`INSERT INTO ai_provider_usage(scope,provider_id,provider_kind,model,total_tokens,estimated_cost_usd,recorded_at)
		 VALUES (?,?,?,?,?,?,?)`,
		"chat", "prov-a", "openai_compat", "model-x", 30, 0.5, ts.Format(time.RFC3339),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Overview, status, charts.
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit", nil, op, nil); rec.Code != http.StatusOK {
		t.Fatalf("overview: got %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/status", nil, op, nil); rec.Code != http.StatusOK {
		t.Fatalf("status: got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/charts?metric=ai_cost_usd&window=1h", nil, op, nil); rec.Code != http.StatusOK {
		t.Fatalf("charts: got %d %s", rec.Code, rec.Body.String())
	}

	// Service units: sshd.service anti-lockout -> 422 (never 401), nginx reload -> 200, restart 409 -> 200, delete -> 200.
	recSSH := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services", map[string]any{
		"id": "svc-ssh", "project_id": "proj-1", "node_id": "node-1", "unit_name": "sshd.service", "display_name": "SSH",
	}, adm, csrfHdr)
	if recSSH.Code != http.StatusCreated {
		t.Fatalf("register sshd: got %d %s", recSSH.Code, recSSH.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services/svc-ssh/action", map[string]any{
		"action": "restart", "approval_id": "appr-ok",
	}, adm, csrfHdr); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("sshd anti-lockout: expected 422, got %d %s", rec.Code, rec.Body.String())
	}
	recWeb := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services", map[string]any{
		"id": "svc-web", "project_id": "proj-1", "node_id": "node-1", "unit_name": "nginx.service", "display_name": "Web",
	}, adm, csrfHdr)
	if recWeb.Code != http.StatusCreated {
		t.Fatalf("register nginx: got %d %s", recWeb.Code, recWeb.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services/svc-web/action", map[string]any{"action": "reload"}, adm, csrfHdr); rec.Code != http.StatusOK {
		t.Fatalf("nginx reload: expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services/svc-web/action", map[string]any{"action": "restart"}, adm, csrfHdr); rec.Code != http.StatusConflict {
		t.Fatalf("nginx restart unapproved: expected 409, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services/svc-web/action", map[string]any{"action": "restart", "approval_id": "appr-ok"}, adm, csrfHdr); rec.Code != http.StatusOK {
		t.Fatalf("nginx restart approved: expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	applier.fail = true
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/services/svc-web/action", map[string]any{"action": "reload"}, adm, csrfHdr); rec.Code != http.StatusBadGateway {
		t.Fatalf("nginx applier fail: expected 502, got %d", rec.Code)
	}
	applier.fail = false
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/services", nil, op, nil); rec.Code != http.StatusOK {
		t.Fatalf("list services: got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/cockpit/services/svc-ssh", nil, adm, csrfHdr); rec.Code != http.StatusOK {
		t.Fatalf("delete service: got %d", rec.Code)
	}

	// Upgrade plans: create -> apply 409 -> apply 200 -> delete 409 -> create+delete 200.
	recUpg := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/upgrades", map[string]any{
		"id": "upg-1", "project_id": "proj-1", "node_id": "node-1", "mode": "security_only", "reboot_policy": "never", "packages": []string{"nginx"},
	}, adm, csrfHdr)
	if recUpg.Code != http.StatusCreated {
		t.Fatalf("create upgrade: got %d %s", recUpg.Code, recUpg.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/upgrades/upg-1/apply", map[string]any{}, adm, csrfHdr); rec.Code != http.StatusConflict {
		t.Fatalf("apply unapproved: expected 409, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/upgrades/upg-1/apply", map[string]any{"approval_id": "appr-ok"}, adm, csrfHdr); rec.Code != http.StatusOK {
		t.Fatalf("apply approved: expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/cockpit/upgrades/upg-1", nil, adm, csrfHdr); rec.Code != http.StatusConflict {
		t.Fatalf("delete applied: expected 409, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/upgrades", nil, op, nil); rec.Code != http.StatusOK {
		t.Fatalf("list upgrades: got %d", rec.Code)
	}

	// Fake LiteLLM server returning 401 on /v1/models -> API probe must return HTTP 200 (never 401)!
	secretVal := "sk-cockpit-api-sentinel-99"
	gwStatus := http.StatusUnauthorized
	fakeGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		if r.URL.Path == "/v1/models" {
			w.WriteHeader(gwStatus)
			if gwStatus == http.StatusOK {
				_, _ = w.Write([]byte(`{"data":[{"id":"gpt-demo"}]}`))
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer fakeGW.Close()

	recGW := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/gateways", map[string]any{
		"id": "gw-1", "kind": "litellm", "display_name": "Demo GW", "base_url": fakeGW.URL, "api_key": secretVal, "allow_loopback_http": true,
	}, adm, csrfHdr)
	if recGW.Code != http.StatusCreated || strings.Contains(recGW.Body.String(), secretVal) || strings.Contains(recGW.Body.String(), fakeGW.URL) {
		t.Fatalf("create gateway failed or leaked: code=%d body=%s", recGW.Code, recGW.Body.String())
	}
	recProbe401 := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe", map[string]any{"timeout_ms": 2000}, adm, csrfHdr)
	if recProbe401.Code != http.StatusOK {
		t.Fatalf("upstream 401 probe must return HTTP 200, got %d %s", recProbe401.Code, recProbe401.Body.String())
	}
	if pr := decodeMap(t, recProbe401)["result"].(map[string]any); pr["ok"] != false || pr["error_class"] != "auth_error" {
		t.Fatalf("unexpected probe result on upstream 401: %+v", pr)
	}
	gwStatus = http.StatusOK
	recProbeOK := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe", nil, adm, csrfHdr)
	if recProbeOK.Code != http.StatusOK {
		t.Fatalf("probe ok: got %d", recProbeOK.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/cockpit/gateways/gw-1", map[string]any{"display_name": "Renamed GW", "enabled": false}, adm, csrfHdr); rec.Code != http.StatusOK {
		t.Fatalf("patch gw: got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/cockpit/gateways/gw-1/probe", nil, adm, csrfHdr); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("probe disabled gw: expected 422, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/cockpit/gateways", nil, op, nil); rec.Code != http.StatusOK {
		t.Fatalf("list gw: got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/cockpit/gateways/gw-1", nil, adm, csrfHdr); rec.Code != http.StatusOK {
		t.Fatalf("delete gw: got %d", rec.Code)
	}

	// Usage export: POST metadata + raw unwrapped JSON/CSV downloads.
	pStart := h.now.Add(-2 * time.Hour).Format(time.RFC3339)
	pEnd := h.now.Format(time.RFC3339)
	recExp := h.doJSON(t, http.MethodPost, "/api/v2/usage-export", map[string]any{
		"tenant_id": "acme", "period_start": pStart, "period_end": pEnd, "format": "json",
	}, adm, csrfHdr)
	if recExp.Code != http.StatusCreated {
		t.Fatalf("create usage export: got %d %s", recExp.Code, recExp.Body.String())
	}
	wantHash := decodeMap(t, recExp)["content_hash"].(string)

	dlJSON := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v2/usage-export/download?format=json&tenant_id=acme&period_start=%s&period_end=%s", pStart, pEnd), nil, op, nil)
	if dlJSON.Code != http.StatusOK {
		t.Fatalf("download json: got %d %s", dlJSON.Code, dlJSON.Body.String())
	}
	sum := sha256.Sum256(dlJSON.Body.Bytes())
	if hex.EncodeToString(sum[:]) != wantHash || dlJSON.Header().Get("X-Synapse-Content-SHA256") != wantHash {
		t.Fatalf("content hash mismatch on raw json download")
	}
	if dlJSON.Header().Get("X-Content-Type-Options") != "nosniff" || dlJSON.Header().Get("Cache-Control") != "no-store" || strings.ContainsAny(dlJSON.Header().Get("Content-Disposition"), "\r\n") {
		t.Fatalf("missing security headers on download: %+v", dlJSON.Header())
	}
	var doc map[string]any
	if err := json.Unmarshal(dlJSON.Body.Bytes(), &doc); err != nil || doc["schema_version"] != cockpitsvc.UsageExportSchemaVersion {
		t.Fatalf("download json must be raw unwrapped document: %s", dlJSON.Body.String())
	}
	dlCSV := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v2/usage-export/download?format=csv&tenant_id=acme&period_start=%s&period_end=%s", pStart, pEnd), nil, op, nil)
	if dlCSV.Code != http.StatusOK || !strings.HasPrefix(dlCSV.Body.String(), "tenant_id,period_start,period_end,") {
		t.Fatalf("download csv failed: code=%d body=%s", dlCSV.Code, dlCSV.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/usage-export?tenant_id=acme&limit=5", nil, op, nil); rec.Code != http.StatusOK {
		t.Fatalf("list usage exports: got %d", rec.Code)
	}
}
