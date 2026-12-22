package stackssvc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const webhookRandomBytes = 24 // 48 lowercase hex chars

func hashWebhookToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func isLowerHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// RefreshStackStatus evaluates stack health via modules/stacks POST /v1/evaluate-status.
// When Docker is unavailable, it records status="disabled" / "docker_engine_unavailable"
// without emitting stacks.degraded (ADR-010, N7). When Docker is available, stacks.degraded
// is emitted strictly on transitions into "degraded".
func (s *Service) RefreshStackStatus(ctx context.Context, stackID string) (EvaluateStatusResponse, error) {
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return EvaluateStatusResponse{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return EvaluateStatusResponse{}, ErrModuleUnavailable
	}
	def, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return EvaluateStatusResponse{}, err
	}

	dockerAvail := !isNilInterface(s.runtime) && s.runtime.DockerAvailable(ctx, def.NodeID)
	req := EvaluateStatusRequest{
		StackID:         cleanID,
		DockerAvailable: dockerAvail,
	}
	if dockerAvail {
		if def.ActiveRevisionID != "" {
			if rev, rerr := s.store.GetStackRevision(ctx, cleanID, def.ActiveRevisionID); rerr == nil {
				req.Compose = rev.ComposeText
			}
		}
		containers, cerr := s.runtime.InspectContainers(ctx, def.NodeID, cleanID)
		if cerr != nil {
			return EvaluateStatusResponse{}, errors.New("stacks: container inspection failed")
		}
		req.Containers = containers
	}

	var evalResp EvaluateStatusResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointEvaluateStatus, req, &evalResp, s.callTimeout); err != nil {
		return EvaluateStatusResponse{}, ErrModuleUnavailable
	}

	prevStatus := def.CurrentStatus
	nowStr := stamp(s.clock())
	if err := s.store.UpdateStackStatus(ctx, cleanID, evalResp.Status, evalResp.Reason, nowStr); err != nil {
		return EvaluateStatusResponse{}, err
	}

	if dockerAvail && evalResp.Status == "degraded" && prevStatus != "degraded" {
		s.publishEvent(ctx, TopicStackDegraded, "stacks:"+cleanID+":degraded:"+nowStr, map[string]any{
			"stack_id":         cleanID,
			"project_id":       def.ProjectID,
			"node_id":          def.NodeID,
			"previous_status":  prevStatus,
			"degraded_reasons": evalResp.DegradedReasons,
		})
	}
	return evalResp, nil
}

// RotateWebhookToken generates a one-time CSPRNG syn_whk_<48-hex> token, persists only
// its lowercase SHA-256 hex digest and short display prefix, and enables webhooks.
func (s *Service) RotateWebhookToken(ctx context.Context, stackID string) (string, error) {
	return s.RotateWebhookTokenBy(ctx, "system", stackID)
}

// RotateWebhookTokenBy rotates a stack's webhook token while attributing the audit entry to actor.
func (s *Service) RotateWebhookTokenBy(ctx context.Context, actor, stackID string) (string, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return "", err
	}
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return "", err
	}
	def, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return "", err
	}
	rawBytes := make([]byte, webhookRandomBytes)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", err
	}
	plaintext := WebhookTokenPrefix + hex.EncodeToString(rawBytes)
	clear(rawBytes)

	def.WebhookEnabled = true
	def.WebhookKeyHashSHA256 = hashWebhookToken(plaintext)
	def.WebhookKeyPrefix = plaintext[:12]
	def.UpdatedAt = stamp(s.clock())
	if err := s.store.UpdateStackDefinition(ctx, def); err != nil {
		return "", err
	}
	s.auditAction(ctx, cleanActor, "stacks.webhook.rotated", cleanID, "ok", "Stack webhook token rotated", map[string]any{
		"stack_id": cleanID, "prefix": def.WebhookKeyPrefix,
	})
	return plaintext, nil
}

// DisableWebhook clears stored webhook hash/prefix metadata and disables webhook triggers.
func (s *Service) DisableWebhook(ctx context.Context, stackID string) error {
	return s.DisableWebhookBy(ctx, "system", stackID)
}

// DisableWebhookBy disables a stack's webhook while attributing the audit entry to actor.
func (s *Service) DisableWebhookBy(ctx context.Context, actor, stackID string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return err
	}
	def, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return err
	}
	def.WebhookEnabled = false
	def.WebhookKeyHashSHA256 = ""
	def.WebhookKeyPrefix = ""
	def.UpdatedAt = stamp(s.clock())
	if err := s.store.UpdateStackDefinition(ctx, def); err != nil {
		return err
	}
	s.auditAction(ctx, cleanActor, "stacks.webhook.disabled", cleanID, "ok", "Stack webhook disabled", map[string]any{
		"stack_id": cleanID,
	})
	return nil
}

// TriggerWebhookRedeploy verifies rawToken via constant-time SHA-256 comparison and runs
// an audited webhook_redeploy against the matching enabled stack.
func (s *Service) TriggerWebhookRedeploy(ctx context.Context, rawToken string) (store.CommitStackDeploymentResult, error) {
	trimmed := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(trimmed, WebhookTokenPrefix) {
		return store.CommitStackDeploymentResult{}, ErrWebhookUnauthorized
	}
	body := strings.TrimPrefix(trimmed, WebhookTokenPrefix)
	if len(body) != webhookRandomBytes*2 || !isLowerHexString(body) {
		return store.CommitStackDeploymentResult{}, ErrWebhookUnauthorized
	}
	candHash := hashWebhookToken(trimmed)
	def, err := s.store.LookupStackByWebhookHash(ctx, candHash)
	if errors.Is(err, store.ErrNotFound) {
		return store.CommitStackDeploymentResult{}, ErrWebhookUnauthorized
	}
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	if subtle.ConstantTimeCompare([]byte(def.WebhookKeyHashSHA256), []byte(candHash)) != 1 {
		return store.CommitStackDeploymentResult{}, ErrWebhookUnauthorized
	}
	return s.redeployWithAction(ctx, def.ID, "webhook:"+def.ID, AutonomyTier2WorkspaceJail, "", "webhook_redeploy")
}
