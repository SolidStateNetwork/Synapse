package logs

import (
	"slices"
	"strings"
	"testing"
)

func TestScrubLine_KnownVaultSecrets(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		line        string
		secrets     []string
		want        string
		wantCount   int
		forbidParts []string
	}{
		{
			name:        "longest-first prevents partial prefix leak",
			line:        "connecting with key my-vault-secret-extended-99 and fallback my-vault-secret",
			secrets:     []string{"my-vault-secret", "my-vault-secret-extended-99"},
			want:        "connecting with key [REDACTED_SECRET] and fallback [REDACTED_SECRET]",
			wantCount:   2,
			forbidParts: []string{"my-vault-secret", "-extended-99"},
		},
		{
			name:      "secrets shorter than 6 chars after trim are ignored",
			line:      "status=ok code=12345 real=super-secret-value",
			secrets:   []string{"", "   ", "ok", " 12345 ", "  super-secret-value  "},
			want:      "status=ok code=12345 real=[REDACTED_SECRET]",
			wantCount: 1,
		},
		{
			name:      "known secret matching placeholder words does not re-redact placeholder",
			line:      "first=alphaSecret99 second=SECRET1",
			secrets:   []string{"alphaSecret99", "SECRET", "REDACTED", "SECRET1"},
			want:      "first=[REDACTED_SECRET] second=[REDACTED_SECRET]",
			wantCount: 2,
		},
		{
			name:        "ansi-wrapped vault secret is stripped and scrubbed",
			line:        "\x1b[31m" + "vault-secret-wrapped" + "\x1b[0m",
			secrets:     []string{"vault-secret-wrapped"},
			want:        "[REDACTED_SECRET]",
			wantCount:   1,
			forbidParts: []string{"vault-secret-wrapped", "\x1b"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			origSecrets := slices.Clone(tc.secrets)
			got, count := ScrubLine(tc.line, tc.secrets)
			if got != tc.want {
				t.Fatalf("ScrubLine() = %q, want %q", got, tc.want)
			}
			if count != tc.wantCount {
				t.Fatalf("redactedCount = %d, want %d", count, tc.wantCount)
			}
			if !slices.Equal(tc.secrets, origSecrets) {
				t.Fatalf("ScrubLine mutated caller knownSecrets slice: got %v, want %v", tc.secrets, origSecrets)
			}
			for _, forbid := range tc.forbidParts {
				if strings.Contains(got, forbid) {
					t.Fatalf("scrubbed output still contains %q: %q", forbid, got)
				}
			}
		})
	}
}

func TestScrubLine_BuiltInPatternsAndANSI(t *testing.T) {
	t.Parallel()

	pemHeader := "-----BE" + "GIN RSA PRI" + "VATE KEY-----"
	pemFooter := "-----EN" + "D RSA PRI" + "VATE KEY-----"
	ecHeader := "-----BE" + "GIN EC PRI" + "VATE KEY-----"
	ghpTok := "ghp_" + strings.Repeat("a", 36)
	ghPatTok := "github_pat_" + strings.Repeat("B", 40)
	skTok := "sk-" + strings.Repeat("x", 32)

	cases := []struct {
		name        string
		line        string
		want        string
		wantCount   int
		forbidParts []string
	}{
		{
			name:        "full multiline PEM private key block",
			line:        "loaded key: " + pemHeader + "\nMIIEpAIBAAKCAQEAtestpayload\n" + pemFooter + " done",
			want:        "loaded key: [REDACTED_SECRET] done",
			wantCount:   1,
			forbidParts: []string{"PRIVATE", "MIIEpAIBAAKCAQEAtestpayload"},
		},
		{
			name:        "standalone PEM private key header line",
			line:        "key dump: " + ecHeader,
			want:        "key dump: [REDACTED_SECRET]",
			wantCount:   1,
			forbidParts: []string{"PRIVATE"},
		},
		{
			name:        "Bearer token case-insensitive",
			line:        "Authorization: bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
			want:        "Authorization: Bearer [REDACTED_SECRET]",
			wantCount:   1,
			forbidParts: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
		},
		{
			name:        "Synapse setup join and session tokens",
			line:        "bootstrap=syn_setup_99aabbcc join=syn_join_11223344 cookie=syn_sess_deadbeefcafe",
			want:        "bootstrap=[REDACTED_SECRET] join=[REDACTED_SECRET] cookie=[REDACTED_SECRET]",
			wantCount:   3,
			forbidParts: []string{"99aabbcc", "11223344", "deadbeefcafe"},
		},
		{
			name:        "GitHub PATs and sk- API keys",
			line:        "gh1=" + ghpTok + " gh2=" + ghPatTok + " llm=" + skTok,
			want:        "gh1=[REDACTED_SECRET] gh2=[REDACTED_SECRET] llm=[REDACTED_SECRET]",
			wantCount:   3,
			forbidParts: []string{ghpTok, ghPatTok, skTok},
		},
		{
			name:        "key-value pairs unquoted single-quoted double-quoted and colon",
			line:        `login password=myPlainPass99 api_key="quoted-api-key-1" secret='single-secret-2' "token": "json-tok-3" token_configured=true`,
			want:        `login password=[REDACTED_SECRET] api_key="[REDACTED_SECRET]" secret='[REDACTED_SECRET]' "token": "[REDACTED_SECRET]" token_configured=true`,
			wantCount:   4,
			forbidParts: []string{"myPlainPass99", "quoted-api-key-1", "single-secret-2", "json-tok-3"},
		},
		{
			name:        "ANSI CSI OSC and control characters stripped while preserving tab",
			line:        "\x1b]0;malicious-title\x07\x1b[1;33mWARN\x1b[0m\tworker\x00\x08\x7f ready",
			want:        "WARN\tworker ready",
			wantCount:   0,
			forbidParts: []string{"\x1b", "\x00", "\x07", "\x08", "\x7f", "malicious-title"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, count := ScrubLine(tc.line, nil)
			if got != tc.want {
				t.Fatalf("ScrubLine() = %q, want %q", got, tc.want)
			}
			if count != tc.wantCount {
				t.Fatalf("redactedCount = %d, want %d", count, tc.wantCount)
			}
			for _, forbid := range tc.forbidParts {
				if strings.Contains(got, forbid) {
					t.Fatalf("scrubbed output leaked %q: %q", forbid, got)
				}
			}
		})
	}
}
