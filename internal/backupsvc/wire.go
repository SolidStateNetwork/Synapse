// Package backupsvc owns Core SQLite backup persistence, Vault-backed PBS credentials,
// per-policy HKDF archive key derivation, symlink-jailed .synbak storage, and fail-isolated
// orchestration against the stateless module.v1 backup engine (ADR-031).
package backupsvc

import "time"

const (
	// ModuleName is the canonical module.v1 identifier for the backup engine.
	ModuleName = "backup"
	// ScopeBackup isolates Vault-encrypted PBS credentials.
	ScopeBackup = "backup"
	// PurposeBackupPBS isolates HKDF encryption keys for stored PBS API tokens.
	PurposeBackupPBS = "module:backup:pbs"
	// PurposeArchiveKeyPrefix domain-separates per-policy 32-byte archive keys.
	PurposeArchiveKeyPrefix = "module:backup:archive:"
	// PurposeProjectSecrets identifies Vault entries scrubbed from exported lexicon files.
	PurposeProjectSecrets = "project-secrets"

	// BackupEnvelopeFormat identifies the sealed .synbak JSON envelope version.
	BackupEnvelopeFormat = "synapse-backup-v1"
	// MaxRawArchiveInputBytes caps raw plaintext bytes so Base64 requests fit inside 8 MiB.
	MaxRawArchiveInputBytes = 5 << 20
	// MaxArchiveEnvelopeBytes caps sealed .synbak envelope reads from disk.
	MaxArchiveEnvelopeBytes = 8 << 20
	// MaxLexiconFileBytes caps individual project lexicon file reads.
	MaxLexiconFileBytes = 2 << 20
	// AES256KeyBytes is the required raw key size for archive sealing and verification.
	AES256KeyBytes = 32
	// MinRedactionSecretLen is the shortest Vault secret scrubbed from lexicon exports.
	MinRedactionSecretLen = 6
	// RedactedPlaceholder replaces scrubbed secrets in exported lexicon files.
	RedactedPlaceholder = "[REDACTED_SECRET]"

	// DefaultScheduleTick is the default background scheduler interval.
	DefaultScheduleTick = 15 * time.Second
	// DefaultControlCallTimeout bounds /v1/schedule-due calls.
	DefaultControlCallTimeout = 10 * time.Second
	// DefaultArchiveCallTimeout bounds /v1/archive-seal and /v1/archive-verify calls.
	DefaultArchiveCallTimeout = 30 * time.Second
	// PBSCallTimeoutPad is added to the policy PBS timeout for module IPC overhead.
	PBSCallTimeoutPad = 3 * time.Second

	// MinPolicyIntervalS matches modules/backup schedule bounds.
	MinPolicyIntervalS = 60
	// MaxPolicyIntervalS matches modules/backup schedule bounds (365 days).
	MaxPolicyIntervalS = 365 * 86400
	// MinPolicyDrillIntervalS matches modules/backup non-zero drill interval bounds.
	MinPolicyDrillIntervalS = 3600
	// MaxRetainCount matches modules/backup retention bounds.
	MaxRetainCount = 10000
	// DefaultRetainCount applies when PolicyInput omits RetainCount.
	DefaultRetainCount = 7
	// DefaultPBSStaleHours applies when PolicyInput omits PBSStaleHours.
	DefaultPBSStaleHours = 26
	// MaxPBSStaleHours bounds PBS stale_hours to 10 years.
	MaxPBSStaleHours = 87600
	// MinPBSTimeoutMS bounds PBS HTTP timeouts.
	MinPBSTimeoutMS = 1000
	// MaxPBSTimeoutMS bounds PBS HTTP timeouts.
	MaxPBSTimeoutMS = 30000
	// DefaultPBSTimeoutMS applies when PolicyInput omits PBSTimeoutMS.
	DefaultPBSTimeoutMS = 10000

	// KindCoreArchive identifies Core SQLite + scrubbed lexicon archive policies.
	KindCoreArchive = "core_archive"
	// KindPBSMonitor identifies read-only PBS datastore verification policies.
	KindPBSMonitor = "pbs_monitor"

	// RunStatusRunning indicates an in-flight backup run.
	RunStatusRunning = "running"
	// RunStatusSucceeded indicates a completed successful backup run.
	RunStatusSucceeded = "succeeded"
	// RunStatusFailed indicates a failed backup run.
	RunStatusFailed = "failed"

	// TopicBackupRunSucceeded is emitted when a Core archive backup completes cleanly.
	TopicBackupRunSucceeded = "backup.run.succeeded"
	// TopicBackupRunFailed is emitted when a Core archive backup fails.
	TopicBackupRunFailed = "backup.run.failed"
	// TopicBackupVerifyFailed is emitted when a PBS verification check is unhealthy or fails.
	TopicBackupVerifyFailed = "backup.verify.failed"
	// TopicBackupDrillCompleted is emitted after a restore drill completes (verified or failed).
	TopicBackupDrillCompleted = "backup.drill.completed"
)

