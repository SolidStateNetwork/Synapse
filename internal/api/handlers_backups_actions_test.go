package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/backup"
)

type inProcessBackupCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
	callErr   error
}

func newInProcessBackupCaller(t *testing.T, pbsClient *http.Client, nowFn func() time.Time) *inProcessBackupCaller {
	t.Helper()
	const tok = "inproc-backup-module-token"
	eng, err := backup.New(backup.Config{Version: backup.ModuleVersion, ModuleToken: tok, Clock: nowFn, HTTPClient: pbsClient})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcessBackupCaller{available: true, token: tok, handler: eng.Handler()}
}

func (c *inProcessBackupCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcessBackupCaller) setCallErr(err error) {
	c.mu.Lock()
	c.callErr = err
	c.mu.Unlock()
}

func (c *inProcessBackupCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcessBackupCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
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
	req := httptest.NewRequestWithContext(ctx, method, "http://backup.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type backupsAPITestEnv struct {
	h      *apiTestHarness
	vault  *vault.Vault
	outbox *events.Outbox
	caller *inProcessBackupCaller
	svc    *backupsvc.Service
	pbsSrv *httptest.Server
	pbsMu  sync.Mutex
	pbsFn  func(w http.ResponseWriter, r *http.Request)
}

func newBackupsAPITestEnv(t *testing.T, allowLoopback bool) *backupsAPITestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	env := &backupsAPITestEnv{h: h}
	env.pbsSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.pbsMu.Lock()
		fn := env.pbsFn
		env.pbsMu.Unlock()
		if fn == nil {
			http.Error(w, "unconfigured", http.StatusInternalServerError)
			return
		}
		fn(w, r)
	}))
	t.Cleanup(env.pbsSrv.Close)

	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	caller := newInProcessBackupCaller(t, env.pbsSrv.Client(), func() time.Time { return h.now })
	svc, err := backupsvc.New(backupsvc.Config{
		Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller,
		Secrets: v, Subkeys: v, DataDir: h.store.DataDir(),
		Clock: func() time.Time { return h.now }, AllowLoopbackPBSHTTP: allowLoopback,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Backups = svc
	env.vault, env.outbox, env.caller, env.svc = v, ob, caller, svc
	return env
}

func (e *backupsAPITestEnv) setPBS(fn func(w http.ResponseWriter, r *http.Request)) {
	e.pbsMu.Lock()
	e.pbsFn = fn
	e.pbsMu.Unlock()
}

func TestBackupsHandlersOfflineZ5AndLiveActionsZeroSecretLeaks(t *testing.T) {
	env := newBackupsAPITestEnv(t, true)
	h := env.h
	adminCookie, adminCSRF, opCookie, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	const (
		projSecret    = "proj-backup-api-secret-2026"
		pbsAuthID     = "synapse@pbs!actionmon"
		pbsAuthSecret = "pbs-action-secret-token-2026"
	)
	ctx := context.Background()
	if err := env.vault.Set(ctx, vault.PurposeProjectSecrets, "project:alpha", "API_TOKEN", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(h.store.DataDir(), "projects", "alpha")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Architecture.md"), []byte("Token "+projSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var pbsHealthy atomic.Bool
	pbsHealthy.Store(true)
	env.setPBS(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PBSAPIToken="+pbsAuthID+":"+pbsAuthSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/snapshots") {
			ts := h.now.Add(-30 * time.Minute).Unix()
			state := "ok"
			if !pbsHealthy.Load() {
				state = "failed"
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"backup-time":%d,"verification":{"state":%q}}]}`, ts, state)
			return
		}
		if strings.Contains(r.URL.Path, "/tasks") {
			st := "OK"
			if !pbsHealthy.Load() {
				st = "verification failed"
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"status":%q}]}`, st)
			return
		}
		http.NotFound(w, r)
	})

	// 1. Z5 offline behavior: CRUD and reads work with module_available:false; actions return 503.
	env.caller.setAvailable(false)
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/backups/status", nil, opCookie, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"module_available":false`) {
		t.Fatalf("offline status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "core-api", "name": "Core API", "kind": "core_archive",
		"enabled": true, "interval_s": 3600, "drill_interval_s": 3600,
		"retain_count": 1, "include_lexicon": true,
	}, adminCookie, adminHeaders); rec.Code != http.StatusCreated {
		t.Fatalf("offline create core_archive = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "pbs-api", "name": "PBS API", "kind": "pbs_monitor",
		"enabled": true, "interval_s": 3600, "pbs_datastore": "prod-ds",
		"pbs_base_url": env.pbsSrv.URL, "pbs_auth_id": pbsAuthID, "pbs_auth_secret": pbsAuthSecret,
	}, adminCookie, adminHeaders); rec.Code != http.StatusCreated {
		t.Fatalf("offline create pbs_monitor = %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{
		"/api/v2/backups/policies/core-api/run",
		"/api/v2/backups/policies/pbs-api/verify-pbs",
		"/api/v2/backups/runs/run-deadbeef/drill",
		"/api/v2/backups/evaluate-due",
	} {
		rec := h.doJSON(t, http.MethodPost, path, map[string]any{}, adminCookie, adminHeaders)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("offline POST %s = %d %s, want 503 shadow", path, rec.Code, rec.Body.String())
		}
	}

	// 2. Non-empty / unknown JSON fields rejected on action POST routes (400).
	env.caller.setAvailable(true)
	for _, path := range []string{
		"/api/v2/backups/policies/core-api/run",
		"/api/v2/backups/policies/pbs-api/verify-pbs",
		"/api/v2/backups/runs/run-deadbeef/drill",
		"/api/v2/backups/evaluate-due",
	} {
		rec := h.doJSON(t, http.MethodPost, path, map[string]any{"extra": true}, adminCookie, adminHeaders)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("unexpected field POST %s = %d %s, want 400", path, rec.Code, rec.Body.String())
		}
	}

	// 3. Run backup -> inspect runs & run/<id> -> run restore drill -> inspect drills.
	runRec := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies/core-api/run", nil, adminCookie, adminHeaders)
	if runRec.Code != http.StatusCreated || !strings.Contains(runRec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("POST run = %d %s", runRec.Code, runRec.Body.String())
	}
	var runResp struct {
		Run struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"run"`
	}
	_ = json.Unmarshal(runRec.Body.Bytes(), &runResp)
	if runResp.Run.ID == "" || runResp.Run.Status != backupsvc.RunStatusSucceeded {
		t.Fatalf("unexpected run response: %s", runRec.Body.String())
	}

	if rec := h.doJSON(t, http.MethodGet, "/api/v2/backups/runs?policy_id=core-api&limit=10", nil, opCookie, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), runResp.Run.ID) {
		t.Fatalf("GET runs = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/backups/runs/"+runResp.Run.ID, nil, opCookie, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), runResp.Run.ID) {
		t.Fatalf("GET run by id = %d %s", rec.Code, rec.Body.String())
	}

	drillRec := h.doJSON(t, http.MethodPost, "/api/v2/backups/runs/"+runResp.Run.ID+"/drill", map[string]any{}, adminCookie, adminHeaders)
	if drillRec.Code != http.StatusCreated || !strings.Contains(drillRec.Body.String(), `"verified":true`) ||
		!strings.Contains(drillRec.Body.String(), `"sqlite_header_ok":true`) {
		t.Fatalf("POST drill = %d %s", drillRec.Code, drillRec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/backups/drills?policy_id=core-api&run_id="+runResp.Run.ID+"&limit=10", nil, opCookie, nil); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), runResp.Run.ID) {
		t.Fatalf("GET drills = %d %s", rec.Code, rec.Body.String())
	}

	// 4. VerifyPBS healthy & unhealthy -> inspect verify-results.
	vOK := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies/pbs-api/verify-pbs", map[string]any{}, adminCookie, adminHeaders)
	if vOK.Code != http.StatusCreated || !strings.Contains(vOK.Body.String(), `"healthy":true`) {
		t.Fatalf("POST verify-pbs healthy = %d %s", vOK.Code, vOK.Body.String())
	}
	h.now = h.now.Add(1 * time.Minute)
	pbsHealthy.Store(false)
	vFail := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies/pbs-api/verify-pbs", map[string]any{}, adminCookie, adminHeaders)
	if vFail.Code != http.StatusCreated || !strings.Contains(vFail.Body.String(), `"healthy":false`) {
		t.Fatalf("POST verify-pbs unhealthy = %d %s", vFail.Code, vFail.Body.String())
	}
	vrList := h.doJSON(t, http.MethodGet, "/api/v2/backups/verify-results?policy_id=pbs-api&limit=10", nil, opCookie, nil)
	if vrList.Code != http.StatusOK || !strings.Contains(vrList.Body.String(), `"pbs-api"`) {
		t.Fatalf("GET verify-results = %d %s", vrList.Code, vrList.Body.String())
	}

	// 5. EvaluateAndRunDue executes due run and prunes older run per retain_count=1.
	h.now = h.now.Add(2 * time.Hour)
	evalRec := h.doJSON(t, http.MethodPost, "/api/v2/backups/evaluate-due", map[string]any{}, adminCookie, adminHeaders)
	if evalRec.Code != http.StatusOK || !strings.Contains(evalRec.Body.String(), `"mode":"shadow"`) ||
		!strings.Contains(evalRec.Body.String(), `"pruned_run_ids":["`+runResp.Run.ID+`"]`) {
		t.Fatalf("POST evaluate-due = %d %s", evalRec.Code, evalRec.Body.String())
	}

	// 6. Unexpected module seal failure returns 502 with zero leaked internal details.
	env.caller.setCallErr(errors.New("secret internal failure " + pbsAuthSecret))
	badRun := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies/core-api/run", nil, adminCookie, adminHeaders)
	if badRun.Code != http.StatusBadGateway || strings.Contains(badRun.Body.String(), pbsAuthSecret) ||
		strings.Contains(badRun.Body.String(), "secret internal failure") {
		t.Fatalf("unexpected seal error = %d %s, want sanitized 502", badRun.Code, badRun.Body.String())
	}
	env.caller.setCallErr(nil)

	// 7. Zero plaintext PBS credentials, project secrets, or derived archive keys in responses or audit.
	rawKey, err := env.vault.DeriveSubkey(backupsvc.PurposeArchiveKeyPrefix + "core-api")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{
		projSecret,
		pbsAuthID,
		pbsAuthSecret,
		base64.StdEncoding.EncodeToString(rawKey),
		hex.EncodeToString(rawKey),
	}
	audRec := h.doJSON(t, http.MethodGet, "/api/v2/audit?limit=100", nil, adminCookie, nil)
	if audRec.Code != http.StatusOK {
		t.Fatalf("GET audit = %d %s", audRec.Code, audRec.Body.String())
	}
	combined := strings.Join([]string{
		runRec.Body.String(),
		drillRec.Body.String(),
		vOK.Body.String(),
		vFail.Body.String(),
		vrList.Body.String(),
		evalRec.Body.String(),
		badRun.Body.String(),
		audRec.Body.String(),
	}, "\n")
	for _, sec := range forbidden {
		if strings.Contains(combined, sec) {
			t.Fatalf("API response or audit log leaked secret %q", sec)
		}
	}
}
