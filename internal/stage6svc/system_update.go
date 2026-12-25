package stage6svc

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func validateUpdateArtifactURL(raw string) error {
	clean := strings.TrimSpace(raw)
	if err := probeguard.ValidateTargetURL(clean); err != nil {
		return ErrInvalidInput
	}
	u, err := url.Parse(clean)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ErrInvalidInput
	}
	host := u.Hostname()
	hostTrim := strings.TrimRight(strings.ToLower(host), ".")
	if hostTrim == "" || hostTrim == "localhost" || strings.HasSuffix(hostTrim, ".localhost") {
		return ErrInvalidInput
	}
	if isNonCanonicalIPv4(host) {
		return ErrInvalidInput
	}
	isLit, err := probeguard.CheckLiteral(host)
	if err != nil {
		return ErrInvalidInput
	}
	if isLit {
		ip := net.ParseIP(host)
		if ip == nil || isPrivateOrReservedExternalIP(ip) {
			return ErrInvalidInput
		}
	}
	return nil
}

func validateMinisigFormat(sig string) error {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(sig), "\r\n", "\n"), "\n")
	if len(lines) != 4 {
		return ErrSignatureInvalid
	}
	if !strings.HasPrefix(lines[0], "untrusted comment:") || !strings.HasPrefix(lines[2], "trusted comment:") {
		return ErrSignatureInvalid
	}
	if strings.TrimSpace(lines[1]) == "" || strings.TrimSpace(lines[3]) == "" {
		return ErrSignatureInvalid
	}
	return nil
}

// payloadMatchesArtifactSHA cryptographically binds artifactSHA to the signed payload:
// either sha256(payload) == artifactSHA, or payload contains a standard sha256sum line
// "<artifactSHA>  <name>" or "<artifactSHA> *<name>".
func payloadMatchesArtifactSHA(payload []byte, artifactSHA string) bool {
	if len(payload) == 0 || !hex64LowerPattern.MatchString(artifactSHA) {
		return false
	}
	sum := sha256.Sum256(payload)
	if hex.EncodeToString(sum[:]) == artifactSHA {
		return true
	}
	text := strings.ReplaceAll(string(payload), "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		if len(line) < 67 || !strings.HasPrefix(line, artifactSHA) {
			continue
		}
		sep := line[64:66]
		if (sep == "  " || sep == " *") && strings.TrimSpace(line[66:]) != "" {
			return true
		}
	}
	return false
}

func (s *Service) verifyUpdateSignature(sig, artifactSHA string, payload []byte) (string, error) {
	trimmed := strings.TrimSpace(sig)
	if trimmed == "" {
		return "", nil
	}
	if err := validateMinisigFormat(trimmed); err != nil {
		return "", err
	}
	if s.verifier == nil {
		return "", ErrSignatureInvalid
	}
	if !payloadMatchesArtifactSHA(payload, artifactSHA) {
		return "", ErrSignatureInvalid
	}
	alg, err := s.verifier.VerifyDetached(payload, []byte(trimmed))
	if err != nil || (alg != "Ed" && alg != "ED") {
		return "", ErrSignatureInvalid
	}
	return alg, nil
}

func computeUpdatePlanSHA256(planID, projectID, kind, version string, nodes []string, canaryNode, artifactSHA, sigAlg string) string {
	return canonicalSHA256(map[string]any{
		"id":              planID,
		"project_id":      projectID,
		"target_kind":     kind,
		"target_version":  version,
		"target_nodes":    nodes,
		"canary_node_id":  canaryNode,
		"artifact_sha256": artifactSHA,
		"signature_alg":   sigAlg,
	})
}

func updatePlanViewFromRecord(r store.SystemUpdatePlanRecord) UpdatePlanView {
	nodes := make([]string, 0)
	_ = json.Unmarshal([]byte(r.TargetNodesJSON), &nodes)
	return UpdatePlanView{
		ID:             r.ID,
		ProjectID:      r.ProjectID,
		TargetKind:     r.TargetKind,
		TargetVersion:  r.TargetVersion,
		TargetNodes:    nodes,
		CanaryNodeID:   r.CanaryNodeID,
		CanaryVerified: r.CanaryVerified,
		ArtifactSHA256: r.ArtifactSHA256,
		PlanSHA256:     r.PlanSHA256,
		SignatureAlg:   r.SignatureAlg,
		AutonomyTier:   r.AutonomyTier,
		ApprovalID:     r.ApprovalID,
		CheckpointID:   r.CheckpointID,
		CurrentStatus:  r.CurrentStatus,
		StatusReason:   r.StatusReason,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
	}
}

