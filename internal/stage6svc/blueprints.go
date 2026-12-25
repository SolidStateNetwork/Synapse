package stage6svc

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var blueprintCatalog = []BlueprintCatalogEntry{
	{
		ID:            "health-beacon-4060",
		Name:          "Health Beacon",
		Description:   "Declarative HTTP health beacon listener bound locally.",
		DefaultPort:   4060,
		CORSPolicy:    "same-origin",
		AutonomyTier:  AutonomyTier2,
		RequiresVault: true,
	},
	{
		ID:            "webhook-sink-4065",
		Name:          "Webhook Sink",
		Description:   "Declarative HMAC-authenticated webhook receiver.",
		DefaultPort:   4065,
		CORSPolicy:    "same-origin",
		AutonomyTier:  AutonomyTier2,
		RequiresVault: true,
	},
	{
		ID:            "kv-memory-store-6380",
		Name:          "KV Memory Store",
		Description:   "In-memory key-value cache blueprint with local bind default.",
		DefaultPort:   6380,
		CORSPolicy:    "same-origin",
		AutonomyTier:  AutonomyTier2,
		RequiresVault: true,
	},
	{
		ID:            "bp-node-microservice",
		Name:          "Node Microservice",
		Description:   "Declarative single-service microservice template.",
		DefaultPort:   4070,
		CORSPolicy:    "same-origin",
		AutonomyTier:  AutonomyTier2,
		RequiresVault: true,
	},
	{
		ID:            "bp-postgres-redis",
		Name:          "PostgreSQL & Redis Stack",
		Description:   "Stateful database and cache stack requiring TIER_3_SUPERVISED approval.",
		DefaultPort:   5432,
		CORSPolicy:    "same-origin",
		AutonomyTier:  AutonomyTier3,
		RequiresVault: true,
	},
	{
		ID:            "bp-n8n-automation",
		Name:          "n8n Automation",
		Description:   "Workflow automation service requiring TIER_3_SUPERVISED approval.",
		DefaultPort:   5678,
		CORSPolicy:    "same-origin",
		AutonomyTier:  AutonomyTier3,
		RequiresVault: true,
	},
	{
		ID:            "bp-uptime-status",
		Name:          "Uptime Status",
		Description:   "Declarative status dashboard blueprint.",
		DefaultPort:   4080,
		CORSPolicy:    "same-origin",
		AutonomyTier:  AutonomyTier2,
		RequiresVault: true,
	},
}

func lookupBlueprint(id string) (BlueprintCatalogEntry, bool) {
	for _, entry := range blueprintCatalog {
		if entry.ID == id {
			return entry, true
		}
	}
	return BlueprintCatalogEntry{}, false
}

// ListBlueprintCatalog returns a copy of the 7-entry declarative blueprint catalog.
func (s *Service) ListBlueprintCatalog() []BlueprintCatalogEntry {
	out := make([]BlueprintCatalogEntry, len(blueprintCatalog))
	copy(out, blueprintCatalog)
	return out
}

// ListBlueprintDeployments returns secret-free blueprint deployment records.
func (s *Service) ListBlueprintDeployments(ctx context.Context, projectID, nodeID string, limit int) ([]BlueprintDeploymentView, error) {
	pid := strings.TrimSpace(projectID)
	nid := strings.TrimSpace(nodeID)
	if pid != "" {
		if _, err := validateSlugID(pid); err != nil {
			return nil, err
		}
	}
	if nid != "" {
		if _, err := validateSlugID(nid); err != nil {
			return nil, err
		}
	}
	rows, err := s.store.ListBlueprintDeployments(ctx, pid, nid, limit)
	if err != nil {
		return nil, err
	}
	out := make([]BlueprintDeploymentView, 0, len(rows))
	for _, r := range rows {
		out = append(out, blueprintViewFromRecord(r))
	}
	return out, nil
}

