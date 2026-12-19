package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
)

type stubAudit struct {
	entries []audit.Entry
	err     error
}

func (a *stubAudit) Append(_ context.Context, in audit.EntryInput) (*audit.Entry, error) {
	if a.err != nil {
		return nil, a.err
	}
	e := audit.Entry{
		Seq:       int64(len(a.entries) + 1),
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Actor:     in.Actor,
		Action:    in.Action,
		Target:    in.Target,
		Status:    in.Status,
		Summary:   in.Summary,
		Details:   in.Details,
	}
	a.entries = append(a.entries, e)
	return &e, nil
}

func (a *stubAudit) Verify(_ context.Context) (*audit.VerifyReport, error) {
	if a.err != nil {
		return nil, a.err
	}
	return &audit.VerifyReport{Valid: true, TotalEntries: len(a.entries), HeadHash: "HEAD"}, nil
}

func (a *stubAudit) List(_ context.Context, limit int) ([]audit.Entry, error) {
	if a.err != nil {
		return nil, a.err
	}
	if limit > len(a.entries) {
		limit = len(a.entries)
	}
	out := make([]audit.Entry, limit)
	copy(out, a.entries[:limit])
	return out, nil
}

type stubSecrets struct {
	values map[string]map[string][]byte
	err    error
}

func (s *stubSecrets) ListKeys(_ context.Context, scope string) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	m := s.values[scope]
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out, nil
}

func (s *stubSecrets) Get(_ context.Context, _, scope, key string) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	v, ok := s.values[scope][key]
	if !ok {
		return nil, errors.New("not found")
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func TestProtocolValidationAndScopes(t *testing.T) {
	t.Parallel()
	if err := ValidateProjectID("default-project"); err != nil {
		t.Fatalf("expected valid project id, got %v", err)
	}
	for _, bad := range []string{"", "a", "../etc", "BAD", "proj..1", "proj\nname", strings.Repeat("a", 65)} {
		if err := ValidateProjectID(bad); err == nil {
			t.Errorf("expected invalid project id for %q", bad)
		}
	}

	cases := []struct {
		name     string
		granted  []string
		required string
		want     bool
	}{
		{"read allows read", []string{ScopeRead}, ScopeRead, true},
		{"read denies execute", []string{ScopeRead}, ScopeExecute, false},
		{"read denies admin", []string{ScopeRead}, ScopeAdmin, false},
		{"execute allows execute", []string{ScopeExecute}, ScopeExecute, true},
		{"execute denies admin", []string{ScopeExecute}, ScopeAdmin, false},
		{"admin allows read", []string{ScopeAdmin}, ScopeRead, true},
		{"admin allows execute", []string{ScopeAdmin}, ScopeExecute, true},
		{"admin allows admin", []string{ScopeAdmin}, ScopeAdmin, true},
		{"empty denies read", nil, ScopeRead, false},
		{"unknown required denied", []string{ScopeAdmin}, "root", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasScope(tc.granted, tc.required); got != tc.want {
				t.Fatalf("HasScope(%v, %q) = %v, want %v", tc.granted, tc.required, got, tc.want)
			}
		})
	}
}

