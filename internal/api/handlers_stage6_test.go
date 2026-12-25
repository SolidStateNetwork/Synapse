package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

type stubStage6Applier struct {
	failApply   error
	blueprintOp int
	updateOp    int
}

func (a *stubStage6Applier) ApplyBlueprint(context.Context, stage6svc.BlueprintApplySpec) error {
	a.blueprintOp++
	return a.failApply
}
func (a *stubStage6Applier) UndeployBlueprint(context.Context, stage6svc.BlueprintApplySpec) error {
	a.blueprintOp++
	return a.failApply
}
func (a *stubStage6Applier) ApplyUpdate(context.Context, stage6svc.UpdateApplySpec) error {
	a.updateOp++
	return a.failApply
}

type stubStage6Checkpoints struct{}

func (stubStage6Checkpoints) CreatePreFlightCheckpoint(_ context.Context, _, _, _, _ string, _ []string) (string, error) {
	return "chk-stage6-test-1", nil
}

type stubStage6Approvals struct{ allow bool }

func (a stubStage6Approvals) VerifyApproval(_ context.Context, check stage6svc.ApprovalCheck) error {
	if a.allow && check.ApprovalID == "apr-valid-1" {
		return nil
	}
	return stage6svc.ErrApprovalRequired
}

type stubStage6Verifier struct{}

func (stubStage6Verifier) VerifyDetached(_, sigBytes []byte) (string, error) {
	if strings.Contains(string(sigBytes), "BADSIG") {
		return "", errors.New("bad sig")
	}
	return "Ed", nil
}

type stage6APIFixture struct {
	h           *apiTestHarness
	adminCookie *http.Cookie
	adminCSRF   string
	opCookie    *http.Cookie
	opCSRF      string
	applier     *stubStage6Applier
	approvals   *stubStage6Approvals
	svc         *stage6svc.Service
	now         time.Time
}

func newStage6APIFixture(t *testing.T, wireStage6 bool) *stage6APIFixture {
	t.Helper()
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	f := &stage6APIFixture{
		h:           h,
		adminCookie: adminCookie,
		adminCSRF:   adminCSRF,
		opCookie:    opCookie,
		opCSRF:      opCSRF,
		applier:     &stubStage6Applier{},
		approvals:   &stubStage6Approvals{allow: true},
		now:         time.Now().UTC(),
	}
	if wireStage6 {
		outbox, err := events.New(h.store, events.Config{})
		if err != nil {
			t.Fatal(err)
		}
		v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
		if err != nil {
			t.Fatal(err)
		}
		svc, err := stage6svc.New(stage6svc.Config{
			Store:       h.store,
			Audit:       h.audit,
			Outbox:      outbox,
			Secrets:     v,
			Checkpoints: stubStage6Checkpoints{},
			Applier:     f.applier,
			Verifier:    stubStage6Verifier{},
			Approvals:   f.approvals,
			DataDir:     h.store.DataDir(),
			Now:         func() time.Time { return f.now },
		})
		if err != nil {
			t.Fatal(err)
		}
		f.svc = svc
		srv, err := NewServer(Dependencies{
			Store: h.store, Audit: h.audit, Auth: h.auth, NodeHub: h.nodeHub, Stage6: svc,
		})
		if err != nil {
			t.Fatal(err)
		}
		srv.stage6MutationTimeoutOverride = 5 * time.Second
		h.server = srv
	}
	return f
}

func (f *stage6APIFixture) adminHdr() map[string]string {
	return map[string]string{auth.CSRFHeaderName: f.adminCSRF}
}

func (f *stage6APIFixture) opHdr() map[string]string {
	return map[string]string{auth.CSRFHeaderName: f.opCSRF}
}