// GetUpdateStatus returns readiness flags and recent secret-free/URL-free system update plans.
func (s *Service) GetUpdateStatus(ctx context.Context, projectID string, limit int) (UpdateStatusView, error) {
	pid := strings.TrimSpace(projectID)
	if pid != "" {
		if _, err := validateSlugID(pid); err != nil {
			return UpdateStatusView{}, err
		}
	}
	rows, err := s.store.ListSystemUpdatePlans(ctx, pid, limit)
	if err != nil {
		return UpdateStatusView{}, err
	}
	plans := make([]UpdatePlanView, 0, len(rows))
	for _, r := range rows {
		plans = append(plans, updatePlanViewFromRecord(r))
	}
	out := UpdateStatusView{
		PlanCount:         len(plans),
		ApplierAvailable:  s.applier != nil,
		VerifierAvailable: s.verifier != nil,
		RecentPlans:       plans,
	}
	if len(plans) > 0 {
		latest := plans[0]
		out.LatestPlan = &latest
	}
	return out, nil
}

// CheckSystemUpdate validates an external HTTPS artifact URL, SHA-256 digest, and optional
// detached minisign signature bound to the artifact digest without persisting or echoing the URL.
func (s *Service) CheckSystemUpdate(_ context.Context, in UpdateCheckInput) (UpdateCheckResult, error) {
	if err := validateUpdateArtifactURL(in.ArtifactURL); err != nil {
		return UpdateCheckResult{}, err
	}
	sha := strings.TrimSpace(in.ArtifactSHA256)
	if !hex64LowerPattern.MatchString(sha) {
		return UpdateCheckResult{}, ErrInvalidInput
	}
	alg, err := s.verifyUpdateSignature(in.Signature, sha, in.Payload)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	return UpdateCheckResult{Valid: true, SignatureAlg: alg}, nil
}

