// Package archivesvc coordinates secret-free archive SQLite state, Vault-backed
// HKDF signing keys, symlink-jailed AuditSnapshot.json artifacts, module.v1
// rollup compaction / snapshot sealing / compliance report rendering, and
// alertsvc-compatible outbox events without importing modules/* or internal/vault.
package archivesvc

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// Module, Vault, event topic, endpoint, and sizing constants for archivesvc.
const (
	ModuleName                  = "archive"
	PurposeArchiveSigningPrefix = "archive-signing-v1:"
	VaultPurposeProjectSecrets  = "project-secrets"
	ArchiveKeyBytes             = 32
	MaxSigningKeyBytes          = 4096
	MaxModuleRequestBytes       = 1 << 20
	DefaultCallTimeout          = 15 * time.Second
	MaxSnapshotFileBytes        = 8 << 20
	MaxSnapshotEntries          = 5000

	TopicArchiveReportGenerated = "archive.report.generated"
	TopicCoreAuditAppended      = "core.audit.appended"
	TopicBackupDrillCompleted   = "backup.drill.completed"
	TopicPanicDrillCompleted    = "panic.drill.completed"

	endpointCompactRollup          = "/v1/compact-rollup"
	endpointSealAuditSnapshot      = "/v1/seal-audit-snapshot"
	endpointVerifyAuditSnapshot    = "/v1/verify-audit-snapshot"
	endpointRenderComplianceReport = "/v1/render-compliance-report"
)

// Sentinel errors returned by archivesvc.
var (
	ErrModuleUnavailable  = errors.New("archive: module unavailable")
	ErrSecretsUnavailable = errors.New("archive: secret store unavailable")
	ErrSubkeyUnavailable  = errors.New("archive: subkey derivation unavailable")
	ErrPathViolation      = errors.New("archive: path violates jail")
	ErrInvalidInput       = errors.New("archive: invalid input")
	ErrPayloadTooLarge    = errors.New("archive: payload too large")
	ErrValidationFailed   = errors.New("archive: validation failed")
	ErrSignatureInvalid   = errors.New("archive: snapshot signature invalid")
	ErrChainBroken        = errors.New("archive: audit chain broken")
	ErrNotFound           = store.ErrNotFound
	ErrConflict           = store.ErrConflict
	ErrCapacityExceeded   = store.ErrCapacityExceeded
	ErrCleanRoomViolation = errors.New("archive: clean-room policy violation")
)

// RollupSample mirrors modules/archive.RollupSample.
type RollupSample struct {
	TS    string  `json:"ts,omitempty"`
	Value float64 `json:"value"`
}

// CompactRollupRequest mirrors modules/archive.CompactRollupRequest.
type CompactRollupRequest struct {
	TenantID    string         `json:"tenant_id,omitempty"`
	ProjectID   string         `json:"project_id"`
	NodeID      string         `json:"node_id,omitempty"`
	MetricKind  string         `json:"metric_kind"`
	WindowKind  string         `json:"window_kind"`
	BucketStart string         `json:"bucket_start"`
	BucketEnd   string         `json:"bucket_end"`
	Samples     []RollupSample `json:"samples"`
}

// CompactRollup mirrors modules/archive.CompactRollup.
type CompactRollup struct {
	SchemaVersion string  `json:"schema_version"`
	TenantID      string  `json:"tenant_id"`
	ProjectID     string  `json:"project_id"`
	NodeID        string  `json:"node_id"`
	MetricKind    string  `json:"metric_kind"`
	WindowKind    string  `json:"window_kind"`
	BucketStart   string  `json:"bucket_start"`
	BucketEnd     string  `json:"bucket_end"`
	SampleCount   int     `json:"sample_count"`
	MinValue      float64 `json:"min_value"`
	MaxValue      float64 `json:"max_value"`
	AvgValue      float64 `json:"avg_value"`
	P95Value      float64 `json:"p95_value"`
	RollupSHA256  string  `json:"rollup_sha256"`
}

