package archive

import (
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxDrillSummaryRunes = 240
	maxDrillModeRunes    = 64
)

// ComplianceAuditSection summarizes audit-chain verification state for a compliance report.
type ComplianceAuditSection struct {
	ChainValid        bool   `json:"chain_valid"`
	TotalEntries      int    `json:"total_entries"`
	VerifiedSnapshots int    `json:"verified_snapshots"`
	TipHash           string `json:"tip_hash"`
}

// BackupDrillEntry records a single backup restore drill outcome.
type BackupDrillEntry struct {
	DrillID     string `json:"drill_id"`
	CompletedAt string `json:"completed_at"`
	Passed      bool   `json:"passed"`
	DurationMS  *int64 `json:"duration_ms,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// PanicDrillEntry records a single break-glass panic drill outcome.
type PanicDrillEntry struct {
	DrillID     string `json:"drill_id"`
	CompletedAt string `json:"completed_at"`
	Passed      bool   `json:"passed"`
	Mode        string `json:"mode,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// ComplianceRollupEntry carries a compacted SLA metric summary row.
type ComplianceRollupEntry struct {
	NodeID      string  `json:"node_id"`
	MetricKind  string  `json:"metric_kind"`
	WindowKind  string  `json:"window_kind"`
	BucketStart string  `json:"bucket_start"`
	MinValue    float64 `json:"min_value"`
	AvgValue    float64 `json:"avg_value"`
	P95Value    float64 `json:"p95_value"`
}

// RenderComplianceReportRequest is the wire payload for POST /v1/render-compliance-report.
type RenderComplianceReportRequest struct {
	ReportID     string                  `json:"report_id"`
	TenantID     string                  `json:"tenant_id,omitempty"`
	ProjectID    string                  `json:"project_id"`
	PeriodLabel  string                  `json:"period_label"`
	GeneratedAt  string                  `json:"generated_at,omitempty"`
	AuditSection ComplianceAuditSection  `json:"audit_section"`
	BackupDrills []BackupDrillEntry      `json:"backup_drills,omitempty"`
	PanicDrills  []PanicDrillEntry       `json:"panic_drills,omitempty"`
	SLARollups   []ComplianceRollupEntry `json:"sla_rollups,omitempty"`
	Notes        string                  `json:"notes,omitempty"`
	KnownSecrets []string                `json:"known_secrets,omitempty"`
}

// ComplianceSummary contains clean-room aggregate metrics for the report.
type ComplianceSummary struct {
	AuditChainValid        bool `json:"audit_chain_valid"`
	AuditTotalEntries      int  `json:"audit_total_entries"`
	AuditVerifiedSnapshots int  `json:"audit_verified_snapshots"`
	BackupDrillsTotal      int  `json:"backup_drills_total"`
	BackupDrillsPassed     int  `json:"backup_drills_passed"`
	PanicDrillsTotal       int  `json:"panic_drills_total"`
	PanicDrillsPassed      int  `json:"panic_drills_passed"`
	SLARollupsCount        int  `json:"sla_rollups_count"`
	NotesPresent           bool `json:"notes_present"`
}

type canonicalCompliancePayload struct {
	SchemaVersion     string            `json:"schema_version"`
	ReportID          string            `json:"report_id"`
	TenantID          string            `json:"tenant_id"`
	ProjectID         string            `json:"project_id"`
	PeriodLabel       string            `json:"period_label"`
	GeneratedAt       string            `json:"generated_at"`
	OverallStatus     string            `json:"overall_status"`
	Summary           ComplianceSummary `json:"summary"`
	Markdown          string            `json:"markdown"`
	RedactionsApplied int               `json:"redactions_applied"`
}

// ComplianceReport is the canonical clean-room report returned by POST /v1/render-compliance-report.
type ComplianceReport struct {
	SchemaVersion     string            `json:"schema_version"`
	ReportID          string            `json:"report_id"`
	TenantID          string            `json:"tenant_id"`
	ProjectID         string            `json:"project_id"`
	PeriodLabel       string            `json:"period_label"`
	GeneratedAt       string            `json:"generated_at"`
	OverallStatus     string            `json:"overall_status"`
	Summary           ComplianceSummary `json:"summary"`
	Markdown          string            `json:"markdown"`
	RedactionsApplied int               `json:"redactions_applied"`
	ContentSHA256     string            `json:"content_sha256"`
}

func isValidPeriodLabel(label string) bool {
	if label == "" || utf8.RuneCountInString(label) > MaxPeriodLabelRunes {
		return false
	}
	for i := range len(label) {
		if label[i] < 0x20 || label[i] > 0x7e {
			return false
		}
	}
	if strings.Contains(label, "://") {
		return false
	}
	_, crN := scrubCleanRoomOnly(label)
	return crN == 0
}

func isValidRollupMetricVal(metricKind string, v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return false
	}
	if strings.HasSuffix(metricKind, "_pct") && v > 100 {
		return false
	}
	return true
}

