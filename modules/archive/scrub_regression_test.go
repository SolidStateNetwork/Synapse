package archive

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRegressionMultilineDigestAndOrder(t *testing.T) {
	t.Parallel()
	// M1: multi-line Digest followed by Bearer must redact the trailing Bearer token.
	bearerTok := "secretBearer" + "Value99"
	multi := "Digest realm=\"x\", nonce=\"abc\"\nBearer " + bearerTok
	out, count := scrubArchiveText(multi, nil)
	if count < 2 || strings.Contains(out, bearerTok) || strings.Contains(out, "abc") {
		t.Fatalf("M1 failed: count=%d out=%q", count, out)
	}

	// Drift Medium: known_secrets must run AFTER IP/path redaction so overlapping
	// secret substrings cannot hide IP or path literals from clean-room detection.
	ipv4 := "203.0.113" + ".7"
	homePath := "/home/" + "alice" + "/secret.key"
	overlapSecrets := normalizeKnownSecrets([]string{"203.0.113", "alice/secret"})
	cleaned, n := scrubArchiveText("peer="+ipv4+" file="+homePath, overlapSecrets)
	if n != 2 || !strings.Contains(cleaned, RedactedIPPlaceholder) || !strings.Contains(cleaned, RedactedPathPlaceholder) {
		t.Fatalf("expected IP/path placeholders before known_secrets, got n=%d %q", n, cleaned)
	}
	if cls, bad := detectSecretOrCleanRoomViolation("peer="+ipv4, overlapSecrets); !bad || cls != ErrClassCleanRoomViolation {
		t.Fatalf("expected clean_room_violation before known_secrets, got (%q, %v)", cls, bad)
	}
	if cls, bad := detectSecretOrCleanRoomViolation("note=alice/secret", overlapSecrets); !bad || cls != ErrClassUnredactedSecret {
		t.Fatalf("expected unredacted_secret for remaining known_secret, got (%q, %v)", cls, bad)
	}
}

func TestRegressionIPv6BypassAndPathsAndKVAndURL(t *testing.T) {
	t.Parallel()
	// M2: label-prefixed IPv6 and unbracketed 8-group IPv6 with :port.
	v6Full := "2001:0db8:0000:0000:0000:0000:0000:0001"
	v6Cases := []struct {
		in     string
		leaked string
	}{
		{"ipv6:2001:db8" + "::1", "2001:db8" + "::1"},
		{"node1:fe80" + "::1", "fe80" + "::1"},
		{"fd:2001:db8" + "::1", "2001:db8" + "::1"},
		{v6Full + ":8443", v6Full},
	}
	for _, tc := range v6Cases {
		out, n := scrubArchiveText(tc.in, nil)
		if n < 1 || strings.Contains(out, tc.leaked) {
			t.Fatalf("M2 failed for %q -> n=%d out=%q", tc.in, n, out)
		}
	}
	// Preserve :8443 port on unbracketed 8-group IPv6.
	if out, _ := scrubArchiveText(v6Full+":8443", nil); !strings.HasSuffix(out, ":8443") {
		t.Fatalf("expected :8443 preserved, got %q", out)
	}

	// L1: localPathRe bypasses.
	user := "alice"
	for _, p := range []string{
		"file:///home/" + user + "/x",
		"`/home/" + user + "/x`",
		"/HOME/" + user + "/x",
		"/users/" + user + "/x",
		"path=/home/" + user,
	} {
		out, n := scrubArchiveText(p, nil)
		if n < 1 || strings.Contains(strings.ToLower(out), user) {
			t.Fatalf("L1 failed for %q -> n=%d out=%q", p, n, out)
		}
	}
	// Non-local URL path must not match.
	if out, n := scrubArchiveText("https://example.invalid/home/"+user+"/page", nil); n != 0 || !strings.Contains(out, "/home/"+user) {
		t.Fatalf("unexpected match on remote URL path: n=%d out=%q", n, out)
	}

	// L2: unclosed quotes in kvSecretRe.
	for _, kv := range []string{
		`password="unclosedSecret123`,
		`token='unclosedSingle123`,
	} {
		out, n := scrubArchiveText(kv, nil)
		if n != 1 || strings.Contains(out, "unclosedSecret123") || strings.Contains(out, "unclosedSingle123") {
			t.Fatalf("L2 failed for %q -> n=%d out=%q", kv, n, out)
		}
	}

	// L3: embedded '@' in URL userinfo.
	uOut, uN := scrubArchiveText("https://user:p@ss@example.invalid/api", nil)
	if uN != 1 || strings.Contains(uOut, "p@ss") || !strings.Contains(uOut, "https://"+RedactedPlaceholder+"@example.invalid/api") {
		t.Fatalf("L3 failed: n=%d out=%q", uN, uOut)
	}

	// L4: Unicode Cf format/bidi characters stripped and rejected in hasControlOrInvalidUTF8.
	cfIn := "ok\u200b\u202etext"
	if got, _ := scrubArchiveText(cfIn, nil); got != "oktext" {
		t.Fatalf("L4 strip failed: %q", got)
	}
	if !hasControlOrInvalidUTF8("a\u200bb") || !hasControlOrInvalidUTF8("a\u202eb") {
		t.Fatal("L4 hasControlOrInvalidUTF8 did not reject Unicode Cf")
	}

	// M5: backslash and Markdown link escaping.
	if got := escapeMarkdownCell(`\|`); got != `\\\|` {
		t.Fatalf("M5 backslash pipe = %q", got)
	}
	if got := escapeMarkdownCell(`\<script>`); got != `\\\<script\>` {
		t.Fatalf("M5 backslash tag = %q", got)
	}
	if got := escapeMarkdownCell(`![alt](https://example.invalid)`); got != `![alt]\(https://example.invalid)` {
		t.Fatalf("M5 link escape = %q", got)
	}
}

