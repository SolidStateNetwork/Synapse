package archivesvc

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type drillEventPayload struct {
	ProjectID string `json:"project_id"`
	NodeID    string `json:"node_id"`
	DrillID   string `json:"drill_id"`
	Passed    bool   `json:"passed"`
}

func severityForOverallStatus(status string) string {
	switch status {
	case "non_compliant":
		return "critical"
	case "attention_required":
		return "warning"
	default:
		return "info"
	}
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Service) collectBackupDrills(ctx context.Context, knownSecrets []string) ([]BackupDrillEntry, error) {
	rows, err := s.store.ReaderDB().QueryContext(ctx,
		`SELECT id, verified, duration_ms, error_class, checked_at
		 FROM backup_restore_drills ORDER BY checked_at DESC, id DESC LIMIT 200`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []BackupDrillEntry
	for rows.Next() {
		var id, durMS int64
		var verified int
		var errClass, checkedAt string
		if scanErr := rows.Scan(&id, &verified, &durMS, &errClass, &checkedAt); scanErr != nil {
			return nil, scanErr
		}
		dur := durMS
		sum := "ok"
		if errClass != "" {
			sum = scrubWithKnownSecrets(errClass, knownSecrets)
		}
		out = append(out, BackupDrillEntry{
			DrillID:     fmt.Sprintf("backup-drill-%d", id),
			CompletedAt: checkedAt,
			Passed:      verified != 0,
			DurationMS:  &dur,
			Summary:     sum,
		})
	}
	return out, rows.Err()
}

func (s *Service) collectPanicDrills(ctx context.Context, knownSecrets []string) ([]PanicDrillEntry, error) {
	rows, err := s.store.ReaderDB().QueryContext(ctx,
		`SELECT id, node_id, verified, error_class, checked_at
		 FROM panic_drills ORDER BY checked_at DESC, id DESC LIMIT 200`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PanicDrillEntry
	for rows.Next() {
		var id, nodeID, errClass, checkedAt string
		var verified int
		if scanErr := rows.Scan(&id, &nodeID, &verified, &errClass, &checkedAt); scanErr != nil {
			return nil, scanErr
		}
		sum := "ok"
		if errClass != "" {
			sum = scrubWithKnownSecrets(errClass, knownSecrets)
		}
		out = append(out, PanicDrillEntry{
			DrillID:     sanitizeSlug(id, 64),
			CompletedAt: checkedAt,
			Passed:      verified != 0,
			Mode:        sanitizeSlug(nodeID, 64),
			Summary:     sum,
		})
	}
	return out, rows.Err()
}

func (s *Service) collectSLARollups(ctx context.Context, tenantID, projectID string) ([]ComplianceRollupEntry, error) {
	recs, err := s.store.ListArchiveRollups(ctx, tenantID, projectID, "", "", "", 500)
	if err != nil {
		return nil, err
	}
	out := make([]ComplianceRollupEntry, 0, len(recs))
	for _, r := range recs {
		out = append(out, ComplianceRollupEntry{
			NodeID:      r.NodeID,
			MetricKind:  r.MetricKind,
			WindowKind:  r.WindowKind,
			BucketStart: r.BucketStart,
			MinValue:    r.MinValue,
			AvgValue:    r.AvgValue,
			P95Value:    r.P95Value,
		})
	}
	return out, nil
}

// GenerateComplianceReport aggregates audit, backup drill, panic drill, and SLA rollup state,
// scrubs notes and summaries, calls POST /v1/render-compliance-report, and atomically commits
// the report row alongside an archive.report.generated outbox event.
func (s *Service) GenerateComplianceReport(ctx context.Context, in GenerateReportInput) (store.ArchiveComplianceReportRecord, error) {
	return s.generateComplianceReportInternal(ctx, in, false, "")
}

func (s *Service) generateComplianceReportInternal(ctx context.Context, in GenerateReportInput, skipVault bool, forcedIdemKey string) (store.ArchiveComplianceReportRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	projectID, err := validateSlug(in.ProjectID)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	reportID := strings.TrimSpace(in.ReportID)
	if reportID == "" {
		reportID = generateID("rep")
	} else if reportID, err = validateSlug(reportID); err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	policyID := strings.TrimSpace(in.PolicyID)
	if policyID != "" {
		if policyID, err = validateSlug(policyID); err != nil {
			return store.ArchiveComplianceReportRecord{}, err
		}
		if err = s.validatePolicyTenant(ctx, policyID, tenantID); err != nil {
			return store.ArchiveComplianceReportRecord{}, err
		}
	}
	periodLabel := strings.TrimSpace(in.PeriodLabel)
	if periodLabel == "" {
		return store.ArchiveComplianceReportRecord{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return store.ArchiveComplianceReportRecord{}, ErrModuleUnavailable
	}

	var knownSecrets []string
	cleanupSecrets := func() {}
	if !skipVault {
		knownSecrets, cleanupSecrets = s.collectProjectSecrets(ctx, projectID)
	}
	defer cleanupSecrets()

	verifyReport, err := s.audit.Verify(ctx)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	var verifiedSnapCount int
	if err := s.store.ReaderDB().QueryRowContext(ctx,
		`SELECT count(*) FROM archive_signed_digests WHERE tenant_id=? AND verified=1`, tenantID,
	).Scan(&verifiedSnapCount); err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}

	backups, err := s.collectBackupDrills(ctx, knownSecrets)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	panics, err := s.collectPanicDrills(ctx, knownSecrets)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	rollups := in.SLARollups
	if rollups == nil {
		rollups, err = s.collectSLARollups(ctx, tenantID, projectID)
		if err != nil {
			return store.ArchiveComplianceReportRecord{}, err
		}
	}

	scrubbedNotes := scrubWithKnownSecrets(strings.TrimSpace(in.Notes), knownSecrets)
	tipHash := verifyReport.LastHash
	if tipHash != "" && tipHash != "GENESIS" && !isLowerHex64(tipHash) {
		tipHash = ""
	}
	var resp RenderComplianceReportResponse
	if err := s.callModule(ctx, endpointRenderComplianceReport, RenderComplianceReportRequest{
		ReportID:    reportID,
		TenantID:    tenantID,
		ProjectID:   projectID,
		PeriodLabel: periodLabel,
		GeneratedAt: s.nowRFC3339(),
		AuditSection: ComplianceAuditSection{
			ChainValid:        verifyReport.Valid,
			TotalEntries:      verifyReport.TotalEntries,
			VerifiedSnapshots: verifiedSnapCount,
			TipHash:           tipHash,
		},
		BackupDrills: backups,
		PanicDrills:  panics,
		SLARollups:   rollups,
		Notes:        scrubbedNotes,
		KnownSecrets: knownSecrets,
	}, &resp); err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	if !resp.OK {
		return store.ArchiveComplianceReportRecord{}, ErrValidationFailed
	}

	rep := resp.Report
	if rep.ReportID != reportID || rep.TenantID != tenantID || rep.ProjectID != projectID || rep.PeriodLabel != periodLabel {
		return store.ArchiveComplianceReportRecord{}, ErrValidationFailed
	}
	summaryBytes, err := json.Marshal(rep.Summary)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	rec := store.ArchiveComplianceReportRecord{
		ID:                rep.ReportID,
		TenantID:          rep.TenantID,
		ProjectID:         rep.ProjectID,
		PolicyID:          policyID,
		PeriodLabel:       rep.PeriodLabel,
		OverallStatus:     rep.OverallStatus,
		SummaryJSON:       string(summaryBytes),
		Markdown:          rep.Markdown,
		RedactionsApplied: rep.RedactionsApplied,
		ContentSHA256:     rep.ContentSHA256,
		GeneratedAt:       rep.GeneratedAt,
	}

	idemKey := forcedIdemKey
	if idemKey == "" {
		idemKey = fmt.Sprintf("archive:report:%s:%s", rec.TenantID, rec.ID)
	}
	alertSev := severityForOverallStatus(rec.OverallStatus)
	summaryMsg := safeAlertSummaryWithKnown(
		fmt.Sprintf("Compliance report %s for %s: %s", rec.ID, rec.ProjectID, rec.OverallStatus),
		"Compliance report generated", knownSecrets,
	)
	publishTx := func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID:       rec.TenantID,
			Topic:          TopicArchiveReportGenerated,
			IdempotencyKey: idemKey,
			Payload: map[string]any{
				"report_id":      rec.ID,
				"project_id":     rec.ProjectID,
				"entity_id":      rec.ID,
				"period_label":   rec.PeriodLabel,
				"overall_status": rec.OverallStatus,
				"severity":       alertSev,
				"summary":        summaryMsg,
			},
		})
		return perr
	}
	saved, created, err := s.store.CommitArchiveComplianceReportTx(ctx, rec, in.IgnoreDup, publishTx)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	if created {
		s.appendAuditWithSecrets(ctx, actor, "archive.report.generated", saved.ID, "success", projectID, "compliance report generated", map[string]any{
			"overall_status": saved.OverallStatus, "period_label": saved.PeriodLabel, "redactions_applied": saved.RedactionsApplied,
		}, knownSecrets, skipVault)
	}
	return saved, nil
}