func (e *Engine) handleRenderComplianceReport(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req RenderComplianceReportRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}

	if len(req.KnownSecrets) > MaxKnownSecrets {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidEntry, "too many known_secrets")
		return
	}
	secrets, cleanupSecrets := copyAndNormalizeKnownSecrets(req.KnownSecrets)
	defer cleanupSecrets()

	reportID := strings.TrimSpace(req.ReportID)
	if cls, ok := validateCleanSlug(reportID, secrets); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid report_id")
		return
	}
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	if cls, ok := validateCleanSlug(tenantID, secrets); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid tenant_id")
		return
	}
	projectID := strings.TrimSpace(req.ProjectID)
	if cls, ok := validateCleanSlug(projectID, secrets); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid project_id")
		return
	}
	periodLabel := strings.TrimSpace(req.PeriodLabel)
	if !isValidPeriodLabel(periodLabel) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidLabel, "invalid period_label")
		return
	}

	var genTime time.Time
	if strings.TrimSpace(req.GeneratedAt) == "" {
		genTime = e.clock().UTC()
	} else {
		var tsErr error
		genTime, tsErr = parseUTCTimestamp(req.GeneratedAt)
		if tsErr != nil {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid generated_at")
			return
		}
	}
	generatedAt := genTime.UTC().Format(time.RFC3339)

	auditSec := req.AuditSection
	if auditSec.TotalEntries < 0 || auditSec.VerifiedSnapshots < 0 {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidEntry, "negative audit section count")
		return
	}
	if auditSec.TipHash != "" && auditSec.TipHash != GenesisHash && !isLowerHex64(auditSec.TipHash) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDigest, "invalid audit tip_hash")
		return
	}
	if len(req.BackupDrills) > MaxBackupDrills || len(req.PanicDrills) > MaxPanicDrills {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDrill, "drill count exceeds limit")
		return
	}
	if len(req.SLARollups) > MaxSLARollups {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidRollup, "sla_rollups count exceeds limit")
		return
	}
	trimmedNotes := strings.TrimSpace(req.Notes)
	if utf8.RuneCountInString(trimmedNotes) > MaxNotesRunes {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidLabel, "notes exceeds max length")
		return
	}

	redactions := 0
	var n int
	periodLabel, n = scrubArchiveText(periodLabel, secrets)
	redactions += n

	nonCompliant := !auditSec.ChainValid
	attention := (len(req.BackupDrills) == 0 && len(req.PanicDrills) == 0) || auditSec.VerifiedSnapshots == 0

	backupPassed := 0
	backupRows := make([]BackupDrillEntry, len(req.BackupDrills))
	for i, d := range req.BackupDrills {
		id := strings.TrimSpace(d.DrillID)
		if !isValidSlugID(id) || (d.DurationMS != nil && *d.DurationMS < 0) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDrill, "invalid backup drill entry")
			return
		}
		if cls, violated := detectSecretOrCleanRoomViolation(id, secrets); violated {
			writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid backup drill entry")
			return
		}
		ts, tsErr := parseUTCTimestamp(d.CompletedAt)
		if tsErr != nil {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid backup drill timestamp")
			return
		}
		sum, sc := scrubArchiveText(strings.TrimSpace(d.Summary), secrets)
		redactions += sc
		sum = truncateRunesPlaceholderSafe(sum, maxDrillSummaryRunes)
		if d.Passed {
			backupPassed++
		} else {
			nonCompliant = true
		}
		backupRows[i] = BackupDrillEntry{DrillID: id, CompletedAt: ts.Format(time.RFC3339), Passed: d.Passed, DurationMS: d.DurationMS, Summary: sum}
	}

	panicPassed := 0
	panicRows := make([]PanicDrillEntry, len(req.PanicDrills))
	for i, d := range req.PanicDrills {
		id := strings.TrimSpace(d.DrillID)
		if !isValidSlugID(id) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDrill, "invalid panic drill entry")
			return
		}
		if cls, violated := detectSecretOrCleanRoomViolation(id, secrets); violated {
			writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid panic drill entry")
			return
		}
		ts, tsErr := parseUTCTimestamp(d.CompletedAt)
		if tsErr != nil {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid panic drill timestamp")
			return
		}
		mode, mc := scrubArchiveText(strings.TrimSpace(d.Mode), secrets)
		redactions += mc
		mode = truncateRunesPlaceholderSafe(mode, maxDrillModeRunes)
		sum, sc := scrubArchiveText(strings.TrimSpace(d.Summary), secrets)
		redactions += sc
		sum = truncateRunesPlaceholderSafe(sum, maxDrillSummaryRunes)
		if d.Passed {
			panicPassed++
		} else {
			nonCompliant = true
		}
		panicRows[i] = PanicDrillEntry{DrillID: id, CompletedAt: ts.Format(time.RFC3339), Passed: d.Passed, Mode: mode, Summary: sum}
	}

	rollupRows := make([]ComplianceRollupEntry, len(req.SLARollups))
	for i, rl := range req.SLARollups {
		nodeID := strings.TrimSpace(rl.NodeID)
		if !isValidSlugID(nodeID) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidRollup, "invalid rollup node_id")
			return
		}
		if cls, violated := detectSecretOrCleanRoomViolation(nodeID, secrets); violated {
			writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid rollup node_id")
			return
		}
		mk := strings.TrimSpace(rl.MetricKind)
		if !isValidMetricKind(mk) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidMetric, "invalid rollup metric_kind")
			return
		}
		wk := strings.TrimSpace(rl.WindowKind)
		if !isValidWindowKind(wk) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidWindow, "invalid rollup window_kind")
			return
		}
		ts, tsErr := parseUTCTimestamp(rl.BucketStart)
		if tsErr != nil {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid rollup bucket_start")
			return
		}
		if !isValidRollupMetricVal(mk, rl.MinValue) || !isValidRollupMetricVal(mk, rl.AvgValue) || !isValidRollupMetricVal(mk, rl.P95Value) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidRollup, "invalid rollup metric value")
			return
		}
		if mk == "availability_pct" {
			if rl.AvgValue < 95.0 {
				nonCompliant = true
			} else if rl.AvgValue < 99.0 {
				attention = true
			}
		}
		rollupRows[i] = ComplianceRollupEntry{
			NodeID: nodeID, MetricKind: mk, WindowKind: wk,
			BucketStart: ts.Format(time.RFC3339),
			MinValue:    round4(rl.MinValue), AvgValue: round4(rl.AvgValue), P95Value: round4(rl.P95Value),
		}
	}

	scrubbedNotes, nc := scrubArchiveText(trimmedNotes, secrets)
	redactions += nc
	scrubbedNotes = truncateRunesPlaceholderSafe(strings.TrimSpace(scrubbedNotes), MaxNotesRunes)
	notesPresent := scrubbedNotes != ""
	if notesPresent {
		attention = true
	}

	overall := "compliant"
	if nonCompliant {
		overall = "non_compliant"
	} else if attention {
		overall = "attention_required"
	}

	summary := ComplianceSummary{
		AuditChainValid:        auditSec.ChainValid,
		AuditTotalEntries:      auditSec.TotalEntries,
		AuditVerifiedSnapshots: auditSec.VerifiedSnapshots,
		BackupDrillsTotal:      len(backupRows),
		BackupDrillsPassed:     backupPassed,
		PanicDrillsTotal:       len(panicRows),
		PanicDrillsPassed:      panicPassed,
		SLARollupsCount:        len(rollupRows),
		NotesPresent:           notesPresent,
	}

	md := renderComplianceMarkdown(reportID, tenantID, projectID, periodLabel, generatedAt, overall, auditSec, backupRows, panicRows, rollupRows, scrubbedNotes)
	if len(md) > MaxMarkdownBytes {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassReportTooLarge, "rendered markdown exceeds 64 KiB")
		return
	}

	payload := canonicalCompliancePayload{
		SchemaVersion:     SchemaVersionComplianceReport,
		ReportID:          reportID,
		TenantID:          tenantID,
		ProjectID:         projectID,
		PeriodLabel:       periodLabel,
		GeneratedAt:       generatedAt,
		OverallStatus:     overall,
		Summary:           summary,
		Markdown:          md,
		RedactionsApplied: redactions,
	}
	report := ComplianceReport{
		SchemaVersion:     payload.SchemaVersion,
		ReportID:          payload.ReportID,
		TenantID:          payload.TenantID,
		ProjectID:         payload.ProjectID,
		PeriodLabel:       payload.PeriodLabel,
		GeneratedAt:       payload.GeneratedAt,
		OverallStatus:     payload.OverallStatus,
		Summary:           payload.Summary,
		Markdown:          payload.Markdown,
		RedactionsApplied: payload.RedactionsApplied,
		ContentSHA256:     canonicalSHA256(payload),
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"report": report,
	})
}