func TestRateLimiterWindowAndEviction(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(func() time.Time { return now })

	d1 := rl.Allow("key-1", 2)
	d2 := rl.Allow("key-1", 2)
	d3 := rl.Allow("key-1", 2)
	if !d1.Allowed || !d2.Allowed || d3.Allowed {
		t.Fatalf("expected first two allowed and third rejected: %+v %+v %+v", d1, d2, d3)
	}
	if d3.RetryAfterSec < 1 || d3.Remaining != 0 || d3.Limit != 2 {
		t.Fatalf("unexpected rate limit decision: %+v", d3)
	}

	now = now.Add(61 * time.Second)
	d4 := rl.Allow("key-1", 2)
	if !d4.Allowed || d4.Remaining != 1 {
		t.Fatalf("expected recovery after 60s window, got %+v", d4)
	}

	for i := 0; i < MaxRateLimitBuckets+5; i++ {
		rl.Allow("bucket-"+string(rune('a'+(i%26)))+"-"+jsonInt(i), 5)
	}
	if got := len(rl.buckets); got > MaxRateLimitBuckets {
		t.Fatalf("expected buckets capped at %d, got %d", MaxRateLimitBuckets, got)
	}
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestScrubTextAndValue(t *testing.T) {
	t.Parallel()
	pemStart := "-----BEG" + "IN PRIVATE KEY-----"
	pemEnd := "-----E" + "ND PRIVATE KEY-----"
	skTok := "sk-test-" + strings.Repeat("a", 24)
	ghTok := "gh" + "p_" + strings.Repeat("b", 20)
	synTok := "syn_mcp_" + strings.Repeat("c", 16)
	known := []string{"SuperSecretValue99"}

	raw := strings.Join([]string{
		"\x1b[31merror\x1b[0m",
		"known=SuperSecretValue99",
		"Authorization: Bearer abcdef1234567890",
		"token=" + synTok,
		"gh=" + ghTok,
		"openai=" + skTok,
		"url=https://admin:pass123@example.invalid/api",
		pemStart + "body" + pemEnd,
		"password=myhunterpassword",
	}, "\n")

	got, n := ScrubText(raw, known)
	if n == 0 {
		t.Fatalf("expected redactions, got 0")
	}
	for _, secret := range []string{"SuperSecretValue99", "abcdef1234567890", synTok, ghTok, skTok, "pass123", "myhunterpassword", pemStart, "\x1b["} {
		if strings.Contains(got, secret) {
			t.Errorf("leaked secret %q in scrubbed output: %s", secret, got)
		}
	}

	val := map[string]any{
		"secret_keys":           []any{"DB_PASSWORD", "API_TOKEN"},
		"secret_keys_available": []any{"JWT_SECRET"},
		"prompt_tokens":         12,
		"api_key":               "plaintext-key-value",
		"nested":                map[string]any{"note": "Bearer xyz987654321", "token": "raw-tok-123456"},
	}
	clean := ScrubValue(val, known).(map[string]any)
	keys := clean["secret_keys"].([]any)
	if len(keys) != 2 || keys[0] != "DB_PASSWORD" {
		t.Fatalf("expected secret_keys names preserved, got %#v", keys)
	}
	if clean["prompt_tokens"] != 12 {
		t.Fatalf("expected prompt_tokens preserved, got %#v", clean["prompt_tokens"])
	}
	if clean["api_key"] != RedactedPlaceholder {
		t.Fatalf("expected api_key redacted, got %#v", clean["api_key"])
	}
	nested := clean["nested"].(map[string]any)
	if nested["token"] != RedactedPlaceholder || strings.Contains(nested["note"].(string), "xyz987654321") {
		t.Fatalf("expected nested secrets redacted, got %#v", nested)
	}
}

func TestServerLifecycleAndErrors(t *testing.T) {
	t.Parallel()
	aud := &stubAudit{}
	srv, err := New(Config{Audit: aud, Version: "v2.5.1"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Register an execute-scoped tool and an admin-scoped tool to verify enforcement.
	if err := srv.RegisterTool(ToolDefinition{
		Name:        "test_exec_tool",
		Description: "execute test",
		InputSchema: map[string]any{"type": "object"},
		Annotations: ToolAnnotations{Title: "Exec Test"},
	}, ScopeExecute, func(context.Context, Caller, map[string]any) (any, bool, error) {
		return map[string]any{"ok": true}, false, nil
	}); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}
	if err := srv.RegisterTool(ToolDefinition{
		Name:        "test_admin_tool",
		Description: "admin test",
		InputSchema: map[string]any{"type": "object"},
		Annotations: ToolAnnotations{Title: "Admin Test"},
	}, ScopeAdmin, func(context.Context, Caller, map[string]any) (any, bool, error) {
		return map[string]any{"ok": true}, false, nil
	},
	); err != nil {
		t.Fatalf("RegisterTool admin: %v", err)
	}

	readCaller := Caller{Actor: "mcp:key:k1", KeyID: "k1", Scopes: []string{ScopeRead}}
	// initialize
	initResp := srv.HandleBytes(context.Background(), readCaller, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	initJSON, _ := json.Marshal(initResp)
	if initResp.Error != nil || !strings.Contains(string(initJSON), `"synapse-core-mcp"`) || !strings.Contains(string(initJSON), `"protocolVersion":"2024-11-05"`) {
		t.Fatalf("unexpected initialize response: %s", initJSON)
	}

	// notifications/initialized without id -> silent notification
	notifResp := srv.HandleBytes(context.Background(), readCaller, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if !notifResp.IsNotification {
		t.Fatalf("expected notification flag true")
	}
	// ping
	pingResp := srv.HandleBytes(context.Background(), readCaller, []byte(`{"jsonrpc":"2.0","id":"p1","method":"ping"}`))
	pingJSON, _ := json.Marshal(pingResp)
	if pingResp.Error != nil || !strings.Contains(string(pingJSON), `"result":{}`) {
		t.Fatalf("unexpected ping response: %s", pingJSON)
	}

	// tools/list sorted deterministically with explicit annotations
	listResp := srv.HandleBytes(context.Background(), readCaller, []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if listResp.Error != nil {
		t.Fatalf("tools/list error: %+v", listResp.Error)
	}
	toolsPayload := listResp.Result.(map[string]any)["tools"].([]ToolDefinition)
	if len(toolsPayload) != 44 { // 42 built-in + 2 test tools
		t.Fatalf("expected 44 tools, got %d", len(toolsPayload))
	}
	for i := 1; i < len(toolsPayload); i++ {
		if toolsPayload[i-1].Name >= toolsPayload[i].Name {
			t.Fatalf("tools/list not sorted: %s >= %s", toolsPayload[i-1].Name, toolsPayload[i].Name)
		}
	}

	// Error cases
	errCases := []struct {
		name   string
		caller Caller
		raw    string
		code   int
	}{
		{"parse error", readCaller, `{invalid`, CodeParseError},
		{"batch rejected", readCaller, `[]`, CodeInvalidRequest},
		{"bad jsonrpc version", readCaller, `{"jsonrpc":"1.0","id":1,"method":"ping"}`, CodeInvalidRequest},
		{"missing method", readCaller, `{"jsonrpc":"2.0","id":1}`, CodeInvalidRequest},
		{"bool id rejected", readCaller, `{"jsonrpc":"2.0","id":true,"method":"ping"}`, CodeInvalidRequest},
		{"oversized rejected", readCaller, `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", MaxRequestBytes+10) + `"}}`, CodeInvalidRequest},
		{"unknown method", readCaller, `{"jsonrpc":"2.0","id":1,"method":"prompts/get"}`, CodeMethodNotFound},
		{"unregistered tool", readCaller, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"unknown_unregistered_tool","arguments":{}}}`, CodeMethodNotFound},
		{"unknown field in params", readCaller, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"synapse_list_peers","extra":1}}`, CodeInvalidParams},
		{"empty tool name", readCaller, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":""}}`, CodeInvalidParams},
		{"no read scope on tools/list", Caller{Actor: "x"}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, CodeForbidden},
		{"read denied execute tool", readCaller, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test_exec_tool","arguments":{}}}`, CodeForbidden},
		{"execute denied admin tool", Caller{Actor: "x", Scopes: []string{ScopeExecute}}, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test_admin_tool","arguments":{}}}`, CodeForbidden},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := srv.HandleBytes(context.Background(), tc.caller, []byte(tc.raw))
			if resp.Error == nil || resp.Error.Code != tc.code {
				t.Fatalf("got %+v, want error code %d", resp, tc.code)
			}
		})
	}

	// Execute tool succeeds for execute scope and records audit
	execResp := srv.HandleBytes(context.Background(), Caller{Actor: "mcp:exec", Scopes: []string{ScopeExecute}}, []byte(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"test_exec_tool","arguments":{}}}`))
	if execResp.Error != nil {
		t.Fatalf("expected execute tool to succeed, got %+v", execResp.Error)
	}
	if len(aud.entries) < 3 {
		t.Fatalf("expected audit entries for denials and call, got %d", len(aud.entries))
	}

	// Audit write error fails closed
	failSrv, _ := New(Config{Audit: &stubAudit{err: errors.New("disk full")}})
	failResp := failSrv.HandleBytes(context.Background(), readCaller, []byte(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"synapse_list_peers","arguments":{}}}`))
	if failResp.Error == nil || failResp.Error.Code != CodeInternalError {
		t.Fatalf("expected internal error when audit fails, got %+v", failResp)
	}
}
