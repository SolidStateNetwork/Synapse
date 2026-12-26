package gatecheck

import (
	"encoding/json"
	"fmt"
	"strings"
)

var mdEscaper = strings.NewReplacer(
	`\`, `\\`,
	`|`, `\|`,
	"`", "'",
	"\r", " ",
	"\n", " ",
	"<", "&lt;",
	">", "&gt;",
)

func escapeMD(s string) string {
	return mdEscaper.Replace(s)
}

// RenderJSON emits deterministic indented JSON with a trailing newline.
func RenderJSON(report *Report) ([]byte, error) {
	if report == nil {
		return nil, ErrNilReport
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("gatecheck: render json: %w", err)
	}
	return append(raw, '\n'), nil
}

// RenderMarkdown emits a clean-room Markdown summary of all eight replacement tracks.
func RenderMarkdown(report *Report) (string, error) {
	if report == nil {
		return "", ErrNilReport
	}
	var b strings.Builder
	b.WriteString("# Replacement Gate Readiness Report\n\n")
	fmt.Fprintf(&b, "- schema_version: `%s`\n", escapeMD(report.SchemaVersion))
	fmt.Fprintf(&b, "- overall_verdict: `%s`\n", escapeMD(report.OverallVerdict))
	fmt.Fprintf(&b, "- ready_tracks: `%d`\n", report.ReadyTracks)
	fmt.Fprintf(&b, "- blocked_tracks: `%d`\n", report.BlockedTracks)
	fmt.Fprintf(&b, "- shadow_days_target: `%d` (E16 [OPEN] advisory estimate)\n", report.ShadowDaysTarget)
	fmt.Fprintf(&b, "- panic_shadow_days_target: `%d` (E16 [OPEN] advisory estimate)\n", report.PanicShadowDaysTarget)
	fmt.Fprintf(&b, "- standby_days_target: `%d` (E16 [OPEN] advisory estimate)\n", report.StandbyDaysTarget)
	fmt.Fprintf(&b, "- advisory_estimate_e16: `%t`\n", report.AdvisoryEstimateE16)
	fmt.Fprintf(&b, "- owner_signoff_required: `%t`\n", report.OwnerSignoffRequired)
	fmt.Fprintf(&b, "- cutover_allowed: %t\n", report.CutoverAllowed)
	fmt.Fprintf(&b, "- audit_chain_valid: `%t` (%d entries)\n", report.AuditChainValid, report.AuditEntryCount)
	if report.AuditReason != "" {
		fmt.Fprintf(&b, "- audit_reason: `%s`\n", escapeMD(report.AuditReason))
	}
	fmt.Fprintf(&b, "- report_sha256: `%s`\n", escapeMD(report.ReportSHA256))
	if report.Actor != "" {
		fmt.Fprintf(&b, "- actor: `%s`\n", escapeMD(report.Actor))
	}
	fmt.Fprintf(&b, "- evaluated_at: `%s`\n\n", escapeMD(report.EvaluatedAt))

	b.WriteString("## Track Summary\n\n")
	b.WriteString("| Track | Phase | Verdict | Shadow Days | Reasons | Rollback Anchor |\n")
	b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- |\n")
	for _, tr := range report.Tracks {
		reasons := "none"
		if len(tr.ReasonCodes) > 0 {
			reasons = strings.Join(tr.ReasonCodes, ", ")
		}
		fmt.Fprintf(
			&b,
			"| `%s` | `%s` | `%s` | `%d/%d` | `%s` | `%s` |\n",
			escapeMD(tr.ID), escapeMD(tr.Phase), escapeMD(tr.Verdict),
			tr.ObservedShadowDays, tr.ShadowDaysTarget,
			escapeMD(reasons), escapeMD(tr.RollbackAnchor),
		)
	}

	b.WriteString("\n## Notes\n\n")
	b.WriteString("- Criteria 4 (`owner_signoff`) and 5 (`warm_standby`) never auto-pass.\n")
	fmt.Fprintf(
		&b,
		"- Thresholds (`%d`, `%d`, and `%d` days) remain advisory estimates under `E16 [OPEN]`.\n",
		report.ShadowDaysTarget, report.PanicShadowDaysTarget, report.StandbyDaysTarget,
	)
	b.WriteString("- Automatic cut-over is disabled (`cutover_allowed: false`).\n")
	for _, tr := range report.Tracks {
		for _, note := range tr.Notes {
			fmt.Fprintf(&b, "- `%s`: %s\n", escapeMD(tr.ID), escapeMD(note))
		}
	}
	return b.String(), nil
}
