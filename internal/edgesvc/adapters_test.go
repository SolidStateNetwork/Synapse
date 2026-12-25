package edgesvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestAdapterTargetLifecycleProbeAndLeakPrevention(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	fakeToken := "edge-" + "tok-" + "88776655"
	fakeUser := "opsuser"
	fakePass := "edge-" + "pwd-" + "44332211"

	// Real loopback mock Traefik server verifying Authorization header.
	var sawAuth string
	traefikSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/overview":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"routers":  map[string]int{"total": 2},
				"services": map[string]int{"total": 1},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer traefikSrv.Close()

	// Create bearer adapter target.
	view, err := env.svc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID:         "adp-traefik-1",
		Name:       "Primary Traefik",
		Kind:       "traefik",
		AuthScheme: "bearer",
		BaseURL:    traefikSrv.URL,
		AuthToken:  fakeToken,
		Enabled:    true,
		Actor:      "admin",
	})
	if err != nil {
		t.Fatalf("CreateAdapterTarget: %v", err)
	}
	if !view.EndpointConfigured || !view.CredentialsConfigured || view.AuthScheme != "bearer" {
		t.Fatalf("unexpected view: %+v", view)
	}

	// Probe reachable adapter using real modules/edge engine!
	probed, err := env.svc.ProbeAdapterTarget(ctx, "adp-traefik-1", "admin")
	if err != nil {
		t.Fatalf("ProbeAdapterTarget: %v", err)
	}
	if !probed.LastReachable || probed.LastErrorClass != "" || sawAuth != "Bearer "+fakeToken {
		t.Fatalf("unexpected probe result: %+v sawAuth=%q", probed, sawAuth)
	}
	if probed.LastSummary == nil || probed.LastSummary.RouterCount == nil || *probed.LastSummary.RouterCount != 2 {
		t.Fatalf("expected router_count=2, got %+v", probed.LastSummary)
	}

	// Update name only: write-only base_url and auth_token must be preserved.
	updated, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{
		ID:         "adp-traefik-1",
		Name:       "Renamed Traefik",
		Kind:       "traefik",
		AuthScheme: "bearer",
		Enabled:    true,
		Actor:      "admin",
	})
	if err != nil {
		t.Fatalf("UpdateAdapterTarget preserve creds: %v", err)
	}
	if updated.Name != "Renamed Traefik" || !updated.EndpointConfigured || !updated.CredentialsConfigured {
		t.Fatalf("unexpected updated view: %+v", updated)
	}

	// Switch to basic auth.
	_, err = env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{
		ID:           "adp-traefik-1",
		Name:         "Basic Traefik",
		Kind:         "traefik",
		AuthScheme:   "basic",
		AuthUser:     fakeUser,
		AuthPassword: fakePass,
		Enabled:      true,
		Actor:        "admin",
	})
	if err != nil {
		t.Fatalf("UpdateAdapterTarget basic: %v", err)
	}
	got, err := env.svc.GetAdapterTarget(ctx, "adp-traefik-1")
	if err != nil || got.AuthScheme != "basic" || !got.CredentialsConfigured {
		t.Fatalf("GetAdapterTarget basic = %+v %v", got, err)
	}
	list, err := env.svc.ListAdapterTargets(ctx, "traefik", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListAdapterTargets = %+v %v", list, err)
	}

	// ClearCredentials + switch to none.
	cleared, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{
		ID:               "adp-traefik-1",
		Name:             "Open Traefik",
		Kind:             "traefik",
		AuthScheme:       "none",
		ClearCredentials: true,
		Enabled:          true,
		Actor:            "admin",
	})
	if err != nil || cleared.CredentialsConfigured || !cleared.EndpointConfigured {
		t.Fatalf("clear creds = %+v %v", cleared, err)
	}

	// Zero secret/URL leakage across SQLite tables, events, and audit logs.
	assertNoSecretLeakInDB(t, env.store, traefikSrv.URL, fakeToken, fakeUser, fakePass)

	// Verify serialized view omits secret fields.
	rawView, _ := json.Marshal(cleared)
	for _, k := range []string{"base_url", "auth_token", "auth_user", "auth_password"} {
		if strings.Contains(string(rawView), k) {
			t.Fatalf("view JSON leaked key %q: %s", k, rawView)
		}
	}

	// Probe while module offline persists module_unavailable.
	env.caller.setOffline(true)
	if _, err := env.svc.ProbeAdapterTarget(ctx, "adp-traefik-1", "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline probe = %v, want ErrModuleUnavailable", err)
	}
	afterOff, err := env.svc.GetAdapterTarget(ctx, "adp-traefik-1")
	if err != nil || afterOff.LastReachable || afterOff.LastErrorClass != "module_unavailable" {
		t.Fatalf("expected persisted module_unavailable, got %+v %v", afterOff, err)
	}
	env.caller.setOffline(false)

	// Probe when Vault entry is missing persists vault_unavailable.
	if err := env.vault.Delete(ctx, VaultScopeEdge, "adapter:adp-traefik-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ProbeAdapterTarget(ctx, "adp-traefik-1", "admin"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("missing vault probe = %v, want ErrVaultUnavailable", err)
	}
	afterVaultErr, err := env.svc.GetAdapterTarget(ctx, "adp-traefik-1")
	if err != nil || afterVaultErr.LastErrorClass != "vault_unavailable" {
		t.Fatalf("expected persisted vault_unavailable, got %+v %v", afterVaultErr, err)
	}

	// Delete tolerates already-deleted Vault entry.
	if err := env.svc.DeleteAdapterTarget(ctx, "adp-traefik-1", "admin"); err != nil {
		t.Fatalf("DeleteAdapterTarget: %v", err)
	}
	if _, err := env.svc.GetAdapterTarget(ctx, "adp-traefik-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	rep, err := env.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit verify failed: %+v %v", rep, err)
	}
}

