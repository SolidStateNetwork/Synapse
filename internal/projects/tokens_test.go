package projects

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type spyRoundTripper struct {
	hits atomic.Int32
	fn   func(*http.Request) (*http.Response, error)
}

func (s *spyRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	s.hits.Add(1)
	return s.fn(r)
}

func TestTokenIssuerOffAndNoneDisabledBehavior(t *testing.T) {
	ctx := context.Background()
	_, aud, _, dataDir := openTestProjectsEnv(t)

	for _, rawURL := range []string{"off", "OFF", "  Off\t", "none", "NONE", " None\n"} {
		spy := &spyRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(`{"token":"syn_join_should_never_happen","expires_at":"2026-12-28T00:00:00Z"}`)),
				Request:    r,
			}, nil
		}}
		issuer, err := NewTokenIssuer(TokenIssuerConfig{
			GatewayControlURL: rawURL,
			DataDir:           dataDir,
			Audit:             aud,
			HTTPClient:        &http.Client{Transport: spy},
		})
		if err != nil {
			t.Fatalf("NewTokenIssuer(%q): unexpected err=%v", rawURL, err)
		}
		out, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{ProjectID: "alpha-one", Tier: "TIER_2_WORKSPACE_JAIL", TTLMinutes: 15})
		if !errors.Is(err, ErrGatewayTokenFailed) || out.Token != "" {
			t.Fatalf("Issue(%q): got out=%+v err=%v, want ErrGatewayTokenFailed", rawURL, out, err)
		}
		if spy.hits.Load() != 0 {
			t.Fatalf("Issue(%q) made %d HTTP calls; expected 0", rawURL, spy.hits.Load())
		}
		// Input validation errors still fire before disabled error.
		if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{Tier: "BAD"}); !errors.Is(err, ErrInvalidTokenTier) {
			t.Fatalf("Issue(%q) bad tier: got %v, want ErrInvalidTokenTier", rawURL, err)
		}
		if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{TTLMinutes: 1441}); !errors.Is(err, ErrInvalidTokenTTL) {
			t.Fatalf("Issue(%q) bad ttl: got %v, want ErrInvalidTokenTTL", rawURL, err)
		}
		if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{ProjectID: "../bad"}); !errors.Is(err, ErrInvalidTokenProjectID) {
			t.Fatalf("Issue(%q) bad project_id: got %v, want ErrInvalidTokenProjectID", rawURL, err)
		}
	}

	// Zero audit entries written for disabled issuance attempts.
	entries, err := aud.List(ctx, 20)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected 0 audit entries for disabled TokenIssuer, got %d (err=%v)", len(entries), err)
	}

	// Nil receiver fails closed without panicking.
	var nilIssuer *TokenIssuer
	if _, err := nilIssuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(err, ErrGatewayTokenFailed) {
		t.Fatalf("nil TokenIssuer.Issue: got %v, want ErrGatewayTokenFailed", err)
	}
}

