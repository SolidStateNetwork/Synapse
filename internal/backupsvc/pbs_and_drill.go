package backupsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const pbsSyntheticPrefix = "pbs-verify-"

// EvaluationSummary reports actions executed by EvaluateAndRunDue.
type EvaluationSummary struct {
	DueRuns          int      `json:"due_runs"`
	DueDrills        int      `json:"due_drills"`
	RunsExecuted     int      `json:"runs_executed"`
	VerifiesExecuted int      `json:"verifies_executed"`
	DrillsExecuted   int      `json:"drills_executed"`
	PrunedRunIDs     []string `json:"pruned_run_ids"`
}

func sanitizePBSErrorClass(raw string) string {
	switch raw {
	case "", "invalid_target", "blocked_address", "auth_error", "timeout", "dns",
		"tls", "upstream_error", "bad_response", "module_unavailable", "secrets_unavailable":
		return raw
	default:
		return "upstream_error"
	}
}

func sanitizeDrillErrorClass(raw string) string {
	switch raw {
	case "", "invalid_input", "checksum_mismatch", "decrypt_failed", "corrupt_archive",
		"bomb_limit", "unsafe_entry", "missing_required", "invalid_sqlite",
		"artifact_missing", "module_unavailable", "secrets_unavailable":
		return raw
	default:
		return "corrupt_archive"
	}
}

// VerifyPBS runs a read-only PBS datastore status check via modules/backup, persists the
// sanitized result, and emits backup.verify.failed on any unhealthy/stale/error outcome.
func (s *Service) VerifyPBS(ctx context.Context, actor, policyID string) (store.BackupVerifyResultRecord, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.BackupVerifyResultRecord{}, err
	}
	if err := ValidateID(policyID); err != nil {
		return store.BackupVerifyResultRecord{}, err
	}
	// Z5 fail-isolation before Vault reads or outbound calls.
	if !s.ModuleAvailable(ctx) {
		return store.BackupVerifyResultRecord{}, ErrModuleUnavailable
	}

	pol, err := s.store.GetBackupPolicy(ctx, policyID)
	if err != nil {
		return store.BackupVerifyResultRecord{}, err
	}
	if pol.Kind != KindPBSMonitor {
		return store.BackupVerifyResultRecord{}, ErrInvalidInput
	}

	checkedTime := s.clock().UTC()
	checkedAt := stamp(checkedTime)

	recordResult := func(rec store.BackupVerifyResultRecord, retErr error) (store.BackupVerifyResultRecord, error) {
		rec.PolicyID = pol.ID
		rec.Datastore = pol.PBSDatastore
		rec.ErrorClass = sanitizePBSErrorClass(rec.ErrorClass)
		rec.CheckedAt = checkedAt
		saved, sErr := s.store.InsertBackupVerifyResult(ctx, rec)
		if sErr != nil {
			return store.BackupVerifyResultRecord{}, sErr
		}
		if !saved.Healthy || saved.Stale || saved.UnverifiedCount > 0 || saved.FailedVerifyCount > 0 || saved.ErrorClass != "" {
			s.publishEvent(ctx, TopicBackupVerifyFailed, fmt.Sprintf("backup:pbs:%s:%d", pol.ID, checkedTime.Unix()), map[string]any{
				"policy_id":           pol.ID,
				"datastore":           saved.Datastore,
				"healthy":             saved.Healthy,
				"stale":               saved.Stale,
				"unverified_count":    saved.UnverifiedCount,
				"failed_verify_count": saved.FailedVerifyCount,
				"error_class":         saved.ErrorClass,
			})
		}
		status := "ok"
		if !saved.Healthy || saved.ErrorClass != "" {
			status = "error"
		}
		_ = s.auditAction(ctx, cleanActor, "backup.pbs.verified", pol.ID, status, "PBS verification executed", map[string]any{
			"policy_id":   pol.ID,
			"healthy":     saved.Healthy,
			"stale":       saved.Stale,
			"error_class": saved.ErrorClass,
		})
		return saved, retErr
	}

	creds, err := s.loadPBSCreds(ctx, pol.ID)
	if err != nil || creds == nil || creds.BaseURL == "" || creds.AuthID == "" || creds.AuthSecret == "" {
		return recordResult(store.BackupVerifyResultRecord{Healthy: false, ErrorClass: "secrets_unavailable"}, ErrSecretsUnavailable)
	}
	cleanURL, _, err := validatePBSBaseURL(creds.BaseURL, s.allowInsecurePBSHTTP, s.allowLoopbackPBSHTTP)
	if err != nil {
		return recordResult(store.BackupVerifyResultRecord{Healthy: false, ErrorClass: "invalid_target"}, nil)
	}

	timeout := time.Duration(pol.PBSTimeoutMS)*time.Millisecond + PBSCallTimeoutPad
	req := PBSStatusRequest{
		BaseURL:    cleanURL,
		Datastore:  pol.PBSDatastore,
		Node:       pol.PBSNode,
		AuthID:     creds.AuthID,
		AuthSecret: creds.AuthSecret,
		StaleHours: pol.PBSStaleHours,
		TimeoutMS:  pol.PBSTimeoutMS,
		Now:        checkedAt,
	}
	var resp PBSStatusResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, "/v1/pbs-status", req, &resp, timeout); err != nil {
		return store.BackupVerifyResultRecord{}, ErrModuleUnavailable
	}
	if !resp.OK {
		return recordResult(store.BackupVerifyResultRecord{Healthy: false, ErrorClass: "bad_response"}, nil)
	}
	return recordResult(store.BackupVerifyResultRecord{
		Healthy:           resp.Healthy,
		SnapshotCount:     resp.SnapshotCount,
		LatestBackupAt:    resp.LatestBackupAt,
		Stale:             resp.Stale,
		UnverifiedCount:   resp.UnverifiedCount,
		FailedVerifyCount: resp.FailedVerifyCount,
		ErrorClass:        resp.ErrorClass,
	}, nil)
}

