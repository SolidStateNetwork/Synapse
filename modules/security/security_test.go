package security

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
		if m.Name != "security" || m.Version != ModuleVersion || m.ContractVersion != modulecontract.ContractV1 {
			t.Fatalf("unexpected manifest header: %+v", m)
		}
		if len(m.Rights) != 0 || m.Rights == nil {
			t.Fatalf("expected non-nil empty rights, got %#v", m.Rights)
		}
		if len(m.UIEntries) != 1 || m.UIEntries[0].ID != "secops" || m.UIEntries[0].Title != "SecOps" || m.UIEntries[0].Route != "/modules/security" || m.UIEntries[0].Category != "security" {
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
		fixed := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
		eng, err := New(Config{
			Version:     "0.2.0",
			ModuleToken: "tok-sec-123",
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

	eng, err := New(Config{ModuleToken: "sec-secret-token"})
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
			req.Header.Set(modulecontract.ModuleTokenHeader, "sec-secret-token")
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
			req.Header.Set(modulecontract.ModuleTokenHeader, "sec-secret-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s status = %d, want 404", tc.method, tc.path, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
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
			{method: http.MethodGet, path: "/v1/lapi-status", allow: http.MethodPost},
			{method: http.MethodGet, path: "/v1/evaluate-fim", allow: http.MethodPost},
			{method: http.MethodGet, path: "/v1/evaluate-intrusion", allow: http.MethodPost},
			{method: http.MethodGet, path: "/v1/plan-blocklist", allow: http.MethodPost},
			{method: http.MethodGet, path: "/v1/evaluate-score", allow: http.MethodPost},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set(modulecontract.ModuleTokenHeader, "sec-secret-token")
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
		}
	})

	t.Run("strict JSON rejects unknown field, trailing tokens, and >1 MiB body", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			body []byte
			want int
		}{
			{name: "unknown field", body: []byte(`{"node_id":"n1","extra":true}`), want: http.StatusBadRequest},
			{name: "trailing token", body: []byte(`{"node_id":"n1"}{"node_id":"n2"}`), want: http.StatusBadRequest},
			{name: "invalid syntax", body: []byte(`{"node_id":`), want: http.StatusBadRequest},
			{name: "oversized body", body: append([]byte(`{"node_id":"`), append(bytes.Repeat([]byte("a"), MaxRequestBytes), []byte(`"}`)...)...), want: http.StatusRequestEntityTooLarge},
			{name: "oversized trailing bytes", body: append([]byte(`{"node_id":"n1"}`), bytes.Repeat([]byte(" "), MaxRequestBytes)...), want: http.StatusRequestEntityTooLarge},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodPost, "/v1/evaluate-score", bytes.NewReader(tc.body))
			req.Header.Set(modulecontract.ModuleTokenHeader, "sec-secret-token")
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

func TestScrubSecurityTextAndHelpers(t *testing.T) {
	t.Parallel()

	pemHeader := "-----BEGIN " + "PRIVATE KEY-----"
	pemFooter := "-----END " + "PRIVATE KEY-----"
	synTok := "syn_" + "1234567890abcdef"
	ghTok := "ghp_" + "1234567890abcdef"
	ghPat := "github_pat_" + "1234567890_abcdef"
	glPat := "glpat-" + "1234567890abcdef"
	slackTok := "xoxb-" + "1234567890-abcdef"
	skTok := "sk-proj-" + "1234567890abcdef"
	awsKey := "AKIA" + "0123456789ABCDEF"
	googleKey := "AIza" + "SyA1234567890abcdef123456"

	cases := []struct {
		name      string
		raw       string
		secrets   []string
		forbidden []string
	}{
		{
			name:      "known secrets longest first",
			raw:       "leak=alphaBetaGamma and alphaBeta and short",
			secrets:   []string{"alphaBeta", "alphaBetaGamma", "short"},
			forbidden: []string{"alphaBetaGamma", "alphaBeta"},
		},
		{
			name:      "pem block and standalone header",
			raw:       "hdr " + pemHeader + "\nMIIB\n" + pemFooter + " tail " + pemHeader,
			forbidden: []string{"MIIB", pemHeader, pemFooter},
		},
		{
			name:      "bearer and basic headers",
			raw:       "Authorization: Bearer abc123SECRET and Basic dXNlcjpwYXNz",
			forbidden: []string{"abc123SECRET", "dXNlcjpwYXNz"},
		},
		{
			name:      "provider token prefixes",
			raw:       strings.Join([]string{synTok, ghTok, ghPat, glPat, slackTok, skTok, awsKey, googleKey}, " "),
			forbidden: []string{synTok, ghTok, ghPat, glPat, slackTok, skTok, awsKey, googleKey},
		},
		{
			name:      "url userinfo and key-value secrets",
			raw:       "https://admin:superpass99@example.test/api password=pwvalue passwd='p2' secret=\"s3\" token: t4 api_key=k5 apikey=k6",
			forbidden: []string{"superpass99", "pwvalue", "p2", "s3", "t4", "k5", "k6"},
		},
		{
			name:      "json-quoted secrets, x-api-key, access_token, client_secret, passphrase",
			raw:       `{"password": "jpass","x-api-key":"jxkey","access_token":"jacc","refresh_token":"jref","client_secret":"jcsec","passphrase":"jphr"}`,
			forbidden: []string{"jpass", "jxkey", "jacc", "jref", "jcsec", "jphr"},
		},
		{
			name:      "empty-user URL and password containing at-sign",
			raw:       "https://:emptyUserSec@example.test/a https://u:p@ss@example.test/b",
			forbidden: []string{"emptyUserSec", "p@ss"},
		},
		{
			name:      "Token, Digest, and ApiKey auth headers",
			raw:       "Token tokVal1 Digest digVal2 ApiKey akVal3",
			forbidden: []string{"tokVal1", "digVal2", "akVal3"},
		},
		{
			name:      "generic known_secrets do not break structural regexes",
			raw:       "Authorization: Bearer bearerVal9 password=kvPassVal8",
			secrets:   []string{"password", "Bearer"},
			forbidden: []string{"bearerVal9", "kvPassVal8"},
		},
		{
			name:      "truncated pem header hides key body",
			raw:       "prefix " + pemHeader + " MIIBase64BodyHere",
			forbidden: []string{pemHeader, "MIIBase64BodyHere"},
		},
		{
			name:      "repeated scheme keywords, optional separators, and quoted auth values",
			raw:       `basic Basic credAlpha123 failed auth token Bearer jwtBeta456 Bearer token secGamma789 Bearer="quotedDoubleVal" Token:'quotedSingleVal' ApiKey:colonKeyVal`,
			forbidden: []string{"credAlpha123", "jwtBeta456", "secGamma789", "quotedDoubleVal", "quotedSingleVal", "colonKeyVal"},
		},
		{
			name:      "digest multi-param header redacts credential fields",
			raw:       `Authorization: Digest username="digUser1", realm="syn", nonce="digNonce2", opaque="digOpaque3", cnonce="digCnonce4", response=digResp5`,
			forbidden: []string{"digUser1", "digNonce2", "digOpaque3", "digCnonce4", "digResp5"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := scrubSecurityText(tc.raw, tc.secrets)
			if !strings.Contains(got, RedactedPlaceholder) {
				t.Fatalf("expected placeholder in %q", got)
			}
			for _, bad := range tc.forbidden {
				if strings.Contains(got, bad) {
					t.Fatalf("scrubbed output leaked %q: %q", bad, got)
				}
			}
		})
	}

	if got := scrubSecurityText("clean message status=ok", nil); got != "clean message status=ok" {
		t.Fatalf("unexpected over-redaction: %q", got)
	}
	if got := scrubSecurityText("clean message mytoken=ok", nil); strings.Contains(got, "=ok") {
		t.Fatalf("expected mytoken value redacted for parity: %q", got)
	}
	if got := scrubSecurityText("Authorization: Bearer ", nil); got != "Authorization: Bearer " {
		t.Fatalf("trailing scheme keyword altered unexpectedly: %q", got)
	}
	if got := scrubSecurityText("multibyte äöü", []string{"äöü"}); got != "multibyte äöü" {
		t.Fatalf("3-rune 6-byte secret should not be redacted: %q", got)
	}
	if got := scrubSecurityText("bad\x00utf\xfftext", nil); strings.Contains(got, "\x00") {
		t.Fatalf("control char not stripped: %q", got)
	}
	if !hasControlOrInvalidUTF8("c1\u0085ctrl") || !hasControlOrInvalidUTF8Bytes([]byte("c1\u0085ctrl")) || !hasControlOrInvalidUTF8Bytes([]byte{0xff, 0xfe}) {
		t.Fatal("expected C1 control char and invalid UTF-8 bytes to be rejected")
	}
	if got := truncateRunes("héllo wörld", 5); got != "héllo" {
		t.Fatalf("truncateRunes = %q, want %q", got, "héllo")
	}
	if got := truncateRunes("abc", 0); got != "" {
		t.Fatalf("truncateRunes(0) = %q, want empty", got)
	}
	if got := sortUniqueStrings(nil); len(got) != 0 || got == nil {
		t.Fatalf("sortUniqueStrings(nil) = %#v, want empty non-nil", got)
	}
	if got := sortUniqueStrings([]string{"b", "a", "b"}); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("sortUniqueStrings = %#v, want [a b]", got)
	}
	if isValidSlugID("bad..id") || isValidSlugID("") || !isValidSlugID("node-01.prod_a") {
		t.Fatal("unexpected isValidSlugID result")
	}
	if canonicalSHA256(make(chan int)) != "" {
		t.Fatal("expected empty canonicalSHA256 for unmarshalable input")
	}

	// [HIGH-01] Repeated Digest keywords must complete in linear time.
	start := time.Now()
	_ = redactAuthHeaders(strings.Repeat("Digest ", 50000))
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("redactAuthHeaders took %v on 50k Digest keywords (expected < 2s)", elapsed)
	}

	// [MEDIUM-01] & [MEDIUM-05] parity checks.
	if got := scrubSecurityText(`Bearer "Bearer" supersecret123`, nil); !strings.Contains(got, `Bearer "`+RedactedPlaceholder+`"`) {
		t.Fatalf("quoted Bearer skipped: %q", got)
	}
	if got := scrubSecurityText(`Basic 'token' supersecret123`, nil); !strings.Contains(got, `Basic '`+RedactedPlaceholder+`'`) {
		t.Fatalf("quoted Basic token skipped: %q", got)
	}
	if got := scrubSecurityText(`Bearer token,secretvalue`, nil); !strings.HasPrefix(got, `Bearer `+RedactedPlaceholder+`,`) {
		t.Fatalf("comma-terminated scheme skipped: %q", got)
	}
	if got := scrubSecurityText(`Bearer token;secretvalue`, nil); !strings.HasPrefix(got, `Bearer `+RedactedPlaceholder+`;`) {
		t.Fatalf("semicolon-terminated scheme skipped: %q", got)
	}
	if got := scrubSecurityText(`Bearer "unclosed_secret`, nil); strings.Contains(got, "unclosed_secret") {
		t.Fatalf("unclosed quote leaked: %q", got)
	}
	for _, tc := range []struct {
		in   string
		leak string
	}{
		{`Digest nonce="abc;def", response="secret123"`, "secret123"},
		{`Digest response='a\'secret123'`, "secret123"},
		{"-----BEGIN PGP PRIVATE " + "KEY BLOCK-----\npgpbody\n-----END PGP PRIVATE " + "KEY BLOCK-----", "pgpbody"},
		{"prefix -----END CERTIFICATE----- suffix", "-----END CERTIFICATE-----"},
		{"https://colonlesssecret@example.test/api", "colonlesssecret"},
		{"sts ASIA0123456789ABCDEF", "ASIA0123456789ABCDEF"},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMTIzIn0.signature12345", "signature12345"},
		{"foo,password=commasecret9", "commasecret9"},
		{`{"my_api_key":"a\"tailsecret","ok":true}`, "tailsecret"},
	} {
		got := scrubSecurityText(tc.in, nil)
		if strings.Contains(got, tc.leak) {
			t.Fatalf("scrubSecurityText(%q) leaked %q: %q", tc.in, tc.leak, got)
		}
	}
}