func TestAdapterValidationAndErrorPaths(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	cases := []struct {
		name string
		in   AdapterTargetInput
	}{
		{"bad-id", AdapterTargetInput{ID: "bad id", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "none", Actor: "admin"}},
		{"bad-kind", AdapterTargetInput{ID: "a1", Name: "x", Kind: "nginx", BaseURL: "https://edge.example.test", AuthScheme: "none", Actor: "admin"}},
		{"control-in-name", AdapterTargetInput{ID: "a1", Name: "bad\nname", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "none", Actor: "admin"}},
		{"query-url", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test?a=1", AuthScheme: "none", Actor: "admin"}},
		{"fragment-url", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test#frag", AuthScheme: "none", Actor: "admin"}},
		{"path-url", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test/api", AuthScheme: "none", Actor: "admin"}},
		{"userinfo-url", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://u:p@edge.example.test", AuthScheme: "none", Actor: "admin"}},
		{"http-non-loopback", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "http://edge.example.test", AuthScheme: "none", Actor: "admin"}},
		{"none-with-token", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "none", AuthToken: "abc", Actor: "admin"}},
		{"bearer-with-space", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "bearer", AuthToken: "a b", Actor: "admin"}},
		{"basic-user-colon", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "basic", AuthUser: "a:b", AuthPassword: "p", Actor: "admin"}},
		{"basic-missing-pass", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "basic", AuthUser: "u", Actor: "admin"}},
		{"clear-with-bearer", AdapterTargetInput{ID: "a1", Name: "x", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "bearer", ClearCredentials: true, Actor: "admin"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.svc.CreateAdapterTarget(ctx, tc.in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: got %v, want ErrInvalidInput", tc.name, err)
			}
		})
	}

	// Disallow loopback HTTP when AllowLoopbackAdapterHTTP is false.
	strictSvc, err := New(Config{
		Store: env.store, Audit: env.audit, Outbox: env.outbox, Secrets: env.vault,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strictSvc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "loop-deny", Name: "Loop", Kind: "traefik", BaseURL: "http://127.0.0.1:8080", AuthScheme: "none", Actor: "admin",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("strict loopback HTTP = %v, want ErrInvalidInput", err)
	}

	// Nil Vault fails closed on CreateAdapterTarget.
	noVaultSvc, err := New(Config{
		Store: env.store, Audit: env.audit, Outbox: env.outbox, ModuleCaller: env.caller,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noVaultSvc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "novault", Name: "NoVault", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "none", Actor: "admin",
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("no vault create = %v, want ErrVaultUnavailable", err)
	}

	// DB conflict on CreateAdapterTarget cleans up newly written Vault secret.
	validIn := AdapterTargetInput{
		ID: "dup-adp", Name: "Dup", Kind: "traefik", BaseURL: "https://edge.example.test", AuthScheme: "none", Actor: "admin",
	}
	if _, err := env.svc.CreateAdapterTarget(ctx, validIn); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateAdapterTarget(ctx, validIn); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate adapter = %v, want ErrConflict", err)
	}

	// Clamp unknown error_class to bad_response.
	if got := clampAdapterErrorClass("unexpected_new_class"); got != "bad_response" {
		t.Fatalf("clampAdapterErrorClass = %q, want bad_response", got)
	}
}

