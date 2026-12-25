package securitysvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestLAPITargetCRUDValidationAndRollback(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, true)
	noLoop := newTestEnv(t, false)

	// AllowLoopbackLAPIHTTP=false rejects http://127.0.0.1.
	if _, err := noLoop.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "l-http", Name: "Loop", EndpointMode: "both", AuthScheme: "api_key",
		BaseURL: "http://127.0.0.1:8080", AuthToken: "tok_secret_1234", Enabled: true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected http loopback rejected when disabled, got %v", err)
	}
	// Rejects non-loopback HTTP, query, fragment, userinfo, non-root path, %, none+token, api_key without token.
	badInputs := []LAPITargetInput{
		{ID: "b1", Name: "B", AuthScheme: "api_key", BaseURL: "http://lapi.example.test", AuthToken: "tok"},
		{ID: "b2", Name: "B", AuthScheme: "api_key", BaseURL: "https://lapi.example.test?a=1", AuthToken: "tok"},
		{ID: "b3", Name: "B", AuthScheme: "api_key", BaseURL: "https://lapi.example.test#frag", AuthToken: "tok"},
		{ID: "b4", Name: "B", AuthScheme: "api_key", BaseURL: "https://u:p@lapi.example.test", AuthToken: "tok"},
		{ID: "b5", Name: "B", AuthScheme: "api_key", BaseURL: "https://lapi.example.test/v1", AuthToken: "tok"},
		{ID: "b6", Name: "B", AuthScheme: "none", BaseURL: "https://lapi.example.test", AuthToken: "unexpected"},
		{ID: "b7", Name: "B", AuthScheme: "api_key", BaseURL: "https://lapi.example.test", AuthToken: ""},
		{ID: "b8", Name: "B", AuthScheme: "bearer", BaseURL: "https://lapi.example.test", AuthToken: "has space"},
		{ID: "b9", Name: "B", AuthScheme: "api_key", BaseURL: "https://[::1%25eth0]", AuthToken: "tok"},
		{ID: "b10", Name: "B", AuthScheme: "api_key", BaseURL: "https://lapi.example.test", AuthToken: "tok", ClearCredentials: true},
		{ID: "b11", Name: "B", EndpointMode: "invalid", AuthScheme: "none", BaseURL: "https://lapi.example.test"},
	}
	for _, bi := range badInputs {
		if _, err := env.svc.CreateLAPITarget(ctx, bi); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("input %s: got %v, want ErrInvalidInput", bi.ID, err)
		}
	}

	// Valid create (loopback HTTP allowed when opted in).
	const secretTok = "lapi_super_secret_token_98765"
	view, err := env.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "crowdsec-main", Name: "CrowdSec Primary", NodeID: "node-a",
		EndpointMode: "both", AuthScheme: "api_key",
		BaseURL: "http://127.0.0.1:18080/", AuthToken: secretTok, Enabled: true, Actor: "alice",
	})
	if err != nil {
		t.Fatalf("CreateLAPITarget: %v", err)
	}
	if !view.EndpointConfigured || !view.CredentialsConfigured || view.AuthScheme != "api_key" {
		t.Fatalf("unexpected view: %+v", view)
	}
	rawView, _ := json.Marshal(view)
	if strings.Contains(string(rawView), secretTok) || strings.Contains(string(rawView), "127.0.0.1") {
		t.Fatalf("secret or URL leaked in view: %s", string(rawView))
	}

	// Duplicate create returns ErrConflict and preserves existing Vault entry.
	if _, err := env.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "crowdsec-main", Name: "Dup", AuthScheme: "none", BaseURL: "https://dup.example.test", Enabled: true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate, got %v", err)
	}
	gotCreds, ok, err := env.svc.readLAPIVault(ctx, "crowdsec-main")
	if err != nil || !ok || gotCreds.AuthToken != secretTok {
		t.Fatalf("expected Vault secret preserved after conflict, got ok=%v err=%v", ok, err)
	}

	// Patch updates name without clobbering URL or token.
	newName := "CrowdSec Renamed"
	patched, err := env.svc.PatchLAPITarget(ctx, LAPITargetPatchInput{ID: "crowdsec-main", Name: &newName, Actor: "alice"})
	if err != nil || patched.Name != newName || !patched.CredentialsConfigured || !patched.EndpointConfigured {
		t.Fatalf("PatchLAPITarget: %+v err=%v", patched, err)
	}

	// Update changing scheme to "none" clears stored token.
	upd, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{
		ID: "crowdsec-main", Name: "CrowdSec Anon", NodeID: "node-a",
		EndpointMode: "decisions", AuthScheme: "none", Enabled: true, Actor: "alice",
	})
	if err != nil || upd.CredentialsConfigured || upd.AuthScheme != "none" {
		t.Fatalf("UpdateLAPITarget none: %+v err=%v", upd, err)
	}

	// List & Get.
	list, err := env.svc.ListLAPITargets(ctx, "node-a", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListLAPITargets: %+v err=%v", list, err)
	}
	if _, err := env.svc.GetLAPITarget(ctx, "crowdsec-main"); err != nil {
		t.Fatalf("GetLAPITarget: %v", err)
	}

	// DB update failure trigger restores previous Vault payload.
	if _, err := env.st.WriterDB().ExecContext(ctx, `
		CREATE TRIGGER fail_lapi_update BEFORE UPDATE ON security_lapi_targets
		BEGIN SELECT RAISE(ABORT, 'forced update fail'); END;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{
		ID: "crowdsec-main", Name: "Should Rollback", NodeID: "node-a",
		EndpointMode: "alerts", AuthScheme: "bearer", AuthToken: "new_token_rollback_test", Enabled: true,
	}); err == nil {
		t.Fatal("expected DB update error")
	}
	restored, ok, err := env.svc.readLAPIVault(ctx, "crowdsec-main")
	if err != nil || !ok || restored.AuthToken != "" {
		t.Fatalf("expected old Vault payload restored (empty token), got %+v ok=%v err=%v", restored, ok, err)
	}
	if _, err := env.st.WriterDB().ExecContext(ctx, `DROP TRIGGER fail_lapi_update`); err != nil {
		t.Fatal(err)
	}

	// Delete removes target and Vault entry.
	if err := env.svc.DeleteLAPITarget(ctx, "crowdsec-main", "alice"); err != nil {
		t.Fatalf("DeleteLAPITarget: %v", err)
	}
	if _, ok, err := env.svc.readLAPIVault(ctx, "crowdsec-main"); err != nil || ok {
		t.Fatalf("expected Vault entry deleted, ok=%v err=%v", ok, err)
	}
}

func TestLAPITargetProbePaths(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)
	if _, err := env.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lapi-p", Name: "Probe Target", NodeID: "node-a", EndpointMode: "both",
		AuthScheme: "api_key", BaseURL: "https://lapi.example.test", AuthToken: "probe_tok_12345", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Mock reachable response first.
	env.caller.handler = func(path string, _, resp any) error {
		if path != "/v1/lapi-status" {
			t.Fatalf("unexpected path: %s", path)
		}
		out := resp.(*LAPIStatusResponse)
		*out = LAPIStatusResponse{
			OK: true, Endpoint: "both", Reachable: true, HTTPStatus: 200,
			Summary: &LAPISummary{ActiveDecisions: 4, BanDecisions: 3, CaptchaDecisions: 1, AlertCount: 2, RemediationAlerts: 1},
		}
		return nil
	}
	v, err := env.svc.ProbeLAPITarget(ctx, "lapi-p", "alice")
	if err != nil || !v.LastReachable || v.LastSummary == nil || v.LastSummary.BanDecisions != 3 {
		t.Fatalf("reachable probe: %+v err=%v", v, err)
	}

	// Unreachable with unknown error class gets clamped to bad_response and opens lapi finding.
	env.caller.handler = func(_ string, _, resp any) error {
		out := resp.(*LAPIStatusResponse)
		*out = LAPIStatusResponse{OK: true, Reachable: false, ErrorClass: "weird_custom"}
		return nil
	}
	v, err = env.svc.ProbeLAPITarget(ctx, "lapi-p", "alice")
	if err != nil || v.LastReachable || v.LastErrorClass != "bad_response" {
		t.Fatalf("clamped probe: %+v err=%v", v, err)
	}
	findings, err := env.svc.ListFindings(ctx, "", "node-a", "lapi", "open", 10)
	if err != nil || len(findings) != 1 || findings[0].LAPITargetID != "lapi-p" {
		t.Fatalf("expected open lapi finding: %+v err=%v", findings, err)
	}

	// Re-probe reachable resolves the lapi finding.
	env.caller.handler = func(_ string, _, resp any) error {
		out := resp.(*LAPIStatusResponse)
		*out = LAPIStatusResponse{OK: true, Reachable: true, HTTPStatus: 200}
		return nil
	}
	if _, err := env.svc.ProbeLAPITarget(ctx, "lapi-p", "alice"); err != nil {
		t.Fatal(err)
	}
	f, err := env.svc.GetFinding(ctx, "lapi-lapi-p")
	if err != nil || f.Status != "resolved" {
		t.Fatalf("expected lapi finding resolved, got %+v err=%v", f, err)
	}

	// Module call error records module_unavailable.
	env.caller.handler = nil
	env.caller.callErr = errors.New("boom")
	if _, err := env.svc.ProbeLAPITarget(ctx, "lapi-p", "alice"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}
	env.caller.callErr = nil

	// Vault missing records vault_unavailable.
	if err := env.vlt.Delete(ctx, VaultScopeSecurity, lapiVaultKey("lapi-p")); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ProbeLAPITarget(ctx, "lapi-p", "alice"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable, got %v", err)
	}

	// Module unavailable records module_unavailable.
	env.caller.status = "unhealthy"
	if _, err := env.svc.ProbeLAPITarget(ctx, "lapi-p", "alice"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}

	// Delete cascades lapi finding cleanly.
	if err := env.svc.DeleteLAPITarget(ctx, "lapi-p", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.GetFinding(ctx, "lapi-lapi-p"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected finding cascaded on LAPI delete, got %v", err)
	}
}

type failingSecretStore struct {
	setErr error
	getErr error
	delErr error
}

func (f failingSecretStore) Set(context.Context, string, string, string, []byte) error {
	return f.setErr
}
func (f failingSecretStore) Get(context.Context, string, string, string) ([]byte, error) {
	return nil, f.getErr
}
func (f failingSecretStore) Delete(context.Context, string, string) error { return f.delErr }
func (f failingSecretStore) ListKeys(context.Context, string) ([]string, error) {
	return nil, nil
}

func TestLAPIErrorAndVaultFailurePaths(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)

	// Invalid IDs across read/patch/delete/probe.
	if _, err := env.svc.GetLAPITarget(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetLAPITarget bad id: %v", err)
	}
	if err := env.svc.DeleteLAPITarget(ctx, "bad id", "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteLAPITarget bad id: %v", err)
	}
	if _, err := env.svc.PatchLAPITarget(ctx, LAPITargetPatchInput{ID: "bad id"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("PatchLAPITarget bad id: %v", err)
	}
	if _, err := env.svc.ProbeLAPITarget(ctx, "bad id", "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ProbeLAPITarget bad id: %v", err)
	}
	if _, err := env.svc.ProbeLAPITarget(ctx, "missing", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ProbeLAPITarget missing: %v", err)
	}

	// Vault nil returns ErrVaultUnavailable.
	noVault, err := New(Config{Store: env.st, Audit: env.aud, Outbox: env.outbox, ModuleCaller: env.caller})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noVault.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lv-nil", Name: "N", AuthScheme: "none", BaseURL: "https://lapi.example.test", Enabled: true,
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable, got %v", err)
	}

	// Vault Set/Get failures.
	badVaultSvc, err := New(Config{
		Store: env.st, Audit: env.aud, Outbox: env.outbox, ModuleCaller: env.caller,
		Secrets: failingSecretStore{setErr: errors.New("vset"), getErr: errors.New("vget"), delErr: errors.New("vdel")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badVaultSvc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lv-set", Name: "N", AuthScheme: "none", BaseURL: "https://lapi.example.test", Enabled: true,
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on Set error, got %v", err)
	}

	// DB insert failure rolls back Vault entry.
	if _, err := env.st.WriterDB().ExecContext(ctx, `
		CREATE TRIGGER fail_lapi_insert BEFORE INSERT ON security_lapi_targets
		BEGIN SELECT RAISE(ABORT, 'forced insert fail'); END;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lv-rb", Name: "RB", AuthScheme: "api_key", BaseURL: "https://lapi.example.test", AuthToken: "tok_rb_1234", Enabled: true,
	}); err == nil {
		t.Fatal("expected DB insert failure")
	}
	if _, ok, err := env.svc.readLAPIVault(ctx, "lv-rb"); err != nil || ok {
		t.Fatalf("expected Vault entry wiped after DB insert fail, ok=%v err=%v", ok, err)
	}
	if _, err := env.st.WriterDB().ExecContext(ctx, `DROP TRIGGER fail_lapi_insert`); err != nil {
		t.Fatal(err)
	}

	// Update/Patch with ClearCredentials on api_key fails; with base_url succeeds; missing Vault returns ErrVaultUnavailable.
	if _, err := env.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lv-ok", Name: "OK", AuthScheme: "api_key", BaseURL: "https://lapi.example.test", AuthToken: "tok_ok_1234", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	schemeNone := "none"
	newURL := "https://lapi2.example.test"
	if _, err := env.svc.PatchLAPITarget(ctx, LAPITargetPatchInput{
		ID: "lv-ok", AuthScheme: &schemeNone, BaseURL: &newURL, ClearCredentials: true,
	}); err != nil {
		t.Fatalf("PatchLAPITarget clear+base_url: %v", err)
	}
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{
		ID: "lv-ok", Name: "Bad Clear", AuthScheme: "api_key", ClearCredentials: true, Enabled: true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput clearing api_key creds, got %v", err)
	}
	if err := env.vlt.Delete(ctx, VaultScopeSecurity, lapiVaultKey("lv-ok")); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{
		ID: "lv-ok", Name: "No Vault", AuthScheme: "none", Enabled: true,
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable when Vault payload missing, got %v", err)
	}
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{ID: "bad id", Name: "X"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpdateLAPITarget bad id: %v", err)
	}
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{ID: "no-such", Name: "X", AuthScheme: "none"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UpdateLAPITarget missing: %v", err)
	}
	if _, err := env.svc.PatchLAPITarget(ctx, LAPITargetPatchInput{ID: "lv-ok", Actor: "bad\x00"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("PatchLAPITarget bad actor: %v", err)
	}
	if _, err := env.svc.PatchLAPITarget(ctx, LAPITargetPatchInput{ID: "no-such"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("PatchLAPITarget missing: %v", err)
	}
	if err := env.svc.DeleteLAPITarget(ctx, "lv-ok", "bad\x00"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteLAPITarget bad actor: %v", err)
	}
	if err := env.svc.DeleteLAPITarget(ctx, "no-such", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteLAPITarget missing: %v", err)
	}
	if _, err := env.svc.GetLAPITarget(ctx, "no-such"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetLAPITarget missing: %v", err)
	}
	if _, err := env.svc.validateLAPIBaseURL("https://ok.example.test\x00"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected control char URL rejected: %v", err)
	}
	if _, err := env.svc.validateLAPIBaseURL("ftp://lapi.example.test"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ftp URL rejected: %v", err)
	}
	if _, err := env.svc.validateLAPIBaseURL("https://169.254.169.254:8443"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected link-local blocked literal rejected: %v", err)
	}
	if _, _, err := noVault.readLAPIVault(ctx, "lv-ok"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected nil vault read error: %v", err)
	}
	if err := noVault.writeLAPIVault(ctx, "lv-ok", lapiVaultPayload{}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected nil vault write error: %v", err)
	}
	if _, _, err := badVaultSvc.readLAPIVault(ctx, "lv-ok"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected vault Get error: %v", err)
	}
	if _, _, _, _, _, _, _, err := validateLAPIMeta(LAPITargetInput{ID: "x", Name: "X", NodeID: "bad node"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected bad node error: %v", err)
	}
	if _, _, _, _, _, _, _, err := validateLAPIMeta(LAPITargetInput{ID: "x", Name: "X", Actor: "bad\x00"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected bad actor error: %v", err)
	}
	if err := env.vlt.Set(ctx, VaultPurposeCrowdSec, VaultScopeSecurity, lapiVaultKey("lv-corrupt"), []byte("{bad")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.svc.readLAPIVault(ctx, "lv-corrupt"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected malformed vault JSON error: %v", err)
	}
	if _, err := env.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lv-del-err", Name: "Del Err", AuthScheme: "none", BaseURL: "https://lapi.example.test", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := badVaultSvc.DeleteLAPITarget(ctx, "lv-del-err", "alice"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on vault delete error, got %v", err)
	}
}

func TestLAPIPolicyFlipEmptyBaseURLAndRollbackAudit(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, true)
	if _, err := env.svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "l-flip", Name: "Flip", NodeID: "node-a", AuthScheme: "api_key",
		BaseURL: "http://127.0.0.1:18081", AuthToken: "tok_flip_1234", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	// [L-01] PatchLAPITarget rejects empty BaseURL.
	empty := "   "
	if _, err := env.svc.PatchLAPITarget(ctx, LAPITargetPatchInput{ID: "l-flip", BaseURL: &empty}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty BaseURL patch, got %v", err)
	}
	// [L-06] ClearCredentials=true with non-empty token on api_key is rejected.
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{
		ID: "l-flip", Name: "Flip", AuthScheme: "api_key", AuthToken: "tok_new_1234", ClearCredentials: true, Enabled: true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for ClearCredentials + token, got %v", err)
	}
	// [Drift #3] auth_scheme=none and ClearCredentials=true both reject non-empty AuthToken on update.
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{
		ID: "l-flip", Name: "Flip", NodeID: "node-a", AuthScheme: "none", AuthToken: "tok_new_1234", ClearCredentials: true, Enabled: true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for scheme=none ClearCredentials + token, got %v", err)
	}
	// [M-03] Flip AllowLoopbackLAPIHTTP true -> false rejects Update, Patch, and Probe.
	env.svc.allowLoopbackLAPIHTTP = false
	if _, err := env.svc.UpdateLAPITarget(ctx, LAPITargetInput{
		ID: "l-flip", Name: "Flip Renamed", NodeID: "node-a", AuthScheme: "api_key", Enabled: true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected policy flip rejection on Update, got %v", err)
	}
	newName := "Flip Patch"
	if _, err := env.svc.PatchLAPITarget(ctx, LAPITargetPatchInput{ID: "l-flip", Name: &newName}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected policy flip rejection on Patch, got %v", err)
	}
	if _, err := env.svc.ProbeLAPITarget(ctx, "l-flip", "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected policy flip rejection on Probe, got %v", err)
	}
	// Empty error_class on unreachable OK=true defaults to bad_response.
	env.svc.allowLoopbackLAPIHTTP = true
	env.caller.handler = func(_ string, _, resp any) error {
		out := resp.(*LAPIStatusResponse)
		*out = LAPIStatusResponse{OK: true, Reachable: false, ErrorClass: ""}
		return nil
	}
	v, err := env.svc.ProbeLAPITarget(ctx, "l-flip", "alice")
	if err != nil || v.LastErrorClass != "bad_response" {
		t.Fatalf("expected empty error_class defaulted to bad_response, got %+v err=%v", v, err)
	}
}
