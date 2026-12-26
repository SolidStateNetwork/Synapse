package archive

import (
	"strings"
	"testing"
	"time"
)

func TestScrubArchiveTextSecretsAndCleanRoom(t *testing.T) {
	t.Parallel()
	pemBegin := "-----" + "BEGIN " + "PRIVATE KEY" + "-----"
	pemEnd := "-----" + "END " + "PRIVATE KEY" + "-----"
	synTok := "syn_" + "abcdefghijklmnop"
	ghTok := "ghp_" + "1234567890abcdef"
	homePath := "/home/" + "alice" + "/secrets/key.pem"
	macPath := "/Users/" + "bob" + "/notes.txt"
	ipv4 := "198.51.100" + ".42"
	ipv6Compressed := "2001:db8" + "::1"
	ipv6Zone := "fe80" + "::1%eth0"
	ipv6Bracket := "[2001:db8" + "::42]:8443"
	urlWithCreds := "https://" + "operator:s3cr3tPass" + "@example.invalid/api"

	secrets, cleanup := copyAndNormalizeKnownSecrets([]string{"short", "  ", RedactedPlaceholder, "MySuperSecretVal", "MySuperSecretVal", "MySuper"})
	defer cleanup()
	if len(secrets) != 2 || secrets[0] != "MySuperSecretVal" || secrets[1] != "MySuper" {
		t.Fatalf("unexpected normalized secrets order: %v", secrets)
	}

	raw := strings.Join([]string{
		"ok",
		pemBegin + "\nMIIBVQ==\n" + pemEnd,
		"tok=" + synTok,
		"gh=" + ghTok,
		"auth=Bearer " + "opaqueBearerValue",
		"Digest username=\"op\", nonce=\"abc123\", response=\"def456\"",
		"password=\"hunter2\"",
		"creds=" + urlWithCreds,
		"path1=" + homePath,
		"path2=" + macPath,
		"ip4=" + ipv4,
		"ip6=" + ipv6Compressed,
		"ip6z=" + ipv6Zone,
		"ip6b=" + ipv6Bracket,
		"custom=MySuperSecretVal",
		"ctrl=a\x00b\x85c\nd\te",
	}, " | ")

	cleaned, count := scrubArchiveText(raw, secrets)
	if count < 10 {
		t.Fatalf("expected >= 10 redactions, got %d; cleaned=%s", count, cleaned)
	}
	for _, leaked := range []string{
		"MIIBVQ==", synTok, ghTok, "opaqueBearerValue", "abc123", "def456",
		"hunter2", "s3cr3tPass", homePath, macPath, ipv4, ipv6Compressed, ipv6Zone, "MySuperSecretVal", "MySuper",
	} {
		if strings.Contains(cleaned, leaked) {
			t.Fatalf("scrubbed output leaked %q: %s", leaked, cleaned)
		}
	}
	if strings.ContainsAny(cleaned, "\x00\x85\n\t") {
		t.Fatalf("control chars remained in %q", cleaned)
	}
}

func TestScrubPreservesVersionsTimestampsAndDigests(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("ab", 32)
	inputs := []string{
		"release v1.2.3.4 deployed at 2026-12-26T08:15:30Z",
		"hash=" + digest,
		"overflow=999.1.2.3 five=1.2.3.4.5",
		"mac=01:02:03:04:05:06 time=12:34:56",
		"cpp=std::string bare=::",
	}
	for _, in := range inputs {
		cleaned, count := scrubArchiveText(in, nil)
		if count != 0 || cleaned != in {
			t.Fatalf("false positive scrub on %q -> %q (count=%d)", in, cleaned, count)
		}
		if cls, bad := detectSecretOrCleanRoomViolation(in, nil); bad {
			t.Fatalf("false positive detect on %q -> %s", in, cls)
		}
	}
}

func TestScrubAuthHeaderEdgeCasesAndLinearTime(t *testing.T) {
	t.Parallel()
	// Repeated auth scheme keyword + unclosed quote + Digest without params.
	in := "Bearer Basic " + "tokVal123" + "; Digest realm; ApiKey \"unclosedToken"
	out, count := scrubArchiveText(in, nil)
	if count < 2 || strings.Contains(out, "tokVal123") || strings.Contains(out, "unclosedToken") {
		t.Fatalf("unexpected auth scrub result: count=%d out=%q", count, out)
	}

	// Already redacted placeholder should not bump count or trigger violation.
	already := "password=" + RedactedPlaceholder + " Bearer " + RedactedPlaceholder
	out2, count2 := scrubArchiveText(already, nil)
	if count2 != 0 || out2 != already {
		t.Fatalf("expected 0 redactions on already-redacted input, got %d (%q)", count2, out2)
	}
	if cls, bad := detectSecretOrCleanRoomViolation(already, nil); bad {
		t.Fatalf("expected no violation on already-redacted input, got %s", cls)
	}

	// Linear-time regression check on crafted Digest header.
	crafted := "Digest " + strings.Repeat("a ", 5000) + "username=\"alice\""
	start := time.Now()
	_, _ = scrubArchiveText(crafted, nil)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("scrubArchiveText took too long on crafted Digest: %v", elapsed)
	}
}

