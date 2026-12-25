package securitysvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxFIMNameRunes  = 120
	maxFIMEntries    = 500
	maxFIMPathBytes  = 512
	maxFIMFilesBytes = 131072
)

var (
	sha256HexRe = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	octalModeRe = regexp.MustCompile(`^[0-7]{3,4}$`)
)

func isStrictPOSIXAbsPath(p string) bool {
	if p == "" || p == "/" || len(p) > maxFIMPathBytes {
		return false
	}
	if hasControl(p) || strings.TrimSpace(p) != p {
		return false
	}
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	if strings.Contains(p, `\`) || strings.Contains(p, "//") {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func normalizeFIMEntries(entries []FIMFileEntry) ([]FIMFileEntry, error) {
	if len(entries) > maxFIMEntries {
		return nil, ErrInvalidInput
	}
	seen := make(map[string]struct{}, len(entries))
	out := make([]FIMFileEntry, 0, len(entries))
	for _, entry := range entries {
		if !isStrictPOSIXAbsPath(entry.Path) {
			return nil, ErrInvalidInput
		}
		if _, dup := seen[entry.Path]; dup {
			return nil, ErrInvalidInput
		}
		if !sha256HexRe.MatchString(entry.SHA256) {
			return nil, ErrInvalidInput
		}
		mode := entry.Mode
		if mode != "" {
			if !octalModeRe.MatchString(mode) {
				return nil, ErrInvalidInput
			}
			if len(mode) == 3 {
				mode = "0" + mode
			}
		}
		seen[entry.Path] = struct{}{}
		out = append(out, FIMFileEntry{
			Path:   entry.Path,
			SHA256: strings.ToLower(entry.SHA256),
			Mode:   mode,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// UpsertFIMBaseline validates POSIX paths/hashes/modes and persists a canonical FIM baseline.
func (s *Service) UpsertFIMBaseline(ctx context.Context, in FIMBaselineInput) (store.SecurityFIMBaselineRecord, error) {
	id, err := validateSlug(in.ID)
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	projectID, err := validateSlug(in.ProjectID)
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	nodeID, err := validateSlug(defaultStr(strings.TrimSpace(in.NodeID), "local-node"))
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	if hasControl(in.Name) {
		return store.SecurityFIMBaselineRecord{}, ErrInvalidInput
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > maxFIMNameRunes {
		return store.SecurityFIMBaselineRecord{}, ErrInvalidInput
	}
	norm, err := normalizeFIMEntries(in.Files)
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	filesJSON, err := json.Marshal(norm)
	if err != nil || len(filesJSON) > maxFIMFilesBytes {
		return store.SecurityFIMBaselineRecord{}, ErrInvalidInput
	}
	now := s.nowRFC3339()
	rec := store.SecurityFIMBaselineRecord{
		ID: id, TenantID: tenantID, ProjectID: projectID, NodeID: nodeID, Name: name,
		FilesJSON: string(filesJSON), BaselineSHA256: canonicalSHA256(norm),
		LastStatus: "clean", CreatedAt: now, UpdatedAt: now,
	}
	saved, err := s.store.UpsertSecurityFIMBaseline(ctx, rec)
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	s.appendAudit(ctx, actor, "security.fim.upserted", saved.ID, "success", saved.ProjectID, "FIM baseline saved", map[string]any{
		"node_id": saved.NodeID, "file_count": len(norm), "baseline_sha256": shaPrefix(saved.BaselineSHA256),
	})
	return saved, nil
}

// GetFIMBaseline returns a stored FIM baseline by ID (works offline per Z5).
func (s *Service) GetFIMBaseline(ctx context.Context, id string) (store.SecurityFIMBaselineRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.SecurityFIMBaselineRecord{}, err
	}
	return s.store.GetSecurityFIMBaseline(ctx, cleanID)
}

// ListFIMBaselines lists stored FIM baselines optionally filtered by projectID and nodeID.
func (s *Service) ListFIMBaselines(ctx context.Context, projectID, nodeID string, limit int) ([]store.SecurityFIMBaselineRecord, error) {
	return s.store.ListSecurityFIMBaselines(ctx, strings.TrimSpace(projectID), strings.TrimSpace(nodeID), limit)
}

// DeleteFIMBaseline removes a FIM baseline by ID (cascading linked findings).
func (s *Service) DeleteFIMBaseline(ctx context.Context, id, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := s.store.DeleteSecurityFIMBaseline(ctx, cleanID); err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "security.fim.deleted", cleanID, "success", "", "FIM baseline deleted", map[string]any{})
	return nil
}

// EvaluateFIMBaseline calls POST /v1/evaluate-fim and atomically updates baseline + FIM finding state.
func (s *Service) EvaluateFIMBaseline(ctx context.Context, baselineID string, observed []FIMFileEntry, actor string) (EvaluateFIMResponse, error) {
	cleanID, err := validateSlug(baselineID)
	if err != nil {
		return EvaluateFIMResponse{}, err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return EvaluateFIMResponse{}, err
	}
	normObserved, err := normalizeFIMEntries(observed)
	if err != nil {
		return EvaluateFIMResponse{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return EvaluateFIMResponse{}, ErrModuleUnavailable
	}
	base, err := s.store.GetSecurityFIMBaseline(ctx, cleanID)
	if err != nil {
		return EvaluateFIMResponse{}, err
	}
	var baselineFiles []FIMFileEntry
	if err := json.Unmarshal([]byte(base.FilesJSON), &baselineFiles); err != nil {
		return EvaluateFIMResponse{}, ErrInvalidInput
	}
	now := s.nowRFC3339()
	var resp EvaluateFIMResponse
	if err := s.callModule(ctx, "/v1/evaluate-fim", EvaluateFIMRequest{
		BaselineID: base.ID, NodeID: base.NodeID, EvaluatedAt: now,
		Baseline: baselineFiles, Observed: normObserved,
	}, &resp, DefaultPlanTimeout); err != nil {
		return EvaluateFIMResponse{}, err
	}
	if !resp.OK {
		return EvaluateFIMResponse{}, ErrValidationFailed
	}
	status := "clean"
	if resp.Summary.DriftDetected {
		status = "drift_detected"
	}
	findingID := derivedID("fim", base.ID)
	finding := &store.SecurityFindingRecord{ID: findingID}
	if resp.Summary.DriftDetected {
		sev := "medium"
		if resp.Summary.Modified > 0 || resp.Summary.Removed > 0 {
			sev = "high"
		}
		summary := s.safeAlertSummary(ctx, base.ProjectID,
			fmt.Sprintf("FIM drift detected (%d modified, %d added, %d removed)", resp.Summary.Modified, resp.Summary.Added, resp.Summary.Removed),
			"FIM drift detected",
		)
		finding = &store.SecurityFindingRecord{
			ID: findingID, TenantID: base.TenantID, ProjectID: base.ProjectID, NodeID: base.NodeID,
			Category: "fim", BaselineID: base.ID, Code: "fim_drift", Severity: sev,
			Status: "open", Summary: summary, Source: "fim_eval", FirstSeenAt: now, LastSeenAt: now,
		}
	}
	if err := s.store.UpdateSecurityFIMEvaluationAndFindingsTx(ctx, base.ID, status, resp.Summary.Modified, resp.Summary.Added, resp.Summary.Removed, now, finding); err != nil {
		return EvaluateFIMResponse{}, err
	}
	s.appendAudit(ctx, cleanActor, "security.fim.evaluated", base.ID, "success", base.ProjectID, "FIM baseline evaluated", map[string]any{
		"status": status, "modified": resp.Summary.Modified, "added": resp.Summary.Added, "removed": resp.Summary.Removed,
	})
	return resp, nil
}

// EvaluateScore aggregates live DB state for (project_id, node_id) including node-level findings
// (project_id == "") and AND-semantics across enabled LAPI targets, calls POST /v1/evaluate-score,
// persists the posture score, and emits an alertsvc-compatible security.score.changed event.
func (s *Service) EvaluateScore(ctx context.Context, in ScoreEvalInput) (store.SecurityAuditScoreRecord, error) {
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	projectID, err := validateSlug(in.ProjectID)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	nodeID, err := validateSlug(defaultStr(strings.TrimSpace(in.NodeID), "local-node"))
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return store.SecurityAuditScoreRecord{}, ErrModuleUnavailable
	}

	baselines, err := s.store.ListSecurityFIMBaselines(ctx, projectID, nodeID, 500)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	var fimMod, fimAdd, fimRem int
	for _, b := range baselines {
		fimMod += b.LastModifiedCount
		fimAdd += b.LastAddedCount
		fimRem += b.LastRemovedCount
	}

	// Collect both project-scoped and node-level (project_id == "") open intrusion findings for nodeID.
	nodeFindings, err := s.store.ListSecurityFindings(ctx, "", nodeID, "intrusion", "open", 500)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	seenFindings := make(map[string]struct{}, len(nodeFindings))
	var openCrit, openHigh, openMed int
	for _, f := range nodeFindings {
		if f.ProjectID != "" && f.ProjectID != projectID {
			continue
		}
		if _, dup := seenFindings[f.ID]; dup {
			continue
		}
		seenFindings[f.ID] = struct{}{}
		switch f.Severity {
		case "critical":
			openCrit++
		case "high":
			openHigh++
		case "medium":
			openMed++
		}
	}

	lapiTargets, err := s.store.ListSecurityLAPITargets(ctx, nodeID, 500)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	lapiConfigured, allEnabledReachable := false, true
	for _, t := range lapiTargets {
		if t.Enabled {
			lapiConfigured = true
			if !t.LastReachable {
				allEnabledReachable = false
			}
		}
	}
	lapiReachable := lapiConfigured && allEnabledReachable

	failedBL, err := s.store.ListSecurityBlocklistEntries(ctx, projectID, nodeID, "failed", 500)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}

	antiLockout := true
	if in.AntiLockoutActive != nil {
		antiLockout = *in.AntiLockoutActive
	}

	now := s.nowRFC3339()
	var resp EvaluateScoreResponse
	if err := s.callModule(ctx, "/v1/evaluate-score", EvaluateScoreRequest{
		NodeID: nodeID, EvaluatedAt: now,
		FIMModified: fimMod, FIMRemoved: fimRem, FIMAdded: fimAdd,
		OpenCritical: openCrit, OpenHigh: openHigh, OpenMedium: openMed,
		LAPIConfigured: lapiConfigured, LAPIReachable: lapiReachable,
		AntiLockoutActive: &antiLockout, FailedBlocklistCount: len(failedBL),
	}, &resp, DefaultPlanTimeout); err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	if !resp.OK {
		return store.SecurityAuditScoreRecord{}, ErrValidationFailed
	}

	penJSON, err := json.Marshal(resp.Penalties)
	if err != nil || len(penJSON) > maxSummaryJSONBytes {
		penJSON = []byte("{}")
	}
	rec := store.SecurityAuditScoreRecord{
		ID: derivedID("score", projectID, nodeID), TenantID: tenantID,
		ProjectID: projectID, NodeID: nodeID, Score: resp.Score, Grade: resp.Grade,
		FIMDriftCount: fimMod + fimAdd + fimRem, OpenIntrusionCount: openCrit + openHigh + openMed,
		LAPIReachable: lapiReachable, AntiLockoutActive: antiLockout,
		FailedBlocklistCount: len(failedBL), PenaltiesJSON: string(penJSON), EvaluatedAt: now,
	}

	alertSev := "info"
	switch {
	case resp.Score < 50:
		alertSev = "critical"
	case resp.Score < 80:
		alertSev = "warning"
	}
	entityID := sanitizeSlug(projectID, 64)
	safeNodeID := sanitizeSlug(nodeID, 64)
	summary := s.safeAlertSummary(ctx, projectID,
		fmt.Sprintf("Security posture score %d/100 (grade %s)", resp.Score, resp.Grade),
		"Security posture score updated",
	)
	idemKey := fmt.Sprintf("security:score:%s:%s:%s", projectID, nodeID, randomIdemSuffix())
	saved, err := s.store.CommitSecurityScoreTx(ctx, rec, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: rec.TenantID, Topic: TopicSecurityScoreChanged, IdempotencyKey: idemKey,
			Payload: map[string]any{
				"score_id": rec.ID, "project_id": projectID, "node_id": safeNodeID,
				"entity_id": entityID, "severity": alertSev, "score": resp.Score,
				"grade": resp.Grade, "summary": summary,
			},
		})
		return perr
	})
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	s.appendAudit(ctx, actor, "security.score.evaluated", saved.ID, "success", projectID, "security posture score evaluated", map[string]any{
		"node_id": nodeID, "score": saved.Score, "grade": saved.Grade,
	})
	return saved, nil
}

// GetScore returns a persisted posture score by ID (works offline per Z5).
func (s *Service) GetScore(ctx context.Context, id string) (store.SecurityAuditScoreRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	return s.store.GetSecurityAuditScore(ctx, cleanID)
}

// GetScoreByScope returns the persisted posture score for (projectID, nodeID).
func (s *Service) GetScoreByScope(ctx context.Context, projectID, nodeID string) (store.SecurityAuditScoreRecord, error) {
	cleanProject, err := validateSlug(projectID)
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	cleanNode, err := validateSlug(defaultStr(strings.TrimSpace(nodeID), "local-node"))
	if err != nil {
		return store.SecurityAuditScoreRecord{}, err
	}
	return s.store.GetSecurityAuditScoreByScope(ctx, cleanProject, cleanNode)
}

// ListScores lists persisted posture scores optionally filtered by projectID and nodeID.
func (s *Service) ListScores(ctx context.Context, projectID, nodeID string, limit int) ([]store.SecurityAuditScoreRecord, error) {
	return s.store.ListSecurityAuditScores(ctx, strings.TrimSpace(projectID), strings.TrimSpace(nodeID), limit)
}

// DeleteScore removes a persisted posture score and appends an audit record.
func (s *Service) DeleteScore(ctx context.Context, id, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := s.store.DeleteSecurityAuditScore(ctx, cleanID); err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "security.score.deleted", cleanID, "success", "", "security score deleted", map[string]any{})
	return nil
}