func TestTokenIssuerNoProxyRedirectBlockAndCustomTransport(t *testing.T) {
	ctx := context.Background()
	_, aud, _, dataDir := openTestProjectsEnv(t)
	const internalTok = "syn_internal_test_token_noproxy_2026_abcdef123456"
	if err := os.WriteFile(filepath.Join(dataDir, InternalTokenFilename), []byte(internalTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Default HTTPClient and HTTPClient with nil Transport both get cloned Proxy: nil without mutating caller client.
	callerClient := &http.Client{Timeout: 2 * time.Second}
	for _, tc := range []struct {
		name string
		cli  *http.Client
	}{
		{"nil_client", nil},
		{"client_without_transport", callerClient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issuer, err := NewTokenIssuer(TokenIssuerConfig{
				GatewayControlURL: "http://core-gateway.invalid:8082",
				DataDir:           dataDir,
				Audit:             aud,
				HTTPClient:        tc.cli,
			})
			if err != nil {
				t.Fatal(err)
			}
			tr, ok := issuer.client.Transport.(*http.Transport)
			if !ok || tr == nil || tr.Proxy != nil {
				t.Fatalf("expected *http.Transport with Proxy==nil, got %T (%v)", issuer.client.Transport, tr)
			}
			if tc.cli != nil && tc.cli.Transport != nil {
				t.Fatal("NewTokenIssuer mutated caller HTTPClient.Transport")
			}

			var proxyHits atomic.Int32
			spyProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				proxyHits.Add(1)
				w.WriteHeader(http.StatusTeapot)
			}))
			t.Cleanup(spyProxy.Close)
			t.Setenv("HTTP_PROXY", spyProxy.URL)
			t.Setenv("http_proxy", spyProxy.URL)

			if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(err, ErrGatewayTokenFailed) {
				t.Fatalf("expected ErrGatewayTokenFailed for unreachable host, got %v", err)
			}
			if proxyHits.Load() != 0 {
				t.Fatalf("spy HTTP_PROXY received %d request(s); expected 0", proxyHits.Load())
			}
		})
	}

	// 2. Redirect target MUST NOT receive X-Synapse-Internal-Token.
	var redirectHits atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectHits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(redirectTarget.Close)

	gwRedirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(gwRedirect.Close)

	redirIssuer, err := NewTokenIssuer(TokenIssuerConfig{
		GatewayControlURL: gwRedirect.URL,
		DataDir:           dataDir,
		Audit:             aud,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := redirIssuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(err, ErrGatewayTokenFailed) {
		t.Fatalf("expected redirect to fail closed, got %v", err)
	}
	if redirectHits.Load() != 0 {
		t.Fatalf("redirect target received %d request(s) with possible internal token leak", redirectHits.Load())
	}

	// 3. Explicit custom Transport is preserved and invoked.
	customRT := &spyRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
		body, _ := json.Marshal(map[string]any{
			"token":      "syn_join_custom_rt_ok",
			"project_id": "alpha-one",
			"tier":       "TIER_2_WORKSPACE_JAIL",
			"expires_at": "2026-12-28T00:00:00Z",
		})
		return &http.Response{
			StatusCode: http.StatusCreated,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(body))),
			Request:    r,
		}, nil
	}}
	customIssuer, err := NewTokenIssuer(TokenIssuerConfig{
		GatewayControlURL: "http://core-gateway.invalid:8082",
		DataDir:           dataDir,
		Audit:             aud,
		HTTPClient:        &http.Client{Transport: customRT},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := customIssuer.Issue(ctx, "user:admin", IssueTokenRequest{ProjectID: "alpha-one"}); err != nil || customRT.hits.Load() != 1 {
		t.Fatalf("expected custom transport hit (err=%v hits=%d)", err, customRT.hits.Load())
	}
}

func TestTokenIssuerURLEdgeCasesTokenValidationAndResponseGuards(t *testing.T) {
	ctx := context.Background()
	_, aud, _, dataDir := openTestProjectsEnv(t)

	// 1. Bad GatewayControlURLs fail closed without echoing embedded secrets.
	badURLs := []string{
		"http://admin:supersecret@127.0.0.1:8082",
		"http://127.0.0.1:8082?token=secret",
		"http://127.0.0.1:8082?",
		"http://127.0.0.1:8082#frag",
		"http://127.0.0.1:8082\n",
		"off://127.0.0.1:8082",
		"ftp://127.0.0.1:8082",
	}
	for _, bad := range badURLs {
		_, err := NewTokenIssuer(TokenIssuerConfig{GatewayControlURL: bad, DataDir: dataDir, Audit: aud})
		if err == nil {
			t.Fatalf("expected error for GatewayControlURL %q", bad)
		}
		if strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("error echoed secret from URL %q: %v", bad, err)
		}
	}

	// 2. Hardened readInternalTokenReadOnly: whitespace env fails closed (no disk fallback),
	// foreign prefixes, internal whitespace/control chars, oversized, and symlink rejected.
	const validTok = "syn_internal_valid_token_2026_1234567890abcdef"
	tokPath := filepath.Join(dataDir, InternalTokenFilename)
	if err := os.WriteFile(tokPath, []byte(validTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	issuer, err := NewTokenIssuer(TokenIssuerConfig{
		GatewayControlURL: "http://core-gateway.invalid:8082",
		DataDir:           dataDir,
		Audit:             aud,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, badEnv := range []string{
		"   ",
		"syn_sess_" + strings.Repeat("a", 32),
		"syn_mcp_" + strings.Repeat("a", 32),
		"syn_join_" + strings.Repeat("a", 32),
		"syn_setup_" + strings.Repeat("a", 32),
		strings.Repeat("a", 20) + " " + strings.Repeat("b", 20),
		strings.Repeat("a", MaxInternalTokenBytes+1),
	} {
		t.Setenv(InternalTokenEnvVar, badEnv)
		if _, err := issuer.readInternalTokenReadOnly(); err == nil {
			t.Fatalf("expected readInternalTokenReadOnly error for env len=%d", len(badEnv))
		}
	}
	t.Setenv(InternalTokenEnvVar, "")

	// Symlink token file and symlink dataDir rejected.
	symDir := t.TempDir()
	realFile := filepath.Join(symDir, "real.tok")
	_ = os.WriteFile(realFile, []byte(validTok+"\n"), 0o600)
	if err := os.Symlink(realFile, filepath.Join(symDir, InternalTokenFilename)); err == nil {
		symIssuer := &TokenIssuer{dataDir: symDir}
		if _, err := symIssuer.readInternalTokenReadOnly(); err == nil {
			t.Fatal("expected symlink .synapse-internal.token to be rejected")
		}
	}
	symLinkDataDir := filepath.Join(t.TempDir(), "link-data")
	if err := os.Symlink(dataDir, symLinkDataDir); err == nil {
		symDirIssuer := &TokenIssuer{dataDir: symLinkDataDir}
		if _, err := symDirIssuer.readInternalTokenReadOnly(); err == nil {
			t.Fatal("expected symlink dataDir to be rejected")
		}
	}

	// 3. Invalid upstream responses fail closed without appending an audit entry.
	badResponses := []string{
		`{"token":"syn_join_ok","project_id":"../bad","tier":"TIER_2_WORKSPACE_JAIL","expires_at":"2026-12-28T00:00:00Z"}`,
		`{"token":"syn_join_ok","project_id":"alpha","tier":"TIER_99","expires_at":"2026-12-28T00:00:00Z"}`,
		`{"token":"syn_join_ok","project_id":"alpha","tier":"TIER_2_WORKSPACE_JAIL","expires_at":"not-rfc3339"}`,
		`{"token":"syn_join_bad\nline","project_id":"alpha","tier":"TIER_2_WORKSPACE_JAIL","expires_at":"2026-12-28T00:00:00Z"}`,
		`{"token":"` + strings.Repeat("a", 65*1024) + `","project_id":"alpha","tier":"TIER_2_WORKSPACE_JAIL","expires_at":"2026-12-28T00:00:00Z"}`,
	}
	for i, body := range badResponses {
		rt := &spyRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusCreated,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		}}
		badRespIssuer, err := NewTokenIssuer(TokenIssuerConfig{
			GatewayControlURL: "http://core-gateway.invalid:8082",
			DataDir:           dataDir,
			Audit:             aud,
			HTTPClient:        &http.Client{Transport: rt},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := badRespIssuer.Issue(ctx, "user:admin", IssueTokenRequest{ProjectID: "alpha"}); !errors.Is(err, ErrGatewayTokenFailed) {
			t.Fatalf("badResp[%d]: expected ErrGatewayTokenFailed, got %v", i, err)
		}
	}
	entries, err := aud.List(ctx, 20)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected 0 audit entries after rejected upstream responses, got %d (err=%v)", len(entries), err)
	}
}