func blueprintViewFromRecord(r store.BlueprintDeploymentRecord) BlueprintDeploymentView {
	return BlueprintDeploymentView{
		ID:            r.ID,
		ProjectID:     r.ProjectID,
		NodeID:        r.NodeID,
		BlueprintID:   r.BlueprintID,
		Port:          r.Port,
		BindAddress:   r.BindAddress,
		CORSPolicy:    r.CORSPolicy,
		AutonomyTier:  r.AutonomyTier,
		ApprovalID:    r.ApprovalID,
		CheckpointID:  r.CheckpointID,
		CurrentStatus: r.CurrentStatus,
		StatusReason:  r.StatusReason,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}

func validateBlueprintPort(port int) error {
	if port < 1024 || port > 65535 {
		return ErrInvalidInput
	}
	switch port {
	case 22, 8090, 51820, 8443:
		return ErrInvalidInput
	}
	return nil
}

func blueprintVaultKey(blueprintID, nodeID string) string {
	return "blueprint:" + blueprintID + ":" + nodeID
}

// DeployBlueprint validates inputs, enforces pre-Vault TIER_3_SUPERVISED gates, provisions
// a CSPRNG secret in Vault (never echoed), records an ADR-004 checkpoint, invokes the optional
// UpdateApplier, and commits secret-free metadata with an outbox event and audit entry.
func (s *Service) DeployBlueprint(ctx context.Context, actor string, in BlueprintDeployInput) (BlueprintDeploymentView, error) {
	act := validateActor(actor)
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(in.ProjectID), DefaultProjectID))
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	nid, err := validateSlugID(defaultStr(strings.TrimSpace(in.NodeID), DefaultNodeID))
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	bpID, err := validateSlugID(in.BlueprintID)
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	entry, ok := lookupBlueprint(bpID)
	if !ok {
		return BlueprintDeploymentView{}, ErrNotFound
	}
	port := in.Port
	if port == 0 {
		port = entry.DefaultPort
	}
	if err := validateBlueprintPort(port); err != nil {
		return BlueprintDeploymentView{}, err
	}
	bindAddr := defaultStr(strings.TrimSpace(in.BindAddress), "127.0.0.1")
	if bindAddr != "127.0.0.1" && bindAddr != "::1" && bindAddr != "0.0.0.0" {
		return BlueprintDeploymentView{}, ErrInvalidInput
	}
	cors := defaultStr(strings.TrimSpace(in.CORSPolicy), "same-origin")
	if cors != "same-origin" && cors != "none" {
		return BlueprintDeploymentView{}, ErrInvalidInput
	}

	effectiveTier := entry.AutonomyTier
	if bindAddr == "0.0.0.0" {
		effectiveTier = AutonomyTier3
	}
	assign, aerr := s.store.GetProjectNodeAssignment(ctx, pid, nid)
	if aerr != nil && !errors.Is(aerr, ErrNotFound) {
		return BlueprintDeploymentView{}, aerr
	}
	if aerr == nil && assign.AutonomyTier == AutonomyTier3 {
		effectiveTier = AutonomyTier3
	}

	planSHA := canonicalSHA256(map[string]any{
		"project_id":   pid,
		"node_id":      nid,
		"blueprint_id": bpID,
		"port":         port,
		"bind_address": bindAddr,
		"cors_policy":  cors,
	})

	// Pre-Vault TIER_3_SUPERVISED gate.
	approvalID := strings.TrimSpace(in.ApprovalID)
	if effectiveTier == AutonomyTier3 {
		if err := s.verifyTier3Approval(ctx, pid, "blueprint.deploy", bpID, planSHA, approvalID); err != nil {
			return BlueprintDeploymentView{}, err
		}
	}

	if s.secrets == nil {
		return BlueprintDeploymentView{}, ErrVaultUnavailable
	}
	vKey := blueprintVaultKey(bpID, nid)
	newlyCreatedSecret := false
	existingSecret, gerr := s.secrets.Get(ctx, VaultPurposeProjectSecrets, pid, vKey)
	if gerr != nil && !errors.Is(gerr, ErrNotFound) {
		return BlueprintDeploymentView{}, ErrVaultUnavailable
	}
	if gerr == nil && len(existingSecret) > 0 {
		clear(existingSecret)
	} else {
		token, terr := randomHexToken("syn_"+"bp_", 24)
		if terr != nil {
			return BlueprintDeploymentView{}, terr
		}
		buf := []byte(token)
		serr := s.secrets.Set(ctx, VaultPurposeProjectSecrets, pid, vKey, buf)
		clear(buf)
		if serr != nil {
			return BlueprintDeploymentView{}, ErrVaultUnavailable
		}
		newlyCreatedSecret = true
	}

	depID := derivedID("bpdep", pid, nid, bpID)
	chkID, err := s.requireCheckpoint(ctx, pid, nid, "blueprint-deploy:"+bpID, "Pre-flight checkpoint before deploying "+bpID, []string{"blueprint:" + bpID})
	if err != nil {
		if newlyCreatedSecret {
			_ = s.secrets.Delete(ctx, pid, vKey)
		}
		return BlueprintDeploymentView{}, err
	}

	status := "disabled"
	statusReason := "applier_unavailable"
	appliedLive := false
	spec := BlueprintApplySpec{
		DeploymentID: depID,
		ProjectID:    pid,
		NodeID:       nid,
		BlueprintID:  bpID,
		Port:         port,
		BindAddress:  bindAddr,
		CORSPolicy:   cors,
		CheckpointID: chkID,
	}
	if s.applier != nil {
		if err := s.applier.ApplyBlueprint(ctx, spec); err != nil {
			if newlyCreatedSecret {
				_ = s.secrets.Delete(ctx, pid, vKey)
			}
			s.appendAudit(ctx, act, "stage6.blueprint.deploy", depID, "failed", pid, s.safeAlertSummary(ctx, pid, err.Error(), maxAlertSummaryRunes), map[string]any{
				"blueprint_id":  bpID,
				"node_id":       nid,
				"checkpoint_id": chkID,
			})
			return BlueprintDeploymentView{}, errors.New("stage6: apply blueprint failed")
		}
		appliedLive = true
		status = "deployed"
		statusReason = ""
	}

	now := s.nowRFC3339()
	rec := store.BlueprintDeploymentRecord{
		ID:            depID,
		ProjectID:     pid,
		NodeID:        nid,
		BlueprintID:   bpID,
		Port:          port,
		BindAddress:   bindAddr,
		CORSPolicy:    cors,
		AutonomyTier:  effectiveTier,
		ApprovalID:    approvalID,
		CheckpointID:  chkID,
		CurrentStatus: status,
		StatusReason:  statusReason,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	saved, err := s.store.CommitBlueprintDeploymentTx(ctx, rec, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID:       "default",
			Topic:          TopicBlueprintChanged,
			IdempotencyKey: "bp-deploy-" + depID + "-" + randomIdemSuffix(),
			Payload: map[string]any{
				"deployment_id": depID,
				"project_id":    pid,
				"node_id":       nid,
				"blueprint_id":  bpID,
				"status":        status,
				"checkpoint_id": chkID,
			},
		})
		return perr
	})
	if err != nil {
		if appliedLive {
			s.appendAudit(ctx, act, "stage6.blueprint.deploy", depID, "critical", pid, "Blueprint applied live but DB commit failed; secret preserved", map[string]any{
				"blueprint_id":  bpID,
				"node_id":       nid,
				"checkpoint_id": chkID,
			})
		} else if newlyCreatedSecret {
			_ = s.secrets.Delete(ctx, pid, vKey)
		}
		return BlueprintDeploymentView{}, err
	}
	s.appendAudit(ctx, act, "stage6.blueprint.deploy", saved.ID, status, pid, "Blueprint "+bpID+" "+status, map[string]any{
		"blueprint_id":  bpID,
		"node_id":       nid,
		"port":          port,
		"bind_address":  bindAddr,
		"cors_policy":   cors,
		"autonomy_tier": effectiveTier,
		"checkpoint_id": chkID,
	})
	return blueprintViewFromRecord(saved), nil
}