func TestDetectSecretOrCleanRoomViolation(t *testing.T) {
	t.Parallel()
	synTok := "syn_" + "secretvalue9876"
	homePath := "/home/" + "alice" + "/file"
	ipv4 := "203.0.113" + ".9"
	ipv6 := "2001:db8" + "::9"
	pemBegin := "-----" + "BEGIN " + "RSA PRIVATE" + " KEY" + "-----"

	cases := []struct {
		name string
		in   string
		cls  string
		bad  bool
	}{
		{"clean", "backup drill completed successfully", "", false},
		{"pem marker", pemBegin, ErrClassUnredactedSecret, true},
		{"syn token", "token " + synTok, ErrClassUnredactedSecret, true},
		{"known secret", "value is CustomSecretXYZ", ErrClassUnredactedSecret, true},
		{"home path", "read " + homePath, ErrClassCleanRoomViolation, true},
		{"ipv4", "peer " + ipv4, ErrClassCleanRoomViolation, true},
		{"ipv6", "peer " + ipv6, ErrClassCleanRoomViolation, true},
	}

	secrets := normalizeKnownSecrets([]string{"CustomSecretXYZ"})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cls, bad := detectSecretOrCleanRoomViolation(tc.in, secrets)
			if bad != tc.bad || cls != tc.cls {
				t.Fatalf("got (%q, %v), want (%q, %v)", cls, bad, tc.cls, tc.bad)
			}
		})
	}
}

func TestTruncatePlaceholderSafeAndEscapeMarkdown(t *testing.T) {
	t.Parallel()
	s := "abc " + RedactedPlaceholder + " xyz"
	// Cutting inside placeholder must pull back before '['.
	if got := truncateRunesPlaceholderSafe(s, 10); got != "abc " {
		t.Fatalf("truncate inside placeholder = %q, want %q", got, "abc ")
	}
	if got := truncateRunesPlaceholderSafe(s, 0); got != "" {
		t.Fatalf("truncate 0 = %q, want empty", got)
	}
	if got := truncateRunesPlaceholderSafe(s, 100); got != s {
		t.Fatalf("truncate > len = %q, want %q", got, s)
	}
	if got := escapeMarkdownCell("a|b`c<d>e#f\ng\rh"); got != "a\\|b\\`c\\<d\\>e\\#f g h" {
		t.Fatalf("escapeMarkdownCell = %q", got)
	}
}

func TestScrubQuotedKVAndAuthEdgeCases(t *testing.T) {
	t.Parallel()
	// Single-quoted and unquoted KV secrets + ':' and '=' auth separators + escaped quoted auth token.
	in := strings.Join([]string{
		"token='singleSecret'",
		"api_key=unquotedSecret",
		`Authorization: Bearer="esc\"val"`,
		`Digest realm="x\"y", nonce=rawNonce, opaque='opVal'; ApiKey: `,
		"[2001:db8" + "::unclosed",
		"Bearer " + "",
		"url=https://" + RedactedPlaceholder + "@example.invalid",
		"url2=https://user:pass@example.invalid",
		"already_kv='" + RedactedPlaceholder + "'",
	}, " | ")
	out, count := scrubArchiveText(in, nil)
	if count < 6 {
		t.Fatalf("expected >= 6 redactions, got %d (%q)", count, out)
	}
	for _, leaked := range []string{"singleSecret", "unquotedSecret", "esc\\\"val", "rawNonce", "opVal", "user:pass"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("leaked %q in %q", leaked, out)
		}
	}
	// Default clock path in New().
	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New(default): %v", err)
	}
	if eng.clock().IsZero() {
		t.Fatal("default clock returned zero time")
	}
	// Control char and empty timestamp errors.
	if _, err := parseUTCTimestamp(""); err == nil {
		t.Fatal("expected error for empty timestamp")
	}
	if _, err := parseUTCTimestamp("2026-12-26T00:00:00Z\n"); err == nil {
		t.Fatal("expected error for control char in timestamp")
	}
}
