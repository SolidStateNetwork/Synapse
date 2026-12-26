package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/gatecheck"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestCoreUpdateAPIEdgeBranchesAndHelpers(t *testing.T) {
	env := newCoreUpdateTestEnv(t, true, true, true, nil)
	ctx := context.Background()
	admH := map[string]string{auth.CSRFHeaderName: env.adminCSR}

	// Subpath bearer (space & HTAB) header & method-not-allowed branches
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update/status", nil, env.opC, map[string]string{"Authorization": "Bearer x"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("subpath bearer expected 401, got %d", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update/status", nil, env.opC, map[string]string{"Authorization": "Bearer\tx"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("subpath bearer HTAB expected 401, got %d", r.Code)
	}
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodPost, "/api/v2/core-update/status", http.MethodGet},
		{http.MethodPost, "/api/v2/core-update/events", http.MethodGet},
		{http.MethodGet, "/api/v2/core-update/check", http.MethodPost},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, nil, env.adminC, admH)
		if r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != tc.allow {
			t.Fatalf("%s %s expected 405 Allow=%s, got %d Allow=%s", tc.method, tc.path, tc.allow, r.Code, r.Header().Get("Allow"))
		}
	}

	// Check/stage/confirm/rollback input & uninitialized state branches
	for _, body := range []string{"", "null", `{"manifest_url":"","channel":"stable"}`, `{"manifest_url":"https://x.example/m.json","channel":"nightly"}`} {
		if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/check", body, env.adminC, admH); r.Code != http.StatusBadRequest {
			t.Fatalf("bad check body %q expected 400, got %d", body, r.Code)
		}
	}
	// Insecure manifest URL rejected with 422
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/check", map[string]any{"manifest_url": "http://public.example/m.json", "channel": "stable"}, env.adminC, admH); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("insecure manifest URL expected 422, got %d", r.Code)
	}
	// Uninitialized state on check/confirm
	rel := newFakeReleaseServer(t, env.signer, "v2.5.2", []byte("synapse-v252"))
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/check", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH); r.Code != http.StatusConflict {
		t.Fatalf("check uninit expected 409, got %d", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", `{}`, env.adminC, admH); r.Code != http.StatusConflict {
		t.Fatalf("confirm uninit expected 409, got %d", r.Code)
	}
	// Invalid confirm timeout_ms / healthz_url control char / insecure URL
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", map[string]any{"timeout_ms": 50}, env.adminC, admH); r.Code != http.StatusBadRequest {
		t.Fatalf("low timeout_ms expected 400, got %d", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", map[string]any{"healthz_url": "http://127.0.0.1/healthz\n"}, env.adminC, admH); r.Code != http.StatusBadRequest {
		t.Fatalf("control char healthz_url expected 400, got %d", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", map[string]any{"healthz_url": "http://public.example/healthz"}, env.adminC, admH); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("insecure healthz_url expected 422, got %d", r.Code)
	}
	// Invalid rollback reason control char / // / >512 bytes -> 422 + persisted rejected event
	for _, badReason := range []string{strings.Repeat("x", 513), "bad\nreason", "//evil.example/path"} {
		if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/rollback", map[string]any{"reason": badReason}, env.adminC, admH); r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad rollback reason %q expected 422, got %d: %s", badReason, r.Code, r.Body.String())
		}
	}
	rbRejEvs, err := env.h.store.ListCoreUpdateEvents(ctx, "rollback", "rejected", 10)
	if err != nil || len(rbRejEvs) < 3 || rbRejEvs[0].ReasonClass != "invalid_reason" {
		t.Fatalf("expected persisted invalid_reason rollback events, got %+v err=%v", rbRejEvs, err)
	}

	// Bootstrap v2.5.1 -> stage v2.5.2 -> apply -> watchdog confirm OK -> watchdog noop -> manual noop -> stage same v2.5.2 (noop) -> rollback OK
	if _, err := env.mgr.Bootstrap(ctx, coreupdate.SlotA, []byte("v251"), "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update/status?limit=5", nil, env.opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"state_initialized":true`) || strings.Contains(r.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("initialized status expected 200 without mode=shadow, got %d: %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/stage", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH); r.Code != http.StatusOK {
		t.Fatalf("stage v2.5.2 expected 200, got %d: %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", `{}`, env.adminC, admH); r.Code != http.StatusOK {
		t.Fatalf("apply v2.5.2 expected 200, got %d: %s", r.Code, r.Body.String())
	}
	okHealth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"synapse-core","version":"v2.5.2"}`))
	}))
	defer okHealth.Close()

	wdRec := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", map[string]any{"healthz_url": okHealth.URL + "/healthz", "timeout_ms": 500}, env.adminC, admH)
	if wdRec.Code != http.StatusOK || !strings.Contains(wdRec.Body.String(), `"mode":"watchdog"`) || strings.Contains(wdRec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("watchdog confirm expected 200 mode=watchdog without shadow, got %d: %s", wdRec.Code, wdRec.Body.String())
	}
	// Watchdog confirm again -> noop
	wdNoop := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", map[string]any{"healthz_url": okHealth.URL + "/healthz"}, env.adminC, admH)
	if wdNoop.Code != http.StatusOK || !strings.Contains(wdNoop.Body.String(), `"outcome":"noop"`) {
		t.Fatalf("watchdog noop expected 200 noop, got %d: %s", wdNoop.Code, wdNoop.Body.String())
	}
	// Manual confirm while not pending -> ok response + persisted noop event
	manNoop := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", `{}`, env.adminC, admH)
	if manNoop.Code != http.StatusOK || !strings.Contains(manNoop.Body.String(), `"mode":"manual"`) || strings.Contains(manNoop.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("manual confirm noop expected 200 mode=manual, got %d: %s", manNoop.Code, manNoop.Body.String())
	}
	// Stage same version -> noop
	stNoop := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/stage", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH)
	if stNoop.Code != http.StatusOK || !strings.Contains(stNoop.Body.String(), `"outcome":"noop"`) {
		t.Fatalf("stage noop expected 200 noop, got %d: %s", stNoop.Code, stNoop.Body.String())
	}
	// Manual rollback -> 200
	rbRec := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/rollback", map[string]any{"reason": "operator test rollback"}, env.adminC, admH)
	if rbRec.Code != http.StatusOK {
		t.Fatalf("manual rollback expected 200, got %d: %s", rbRec.Code, rbRec.Body.String())
	}

	// Corrupt state -> writeCoreUpdateError (422)
	if err := os.WriteFile(filepath.Join(env.dataDir, coreupdate.RootDirName, coreupdate.StateFileName), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update/status", nil, env.opC, nil); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt state expected 422, got %d: %s", r.Code, r.Body.String())
	}

	// Helper unit assertions
	if got := env.h.server.defaultCoreUpdateChannel(); got != coreupdate.ChannelStable {
		t.Fatalf("expected stable default channel, got %q", got)
	}
	env.h.server.deps.Config.CoreUpdateChannel = "invalid"
	if got := env.h.server.defaultCoreUpdateChannel(); got != coreupdate.ChannelStable {
		t.Fatalf("expected stable fallback channel, got %q", got)
	}
	if code, rc, _ := classifyCoreUpdateError(coreupdate.ErrUpstreamHTTP); code != http.StatusUnprocessableEntity || rc != "upstream_http_error" {
		t.Fatalf("expected 422 upstream_http_error, got %d %s", code, rc)
	}
	if code, rc, _ := classifyCoreUpdateError(errors.New("boom")); code != http.StatusInternalServerError || rc != "internal_error" {
		t.Fatalf("unexpected default error classification: %d %s", code, rc)
	}
	if outcomeForStatus(http.StatusInternalServerError) != "failed" {
		t.Fatal("expected failed outcome for 500")
	}
	if normalizeLowerHex64("not-hex") != "" || normalizeLowerHex64(strings.Repeat("G", 64)) != "" {
		t.Fatal("expected empty on invalid hex64")
	}
	if normalizeUpperHex16("short") != "" || normalizeUpperHex16(strings.Repeat("z", 16)) != "" {
		t.Fatal("expected empty on invalid hex16")
	}
	if got := truncateSafeASCII("a\néb"+strings.Repeat("c", 20), 5); len(got) != 5 || strings.Contains(got, "\n") || strings.Contains(got, "é") {
		t.Fatalf("unexpected truncateSafeASCII: %q", got)
	}
	var dst struct{}
	nilReq := httptest.NewRequest(http.MethodPost, "/", nil)
	nilReq.Body = nil
	if err := decodeCoreUpdateJSON(nilReq, &dst, true); err != nil {
		t.Fatalf("nil body allowEmpty=true failed: %v", err)
	}
	if err := decodeCoreUpdateJSON(nilReq, &dst, false); err == nil {
		t.Fatal("nil body allowEmpty=false expected error")
	}
}