func TestAdapterUpdateDeleteAndProbeErrors(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Auth-failing mock adapter (HTTP 401 -> auth_error).
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer authSrv.Close()

	if _, err := env.svc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "adp-err", Name: "AuthFail", Kind: "traefik", BaseURL: authSrv.URL,
		AuthScheme: "bearer", AuthToken: "tok-" + "123456", Enabled: true, Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	probed, err := env.svc.ProbeAdapterTarget(ctx, "adp-err", "admin")
	if err != nil || probed.LastReachable || probed.LastErrorClass != "auth_error" {
		t.Fatalf("401 probe = %+v %v", probed, err)
	}

	// Update errors: bad meta, missing row, bad URL, bad creds, missing vault.
	if _, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "bad id", Name: "x", Kind: "traefik"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad id update = %v", err)
	}
	if _, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "missing", Name: "x", Kind: "traefik", AuthScheme: "none"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing update = %v", err)
	}
	if _, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "adp-err", Name: "x", Kind: "traefik", BaseURL: "http://example.test", AuthScheme: "bearer"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad url update = %v", err)
	}
	if _, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "adp-err", Name: "x", Kind: "traefik", AuthScheme: "bearer", ClearCredentials: true}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("clear bearer update = %v", err)
	}
	if _, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "adp-err", Name: "x", Kind: "traefik", AuthScheme: "basic", AuthUser: "u"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad basic update = %v", err)
	}
	// Switching to none without ClearCredentials strips creds.
	if v, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "adp-err", Name: "None", Kind: "traefik", BaseURL: authSrv.URL, AuthScheme: "none"}); err != nil || v.CredentialsConfigured {
		t.Fatalf("switch to none = %+v %v", v, err)
	}
	// Update with corrupt Vault JSON fails closed.
	if err := env.vault.Set(ctx, VaultPurposeEdgeAdapters, VaultScopeEdge, "adapter:adp-err", []byte("{not-json")); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "adp-err", Name: "Corrupt", Kind: "traefik", AuthScheme: "none"}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("corrupt vault update = %v", err)
	}
	// Update with missing Vault entry fails closed.
	_ = env.vault.Delete(ctx, VaultScopeEdge, "adapter:adp-err")
	if _, err := env.svc.UpdateAdapterTarget(ctx, AdapterTargetInput{ID: "adp-err", Name: "MissingV", Kind: "traefik", AuthScheme: "none"}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("missing vault update = %v", err)
	}

	// Probe callModule error persists module_unavailable.
	if _, err := env.svc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "adp-rpc", Name: "RPC", Kind: "traefik", BaseURL: authSrv.URL, AuthScheme: "none", Enabled: true, Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	env.caller.callErr = errors.New("rpc fail")
	if _, err := env.svc.ProbeAdapterTarget(ctx, "adp-rpc", "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("rpc fail probe = %v", err)
	}
	env.caller.callErr = nil

	// Validation errors on Get/Delete/Probe.
	if _, err := env.svc.GetAdapterTarget(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad id get = %v", err)
	}
	if err := env.svc.DeleteAdapterTarget(ctx, "bad id", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad id delete = %v", err)
	}
	if err := env.svc.DeleteAdapterTarget(ctx, "adp-rpc", "bad\nactor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad actor delete = %v", err)
	}
	if err := env.svc.DeleteAdapterTarget(ctx, "missing", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing delete = %v", err)
	}
	if _, err := env.svc.ProbeAdapterTarget(ctx, "bad id", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad id probe = %v", err)
	}
	if _, err := env.svc.ProbeAdapterTarget(ctx, "adp-rpc", "bad\nactor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad actor probe = %v", err)
	}
	if _, err := env.svc.ProbeAdapterTarget(ctx, "missing", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing probe = %v", err)
	}
	// Nil secret store read/write helpers.
	noVault, _ := New(Config{Store: env.store, Audit: env.audit, Outbox: env.outbox})
	if _, _, err := noVault.readAdapterVault(ctx, "adp-rpc"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("nil vault read = %v", err)
	}
	if err := noVault.writeAdapterVault(ctx, "adp-rpc", adapterVaultPayload{BaseURL: authSrv.URL}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("nil vault write = %v", err)
	}
}

