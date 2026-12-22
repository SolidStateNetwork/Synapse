package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
)

// External request DTOs intentionally omit actor and stack_id so DisallowUnknownFields
// rejects spoofed identity or target fields with HTTP 400.
type stackDeployPayload struct {
	Compose      string `json:"compose"`
	AutonomyTier string `json:"autonomy_tier,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

type stackTierApprovalPayload struct {
	AutonomyTier string `json:"autonomy_tier,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

type stackRollbackPayload struct {
	RevisionID   string `json:"revision_id"`
	AutonomyTier string `json:"autonomy_tier,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

type stackSecretSetPayload struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (s *Server) serveStacksSetSecret(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	var body stackSecretSetPayload
	if r.Body == nil || stackssvc.DecodeJSON(r.Body, &body) != nil {
		writeStacksError(w, stackssvc.ErrInvalidInput)
		return
	}
	valBytes := []byte(body.Value)
	defer clear(valBytes)

	if err := svc.SetStackSecret(r.Context(), actor, id, body.Key, valBytes); err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"stack_id":   id,
		"secret_key": body.Key,
	})
}

func (s *Server) serveStacksDeleteSecret(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id, key string,
) {
	if err := decodeOptionalEmptyStacksJSON(r); err != nil {
		writeStacksError(w, err)
		return
	}
	if err := svc.DeleteStackSecret(r.Context(), actor, id, key); err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"mode":        "shadow",
		"stack_id":    id,
		"deleted_key": key,
	})
}

func (s *Server) serveStacksDeploy(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	var body stackDeployPayload
	if r.Body == nil || stackssvc.DecodeJSON(r.Body, &body) != nil {
		writeStacksError(w, stackssvc.ErrInvalidInput)
		return
	}
	res, err := svc.DeployStack(r.Context(), stackssvc.DeployStackInput{
		StackID:      id,
		Actor:        actor,
		AutonomyTier: body.AutonomyTier,
		ApprovalID:   body.ApprovalID,
		Compose:      body.Compose,
	})
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"stack":      res.Definition,
		"revision":   res.Revision,
		"deployment": res.Deployment,
	})
}

func (s *Server) serveStacksRedeploy(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	var body stackTierApprovalPayload
	if err := decodeOptionalStrictStacksJSON(r, &body); err != nil {
		writeStacksError(w, err)
		return
	}
	res, err := svc.RedeployStack(r.Context(), id, actor, body.AutonomyTier, body.ApprovalID)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"stack":      res.Definition,
		"deployment": res.Deployment,
	})
}

func (s *Server) serveStacksRollback(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	var body stackRollbackPayload
	if r.Body == nil || stackssvc.DecodeJSON(r.Body, &body) != nil {
		writeStacksError(w, stackssvc.ErrInvalidInput)
		return
	}
	res, err := svc.RollbackStack(r.Context(), id, body.RevisionID, actor, body.AutonomyTier, body.ApprovalID)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"stack":      res.Definition,
		"deployment": res.Deployment,
	})
}

func (s *Server) serveStacksRemove(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	var body stackTierApprovalPayload
	if err := decodeOptionalStrictStacksJSON(r, &body); err != nil {
		writeStacksError(w, err)
		return
	}
	res, err := svc.RemoveStack(r.Context(), id, actor, body.AutonomyTier, body.ApprovalID)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"stack":      res.Definition,
		"deployment": res.Deployment,
	})
}

func (s *Server) serveStacksRefreshStatus(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	id string,
) {
	if err := decodeOptionalEmptyStacksJSON(r); err != nil {
		writeStacksError(w, err)
		return
	}
	eval, err := svc.RefreshStackStatus(r.Context(), id)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	if eval.DegradedReasons == nil {
		eval.DegradedReasons = []string{}
	}
	if eval.Services == nil {
		eval.Services = []stackssvc.ServiceStatusEvaluation{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"evaluation": eval,
		"status":     eval.Status,
		"reason":     eval.Reason,
		"degraded":   eval.Degraded,
	})
}

func (s *Server) serveStacksWebhookRotate(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	if err := decodeOptionalEmptyStacksJSON(r); err != nil {
		writeStacksError(w, err)
		return
	}
	tok, err := svc.RotateWebhookTokenBy(r.Context(), actor, id)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	prefix := tok
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"mode":            "shadow",
		"stack_id":        id,
		"plaintext_token": tok,
		"prefix":          prefix,
	})
}

func (s *Server) serveStacksWebhookDisable(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	if err := decodeOptionalEmptyStacksJSON(r); err != nil {
		writeStacksError(w, err)
		return
	}
	if err := svc.DisableWebhookBy(r.Context(), actor, id); err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"mode":            "shadow",
		"stack_id":        id,
		"webhook_enabled": false,
	})
}

func (s *Server) handleStacksWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// Reject any URL query string so webhook tokens never land in access logs.
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "webhook query parameters are not permitted")
		return
	}
	tok, ok := extractStacksWebhookToken(r)
	if !ok {
		writeStacksError(w, stackssvc.ErrWebhookUnauthorized)
		return
	}
	if s.deps.Stacks == nil {
		if !isSyntacticallyValidWebhookToken(tok) {
			writeStacksError(w, stackssvc.ErrWebhookUnauthorized)
			return
		}
		writeStacksError(w, stackssvc.ErrModuleUnavailable)
		return
	}
	res, err := s.deps.Stacks.TriggerWebhookRedeploy(r.Context(), tok)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"stack":      res.Definition,
		"deployment": res.Deployment,
	})
}

func extractStacksWebhookToken(r *http.Request) (string, bool) {
	authVals := r.Header.Values("Authorization")
	hdrVals := r.Header.Values(webhookTokenHeader)
	if len(authVals) > 1 || len(hdrVals) > 1 {
		return "", false
	}

	var bearerTok, customTok string
	if len(authVals) == 1 {
		raw := authVals[0]
		if hasStacksControl(raw) {
			return "", false
		}
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) < 7 || !strings.EqualFold(trimmed[:7], "Bearer ") {
			return "", false
		}
		bearerTok = strings.TrimSpace(trimmed[7:])
		if bearerTok == "" {
			return "", false
		}
	}
	if len(hdrVals) == 1 {
		raw := hdrVals[0]
		if hasStacksControl(raw) {
			return "", false
		}
		customTok = strings.TrimSpace(raw)
		if customTok == "" {
			return "", false
		}
	}
	if bearerTok == "" && customTok == "" {
		return "", false
	}
	if bearerTok != "" && customTok != "" && bearerTok != customTok {
		return "", false
	}
	if bearerTok != "" {
		return bearerTok, true
	}
	return customTok, true
}

func isSyntacticallyValidWebhookToken(tok string) bool {
	if !strings.HasPrefix(tok, stackssvc.WebhookTokenPrefix) {
		return false
	}
	body := strings.TrimPrefix(tok, stackssvc.WebhookTokenPrefix)
	if len(body) != webhookHexBodyLen {
		return false
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Server) serveStacksImportLegacy(w http.ResponseWriter, r *http.Request, svc *stackssvc.Service) {
	var body struct {
		ProjectID string `json:"project_id"`
	}
	if r.Body == nil || stackssvc.DecodeJSON(r.Body, &body) != nil {
		writeStacksError(w, stackssvc.ErrInvalidInput)
		return
	}
	projID, err := parseOptionalStacksSlug(body.ProjectID)
	if err != nil || projID == "" {
		writeStacksError(w, stackssvc.ErrInvalidInput)
		return
	}
	dataDir := strings.TrimSpace(s.deps.DataDir)
	if dataDir == "" {
		dataDir = strings.TrimSpace(s.deps.Store.DataDir())
	}
	legacyPath := filepath.Join(dataDir, "projects", projID, "GitStacks.json")
	res, err := svc.ImportLegacyGitStacks(r.Context(), projID, legacyPath)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"project_id": projID,
		"imported":   res.Imported,
		"skipped":    res.Skipped,
	})
}

func writeStacksError(w http.ResponseWriter, err error) {
	code, msg := http.StatusBadGateway, "stack runtime operation failed"
	switch {
	case errors.Is(err, stackssvc.ErrWebhookUnauthorized):
		code, msg = http.StatusUnauthorized, "unauthorized webhook token"
	case errors.Is(err, stackssvc.ErrInvalidInput), errors.Is(err, stackssvc.ErrPathViolation):
		code, msg = http.StatusBadRequest, "invalid stack request input"
	case errors.Is(err, stackssvc.ErrNotFound), errors.Is(err, os.ErrNotExist):
		code, msg = http.StatusNotFound, "stack resource not found"
	case errors.Is(err, stackssvc.ErrApprovalRequired):
		code, msg = http.StatusConflict, "approval required for TIER_3_SUPERVISED stack operation"
	case errors.Is(err, stackssvc.ErrConflict):
		code, msg = http.StatusConflict, "stack resource conflict"
	case errors.Is(err, stackssvc.ErrCapacity):
		code, msg = http.StatusConflict, "stack resource limit reached"
	case errors.Is(err, stackssvc.ErrValidationFailed):
		code, msg = http.StatusUnprocessableEntity, "compose specification validation failed"
	case errors.Is(err, stackssvc.ErrMissingEnvVar):
		code, msg = http.StatusUnprocessableEntity, "missing required stack environment variable"
	case errors.Is(err, stackssvc.ErrModuleUnavailable):
		code, msg = http.StatusServiceUnavailable, "stacks module unavailable"
	case errors.Is(err, stackssvc.ErrDockerUnavailable):
		code, msg = http.StatusServiceUnavailable, "docker engine unavailable"
	case errors.Is(err, stackssvc.ErrCheckpointFailed):
		code, msg = http.StatusServiceUnavailable, "pre-flight checkpoint unavailable"
	case errors.Is(err, stackssvc.ErrSecretsUnavailable):
		code, msg = http.StatusServiceUnavailable, "stack secret store unavailable"
	}
	writeError(w, code, msg)
}