// RunRestoreDrill reads a jailed .synbak artifact, verifies its digest and contents via
// modules/backup /v1/archive-verify, records the drill, updates last_drill_at, and emits an event.
func (s *Service) RunRestoreDrill(ctx context.Context, actor, runID string) (store.BackupRestoreDrillRecord, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.BackupRestoreDrillRecord{}, err
	}
	if err := ValidateID(runID); err != nil {
		return store.BackupRestoreDrillRecord{}, err
	}
	// Z5 fail-isolation before Vault reads or artifact access.
	if !s.ModuleAvailable(ctx) {
		return store.BackupRestoreDrillRecord{}, ErrModuleUnavailable
	}
	if isNilInterface(s.subkeys) {
		return store.BackupRestoreDrillRecord{}, ErrSecretsUnavailable
	}

	run, err := s.store.GetBackupRun(ctx, runID)
	if err != nil {
		return store.BackupRestoreDrillRecord{}, err
	}
	if run.Status != RunStatusSucceeded {
		return store.BackupRestoreDrillRecord{}, ErrInvalidInput
	}

	wallStart := time.Now()
	checkedTime := s.clock().UTC()
	checkedAt := stamp(checkedTime)

	recordDrill := func(rec store.BackupRestoreDrillRecord) (store.BackupRestoreDrillRecord, error) {
		rec.PolicyID = run.PolicyID
		rec.RunID = run.ID
		rec.ErrorClass = sanitizeDrillErrorClass(rec.ErrorClass)
		rec.DurationMS = max(int64(0), time.Since(wallStart).Milliseconds())
		rec.CheckedAt = checkedAt
		saved, sErr := s.store.InsertBackupRestoreDrill(ctx, rec)
		if sErr != nil {
			return store.BackupRestoreDrillRecord{}, sErr
		}
		_ = s.store.UpdateBackupDrillTimestamp(ctx, run.PolicyID, run.ID, checkedAt)
		s.publishEvent(ctx, TopicBackupDrillCompleted, fmt.Sprintf("backup:drill:%s:%d", run.ID, checkedTime.Unix()), map[string]any{
			"policy_id":        run.PolicyID,
			"run_id":           run.ID,
			"verified":         saved.Verified,
			"sqlite_header_ok": saved.SQLiteHeaderOK,
			"entry_count":      saved.EntryCount,
			"error_class":      saved.ErrorClass,
		})
		status := "ok"
		if !saved.Verified {
			status = "error"
		}
		_ = s.auditAction(ctx, cleanActor, "backup.drill.completed", run.ID, status, "Backup restore drill completed", map[string]any{
			"policy_id":        run.PolicyID,
			"run_id":           run.ID,
			"verified":         saved.Verified,
			"sqlite_header_ok": saved.SQLiteHeaderOK,
			"error_class":      saved.ErrorClass,
		})
		return saved, nil
	}

	if run.PrunedAt != "" {
		return recordDrill(store.BackupRestoreDrillRecord{Verified: false, ErrorClass: "artifact_missing"})
	}
	rawEnv, exists, rErr := s.readJailedEnvelope(run.PolicyID, run.ID)
	if errors.Is(rErr, ErrPathViolation) {
		return store.BackupRestoreDrillRecord{}, ErrPathViolation
	}
	if rErr != nil {
		return recordDrill(store.BackupRestoreDrillRecord{Verified: false, ErrorClass: "corrupt_archive"})
	}
	if !exists {
		return recordDrill(store.BackupRestoreDrillRecord{Verified: false, ErrorClass: "artifact_missing"})
	}

	var env SealedBackupEnvelope
	if err := json.Unmarshal(rawEnv, &env); err != nil {
		return recordDrill(store.BackupRestoreDrillRecord{Verified: false, ErrorClass: "corrupt_archive"})
	}
	if env.Format != BackupEnvelopeFormat || env.PolicyID != run.PolicyID || env.RunID != run.ID {
		return recordDrill(store.BackupRestoreDrillRecord{Verified: false, ErrorClass: "invalid_input"})
	}

	rawKey, err := s.subkeys.DeriveSubkey(PurposeArchiveKeyPrefix + run.PolicyID)
	if err != nil || len(rawKey) != AES256KeyBytes {
		clear(rawKey)
		return recordDrill(store.BackupRestoreDrillRecord{Verified: false, ErrorClass: "secrets_unavailable"})
	}
	defer clear(rawKey)

	verifyReq := ArchiveVerifyRequest{
		PolicyID:                 env.PolicyID,
		RunID:                    env.RunID,
		CreatedAt:                env.CreatedAt,
		KeyBase64:                base64.StdEncoding.EncodeToString(rawKey),
		NonceBase64:              env.NonceBase64,
		CiphertextBase64:         env.CiphertextBase64,
		ExpectedCiphertextSHA256: run.CiphertextSHA256,
		RequiredEntries:          []string{"core-db.sqlite", "manifest.json"},
	}
	var verifyResp ArchiveVerifyResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, "/v1/archive-verify", verifyReq, &verifyResp, DefaultArchiveCallTimeout); err != nil {
		if !s.ModuleAvailable(ctx) {
			return store.BackupRestoreDrillRecord{}, ErrModuleUnavailable
		}
		return recordDrill(store.BackupRestoreDrillRecord{Verified: false, ErrorClass: "corrupt_archive"})
	}

	sqliteOK := false
	for _, entry := range verifyResp.RestoredEntries {
		if entry.Name == "core-db.sqlite" && entry.SQLiteHeaderOK {
			sqliteOK = true
			break
		}
	}
	errClass := verifyResp.ErrorClass
	verified := verifyResp.OK && verifyResp.Verified && sqliteOK
	if verifyResp.OK && verifyResp.Verified && !sqliteOK && errClass == "" {
		errClass = "invalid_sqlite"
	}
	return recordDrill(store.BackupRestoreDrillRecord{
		Verified:       verified,
		EntryCount:     len(verifyResp.RestoredEntries),
		SQLiteHeaderOK: sqliteOK,
		ErrorClass:     errClass,
	})
}