func signWebhookBody(secret, ts string, raw []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestStage6UnconfiguredAndAuthGuards(t *testing.T) {
	f := newStage6APIFixture(t, false)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/blueprints"},
		{http.MethodPost, "/api/v2/blueprints/health-beacon-4060/deploy"},
		{http.MethodGet, "/api/v2/playbooks"},
		{http.MethodGet, "/api/v2/playbooks/webhook"},
		{http.MethodGet, "/api/v2/system-update"},
		{http.MethodGet, "/api/v2/projects/proj-1/lexicon"},
	} {
		rec := f.h.doJSON(t, tc.method, tc.path, nil, f.adminCookie, f.adminHdr())
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil Stage6 %s %s = %d, want 503", tc.method, tc.path, rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected Cache-Control: no-store on %s %s", tc.method, tc.path)
		}
		// Unauthenticated -> 401
		if urec := f.h.doJSON(t, tc.method, tc.path, nil, nil, nil); urec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d, want 401", tc.method, tc.path, urec.Code)
		}
		// MCP/Bearer exclusion -> 401 even with valid admin cookie
		mcpHdr := map[string]string{"X-Synapse-MCP-Key": "k", auth.CSRFHeaderName: f.adminCSRF}
		if mrec := f.h.doJSON(t, tc.method, tc.path, nil, f.adminCookie, mcpHdr); mrec.Code != http.StatusUnauthorized {
			t.Fatalf("mcp hdr %s %s = %d, want 401", tc.method, tc.path, mrec.Code)
		}
		bearerHdr := map[string]string{"Authorization": "Bearer fake", auth.CSRFHeaderName: f.adminCSRF}
		if brec := f.h.doJSON(t, tc.method, tc.path, nil, f.adminCookie, bearerHdr); brec.Code != http.StatusUnauthorized {
			t.Fatalf("bearer hdr %s %s = %d, want 401", tc.method, tc.path, brec.Code)
		}
	}
	// Webhook POST with signature header when Stage6 nil -> 503
	whSigHdr := map[string]string{"X-Synapse-Signature": strings.Repeat("a", 64), "X-Synapse-Timestamp": "1700000000"}
	if rec := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", map[string]any{"playbook_id": "pb-1"}, nil, whSigHdr); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil Stage6 HMAC webhook = %d, want 503", rec.Code)
	}
	// Webhook POST without signature header when Stage6 nil (admin) -> 503
	if rec := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", map[string]any{"playbook_id": "pb-1"}, f.adminCookie, f.adminHdr()); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil Stage6 session webhook = %d, want 503", rec.Code)
	}
	// Webhook POST without signature header and with Bearer header -> 401
	if rec := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", map[string]any{"playbook_id": "pb-1"}, f.adminCookie, map[string]string{"Authorization": "Bearer fake"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("webhook bearer = %d, want 401", rec.Code)
	}
}