// PlanSystemUpdate creates a declarative, URL-free system update plan enforcing the R7
// single-canary-first gate and preventing cross-project or active-plan overwrites.
func (s *Service) PlanSystemUpdate(ctx context.Context, actor string, in UpdatePlanInput) (UpdatePlanView, error) {
	act := validateActor(actor)
	planID, err := validateSlugID(in.ID)
	if err != nil {
		return UpdatePlanView{}, err
	}
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(in.ProjectID), DefaultProjectID))
	if err != nil {
		return UpdatePlanView{}, err
	}
	kind := strings.TrimSpace(in.TargetKind)
	if kind != "core" && kind != "axon" && kind != "fleet" {
		return UpdatePlanView{}, ErrInvalidInput
	}
	version := strings.TrimSpace(in.TargetVersion)
	if version == "" || hasControl(version) || len(version) > 64 {
		return UpdatePlanView{}, ErrInvalidInput
	}
	if err := validateUpdateArtifactURL(in.ArtifactURL); err != nil {
		return UpdatePlanView{}, err
	}
	sha := strings.TrimSpace(in.ArtifactSHA256)
	if !hex64LowerPattern.MatchString(sha) {
		return UpdatePlanView{}, ErrInvalidInput
	}
	sigAlg, err := s.verifyUpdateSignature(in.Signature, sha, in.Payload)
	if err != nil {
		return UpdatePlanView{}, err
	}
	nodes := make([]string, 0, len(in.TargetNodes))
	nodeSet := make(map[string]bool, len(in.TargetNodes))
	for _, n := range in.TargetNodes {
		clean, nerr := validateSlugID(n)
		if nerr != nil {
			return UpdatePlanView{}, nerr
		}
		if !nodeSet[clean] {
			nodeSet[clean] = true
			nodes = append(nodes, clean)
		}
	}
	if kind == "fleet" && len(nodes) == 0 {
		return UpdatePlanView{}, ErrInvalidInput
	}
	canaryNode := strings.TrimSpace(in.CanaryNodeID)
	if canaryNode != "" {
		if _, cerr := validateSlugID(canaryNode); cerr != nil {
			return UpdatePlanView{}, cerr
		}
		if !nodeSet[canaryNode] {
			return UpdatePlanView{}, ErrCanaryRequired
		}
	}
	if (kind == "fleet" || len(nodes) > 1) && canaryNode == "" {
		return UpdatePlanView{}, ErrCanaryRequired
	}
	if existing, gerr := s.store.GetSystemUpdatePlan(ctx, planID); gerr == nil {
		if existing.ProjectID != pid || existing.CurrentStatus == "canary_applied" || existing.CurrentStatus == "applied" {
			return UpdatePlanView{}, ErrConflict
		}
	} else if !errors.Is(gerr, ErrNotFound) {
		return UpdatePlanView{}, gerr
	}
	nodesJSON, err := json.Marshal(nodes)
	if err != nil || len(nodesJSON) > 8192 {
		return UpdatePlanView{}, ErrInvalidInput
	}
	planSHA := computeUpdatePlanSHA256(planID, pid, kind, version, nodes, canaryNode, sha, sigAlg)
	now := s.nowRFC3339()
	saved, err := s.store.CommitSystemUpdatePlanTx(ctx, store.SystemUpdatePlanRecord{
		ID:              planID,
		ProjectID:       pid,
		TargetKind:      kind,
		TargetVersion:   version,
		TargetNodesJSON: string(nodesJSON),
		CanaryNodeID:    canaryNode,
		CanaryVerified:  false,
		ArtifactSHA256:  sha,
		PlanSHA256:      planSHA,
		SignatureAlg:    sigAlg,
		AutonomyTier:    AutonomyTier3,
		CurrentStatus:   "planned",
		CreatedAt:       now,
		UpdatedAt:       now,
	}, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID:       "default",
			Topic:          TopicUpdatePlanned,
			IdempotencyKey: "upd-plan-" + planID + "-" + randomIdemSuffix(),
			Payload: map[string]any{
				"plan_id":         planID,
				"project_id":      pid,
				"target_kind":     kind,
				"target_version":  version,
				"artifact_sha256": sha,
				"plan_sha256":     planSHA,
				"signature_alg":   sigAlg,
			},
		})
		return perr
	})
	if err != nil {
		return UpdatePlanView{}, err
	}
	s.appendAudit(ctx, act, "stage6.update.plan", planID, "planned", pid, "Planned "+kind+" update "+version, map[string]any{
		"target_kind":     kind,
		"target_version":  version,
		"artifact_sha256": sha,
		"plan_sha256":     planSHA,
		"signature_alg":   sigAlg,
	})
	return updatePlanViewFromRecord(saved), nil
}

