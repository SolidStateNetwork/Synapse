package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHardenedInstallScriptGuardrails(t *testing.T) {
	handler, _, _, _ := setupTestGateway(t)

	req := httptest.NewRequest(http.MethodGet, "/install.sh", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Host = "gateway.example.org"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /install.sh, got %d", rec.Code)
	}

	script := rec.Body.String()
	if strings.Contains(script, "@@CORE_URL@@") {
		t.Fatalf("expected @@CORE_URL@@ placeholder to be replaced in /install.sh")
	}

	requiredTokens := []string{
		"https://gateway.example.org",
		"require_secure_url()",
		"SYNAPSE_ALLOW_INSECURE_HTTP",
		"verify_sha256()",
		"SHA256SUMS.txt",
		"verify_signature()",
		"TODO(P2)",
		"Unsupported CPU architecture",
		`SYNAPSE_JOIN_TOKEN="$TOKEN" "$INSTALL_DIR/axon" "$@"`,
	}
	for _, token := range requiredTokens {
		if !strings.Contains(script, token) {
			t.Fatalf("expected hardened /install.sh to contain %q", token)
		}
	}

	if strings.Contains(script, `"$INSTALL_DIR/axon" "$@" "$TOKEN"`) {
		t.Fatalf("expected /install.sh not to pass join token as a positional CLI argument")
	}

	if strings.Contains(script, `download_url "https://github.com/SolidStateNetwork/Synapse/releases/latest/download/axon-linux-${ARCH}" "$TMP_BIN"`) {
		t.Fatalf("expected unverified direct GitHub Releases fallback download to be removed from /install.sh")
	}

	// Empty Host fallback uses loopback http://127.0.0.1:8081 cleanly without Sprintf formatting corruption.
	emptyHostReq := httptest.NewRequest(http.MethodGet, "/install.sh", nil)
	emptyHostReq.Host = ""
	emptyHostRec := httptest.NewRecorder()
	handler.ServeHTTP(emptyHostRec, emptyHostReq)
	if emptyHostRec.Code != http.StatusOK || !strings.Contains(emptyHostRec.Body.String(), "http://127.0.0.1:8081") {
		t.Fatalf("expected loopback fallback URL when Host is empty, got code=%d", emptyHostRec.Code)
	}
}