func TestStage6BlueprintsAPI(t *testing.T) {
	f := newStage6APIFixture(t, true)
	// GET returns non-nil arrays
	rec := f.h.doJSON(t, http.MethodGet, "/api/v2/blueprints?limit=999", nil, f.opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"stage6"`) || !strings.Contains(rec.Body.String(), `"deployments":[]`) || !strings.Contains(rec.Body.String(), `"active_cartridges":[]`) {
		t.Fatalf("GET blueprints = %d %s", rec.Code, rec.Body.String())
	}
	// Method not allowed, bad query, unknown subpath
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /blueprints = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/blueprints?limit=0", nil, f.adminCookie, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("bad limit = %d, want 400", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/blueprints?bogus=1", nil, f.adminCookie, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown query = %d, want 400", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/blueprints/bp-1/deploy", nil, f.adminCookie, nil); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET deploy = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-1/unknown", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusNotFound {
		t.Fatalf("unknown blueprint subpath = %d, want 404", r.Code)
	}
	// Operator forbidden, missing CSRF forbidden
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/deploy", map[string]any{}, f.opCookie, f.opHdr()); r.Code != http.StatusForbidden {
		t.Fatalf("op deploy = %d, want 403", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/deploy", map[string]any{}, f.adminCookie, nil); r.Code != http.StatusForbidden {
		t.Fatalf("no csrf deploy = %d, want 403", r.Code)
	}
	// TIER_3 without approval -> 409, with valid approval -> 200, then undeploy -> 200
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/deploy", map[string]any{}, f.adminCookie, f.adminHdr()); r.Code != http.StatusConflict {
		t.Fatalf("tier3 no approval = %d, want 409", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/deploy", map[string]any{"approval_id": "apr-valid-1"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"stage6"`) || !strings.Contains(r.Body.String(), `"deployed"`) {
		t.Fatalf("tier3 deploy = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/deploy", `{"unknown":1}`, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/undeploy", map[string]any{"approval_id": "apr-valid-1"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"undeployed"`) {
		t.Fatalf("tier3 undeploy = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/undeploy", `null`, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("null undeploy = %d, want 400", r.Code)
	}
}

func TestStage6PlaybooksAndWebhooksAPI(t *testing.T) {
	f := newStage6APIFixture(t, true)
	// Oversized JSON body -> 413
	big := `{"id":"pb-big","name":"` + strings.Repeat("x", maxJSONBytes) + `"}`
	reqBig := httptest.NewRequest(http.MethodPost, "/api/v2/playbooks", bytes.NewBufferString(big))
	reqBig.Header.Set("Content-Type", "application/json")
	reqBig.Header.Set(auth.CSRFHeaderName, f.adminCSRF)
	reqBig.AddCookie(f.adminCookie)
	recBig := httptest.NewRecorder()
	f.h.server.Handler().ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body = %d, want 413", recBig.Code)
	}
	// List empty non-nil []
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/playbooks", nil, f.opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"playbooks":[]`) {
		t.Fatalf("GET playbooks = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodDelete, "/api/v2/playbooks", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /playbooks = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/playbooks/pb-1/extra/sub/x", nil, f.adminCookie, nil); r.Code != http.StatusNotFound {
		t.Fatalf("extra playbook path = %d, want 404", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/playbooks/pb-1//run", nil, f.adminCookie, nil); r.Code != http.StatusNotFound {
		t.Fatalf("empty segment = %d, want 404", r.Code)
	}
	// Cycle detection -> 422
	cyc := map[string]any{
		"id": "pb-cyc", "name": "Cycle", "enabled": true,
		"steps": []map[string]any{
			{"id": "a", "action": "noop_gate", "on_success": "b"},
			{"id": "b", "action": "noop_gate", "on_success": "a"},
		},
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks", cyc, f.adminCookie, f.adminHdr()); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cycle playbook = %d, want 422", r.Code)
	}
	// Create -> 201, trailing token -> 400
	pb := map[string]any{
		"id": "pb-smoke", "name": "Smoke", "enabled": true,
		"steps": []map[string]any{{"id": "s1", "action": "audit_note", "note": "ok"}},
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks", pb, f.adminCookie, f.adminHdr()); r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), `"mode":"stage6"`) {
		t.Fatalf("create playbook = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks", `{"id":"x"}{}`, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("trailing token = %d, want 400", r.Code)
	}
	// GET, PUT mismatch 400, PATCH 200, manual run 200, method not allowed
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/playbooks/pb-smoke", nil, f.opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"runs":[]`) {
		t.Fatalf("GET playbook = %d %s", r.Code, r.Body.String())
	}
	pbMismatch := map[string]any{"id": "other", "name": "X", "enabled": true, "steps": pb["steps"]}
	if r := f.h.doJSON(t, http.MethodPut, "/api/v2/playbooks/pb-smoke", pbMismatch, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("PUT id mismatch = %d, want 400", r.Code)
	}
	pbPatch := map[string]any{"name": "Smoke Updated", "enabled": true, "steps": pb["steps"]}
	if r := f.h.doJSON(t, http.MethodPatch, "/api/v2/playbooks/pb-smoke", pbPatch, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("PATCH playbook = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/pb-smoke", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /playbooks/{id} = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/playbooks/pb-smoke/run", nil, f.adminCookie, nil); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /run = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/pb-smoke/run", map[string]any{}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("manual run = %d %s", r.Code, r.Body.String())
	}
	// GET webhook descriptor
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/playbooks/webhook", nil, f.opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"stage6"`) || !strings.Contains(r.Body.String(), "HMAC-SHA256") {
		t.Fatalf("GET webhook = %d %s", r.Code, r.Body.String())
	}
	// Rotate secret
	rotRec := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/pb-smoke/webhook/rotate", map[string]any{}, f.adminCookie, f.adminHdr())
	var rot struct {
		Secret string `json:"secret"`
	}
	if rotRec.Code != http.StatusOK || json.Unmarshal(rotRec.Body.Bytes(), &rot) != nil || rot.Secret == "" {
		t.Fatalf("rotate webhook = %d %s", rotRec.Code, rotRec.Body.String())
	}
	// Query string rejected: 401 unauthenticated (auth-first F-05), 400 authenticated admin
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook?secret=nope", `{"playbook_id":"pb-smoke"}`, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("unauth webhook raw query = %d, want 401", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook?secret=nope", `{"playbook_id":"pb-smoke"}`, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("admin webhook raw query = %d, want 400", r.Code)
	}
	// Duplicate signature header -> 401
	reqDup := httptest.NewRequest(http.MethodPost, "/api/v2/playbooks/webhook", bytes.NewBufferString(`{"playbook_id":"pb-smoke"}`))
	reqDup.Header.Add("X-Synapse-Signature", strings.Repeat("a", 64))
	reqDup.Header.Add("X-Synapse-Signature", strings.Repeat("b", 64))
	recDup := httptest.NewRecorder()
	f.h.server.Handler().ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusUnauthorized {
		t.Fatalf("dup sig header = %d, want 401", recDup.Code)
	}
	// Valid HMAC -> 200; replay -> 401; forged with valid admin cookie -> 401 (never falls back!)
	ts := strconv.FormatInt(f.now.Unix(), 10)
	rawBody := []byte(`{"playbook_id":"pb-smoke","event":"push"}`)
	sig := signWebhookBody(rot.Secret, ts, rawBody)
	hdr := map[string]string{"X-Synapse-Signature": sig, "X-Synapse-Timestamp": ts}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", string(rawBody), nil, hdr); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"stage6"`) {
		t.Fatalf("valid HMAC webhook = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", string(rawBody), nil, hdr); r.Code != http.StatusUnauthorized {
		t.Fatalf("replayed HMAC webhook = %d, want 401", r.Code)
	}
	badHdr := map[string]string{"X-Synapse-Signature": strings.Repeat("f", 64), "X-Synapse-Timestamp": ts}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", string(rawBody), f.adminCookie, badHdr); r.Code != http.StatusUnauthorized {
		t.Fatalf("forged HMAC with admin cookie = %d, want 401", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", `{bad`, f.adminCookie, badHdr); r.Code != http.StatusUnauthorized {
		t.Fatalf("malformed HMAC body = %d, want 401", r.Code)
	}
	// R16: body containing webhook_secret with valid HMAC -> 400
	secBody := []byte(`{"playbook_id":"pb-smoke","webhook_` + `secret":"x"}`)
	secHdr := map[string]string{"X-Synapse-Signature": signWebhookBody(rot.Secret, ts, secBody), "X-Synapse-Timestamp": ts}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", string(secBody), nil, secHdr); r.Code != http.StatusBadRequest {
		t.Fatalf("R16 webhook_secret in HMAC body = %d, want 400", r.Code)
	}
	// Session mode webhook (admin+CSRF) -> 200; with webhook_secret -> 400
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", map[string]any{"playbook_id": "pb-smoke"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("session webhook = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", map[string]any{"playbook_id": "pb-smoke", "webhook_secret": "x"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("session webhook_secret = %d, want 400", r.Code)
	}
	// DELETE playbook -> 200, missing -> 404
	if r := f.h.doJSON(t, http.MethodDelete, "/api/v2/playbooks/pb-smoke", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("DELETE playbook = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodDelete, "/api/v2/playbooks/pb-smoke", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing playbook = %d, want 404", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodDelete, "/api/v2/playbooks/webhook", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /webhook = %d, want 405", r.Code)
	}
}