// SchedulePolicy mirrors modules/backup SchedulePolicy wire JSON 1:1.
type SchedulePolicy struct {
	ID             string `json:"id"`
	Enabled        bool   `json:"enabled"`
	IntervalS      int64  `json:"interval_s"`
	DrillIntervalS int64  `json:"drill_interval_s,omitempty"`
	RetainCount    int    `json:"retain_count"`
	LastDrillAt    string `json:"last_drill_at,omitempty"`
}

// ScheduleRun mirrors modules/backup ScheduleRun wire JSON 1:1.
type ScheduleRun struct {
	ID          string `json:"id"`
	PolicyID    string `json:"policy_id"`
	Status      string `json:"status"`
	CompletedAt string `json:"completed_at,omitempty"`
	DrillAt     string `json:"drill_at,omitempty"`
}

// ScheduleDueRequest mirrors modules/backup ScheduleDueRequest wire JSON 1:1.
type ScheduleDueRequest struct {
	Now      string           `json:"now"`
	Policies []SchedulePolicy `json:"policies"`
	Runs     []ScheduleRun    `json:"runs,omitempty"`
}

// DueRun mirrors modules/backup DueRun wire JSON 1:1.
type DueRun struct {
	PolicyID        string `json:"policy_id"`
	Reason          string `json:"reason"`
	LastSucceededAt string `json:"last_succeeded_at,omitempty"`
	DueAt           string `json:"due_at"`
}

// DueDrill mirrors modules/backup DueDrill wire JSON 1:1.
type DueDrill struct {
	PolicyID    string `json:"policy_id"`
	TargetRunID string `json:"target_run_id"`
	Reason      string `json:"reason"`
	LastDrillAt string `json:"last_drill_at,omitempty"`
	DueAt       string `json:"due_at"`
}

// ScheduleDueResponse mirrors modules/backup ScheduleDueResponse wire JSON 1:1.
type ScheduleDueResponse struct {
	OK          bool       `json:"ok"`
	DueRuns     []DueRun   `json:"due_runs"`
	DueDrills   []DueDrill `json:"due_drills"`
	PruneRunIDs []string   `json:"prune_run_ids"`
}

// PBSStatusRequest mirrors modules/backup PBSStatusRequest wire JSON 1:1.
type PBSStatusRequest struct {
	BaseURL    string `json:"base_url"`
	Datastore  string `json:"datastore"`
	Node       string `json:"node,omitempty"`
	AuthID     string `json:"auth_id"`
	AuthSecret string `json:"auth_secret"`
	StaleHours int    `json:"stale_hours,omitempty"`
	TimeoutMS  int    `json:"timeout_ms,omitempty"`
	Now        string `json:"now,omitempty"`
}

// PBSStatusResponse mirrors modules/backup PBSStatusResponse wire JSON 1:1.
type PBSStatusResponse struct {
	OK                bool   `json:"ok"`
	Healthy           bool   `json:"healthy"`
	Datastore         string `json:"datastore"`
	SnapshotCount     int    `json:"snapshot_count"`
	LatestBackupAt    string `json:"latest_backup_at"`
	Stale             bool   `json:"stale"`
	UnverifiedCount   int    `json:"unverified_count"`
	FailedVerifyCount int    `json:"failed_verify_count"`
	ErrorClass        string `json:"error_class"`
}