// UndeployBlueprint removes a blueprint deployment, enforcing applier availability on deployed rows
// and TIER_3_SUPERVISED approval on Tier-3 blueprints or Tier-3 nodes.
func (s *Service) UndeployBlueprint(ctx context.Context, actor, projectID, nodeID, blueprintID, approvalID string) (BlueprintDeploymentView, error) {
	act := validateActor(actor)
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	nid, err := validateSlugID(defaultStr(strings.TrimSpace(nodeID), DefaultNodeID))
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	bpID, err := validateSlugID(blueprintID)
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	existing, err := s.store.GetBlueprintDeploymentByTuple(ctx, pid, nid, bpID)
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	entry, hasCatalog := lookupBlueprint(bpID)
	isTier3 := existing.AutonomyTier == AutonomyTier3 || (hasCatalog && entry.AutonomyTier == AutonomyTier3)
	assign, aerr := s.store.GetProjectNodeAssignment(ctx, pid, nid)
	if aerr != nil && !errors.Is(aerr, ErrNotFound) {
		return BlueprintDeploymentView{}, aerr
	}
	if aerr == nil && assign.AutonomyTier == AutonomyTier3 {
		isTier3 = true
	}
	if isTier3 {
		undepSHA := canonicalSHA256(map[string]any{
			"action":        "blueprint.undeploy",
			"deployment_id": existing.ID,
			"project_id":    pid,
			"node_id":       nid,
			"blueprint_id":  bpID,
		})
		if err := s.verifyTier3Approval(ctx, pid, "blueprint.undeploy", bpID, undepSHA, approvalID); err != nil {
			return BlueprintDeploymentView{}, err
		}
	}
	if existing.CurrentStatus == "deployed" {
		if s.applier == nil {
			return BlueprintDeploymentView{}, ErrApplierUnavailable
		}
		if err := s.applier.UndeployBlueprint(ctx, BlueprintApplySpec{
			DeploymentID: existing.ID,
			ProjectID:    existing.ProjectID,
			NodeID:       existing.NodeID,
			BlueprintID:  existing.BlueprintID,
			Port:         existing.Port,
			BindAddress:  existing.BindAddress,
			CORSPolicy:   existing.CORSPolicy,
			CheckpointID: existing.CheckpointID,
		}); err != nil {
			return BlueprintDeploymentView{}, errors.New("stage6: undeploy blueprint failed")
		}
	}
	existing.CurrentStatus = "undeployed"
	existing.StatusReason = ""
	existing.ApprovalID = strings.TrimSpace(approvalID)
	existing.UpdatedAt = s.nowRFC3339()
	saved, err := s.store.CommitBlueprintDeploymentTx(ctx, existing, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID:       "default",
			Topic:          TopicBlueprintChanged,
			IdempotencyKey: "bp-undeploy-" + existing.ID + "-" + randomIdemSuffix(),
			Payload: map[string]any{
				"deployment_id": existing.ID,
				"project_id":    pid,
				"node_id":       nid,
				"blueprint_id":  bpID,
				"status":        "undeployed",
			},
		})
		return perr
	})
	if err != nil {
		return BlueprintDeploymentView{}, err
	}
	if s.secrets != nil {
		if derr := s.secrets.Delete(ctx, pid, blueprintVaultKey(bpID, nid)); derr != nil && !errors.Is(derr, ErrNotFound) {
			s.appendAudit(ctx, act, "stage6.blueprint.secret_cleanup", saved.ID, "warning", pid, "Blueprint undeployed but Vault secret cleanup failed", map[string]any{
				"blueprint_id": bpID,
				"node_id":      nid,
			})
		}
	}
	s.appendAudit(ctx, act, "stage6.blueprint.undeploy", saved.ID, "undeployed", pid, "Blueprint "+bpID+" undeployed", map[string]any{
		"blueprint_id": bpID,
		"node_id":      nid,
	})
	return blueprintViewFromRecord(saved), nil
}