// CompactRollupResponse mirrors the response envelope of POST /v1/compact-rollup.
type CompactRollupResponse struct {
	OK     bool          `json:"ok"`
	Rollup CompactRollup `json:"rollup"`
}

// AuditEntry mirrors modules/archive.AuditEntry with all 10 hash-chained fields.
// "details" is intentionally omitted to match strict unknown-field module decoding.
type AuditEntry struct {
	Seq         int64  `json:"seq"`
	Timestamp   string `json:"timestamp"`
	Actor       string `json:"actor"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Status      string `json:"status"`
	Summary     string `json:"summary"`
	DetailsJSON string `json:"details_json"`
	PrevHash    string `json:"prev_hash"`
	EntryHash   string `json:"entry_hash"`
}

// SealedAuditSnapshot mirrors modules/archive.SealedAuditSnapshot.
type SealedAuditSnapshot struct {
	SchemaVersion       string       `json:"schema_version"`
	SnapshotID          string       `json:"snapshot_id"`
	TenantID            string       `json:"tenant_id"`
	ProjectID           string       `json:"project_id"`
	SealedAt            string       `json:"sealed_at"`
	FirstSeq            int64        `json:"first_seq"`
	LastSeq             int64        `json:"last_seq"`
	EntryCount          int          `json:"entry_count"`
	HeadHash            string       `json:"head_hash"`
	TipHash             string       `json:"tip_hash"`
	PrevSnapshotSHA256  string       `json:"prev_snapshot_sha256"`
	Entries             []AuditEntry `json:"entries"`
	SnapshotSHA256      string       `json:"snapshot_sha256"`
	SignerFingerprint   string       `json:"signer_fingerprint"`
	SignatureHMACSHA256 string       `json:"signature_hmac_sha256"`
}

// SealAuditSnapshotRequest mirrors modules/archive.SealAuditSnapshotRequest.
type SealAuditSnapshotRequest struct {
	SigningKeyB64      string       `json:"signing_key_b64"`
	SnapshotID         string       `json:"snapshot_id"`
	TenantID           string       `json:"tenant_id,omitempty"`
	ProjectID          string       `json:"project_id,omitempty"`
	SealedAt           string       `json:"sealed_at,omitempty"`
	PrevSnapshotSHA256 string       `json:"prev_snapshot_sha256,omitempty"`
	Entries            []AuditEntry `json:"entries"`
	KnownSecrets       []string     `json:"known_secrets,omitempty"`
}

// SealAuditSnapshotResponse mirrors the response envelope of POST /v1/seal-audit-snapshot.
type SealAuditSnapshotResponse struct {
	OK       bool                `json:"ok"`
	Snapshot SealedAuditSnapshot `json:"snapshot"`
}

// VerifyAuditSnapshotRequest mirrors modules/archive.VerifyAuditSnapshotRequest.
type VerifyAuditSnapshotRequest struct {
	SigningKeyB64              string              `json:"signing_key_b64"`
	ExpectedSnapshotSHA256     *string             `json:"expected_snapshot_sha256,omitempty"`
	ExpectedPrevSnapshotSHA256 *string             `json:"expected_prev_snapshot_sha256,omitempty"`
	Snapshot                   SealedAuditSnapshot `json:"snapshot"`
}

// VerifyAuditSnapshotResponse mirrors modules/archive.VerifyAuditSnapshotResponse.
type VerifyAuditSnapshotResponse struct {
	OK             bool   `json:"ok"`
	Valid          bool   `json:"valid"`
	SignatureValid bool   `json:"signature_valid"`
	ChainValid     bool   `json:"chain_valid"`
	SnapshotID     string `json:"snapshot_id"`
	ErrorClass     string `json:"error_class,omitempty"`
	BrokenAtSeq    int64  `json:"broken_at_seq,omitempty"`
}

// ComplianceAuditSection mirrors modules/archive.ComplianceAuditSection.
type ComplianceAuditSection struct {
	ChainValid        bool   `json:"chain_valid"`
	TotalEntries      int    `json:"total_entries"`
	VerifiedSnapshots int    `json:"verified_snapshots"`
	TipHash           string `json:"tip_hash"`
}

// BackupDrillEntry mirrors modules/archive.BackupDrillEntry.
type BackupDrillEntry struct {
	DrillID     string `json:"drill_id"`
	CompletedAt string `json:"completed_at"`
	Passed      bool   `json:"passed"`
	DurationMS  *int64 `json:"duration_ms,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// PanicDrillEntry mirrors modules/archive.PanicDrillEntry.
type PanicDrillEntry struct {
	DrillID     string `json:"drill_id"`
	CompletedAt string `json:"completed_at"`
	Passed      bool   `json:"passed"`
	Mode        string `json:"mode,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// ComplianceRollupEntry mirrors modules/archive.ComplianceRollupEntry.
type ComplianceRollupEntry struct {
	NodeID      string  `json:"node_id"`
	MetricKind  string  `json:"metric_kind"`
	WindowKind  string  `json:"window_kind"`
	BucketStart string  `json:"bucket_start"`
	MinValue    float64 `json:"min_value"`
	AvgValue    float64 `json:"avg_value"`
	P95Value    float64 `json:"p95_value"`
}

// RenderComplianceReportRequest mirrors modules/archive.RenderComplianceReportRequest.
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

// ComplianceSummary mirrors modules/archive.ComplianceSummary.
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

// ComplianceReport mirrors modules/archive.ComplianceReport.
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

// RenderComplianceReportResponse mirrors the response envelope of POST /v1/render-compliance-report.
type RenderComplianceReportResponse struct {
	OK     bool             `json:"ok"`
	Report ComplianceReport `json:"report"`
}

// StatusOverview summarizes archive module readiness and persisted row counts.
type StatusOverview struct {
	ModuleAvailable bool `json:"module_available"`
	PolicyCount     int  `json:"policy_count"`
	RollupCount     int  `json:"rollup_count"`
	DigestCount     int  `json:"digest_count"`
	ReportCount     int  `json:"report_count"`
}

// PolicyInput specifies creation parameters for an archive retention policy.
type PolicyInput struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id,omitempty"`
	ProjectID     string `json:"project_id"`
	NodeID        string `json:"node_id,omitempty"`
	Name          string `json:"name"`
	MetricKind    string `json:"metric_kind"`
	WindowKind    string `json:"window_kind"`
	RetentionDays int    `json:"retention_days"`
	Enabled       bool   `json:"enabled"`
	Actor         string `json:"actor,omitempty"`
}

// PolicyPatchInput specifies atomic partial updates for an archive retention policy.
type PolicyPatchInput struct {
	ID            string  `json:"id"`
	NodeID        *string `json:"node_id,omitempty"`
	Name          *string `json:"name,omitempty"`
	MetricKind    *string `json:"metric_kind,omitempty"`
	WindowKind    *string `json:"window_kind,omitempty"`
	RetentionDays *int    `json:"retention_days,omitempty"`
	Enabled       *bool   `json:"enabled,omitempty"`
	Actor         string  `json:"actor,omitempty"`
}

// CompactRollupInput specifies caller parameters for compacting and storing a metric rollup.
type CompactRollupInput struct {
	ID          string         `json:"id,omitempty"`
	TenantID    string         `json:"tenant_id,omitempty"`
	ProjectID   string         `json:"project_id"`
	NodeID      string         `json:"node_id,omitempty"`
	PolicyID    string         `json:"policy_id,omitempty"`
	MetricKind  string         `json:"metric_kind"`
	WindowKind  string         `json:"window_kind"`
	BucketStart string         `json:"bucket_start"`
	BucketEnd   string         `json:"bucket_end"`
	Samples     []RollupSample `json:"samples"`
	Actor       string         `json:"actor,omitempty"`
}

// SealSnapshotInput specifies caller parameters for sealing an audit-chain snapshot.
type SealSnapshotInput struct {
	SnapshotID         string       `json:"snapshot_id,omitempty"`
	TenantID           string       `json:"tenant_id,omitempty"`
	ProjectID          string       `json:"project_id,omitempty"`
	PolicyID           string       `json:"policy_id,omitempty"`
	FromSeq            int64        `json:"from_seq,omitempty"`
	ToSeq              int64        `json:"to_seq,omitempty"`
	PrevSnapshotSHA256 string       `json:"prev_snapshot_sha256,omitempty"`
	Entries            []AuditEntry `json:"entries,omitempty"`
	Actor              string       `json:"actor,omitempty"`
}

// VerifySnapshotInput specifies caller parameters for verifying a stored or supplied snapshot.
type VerifySnapshotInput struct {
	SnapshotID                 string               `json:"snapshot_id,omitempty"`
	TenantID                   string               `json:"tenant_id,omitempty"`
	Snapshot                   *SealedAuditSnapshot `json:"snapshot,omitempty"`
	ExpectedSnapshotSHA256     *string              `json:"expected_snapshot_sha256,omitempty"`
	ExpectedPrevSnapshotSHA256 *string              `json:"expected_prev_snapshot_sha256,omitempty"`
	Actor                      string               `json:"actor,omitempty"`
}

// GenerateReportInput specifies caller parameters for generating and storing a compliance report.
type GenerateReportInput struct {
	ReportID    string                  `json:"report_id,omitempty"`
	TenantID    string                  `json:"tenant_id,omitempty"`
	ProjectID   string                  `json:"project_id"`
	PolicyID    string                  `json:"policy_id,omitempty"`
	PeriodLabel string                  `json:"period_label"`
	Notes       string                  `json:"notes,omitempty"`
	SLARollups  []ComplianceRollupEntry `json:"sla_rollups,omitempty"`
	IgnoreDup   bool                    `json:"ignore_dup,omitempty"`
	Actor       string                  `json:"actor,omitempty"`
}

// PruneResult summarizes expired archive rows and snapshot files removed by PruneExpired.
type PruneResult struct {
	PoliciesPruned int `json:"policies_pruned"`
	RollupsDeleted int `json:"rollups_deleted"`
	DigestsDeleted int `json:"digests_deleted"`
	ReportsDeleted int `json:"reports_deleted"`
	FilesRemoved   int `json:"files_removed"`
	FilesFailed    int `json:"files_failed"`
}

// ModuleCaller invokes module.v1 endpoints through the supervisor.
type ModuleCaller interface {
	GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(ctx context.Context, module, method, path string, req, resp any, timeout time.Duration) error
}

// SecretStore matches *vault.Vault directly without importing internal/vault.
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// SubkeyDeriver matches *vault.Vault DeriveSubkey without importing internal/vault.
type SubkeyDeriver interface {
	DeriveSubkey(purpose string) ([]byte, error)
}

// Outbox publishes durable secret-free events inside or outside SQLite transactions.
type Outbox interface {
	Publish(ctx context.Context, in events.PublishInput) (*events.Event, bool, error)
	PublishTx(ctx context.Context, tx *sql.Tx, in events.PublishInput) (*events.Event, bool, error)
}

// Audit matches *audit.Logger Append/List/Verify.
type Audit interface {
	Append(ctx context.Context, in audit.EntryInput) (*audit.Entry, error)
	List(ctx context.Context, limit int) ([]audit.Entry, error)
	Verify(ctx context.Context) (*audit.VerifyReport, error)
}

// Clock provides deterministic UTC timestamps.
type Clock func() time.Time