// ArchiveEntryInput mirrors modules/backup ArchiveEntryInput wire JSON 1:1.
type ArchiveEntryInput struct {
	Name          string `json:"name"`
	ContentBase64 string `json:"content_base64"`
}

// ArchiveSealRequest mirrors modules/backup ArchiveSealRequest wire JSON 1:1.
type ArchiveSealRequest struct {
	PolicyID  string              `json:"policy_id"`
	RunID     string              `json:"run_id"`
	CreatedAt string              `json:"created_at"`
	KeyBase64 string              `json:"key_base64"`
	Entries   []ArchiveEntryInput `json:"entries"`
}

// ArchiveSealResponse mirrors modules/backup ArchiveSealResponse wire JSON 1:1.
type ArchiveSealResponse struct {
	OK               bool   `json:"ok"`
	NonceBase64      string `json:"nonce_base64"`
	CiphertextBase64 string `json:"ciphertext_base64"`
	CiphertextSHA256 string `json:"ciphertext_sha256"`
	PlaintextBytes   int64  `json:"plaintext_bytes"`
	CiphertextBytes  int64  `json:"ciphertext_bytes"`
	EntryCount       int    `json:"entry_count"`
}

// ArchiveVerifyRequest mirrors modules/backup ArchiveVerifyRequest wire JSON 1:1.
type ArchiveVerifyRequest struct {
	PolicyID                 string   `json:"policy_id"`
	RunID                    string   `json:"run_id"`
	CreatedAt                string   `json:"created_at"`
	KeyBase64                string   `json:"key_base64"`
	NonceBase64              string   `json:"nonce_base64"`
	CiphertextBase64         string   `json:"ciphertext_base64"`
	ExpectedCiphertextSHA256 string   `json:"expected_ciphertext_sha256"`
	RequiredEntries          []string `json:"required_entries,omitempty"`
}

// RestoredEntry mirrors modules/backup RestoredEntry wire JSON 1:1.
type RestoredEntry struct {
	Name           string `json:"name"`
	Bytes          int64  `json:"bytes"`
	SHA256         string `json:"sha256"`
	SQLiteHeaderOK bool   `json:"sqlite_header_ok"`
}

// ArchiveVerifyResponse mirrors modules/backup ArchiveVerifyResponse wire JSON 1:1.
type ArchiveVerifyResponse struct {
	OK              bool            `json:"ok"`
	Verified        bool            `json:"verified"`
	RestoredEntries []RestoredEntry `json:"restored_entries"`
	MissingRequired []string        `json:"missing_required"`
	ErrorClass      string          `json:"error_class"`
}

// SealedBackupEnvelope is the on-disk JSON envelope stored in <DataDir>/backups/<policy_id>/<run_id>.synbak.
type SealedBackupEnvelope struct {
	Format           string `json:"format"`
	PolicyID         string `json:"policy_id"`
	RunID            string `json:"run_id"`
	CreatedAt        string `json:"created_at"`
	NonceBase64      string `json:"nonce_base64"`
	CiphertextBase64 string `json:"ciphertext_base64"`
	CiphertextSHA256 string `json:"ciphertext_sha256"`
	PlaintextBytes   int64  `json:"plaintext_bytes"`
	CiphertextBytes  int64  `json:"ciphertext_bytes"`
	EntryCount       int    `json:"entry_count"`
}

// ArchiveManifestEntry summarizes one packaged archive entry inside manifest.json.
type ArchiveManifestEntry struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// ArchiveManifest is the secret-free manifest.json entry packaged inside every Core archive.
type ArchiveManifest struct {
	Format        string                 `json:"format"`
	PolicyID      string                 `json:"policy_id"`
	RunID         string                 `json:"run_id"`
	CreatedAt     string                 `json:"created_at"`
	SchemaVersion int                    `json:"schema_version"`
	Entries       []ArchiveManifestEntry `json:"entries"`
}