func renderComplianceMarkdown(
	reportID, tenantID, projectID, periodLabel, generatedAt, overall string,
	auditSec ComplianceAuditSection,
	backups []BackupDrillEntry,
	panics []PanicDrillEntry,
	rollups []ComplianceRollupEntry,
	notes string,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Compliance Report %s\n\n", escapeMarkdownCell(reportID))
	fmt.Fprintf(&b, "- Tenant: %s\n", escapeMarkdownCell(tenantID))
	fmt.Fprintf(&b, "- Project: %s\n", escapeMarkdownCell(projectID))
	fmt.Fprintf(&b, "- Period: %s\n", escapeMarkdownCell(periodLabel))
	fmt.Fprintf(&b, "- Generated: %s\n", escapeMarkdownCell(generatedAt))
	fmt.Fprintf(&b, "- Overall Status: %s\n\n", escapeMarkdownCell(overall))

	b.WriteString("## Audit Chain\n\n")
	fmt.Fprintf(&b, "| Chain Valid | Total Entries | Verified Snapshots | Tip Hash |\n| --- | --- | --- | --- |\n| %t | %d | %d | %s |\n\n",
		auditSec.ChainValid, auditSec.TotalEntries, auditSec.VerifiedSnapshots, escapeMarkdownCell(auditSec.TipHash))

	if len(backups) > 0 {
		b.WriteString("## Backup Drills\n\n| Drill ID | Completed At | Passed | Duration (ms) | Summary |\n| --- | --- | --- | --- | --- |\n")
		for _, d := range backups {
			dur := "-"
			if d.DurationMS != nil {
				dur = fmt.Sprintf("%d", *d.DurationMS)
			}
			fmt.Fprintf(&b, "| %s | %s | %t | %s | %s |\n",
				escapeMarkdownCell(d.DrillID), escapeMarkdownCell(d.CompletedAt), d.Passed, dur, escapeMarkdownCell(d.Summary))
		}
		b.WriteByte('\n')
	}

	if len(panics) > 0 {
		b.WriteString("## Panic Drills\n\n| Drill ID | Completed At | Passed | Mode | Summary |\n| --- | --- | --- | --- | --- |\n")
		for _, d := range panics {
			fmt.Fprintf(&b, "| %s | %s | %t | %s | %s |\n",
				escapeMarkdownCell(d.DrillID), escapeMarkdownCell(d.CompletedAt), d.Passed, escapeMarkdownCell(d.Mode), escapeMarkdownCell(d.Summary))
		}
		b.WriteByte('\n')
	}

	if len(rollups) > 0 {
		b.WriteString("## SLA Rollups\n\n| Node | Metric | Window | Bucket Start | Min | Avg | P95 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, rl := range rollups {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %.4f | %.4f | %.4f |\n",
				escapeMarkdownCell(rl.NodeID), escapeMarkdownCell(rl.MetricKind), escapeMarkdownCell(rl.WindowKind),
				escapeMarkdownCell(rl.BucketStart), rl.MinValue, rl.AvgValue, rl.P95Value)
		}
		b.WriteByte('\n')
	}

	if notes != "" {
		b.WriteString("## Notes\n\n")
		b.WriteString(escapeMarkdownCell(notes))
		b.WriteByte('\n')
	}
	return b.String()
}