// GetReport returns a persisted compliance report by ID (works offline per Z5).
func (s *Service) GetReport(ctx context.Context, id string) (store.ArchiveComplianceReportRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.ArchiveComplianceReportRecord{}, err
	}
	return s.store.GetArchiveComplianceReport(ctx, cleanID)
}

// ListReports lists persisted compliance reports matching optional filters.
func (s *Service) ListReports(ctx context.Context, tenantID, projectID, status string, limit int) ([]store.ArchiveComplianceReportRecord, error) {
	return s.store.ListArchiveComplianceReports(ctx, strings.TrimSpace(tenantID), strings.TrimSpace(projectID), strings.TrimSpace(status), limit)
}

// DeleteReport removes a persisted compliance report by ID and audits.
func (s *Service) DeleteReport(ctx context.Context, id, actorRaw string) error {
	actor, err := validateActor(actorRaw)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteArchiveComplianceReport(ctx, cleanID); err != nil {
		return err
	}
	s.appendAudit(ctx, actor, "archive.report.deleted", cleanID, "success", "", "compliance report deleted", map[string]any{})
	return nil
}

func deterministicEventID(env modulecontract.EventEnvelope, prefix string) string {
	if env.EventID > 0 {
		return fmt.Sprintf("%s-%d", prefix, env.EventID)
	}
	sum := sha256.Sum256([]byte(env.TenantID + "\x00" + env.Topic + "\x00" + string(env.Payload) + "\x00" + env.CreatedAt))
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

// ConsumeEnvelope processes core.audit.appended, backup.drill.completed, and panic.drill.completed events.
// Self-emitted archive.* topics, unrelated topics, and null/malformed JSON are safely acknowledged as no-ops.
// Untrusted event payloads never trigger Vault secret decryption.
func (s *Service) ConsumeEnvelope(ctx context.Context, env modulecontract.EventEnvelope) error {
	topic := strings.TrimSpace(env.Topic)
	if strings.HasPrefix(topic, "archive.") {
		return nil
	}
	if topic != TopicCoreAuditAppended && topic != TopicBackupDrillCompleted && topic != TopicPanicDrillCompleted {
		return nil
	}
	trimmed := strings.TrimSpace(string(env.Payload))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if !json.Valid(env.Payload) {
		return nil
	}
	if topic == TopicCoreAuditAppended {
		// Acknowledge as a no-op to avoid recursive audit/report storms and
		// prevent untrusted event delivery from touching Vault secrets.
		return nil
	}
	var payload drillEventPayload
	if json.Unmarshal(env.Payload, &payload) != nil {
		return nil
	}
	if !s.ModuleAvailable(ctx) {
		return nil
	}

	tenantID, err := validateTenantID(env.TenantID)
	if err != nil {
		tenantID = "default"
	}
	projectID := sanitizeSlug(defaultStr(strings.TrimSpace(payload.ProjectID), "default"), 64)
	period := "event-drill"
	if parsed, pErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(env.CreatedAt)); pErr == nil {
		period = parsed.UTC().Format("2006-01-02")
	}
	repID := deterministicEventID(env, "rep-ev")
	idemKey := "archive:ev:" + repID

	_, err = s.generateComplianceReportInternal(ctx, GenerateReportInput{
		ReportID:    repID,
		TenantID:    tenantID,
		ProjectID:   projectID,
		PeriodLabel: period,
		IgnoreDup:   true,
		Actor:       "system",
	}, true, idemKey)
	if err != nil {
		// Fail-isolated per Z5: offline or invalid module responses never stall the event bus.
		return nil
	}
	return nil
}