func TestRegressionSeqOverflowRollupSlugsNotesAndWriteJSON(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()
	keyB64 := makeTestKeyB64(0x33, 32)

	// M3: int64 seq overflow in seal and verify.
	prevHex := strings.Repeat("a", 64)
	e1 := AuditEntry{Seq: math.MaxInt64, Timestamp: "2026-12-26T08:00:00Z", Actor: "a", Action: "b", Status: "ok", DetailsJSON: "{}", PrevHash: prevHex}
	e1.EntryHash = independentAuditHash(e1.Seq, e1.Timestamp, e1.Actor, e1.Action, e1.Target, e1.Status, e1.Summary, e1.DetailsJSON, e1.PrevHash)
	e2 := AuditEntry{Seq: math.MinInt64, Timestamp: "2026-12-26T08:00:01Z", Actor: "a", Action: "b", Status: "ok", DetailsJSON: "{}", PrevHash: e1.EntryHash}
	e2.EntryHash = independentAuditHash(e2.Seq, e2.Timestamp, e2.Actor, e2.Action, e2.Target, e2.Status, e2.Summary, e2.DetailsJSON, e2.PrevHash)
	rrSeal := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot_id": "s-ovf", "entries": []AuditEntry{e1, e2},
	})
	assertErrorClass(t, rrSeal, http.StatusUnprocessableEntity, ErrClassInvalidEntry)

	e2Pos := e2
	e2Pos.Seq = 1
	e2Pos.EntryHash = independentAuditHash(e2Pos.Seq, e2Pos.Timestamp, e2Pos.Actor, e2Pos.Action, e2Pos.Target, e2Pos.Status, e2Pos.Summary, e2Pos.DetailsJSON, e2Pos.PrevHash)
	rrSealOvf := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot_id": "s-ovf", "entries": []AuditEntry{e1, e2Pos},
	})
	assertErrorClass(t, rrSealOvf, http.StatusUnprocessableEntity, ErrClassChainBroken)

	snapOvf := SealedAuditSnapshot{
		SchemaVersion: SchemaVersionAuditSnapshot, SnapshotID: "s-ovf", TenantID: "default",
		SealedAt: "2026-12-26T08:00:00Z", FirstSeq: e1.Seq, LastSeq: e2Pos.Seq, EntryCount: 2,
		HeadHash: e1.EntryHash, TipHash: e2Pos.EntryHash, Entries: []AuditEntry{e1, e2Pos},
	}
	resignSnapshot(keyB64, &snapOvf)
	rrVerOvf := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot": snapOvf,
	})
	var vrOvf VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrVerOvf.Body.Bytes(), &vrOvf)
	if vrOvf.ErrorClass != ErrClassChainBroken || vrOvf.BrokenAtSeq != 1 {
		t.Fatalf("M3 verify overflow = %+v", vrOvf)
	}

	// M4: latency_ms 1e306 must not overflow round4 to +Inf; writeJSON handles marshal error with 500.
	rrLat := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", map[string]any{
		"project_id": "proj-lat", "metric_kind": "latency_ms", "window_kind": "hourly",
		"bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z",
		"samples": []RollupSample{{Value: 1e306}},
	})
	if rrLat.Code != http.StatusOK {
		t.Fatalf("M4 latency_ms 1e306 status = %d body = %s", rrLat.Code, rrLat.Body.String())
	}
	rr500 := httptest.NewRecorder()
	writeJSON(rr500, http.StatusOK, make(chan int))
	if rr500.Code != http.StatusInternalServerError {
		t.Fatalf("M4 writeJSON marshal error status = %d, want 500", rr500.Code)
	}

	// M6: IPv4 literal & syn_ token rejected in slug fields across endpoints without echoing.
	ipv4Slug := "192.0.2" + ".1"
	tokSlug := "syn_" + "slugsecret12345"
	rrR1 := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", map[string]any{
		"project_id": ipv4Slug, "metric_kind": "cpu_pct", "window_kind": "hourly",
		"bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z",
		"samples": []RollupSample{{Value: 10}},
	})
	assertErrorClass(t, rrR1, http.StatusUnprocessableEntity, ErrClassCleanRoomViolation)
	if strings.Contains(rrR1.Body.String(), ipv4Slug) {
		t.Fatalf("M6 leaked IPv4 slug: %s", rrR1.Body.String())
	}
	rrR2 := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", map[string]any{
		"project_id": tokSlug, "metric_kind": "cpu_pct", "window_kind": "hourly",
		"bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z",
		"samples": []RollupSample{{Value: 10}},
	})
	assertErrorClass(t, rrR2, http.StatusUnprocessableEntity, ErrClassUnredactedSecret)
	if strings.Contains(rrR2.Body.String(), tokSlug) {
		t.Fatalf("M6 leaked token slug: %s", rrR2.Body.String())
	}
	// Also test compliance drill_id and rollup node_id clean-room rejection.
	cReq := baseComplianceReq()
	cReq["backup_drills"] = []map[string]any{{"drill_id": ipv4Slug, "completed_at": "2026-12-20T10:00:00Z", "passed": true}}
	assertErrorClass(t, doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", cReq), http.StatusUnprocessableEntity, ErrClassCleanRoomViolation)
	cReq2 := baseComplianceReq()
	cReq2["panic_drills"] = []map[string]any{{"drill_id": tokSlug, "completed_at": "2026-12-20T10:00:00Z", "passed": true}}
	assertErrorClass(t, doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", cReq2), http.StatusUnprocessableEntity, ErrClassUnredactedSecret)
	cReq3 := baseComplianceReq()
	cReq3["sla_rollups"] = []map[string]any{{"node_id": ipv4Slug, "metric_kind": "cpu_pct", "window_kind": "daily", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 1, "avg_value": 1, "p95_value": 1}}
	assertErrorClass(t, doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", cReq3), http.StatusUnprocessableEntity, ErrClassCleanRoomViolation)

	// I2: control-char-only notes must not trigger attention_required or render ## Notes.
	cNotes := baseComplianceReq()
	cNotes["notes"] = "\u200b\u202e\x00\u0085"
	rrN := doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", cNotes)
	var nr struct {
		Report ComplianceReport `json:"report"`
	}
	_ = json.Unmarshal(rrN.Body.Bytes(), &nr)
	if nr.Report.OverallStatus != "compliant" || nr.Report.Summary.NotesPresent || strings.Contains(nr.Report.Markdown, "## Notes") {
		t.Fatalf("I2 failed: status=%q notesPresent=%v md=%s", nr.Report.OverallStatus, nr.Report.Summary.NotesPresent, nr.Report.Markdown)
	}
}