func TestStage6SystemUpdateAPIAndErrorMappings(t *testing.T) {
	f := newStage6APIFixture(t, true)
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/system-update", nil, f.opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"recent_plans":[]`) {
		t.Fatalf("GET system-update = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodDelete, "/api/v2/system-update", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE system-update = %d, want 405", r.Code)
	}
	payload := []byte("release-bytes-v260")
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])
	goodURL := "https://releases.example.test/synapse.tar.gz"
	goodSig := "untrusted comment: test\nRWRok\ntrusted comment: ok\nOK=="
	badSig := "untrusted comment: test\nBADSIG\ntrusted comment: bad\nBAD=="

	// Plain HTTP check -> 422
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "check", "artifact_url": "http://releases.example.test/a", "artifact_sha256": shaHex,
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("http check = %d, want 422", r.Code)
	}
	// Bad signature check -> 422
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "check", "artifact_url": goodURL, "artifact_sha256": shaHex, "signature": badSig, "payload": payload,
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad sig check = %d, want 422", r.Code)
	}
	// Valid check -> 200
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "check", "artifact_url": goodURL, "artifact_sha256": shaHex, "signature": goodSig, "payload": payload,
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("valid check = %d %s", r.Code, r.Body.String())
	}
	// Missing multi-node canary_node_id on plan -> 422
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "plan", "id": "upd-no-canary", "target_kind": "fleet", "target_version": "2.6.0",
		"target_nodes": []string{"n1", "n2"}, "artifact_url": goodURL, "artifact_sha256": shaHex,
		"signature": goodSig, "payload": payload,
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("plan missing canary = %d, want 422", r.Code)
	}
	// Signed fleet plan -> 200
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "plan", "id": "upd-fleet-1", "target_kind": "fleet", "target_version": "2.6.0",
		"target_nodes": []string{"n1", "n2"}, "canary_node_id": "n1",
		"artifact_url": goodURL, "artifact_sha256": shaHex, "signature": goodSig, "payload": payload,
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("plan fleet = %d %s", r.Code, r.Body.String())
	}
	// R7: fleet before canary -> 409
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "apply", "id": "upd-fleet-1", "stage": "fleet", "approval_id": "apr-valid-1",
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusConflict {
		t.Fatalf("fleet before canary = %d, want 409", r.Code)
	}
	// Canary -> 200 -> Fleet -> 200
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "apply", "plan_id": "upd-fleet-1", "stage": "canary", "approval_id": "apr-valid-1",
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("canary apply = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "apply", "plan_id": "upd-fleet-1", "stage": "fleet", "approval_id": "apr-valid-1",
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"stage6"`) {
		t.Fatalf("fleet apply = %d %s", r.Code, r.Body.String())
	}
	// Unknown action -> 400
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{"action": "bogus"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown action = %d, want 400", r.Code)
	}
	// Direct writeStage6Error branch coverage
	for _, tc := range []struct {
		err  error
		want int
	}{
		{stage6svc.ErrCapacityExceeded, http.StatusConflict},
		{stage6svc.ErrProtectedCartridge, http.StatusConflict},
		{stage6svc.ErrCheckpointUnavailable, http.StatusServiceUnavailable},
		{stage6svc.ErrVaultUnavailable, http.StatusServiceUnavailable},
		{errors.New("boom"), http.StatusInternalServerError},
	} {
		w := httptest.NewRecorder()
		writeStage6Error(w, tc.err)
		if w.Code != tc.want {
			t.Fatalf("writeStage6Error(%v) = %d, want %d", tc.err, w.Code, tc.want)
		}
	}
}
