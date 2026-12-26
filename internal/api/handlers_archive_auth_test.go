package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

func doJSONFromAddr(
	t *testing.T,
	h *apiTestHarness,
	remoteAddr, method, path string,
	body any,
	cookie *http.Cookie,
	headers map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:8090"+path, &buf)
	req.RemoteAddr = remoteAddr
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(rec, req)
	return rec
}

func TestArchiveSealFromSeq1AfterHTTPAuthLifecycle(t *testing.T) {
	env := newArchiveAPITestEnv(t)
	h := env.h
	ctx := context.Background()

	setupTokBytes, err := os.ReadFile(h.auth.SetupTokenPath())
	if err != nil {
		t.Fatal(err)
	}
	setupTok := strings.TrimSpace(string(setupTokBytes))
	synthSecretUser := strings.Join([]string{"syn", "mcp", "pastedtoken12345"}, "_")
	ipV4Prefix := strings.Join([]string{"198", "51", "100"}, ".")
	ipRLPrefix := strings.Join([]string{"203", "0", "113"}, ".")
	ipV6Addr := strings.Join([]string{"2001", "db8", "", "44"}, ":")

	// 1. Setup with invalid token -> 403 (service.go audit call #2).
	if r := doJSONFromAddr(t, h, ipV4Prefix+".44:51234", http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": "wrong-setup-token", "username": "admin", "password": "StrongAdminPassword!2026",
	}, nil, nil); r.Code != http.StatusForbidden {
		t.Fatalf("invalid setup token = %d %s, want 403", r.Code, r.Body.String())
	}

	// 2. Valid setup creating admin and operator -> 200 (service.go audit call #3).
	setupRec := doJSONFromAddr(t, h, ipV4Prefix+".44:51235", http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token":       setupTok,
		"admin_username":    "admin",
		"admin_password":    "StrongAdminPassword!2026",
		"operator_username": "ops-reader",
		"operator_password": "StrongOperatorPassword!2026",
	}, nil, nil)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("valid setup = %d %s, want 200", setupRec.Code, setupRec.Body.String())
	}
	adminCookie := extractSessionCookie(t, setupRec)
	var setupBody struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(setupRec.Body.Bytes(), &setupBody); err != nil {
		t.Fatal(err)
	}
	adminCSRF := map[string]string{auth.CSRFHeaderName: setupBody.CSRFToken}

	// 3. Setup replay from IPv6 -> 403 (service.go audit call #1).
	if r := doJSONFromAddr(t, h, "["+ipV6Addr+"]:51236", http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": setupTok, "username": "admin", "password": "AnotherStrongPassword!2026",
	}, nil, nil); r.Code != http.StatusForbidden {
		t.Fatalf("setup replay = %d %s, want 403", r.Code, r.Body.String())
	}

	// 4. Enroll and activate TOTP on admin so MFA login failure path is exercised.
	enrollRec := doJSONFromAddr(t, h, ipV4Prefix+".44:51237", http.MethodPost, "/api/v2/auth/totp", map[string]any{
		"action": "enroll",
	}, adminCookie, adminCSRF)
	if enrollRec.Code != http.StatusOK {
		t.Fatalf("totp enroll = %d %s, want 200", enrollRec.Code, enrollRec.Body.String())
	}
	var enrollBody struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(enrollRec.Body.Bytes(), &enrollBody); err != nil {
		t.Fatal(err)
	}
	totpCode, _, err := auth.ComputeTOTPCode(enrollBody.Secret, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if r := doJSONFromAddr(t, h, ipV4Prefix+".44:51237", http.MethodPost, "/api/v2/auth/totp", map[string]any{
		"action": "activate", "code": totpCode,
	}, adminCookie, adminCSRF); r.Code != http.StatusOK {
		t.Fatalf("totp activate = %d %s, want 200", r.Code, r.Body.String())
	}

	// 5. Unknown username with IP literal, secret-prefixed, and embedded secret usernames -> 401 (sessions_and_mfa.go call #2).
	for i, uname := range []string{ipV4Prefix + ".99", synthSecretUser, "u-" + synthSecretUser, "ghost-user"} {
		addr := ipV4Prefix + "." + string(rune('1'+i)) + "0:51238"
		if r := doJSONFromAddr(t, h, addr, http.MethodPost, "/api/v2/auth/login", map[string]any{
			"username": uname, "password": "WrongPassword!2026",
		}, nil, nil); r.Code != http.StatusUnauthorized {
			t.Fatalf("unknown login (%q) = %d %s, want 401", uname, r.Code, r.Body.String())
		}
	}

	// 6. Existing user wrong password -> 401 (sessions_and_mfa.go call #3).
	if r := doJSONFromAddr(t, h, ipV4Prefix+".50:51239", http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "ops-reader", "password": "WrongOperatorPassword!2026",
	}, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d %s, want 401", r.Code, r.Body.String())
	}

	// 7. MFA failure on admin -> 401 (sessions_and_mfa.go call #4).
	if r := doJSONFromAddr(t, h, ipV4Prefix+".60:51239", http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "admin", "password": "StrongAdminPassword!2026", "totp_code": "000000",
	}, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("bad MFA = %d %s, want 401", r.Code, r.Body.String())
	}

	// 8. Rate-limit repeated failures from dedicated RFC 5737 IP -> 429 (sessions_and_mfa.go call #1).
	for i := 0; i < 3; i++ {
		if r := doJSONFromAddr(t, h, ipRLPrefix+".77:40000", http.MethodPost, "/api/v2/auth/login", map[string]any{
			"username": "rl-target", "password": "WrongPassword!2026",
		}, nil, nil); r.Code != http.StatusUnauthorized {
			t.Fatalf("rl failure %d = %d %s, want 401", i, r.Code, r.Body.String())
		}
	}
	rlRec := doJSONFromAddr(t, h, ipRLPrefix+".77:40000", http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "rl-target", "password": "WrongPassword!2026",
	}, nil, nil)
	if rlRec.Code != http.StatusTooManyRequests || rlRec.Header().Get("Retry-After") == "" {
		t.Fatalf("rate-limited login = %d retry=%q body=%s, want 429", rlRec.Code, rlRec.Header().Get("Retry-After"), rlRec.Body.String())
	}

	// 9. Successful operator login -> 200 (sessions_and_mfa.go call #5).
	okRec := doJSONFromAddr(t, h, ipV4Prefix+".80:51240", http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "ops-reader", "password": "StrongOperatorPassword!2026",
	}, nil, nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid operator login = %d %s, want 200", okRec.Code, okRec.Body.String())
	}

	// 10. Seal audit snapshot starting from seq=1 through the real modules/archive engine.
	sealRec := doJSONFromAddr(t, h, ipV4Prefix+".44:51241", http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{
		"snapshot_id": "snap-auth-seq1", "project_id": "proj-auth", "from_seq": 1,
	}, adminCookie, adminCSRF)
	if sealRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v2/archive/snapshots/seal from_seq=1 = %d %s, want 201", sealRec.Code, sealRec.Body.String())
	}
	var sealResp struct {
		Snapshot struct {
			FirstSeq   int64 `json:"first_seq"`
			EntryCount int   `json:"entry_count"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(sealRec.Body.Bytes(), &sealResp); err != nil {
		t.Fatal(err)
	}
	if sealResp.Snapshot.FirstSeq != 1 || sealResp.Snapshot.EntryCount < 8 {
		t.Fatalf("unexpected sealed snapshot bounds: %+v", sealResp.Snapshot)
	}

	// 11. Verify sealed snapshot via HTTP -> 200 valid:true, signature_valid:true, chain_valid:true.
	verRec := doJSONFromAddr(t, h, ipV4Prefix+".44:51242", http.MethodPost, "/api/v2/archive/snapshots/snap-auth-seq1/verify", map[string]any{}, adminCookie, adminCSRF)
	if verRec.Code != http.StatusOK || !strings.Contains(verRec.Body.String(), `"valid":true`) ||
		!strings.Contains(verRec.Body.String(), `"signature_valid":true`) || !strings.Contains(verRec.Body.String(), `"chain_valid":true`) {
		t.Fatalf("verify snapshot = %d %s, want 200 valid", verRec.Code, verRec.Body.String())
	}

	// 12. Inspect audit_logs directly: zero raw IPs, zero "ip" key, zero synthetic secret usernames, ip_tag present.
	rows, err := h.store.ReaderDB().QueryContext(ctx, `SELECT action, target, details_json FROM audit_logs ORDER BY seq ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var foundTag int
	for rows.Next() {
		var action, target, details string
		if err := rows.Scan(&action, &target, &details); err != nil {
			t.Fatal(err)
		}
		for _, needle := range []string{ipV4Prefix, ipRLPrefix, ipV6Addr, `"ip":`, synthSecretUser} {
			if strings.Contains(target, needle) || strings.Contains(details, needle) {
				t.Fatalf("audit row action=%s leaked %q (target=%q details=%q)", action, needle, target, details)
			}
		}
		if strings.Contains(details, `"ip_tag":"ip-`) {
			foundTag++
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if foundTag < 8 {
		t.Fatalf("expected >= 8 audit rows carrying ip_tag, got %d", foundTag)
	}
}