// EvaluateAndRunDue consults modules/backup /v1/schedule-due and executes due backups,
// PBS verifications, restore drills, and retention pruning idempotently.
func (s *Service) EvaluateAndRunDue(ctx context.Context) (EvaluationSummary, error) {
	s.evalMu.Lock()
	defer s.evalMu.Unlock()

	summary := EvaluationSummary{PrunedRunIDs: []string{}}
	// Z5 fail-isolation before reading policies, Vault, or runs.
	if !s.ModuleAvailable(ctx) {
		return summary, ErrModuleUnavailable
	}

	resp, policyByID, err := s.queryScheduleDue(ctx)
	if err != nil {
		return summary, err
	}
	summary.DueRuns = len(resp.DueRuns)
	summary.DueDrills = len(resp.DueDrills)

	for _, due := range resp.DueRuns {
		pol, ok := policyByID[due.PolicyID]
		if !ok {
			continue
		}
		if pol.Kind == KindCoreArchive {
			if _, rErr := s.RunBackup(ctx, "scheduler", pol.ID); rErr == nil {
				summary.RunsExecuted++
			}
		} else if pol.Kind == KindPBSMonitor {
			if _, vErr := s.VerifyPBS(ctx, "scheduler", pol.ID); vErr == nil {
				summary.VerifiesExecuted++
			}
		}
	}
	for _, drill := range resp.DueDrills {
		if _, dErr := s.RunRestoreDrill(ctx, "scheduler", drill.TargetRunID); dErr == nil {
			summary.DrillsExecuted++
		}
	}

	pruneIDs := resp.PruneRunIDs
	if summary.RunsExecuted > 0 {
		if nextResp, _, qErr := s.queryScheduleDue(ctx); qErr == nil {
			pruneIDs = nextResp.PruneRunIDs
		}
	}
	pruned, pErr := s.pruneRunIDs(ctx, pruneIDs)
	summary.PrunedRunIDs = pruned
	return summary, pErr
}