func TestGatesAPIEdgeBranches(t *testing.T) {
	h := newAPITestHarness(t)
	adminC, adminCSR, opC, _ := seedArchiveUsers(t, h)
	admH := map[string]string{auth.CSRFHeaderName: adminCSR}

	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates/status", nil, opC, map[string]string{"Authorization": "Bearer x"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("subpath bearer expected 401, got %d", r.Code)
	}
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodPost, "/api/v2/gates/status", http.MethodGet},
		{http.MethodGet, "/api/v2/gates/evaluate", http.MethodPost},
		{http.MethodPost, "/api/v2/gates/export", http.MethodGet},
	} {
		r := h.doJSON(t, tc.method, tc.path, nil, adminC, admH)
		if r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != tc.allow {
			t.Fatalf("%s %s expected 405 Allow=%s, got %d Allow=%s", tc.method, tc.path, tc.allow, r.Code, r.Header().Get("Allow"))
		}
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate?foo=1", `{}`, adminC, admH); r.Code != http.StatusBadRequest {
		t.Fatalf("evaluate query expected 400, got %d", r.Code)
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates/export?", nil, opC, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("export ForceQuery expected 400, got %d", r.Code)
	}

	// Seed rows with audit_chain_valid=false and audit_entry_count=0 to cover loadGateReportByID branches.
	ctx := context.Background()
	tracksRaw, _ := json.Marshal([]gatecheck.TrackReport{{ID: "t1", Verdict: gatecheck.VerdictBlocked, ReasonCodes: []string{"r1"}}})
	for _, row := range []store.ReplacementGateEvaluation{
		{
			ID: "gate-invalid-audit", OverallVerdict: gatecheck.VerdictBlocked, ReadyTracks: 0, BlockedTracks: 8,
			ShadowDaysTarget: 14, PanicShadowDaysTarget: 28, StandbyDaysTarget: 30, AdvisoryEstimateE16: true, OwnerSignoffRequired: true,
			AuditChainValid: false, AuditEntryCount: 1, TracksJSON: string(tracksRaw), ReportSHA256: strings.Repeat("a", 64), Actor: "test", EvaluatedAt: "2026-12-26T00:00:00Z",
		},
		{
			ID: "gate-empty-audit", OverallVerdict: gatecheck.VerdictBlocked, ReadyTracks: 0, BlockedTracks: 8,
			ShadowDaysTarget: 14, PanicShadowDaysTarget: 28, StandbyDaysTarget: 30, AdvisoryEstimateE16: true, OwnerSignoffRequired: true,
			AuditChainValid: true, AuditEntryCount: 0, TracksJSON: string(tracksRaw), ReportSHA256: strings.Repeat("b", 64), Actor: "test", EvaluatedAt: "2026-12-26T00:00:00Z",
		},
	} {
		rCopy := row
		if err := h.store.AppendReplacementGateEvaluation(ctx, &rCopy); err != nil {
			t.Fatal(err)
		}
	}
	r1 := h.doJSON(t, http.MethodGet, "/api/v2/gates/export?evaluation_id=gate-invalid-audit", nil, opC, nil)
	if r1.Code != http.StatusOK || !strings.Contains(r1.Body.String(), "audit_chain_invalid") {
		t.Fatalf("expected audit_chain_invalid export, got %d: %s", r1.Code, r1.Body.String())
	}
	r2 := h.doJSON(t, http.MethodGet, "/api/v2/gates/export?evaluation_id=gate-empty-audit", nil, opC, nil)
	if r2.Code != http.StatusOK || !strings.Contains(r2.Body.String(), "audit_chain_empty") {
		t.Fatalf("expected audit_chain_empty export, got %d: %s", r2.Code, r2.Body.String())
	}

	// Cover writeWatchdogResult rollback_failed branch directly with state fields.
	rec := httptest.NewRecorder()
	h.server.writeWatchdogResult(ctx, rec, "user:admin", "v2.5.2", coreupdate.WatchdogResult{
		Confirmed: false, RolledBack: false, Outcome: "rollback_failed",
		State: coreupdate.UpdateState{
			Channel: coreupdate.ChannelStable, ActiveSlot: coreupdate.SlotB, ActiveVersion: "v2.5.2",
			ActiveSHA256: strings.Repeat("a", 64), ActiveKeyID: "0123456789ABCDEF", CheckpointID: "chk-core-rb-fail",
		},
	}, coreupdate.ErrHealthCheckFailed)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"rolled_back":false`) || !strings.Contains(rec.Body.String(), `"reason_class":"rollback_failed"`) {
		t.Fatalf("expected 422 rolled_back=false reason_class=rollback_failed, got %d: %s", rec.Code, rec.Body.String())
	}
	// Verify gates subpath rejects Bearer HTAB and does not inject mode=shadow.
	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates/status", nil, opC, map[string]string{"Authorization": "Bearer\tx"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("gates HTAB bearer expected 401, got %d", r.Code)
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates/status", nil, opC, nil); r.Code != http.StatusOK || strings.Contains(r.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("gates status must not include mode=shadow, got %d: %s", r.Code, r.Body.String())
	}
}
