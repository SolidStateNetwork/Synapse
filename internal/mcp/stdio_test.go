package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestServeStdioLifecycleAndLimits(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	srv, err := New(Config{
		Audit:           &stubAudit{},
		Clock:           func() time.Time { return now },
		RateLimitPerMin: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	caller := Caller{Actor: "stdio:local", KeyID: "stdio-1", Scopes: []string{ScopeRead}, RateLimitPerMin: 10}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"ping"}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	if err := ServeStdio(context.Background(), srv, strings.NewReader(input), &stdout, &stderr, caller); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected clean stderr, got %s", stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON responses (notification silent), got %d:\n%s", len(lines), stdout.String())
	}
	for _, line := range lines {
		var env map[string]any
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("stdout contained non-JSON line %q: %v", line, err)
		}
		if env["jsonrpc"] != "2.0" {
			t.Fatalf("unexpected envelope: %s", line)
		}
	}

	// Oversized line returns -32600 and error
	huge := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", MaxRequestBytes+64) + `"}}` + "\n"
	var out2, err2 bytes.Buffer
	if err := ServeStdio(context.Background(), srv, strings.NewReader(huge), &out2, &err2, caller); err == nil {
		t.Fatalf("expected error on oversized stdio line")
	}
	if !strings.Contains(out2.String(), "-32600") {
		t.Fatalf("expected -32600 error response, got %s", out2.String())
	}

	// Rate limit returns -32002
	rlCaller := Caller{Actor: "stdio:rl", KeyID: "rl-1", Scopes: []string{ScopeRead}, RateLimitPerMin: 1}
	twoLines := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"
	var out3, err3 bytes.Buffer
	if err := ServeStdio(context.Background(), srv, strings.NewReader(twoLines), &out3, &err3, rlCaller); err != nil {
		t.Fatalf("ServeStdio rate limit: %v", err)
	}
	if !strings.Contains(out3.String(), "-32002") {
		t.Fatalf("expected -32002 rate limit response, got %s", out3.String())
	}
}