func (s *Service) queryScheduleDue(ctx context.Context) (ScheduleDueResponse, map[string]store.BackupPolicyRecord, error) {
	policies, err := s.store.ListBackupPolicies(ctx)
	if err != nil {
		return ScheduleDueResponse{}, nil, err
	}
	policyByID := make(map[string]store.BackupPolicyRecord, len(policies))
	wirePols := make([]SchedulePolicy, 0, len(policies))
	for _, pol := range policies {
		if !pol.Enabled {
			continue
		}
		policyByID[pol.ID] = pol
		wirePols = append(wirePols, SchedulePolicy{
			ID:             pol.ID,
			Enabled:        pol.Enabled,
			IntervalS:      pol.IntervalS,
			DrillIntervalS: pol.DrillIntervalS,
			RetainCount:    pol.RetainCount,
			LastDrillAt:    pol.LastDrillAt,
		})
	}
	if len(wirePols) == 0 {
		return ScheduleDueResponse{OK: true, DueRuns: []DueRun{}, DueDrills: []DueDrill{}, PruneRunIDs: []string{}}, policyByID, nil
	}

	activeRuns, err := s.store.ListActiveBackupRunsForSchedule(ctx, 500)
	if err != nil {
		return ScheduleDueResponse{}, nil, err
	}
	wireRuns := make([]ScheduleRun, 0, len(activeRuns))
	for _, run := range activeRuns {
		if _, ok := policyByID[run.PolicyID]; !ok {
			continue
		}
		wireRuns = append(wireRuns, ScheduleRun{
			ID:          run.ID,
			PolicyID:    run.PolicyID,
			Status:      run.Status,
			CompletedAt: run.CompletedAt,
			DrillAt:     run.LastDrillAt,
		})
	}
	for _, pol := range policies {
		if !pol.Enabled || pol.Kind != KindPBSMonitor {
			continue
		}
		latest, vErr := s.store.ListBackupVerifyResults(ctx, pol.ID, 1)
		if vErr == nil && len(latest) == 1 {
			wireRuns = append(wireRuns, ScheduleRun{
				ID:          fmt.Sprintf("%s%d", pbsSyntheticPrefix, latest[0].ID),
				PolicyID:    pol.ID,
				Status:      RunStatusSucceeded,
				CompletedAt: latest[0].CheckedAt,
			})
		}
	}

	req := ScheduleDueRequest{
		Now:      stamp(s.clock()),
		Policies: wirePols,
		Runs:     wireRuns,
	}
	var resp ScheduleDueResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, "/v1/schedule-due", req, &resp, DefaultControlCallTimeout); err != nil {
		return ScheduleDueResponse{}, nil, ErrModuleUnavailable
	}
	if !resp.OK {
		return ScheduleDueResponse{}, nil, errors.New("backup: invalid schedule-due response")
	}
	return resp, policyByID, nil
}

func (s *Service) pruneRunIDs(ctx context.Context, ids []string) ([]string, error) {
	pruned := []string{}
	nowStr := stamp(s.clock())
	for _, id := range ids {
		if strings.HasPrefix(id, pbsSyntheticPrefix) {
			continue
		}
		run, err := s.store.GetBackupRun(ctx, id)
		if errors.Is(err, store.ErrNotFound) || run.PrunedAt != "" {
			continue
		}
		if err != nil {
			return pruned, err
		}
		if err := s.removeJailedArtifact(run.PolicyID, run.ID); err != nil {
			return pruned, err
		}
		if err := s.store.MarkBackupRunPruned(ctx, run.ID, nowStr); err != nil {
			return pruned, err
		}
		pruned = append(pruned, run.ID)
		_ = s.auditAction(ctx, "scheduler", "backup.run.pruned", run.ID, "ok", "Backup artifact pruned by retention policy", map[string]any{
			"policy_id": run.PolicyID,
			"run_id":    run.ID,
		})
	}
	return pruned, nil
}