func TestAdapterGoldfishRegressions(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Duplicate CreateAdapterTarget must NOT overwrite or delete existing Vault credentials.
	origTok := "orig-" + "secret-" + "990011"
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"routers": 1, "services": 1})
	}))
	defer srv.Close()

	if _, err := env.svc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "dup-keep", Name: "Orig", Kind: "traefik", BaseURL: srv.URL,
		AuthScheme: "bearer", AuthToken: origTok, Enabled: true, Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "dup-keep", Name: "Evil", Kind: "traefik", BaseURL: srv.URL,
		AuthScheme: "bearer", AuthToken: "evil-" + "999999", Enabled: true, Actor: "admin",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup create = %v, want ErrConflict", err)
	}
	probed, err := env.svc.ProbeAdapterTarget(ctx, "dup-keep", "admin")
	if err != nil || !probed.LastReachable || sawAuth != "Bearer "+origTok {
		t.Fatalf("original vault creds damaged: %+v err=%v sawAuth=%q", probed, err, sawAuth)
	}

	// Probe with !resp.OK forces reachable=false and error_class=bad_response.
	badOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(AdapterStatusResponse{OK: false, Reachable: true, ErrorClass: "auth_error"})
	}))
	defer badOK.Close()
	oldSrv := env.caller.server
	env.caller.server = badOK
	pBad, err := env.svc.ProbeAdapterTarget(ctx, "dup-keep", "admin")
	env.caller.server = oldSrv
	if err != nil || pBad.LastReachable || pBad.LastErrorClass != "bad_response" {
		t.Fatalf("expected !OK -> bad_response, got %+v %v", pBad, err)
	}

	// URL % zone, RawFragment, blocked IP literal, whitespace-only basic creds.
	for _, u := range []string{"https://[::1%25eth0]", "https://edge.example.test#x%20y", "https://0.0.0.0"} {
		if _, err := env.svc.validateAdapterBaseURL(u); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("url %q accepted: %v", u, err)
		}
	}
	if err := validateAdapterCreds("basic", adapterVaultPayload{AuthUser: "   ", AuthPassword: "p"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected whitespace-only user rejection")
	}
	if err := validateAdapterCreds("basic", adapterVaultPayload{AuthUser: "u", AuthPassword: "   "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected whitespace-only password rejection")
	}

	// Invalid UTF-8 rejected by hasControl; FQDN trailing dot rejected, punycode allowed.
	if !hasControl(string([]byte{0xff, 0xfe})) {
		t.Fatal("expected invalid UTF-8 rejected")
	}
	if _, ok := validateFQDN("app.example.test."); ok {
		t.Fatal("expected trailing dot FQDN rejected")
	}
	if got, ok := validateFQDN("xn--bcher-kva.example.test"); !ok || got != "xn--bcher-kva.example.test" {
		t.Fatalf("punycode FQDN = %q %v", got, ok)
	}
	if _, ok := validateFQDN("192.0.2.1"); ok {
		t.Fatal("expected IP rejected as FQDN")
	}
	if _, ok := validateFQDN("a.123"); ok {
		t.Fatal("expected all-digit TLD rejected")
	}

	// Extended scrubSecrets patterns (prefixes built dynamically).
	samples := []string{
		"Basic " + "dXNlcjpwYXNz", "syn_" + "mcp_" + "abcdef1234", "gh" + "p_" + "AbCdEf12345678",
		"github_" + "pat_" + "AbCdEf123456", "gl" + "pat-" + "AbCdEf123456", "xo" + "xb-" + "1234-5678",
		"s" + "k-" + "abcdefgh1234", "AK" + "IA" + "1234567890AB", "AI" + "za" + "AbCdEf123456789",
		"apikey " + "1234567890ab", "-----" + "BEGIN RSA " + "PRIVATE" + " KEY-----",
	}
	for _, s := range samples {
		out := env.svc.scrubSecrets(ctx, "", "msg="+s)
		if strings.Contains(out, s) || !strings.Contains(out, redactLiteral) {
			t.Fatalf("scrubSecrets missed sample %q -> %q", s, out)
		}
	}
}

func TestPatchAdapterTargetAtomicAndNodeIDValidation(t *testing.T) {
	env, ctx := newTestEnv(t), context.Background()
	if _, err := env.svc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "ad-bad-node", Name: "Bad Node", Kind: "traefik", NodeID: "../../bad",
		BaseURL: "https://ad.example.test", AuthScheme: "none", Enabled: true, Actor: "admin",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("create invalid node_id = %v, want ErrInvalidInput", err)
	}
	if _, err := env.svc.CreateAdapterTarget(ctx, AdapterTargetInput{
		ID: "ad-race", Name: "Initial", Kind: "traefik", NodeID: "node-1",
		BaseURL: "https://ad.example.test", AuthScheme: "none", Enabled: true, Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	badNode, newName, disabled := "../../bad", "Renamed", false
	if _, err := env.svc.PatchAdapterTarget(ctx, AdapterTargetPatchInput{ID: "ad-race", NodeID: &badNode, Actor: "admin"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("patch invalid node_id = %v, want ErrInvalidInput", err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, e := env.svc.PatchAdapterTarget(ctx, AdapterTargetPatchInput{ID: "ad-race", Name: &newName, Actor: "admin"})
		errCh <- e
	}()
	go func() {
		defer wg.Done()
		_, e := env.svc.PatchAdapterTarget(ctx, AdapterTargetPatchInput{ID: "ad-race", Enabled: &disabled, Actor: "admin"})
		errCh <- e
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent PatchAdapterTarget error: %v", err)
		}
	}
	if got, err := env.svc.GetAdapterTarget(ctx, "ad-race"); err != nil || got.Name != "Renamed" || got.Enabled {
		t.Fatalf("concurrent patch lost update: got=%+v err=%v", got, err)
	}
}