// ApplySystemUpdate executes a canary or fleet stage update behind TIER_3_SUPERVISED approval,
// signature verification, canonical PlanSHA256 verification, explicit state transitions,
// ADR-004 checkpointing, UpdateApplier availability, and R7 canary gates.
func (s *Service) ApplySystemUpdate(ctx context.Context, actor string, in UpdateApplyInput) (UpdatePlanView, error) {
	act := validateActor(actor)
	planID, err := validateSlugID(in.PlanID)
	if err != nil {
		return UpdatePlanView{}, err
	}
	stage := strings.TrimSpace(in.Stage)
	if stage != "canary" && stage != "fleet" {
		return UpdatePlanView{}, ErrInvalidInput
	}
	plan, err := s.store.GetSystemUpdatePlan(ctx, planID)
	if err != nil {
		return UpdatePlanView{}, err
	}
	if err := s.verifyTier3Approval(ctx, plan.ProjectID, "update.apply."+stage, plan.ID, plan.PlanSHA256, in.ApprovalID); err != nil {
		return UpdatePlanView{}, err
	}
	if plan.SignatureAlg != "Ed" && plan.SignatureAlg != "ED" {
		return UpdatePlanView{}, ErrSignatureInvalid
	}
	var nodes []string
	if err := json.Unmarshal([]byte(plan.TargetNodesJSON), &nodes); err != nil {
		return UpdatePlanView{}, ErrConflict
	}
	expectedSHA := computeUpdatePlanSHA256(plan.ID, plan.ProjectID, plan.TargetKind, plan.TargetVersion, nodes, plan.CanaryNodeID, plan.ArtifactSHA256, plan.SignatureAlg)
	if expectedSHA != plan.PlanSHA256 {
		return UpdatePlanView{}, ErrConflict
	}
	canaryGated := plan.TargetKind == "fleet" || plan.CanaryNodeID != ""
	if stage == "canary" {
		if plan.CanaryNodeID == "" {
			return UpdatePlanView{}, ErrCanaryRequired
		}
		if plan.CurrentStatus != "planned" {
			return UpdatePlanView{}, ErrConflict
		}
	} else {
		if canaryGated {
			if !plan.CanaryVerified {
				return UpdatePlanView{}, ErrCanaryRequired
			}
			if plan.CurrentStatus != "canary_applied" {
				return UpdatePlanView{}, ErrConflict
			}
		} else if plan.CurrentStatus != "planned" {
			return UpdatePlanView{}, ErrConflict
		}
	}
	if s.applier == nil {
		return UpdatePlanView{}, ErrApplierUnavailable
	}
	chkNode := defaultStr(plan.CanaryNodeID, DefaultNodeID)
	chkID, err := s.requireCheckpoint(ctx, plan.ProjectID, chkNode, "update-apply:"+plan.ID, "Pre-flight checkpoint before "+stage+" update "+plan.TargetVersion, []string{"update:" + plan.ID})
	if err != nil {
		return UpdatePlanView{}, err
	}
	if err := s.applier.ApplyUpdate(ctx, UpdateApplySpec{
		PlanID:         plan.ID,
		ProjectID:      plan.ProjectID,
		TargetKind:     plan.TargetKind,
		TargetVersion:  plan.TargetVersion,
		Stage:          stage,
		TargetNodes:    nodes,
		CanaryNodeID:   plan.CanaryNodeID,
		ArtifactSHA256: plan.ArtifactSHA256,
		PlanSHA256:     plan.PlanSHA256,
		CheckpointID:   chkID,
	}); err != nil {
		s.appendAudit(ctx, act, "stage6.update.apply", plan.ID, "failed", plan.ProjectID, s.safeAlertSummary(ctx, plan.ProjectID, err.Error(), maxAlertSummaryRunes), map[string]any{
			"stage":         stage,
			"checkpoint_id": chkID,
		})
		return UpdatePlanView{}, errors.New("stage6: apply update failed")
	}
	plan.ApprovalID = strings.TrimSpace(in.ApprovalID)
	plan.CheckpointID = chkID
	plan.StatusReason = ""
	if stage == "canary" {
		plan.CanaryVerified = true
		plan.CurrentStatus = "canary_applied"
	} else {
		plan.CurrentStatus = "applied"
	}
	plan.UpdatedAt = s.nowRFC3339()
	saved, err := s.store.CommitSystemUpdatePlanTx(ctx, plan, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID:       "default",
			Topic:          TopicUpdateApplied,
			IdempotencyKey: "upd-apply-" + plan.ID + "-" + stage + "-" + randomIdemSuffix(),
			Payload: map[string]any{
				"plan_id":         plan.ID,
				"project_id":      plan.ProjectID,
				"stage":           stage,
				"status":          plan.CurrentStatus,
				"canary_verified": plan.CanaryVerified,
				"checkpoint_id":   chkID,
			},
		})
		return perr
	})
	if err != nil {
		s.appendAudit(ctx, act, "stage6.update.apply", plan.ID, "critical", plan.ProjectID, "Update applied live but DB commit failed", map[string]any{
			"stage":         stage,
			"checkpoint_id": chkID,
		})
		return UpdatePlanView{}, err
	}
	s.appendAudit(ctx, act, "stage6.update.apply", saved.ID, saved.CurrentStatus, saved.ProjectID, "Applied "+stage+" update "+saved.TargetVersion, map[string]any{
		"stage":           stage,
		"canary_verified": saved.CanaryVerified,
		"checkpoint_id":   chkID,
	})
	return updatePlanViewFromRecord(saved), nil
}
