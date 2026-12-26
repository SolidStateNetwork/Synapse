package archive

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func baseComplianceReq() map[string]any {
	return map[string]any{
		"report_id":    "rep-001",
		"project_id":   "proj-alpha",
		"period_label": "2026-Q4",
		"audit_section": map[string]any{
			"chain_valid":        true,
			"total_entries":      120,
			"verified_snapshots": 4,
			"tip_hash":           strings.Repeat("a", 64),
		},
		"backup_drills": []map[string]any{
			{"drill_id": "bk-1", "completed_at": "2026-12-20T10:00:00Z", "passed": true, "duration_ms": 4200, "summary": "restore ok"},
		},
		"panic_drills": []map[string]any{
			{"drill_id": "pn-1", "completed_at": "2026-12-21T10:00:00Z", "passed": true, "mode": "dry-run", "summary": "drill ok"},
		},
		"sla_rollups": []map[string]any{
			{"node_id": "node-1", "metric_kind": "availability_pct", "window_kind": "monthly", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 99.1, "avg_value": 99.8, "p95_value": 99.9},
		},
	}
}

func TestRenderComplianceReportPrecedenceMatrix(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()

	cases := []struct {
		name   string
		mutate func(m map[string]any)
		want   string
	}{
		{"compliant baseline", func(m map[string]any) {}, "compliant"},
		{"chain broken -> non_compliant", func(m map[string]any) {
			m["audit_section"].(map[string]any)["chain_valid"] = false
		}, "non_compliant"},
		{"failed backup drill -> non_compliant", func(m map[string]any) {
			m["backup_drills"] = []map[string]any{{"drill_id": "bk-f", "completed_at": "2026-12-20T10:00:00Z", "passed": false}}
		}, "non_compliant"},
		{"failed panic drill -> non_compliant", func(m map[string]any) {
			m["panic_drills"] = []map[string]any{{"drill_id": "pn-f", "completed_at": "2026-12-21T10:00:00Z", "passed": false}}
		}, "non_compliant"},
		{"availability < 95 -> non_compliant", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "n1", "metric_kind": "availability_pct", "window_kind": "daily", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 90, "avg_value": 94.9, "p95_value": 99}}
		}, "non_compliant"},
		{"no drills -> attention_required", func(m map[string]any) {
			m["backup_drills"] = []map[string]any{}
			m["panic_drills"] = []map[string]any{}
		}, "attention_required"},
		{"zero verified snapshots -> attention_required", func(m map[string]any) {
			m["audit_section"].(map[string]any)["verified_snapshots"] = 0
		}, "attention_required"},
		{"availability < 99 -> attention_required", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "n1", "metric_kind": "availability_pct", "window_kind": "daily", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 95, "avg_value": 98.5, "p95_value": 99}}
		}, "attention_required"},
		{"notes present -> attention_required", func(m map[string]any) {
			m["notes"] = "follow-up check scheduled"
		}, "attention_required"},
		{"non_compliant overrides attention_required", func(m map[string]any) {
			m["notes"] = "note"
			m["audit_section"].(map[string]any)["chain_valid"] = false
		}, "non_compliant"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseComplianceReq()
			tc.mutate(req)
			rr := doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", req)
			assertNoStore(t, rr)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
			}
			var resp struct {
				OK     bool             `json:"ok"`
				Report ComplianceReport `json:"report"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !resp.OK || resp.Report.OverallStatus != tc.want {
				t.Fatalf("overall_status = %q, want %q", resp.Report.OverallStatus, tc.want)
			}
			if resp.Report.SchemaVersion != SchemaVersionComplianceReport || !isLowerHex64(resp.Report.ContentSHA256) {
				t.Fatalf("invalid report header/hash: %+v", resp.Report)
			}
		})
	}
}

func TestRenderComplianceReportScrubEscapeAndDeterminism(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()
	synTok := "syn_" + "reportsecret12345"
	homePath := "/home/" + "alice" + "/archive.log"
	req := baseComplianceReq()
	req["known_secrets"] = []string{"TopSecretPhrase"}
	req["notes"] = "leaked " + synTok + " and " + homePath + " | `code` <tag> #h\nTopSecretPhrase"
	req["backup_drills"] = []map[string]any{
		{"drill_id": "bk-1", "completed_at": "2026-12-20T10:00:00Z", "passed": true, "summary": "ok | <script> " + synTok},
	}

	rr1 := doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", req)
	if rr1.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr1.Code, rr1.Body.String())
	}
	var resp1 struct {
		Report ComplianceReport `json:"report"`
	}
	_ = json.Unmarshal(rr1.Body.Bytes(), &resp1)
	rep := resp1.Report
	if rep.RedactionsApplied < 4 {
		t.Fatalf("expected >= 4 redactions, got %d", rep.RedactionsApplied)
	}
	for _, leaked := range []string{synTok, homePath, "TopSecretPhrase", "<script>", "<tag>"} {
		if strings.Contains(rep.Markdown, leaked) {
			t.Fatalf("markdown leaked/unescaped %q:\n%s", leaked, rep.Markdown)
		}
	}
	if !strings.Contains(rep.Markdown, `\<script\>`) || !strings.Contains(rep.Markdown, `\|`) || !strings.Contains(rep.Markdown, "\\`code\\`") {
		t.Fatalf("expected escaped markdown metacharacters in:\n%s", rep.Markdown)
	}

	// Deterministic content_sha256.
	rr2 := doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", req)
	var resp2 struct {
		Report ComplianceReport `json:"report"`
	}
	_ = json.Unmarshal(rr2.Body.Bytes(), &resp2)
	if resp2.Report.ContentSHA256 != rep.ContentSHA256 {
		t.Fatalf("non-deterministic content_sha256: %s != %s", resp2.Report.ContentSHA256, rep.ContentSHA256)
	}
}

func TestRenderComplianceReportValidationAndSizeCap(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()
	badIP := "192.0.2" + ".1"
	badPath := "/home/" + "alice" + "/x"

	cases := []struct {
		name      string
		mutate    func(m map[string]any)
		wantClass string
	}{
		{"bad report_id", func(m map[string]any) { m["report_id"] = "" }, ErrClassInvalidSlug},
		{"bad period_label URL", func(m map[string]any) { m["period_label"] = "https://example.invalid" }, ErrClassInvalidLabel},
		{"bad period_label IP", func(m map[string]any) { m["period_label"] = "run " + badIP }, ErrClassInvalidLabel},
		{"bad period_label path", func(m map[string]any) { m["period_label"] = badPath }, ErrClassInvalidLabel},
		{"bad period_label non-ascii", func(m map[string]any) { m["period_label"] = "Q4-über" }, ErrClassInvalidLabel},
		{"bad generated_at", func(m map[string]any) { m["generated_at"] = "invalid" }, ErrClassInvalidTimestamp},
		{"bad tip_hash", func(m map[string]any) { m["audit_section"].(map[string]any)["tip_hash"] = "xyz" }, ErrClassInvalidDigest},
		{"negative total_entries", func(m map[string]any) { m["audit_section"].(map[string]any)["total_entries"] = -1 }, ErrClassInvalidEntry},
		{"bad backup drill slug", func(m map[string]any) {
			m["backup_drills"] = []map[string]any{{"drill_id": "-bad", "completed_at": "2026-12-20T10:00:00Z", "passed": true}}
		}, ErrClassInvalidDrill},
		{"negative duration_ms", func(m map[string]any) {
			m["backup_drills"] = []map[string]any{{"drill_id": "ok", "completed_at": "2026-12-20T10:00:00Z", "passed": true, "duration_ms": -5}}
		}, ErrClassInvalidDrill},
		{"bad rollup metric", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "n1", "metric_kind": "nope", "window_kind": "daily", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 1, "avg_value": 1, "p95_value": 1}}
		}, ErrClassInvalidMetric},
		{"notes over 1000 runes", func(m map[string]any) { m["notes"] = strings.Repeat("n", MaxNotesRunes+1) }, ErrClassInvalidLabel},
		{"markdown exceeds 64 KiB", func(m map[string]any) {
			drills := make([]map[string]any, MaxBackupDrills)
			for i := range MaxBackupDrills {
				drills[i] = map[string]any{
					"drill_id":     fmt.Sprintf("bk-%03d", i),
					"completed_at": "2026-12-20T10:00:00Z",
					"passed":       true,
					"summary":      strings.Repeat("`", 200),
				}
			}
			m["backup_drills"] = drills
		}, ErrClassReportTooLarge},
		{"bad tenant_id", func(m map[string]any) { m["tenant_id"] = "bad..t" }, ErrClassInvalidSlug},
		{"bad project_id", func(m map[string]any) { m["project_id"] = "-bad" }, ErrClassInvalidSlug},
		{"empty period_label", func(m map[string]any) { m["period_label"] = "   " }, ErrClassInvalidLabel},
		{"too many known_secrets", func(m map[string]any) { m["known_secrets"] = make([]string, MaxKnownSecrets+1) }, ErrClassInvalidEntry},
		{"too many backup drills", func(m map[string]any) { m["backup_drills"] = make([]BackupDrillEntry, MaxBackupDrills+1) }, ErrClassInvalidDrill},
		{"too many sla_rollups", func(m map[string]any) { m["sla_rollups"] = make([]ComplianceRollupEntry, MaxSLARollups+1) }, ErrClassInvalidRollup},
		{"bad backup drill timestamp", func(m map[string]any) {
			m["backup_drills"] = []map[string]any{{"drill_id": "ok", "completed_at": "bad", "passed": true}}
		}, ErrClassInvalidTimestamp},
		{"bad panic drill slug", func(m map[string]any) {
			m["panic_drills"] = []map[string]any{{"drill_id": "-bad", "completed_at": "2026-12-20T10:00:00Z", "passed": true}}
		}, ErrClassInvalidDrill},
		{"bad panic drill timestamp", func(m map[string]any) {
			m["panic_drills"] = []map[string]any{{"drill_id": "ok", "completed_at": "bad", "passed": true}}
		}, ErrClassInvalidTimestamp},
		{"bad rollup node_id", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "-bad", "metric_kind": "cpu_pct", "window_kind": "daily", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 1, "avg_value": 1, "p95_value": 1}}
		}, ErrClassInvalidRollup},
		{"bad rollup window", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "n1", "metric_kind": "cpu_pct", "window_kind": "yearly", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 1, "avg_value": 1, "p95_value": 1}}
		}, ErrClassInvalidWindow},
		{"bad rollup bucket_start", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "n1", "metric_kind": "cpu_pct", "window_kind": "daily", "bucket_start": "bad", "min_value": 1, "avg_value": 1, "p95_value": 1}}
		}, ErrClassInvalidTimestamp},
		{"rollup pct over 100", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "n1", "metric_kind": "cpu_pct", "window_kind": "daily", "bucket_start": "2026-12-01T00:00:00Z", "min_value": 1, "avg_value": 101, "p95_value": 1}}
		}, ErrClassInvalidRollup},
		{"rollup negative value", func(m map[string]any) {
			m["sla_rollups"] = []map[string]any{{"node_id": "n1", "metric_kind": "latency_ms", "window_kind": "daily", "bucket_start": "2026-12-01T00:00:00Z", "min_value": -1, "avg_value": 1, "p95_value": 1}}
		}, ErrClassInvalidRollup},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseComplianceReq()
			tc.mutate(req)
			rr := doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", req)
			assertErrorClass(t, rr, http.StatusUnprocessableEntity, tc.wantClass)
		})
	}

	// Explicit generated_at normalized to UTC RFC3339.
	req := baseComplianceReq()
	req["generated_at"] = "2026-12-26T10:30:00+02:00"
	rr := doJSONReq(t, h, http.MethodPost, "/v1/render-compliance-report", "tok", req)
	if rr.Code != http.StatusOK {
		t.Fatalf("explicit generated_at status = %d body = %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Report ComplianceReport `json:"report"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Report.GeneratedAt != "2026-12-26T08:30:00Z" {
		t.Fatalf("generated_at = %q, want 2026-12-26T08:30:00Z", resp.Report.GeneratedAt)
	}
}
