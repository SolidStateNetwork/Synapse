package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
)

const (
	deployMutationTimeout     = 60 * time.Second // INFO-02 bounded per-request timeout
	deploySocketDeadlineGrace = 5 * time.Second
)

func (s *Server) beginDeployMutation(
	parent context.Context,
	w http.ResponseWriter,
) (context.Context, context.CancelFunc) {
	timeout := deployMutationTimeout
	if s != nil && s.deployMutationTimeoutOverride > 0 {
		timeout = s.deployMutationTimeoutOverride
	}
	rc := http.NewResponseController(w)
	dl := time.Now().Add(timeout + deploySocketDeadlineGrace)
	_ = rc.SetReadDeadline(dl)
	_ = rc.SetWriteDeadline(dl)
	return context.WithTimeout(parent, timeout)
}

// External DTOs omit actor, pipeline_id, and signing_key_b64 so DisallowUnknownFields
// rejects spoofed identity, target, or key fields with HTTP 400.
type deployRolloutPayload struct {
	AutonomyTier      string                      `json:"autonomy_tier,omitempty"`
	ApprovalID        string                      `json:"approval_id,omitempty"`
	ArtifactRef       string                      `json:"artifact_ref"`
	ArtifactSHA256    string                      `json:"artifact_sha256"`
	AllowSameDigest   bool                        `json:"allow_same_digest,omitempty"`
	Summary           string                      `json:"summary,omitempty"`
	DesiredTopology   *deploysvc.TopologyBundle   `json:"desired_topology,omitempty"`
	CurrentServices   []deploysvc.TopologyService `json:"current_services,omitempty"`
	CurrentCartridges []string                    `json:"current_cartridges,omitempty"`
	CurrentRoutes     []deploysvc.TopologyRoute   `json:"current_routes,omitempty"`
}

type deployRollbackPayload struct {
	TargetReleaseID string `json:"target_release_id,omitempty"`
	AutonomyTier    string `json:"autonomy_tier,omitempty"`
	ApprovalID      string `json:"approval_id,omitempty"`
	Reason          string `json:"reason,omitempty"`
	VerifyCanary    bool   `json:"verify_canary,omitempty"`
}

type deployTopologySignPayload struct {
	ProjectID string                   `json:"project_id"`
	Bundle    deploysvc.TopologyBundle `json:"bundle"`
}

type deployTopologyVerifyDriftPayload struct {
	ProjectID         string                      `json:"project_id"`
	DesiredBundle     deploysvc.TopologyBundle    `json:"desired_bundle"`
	CurrentServices   []deploysvc.TopologyService `json:"current_services,omitempty"`
	CurrentCartridges []string                    `json:"current_cartridges,omitempty"`
	CurrentRoutes     []deploysvc.TopologyRoute   `json:"current_routes,omitempty"`
}

func (s *Server) serveDeployRollout(
	w http.ResponseWriter,
	r *http.Request,
	svc *deploysvc.Service,
	actor, id string,
) {
	var body deployRolloutPayload
	if r.Body == nil || deploysvc.DecodeJSON(r.Body, &body) != nil {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginDeployMutation(r.Context(), w)
	defer cancel()

	res, err := svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:        id,
		Actor:             actor,
		AutonomyTier:      body.AutonomyTier,
		ApprovalID:        body.ApprovalID,
		ArtifactRef:       body.ArtifactRef,
		ArtifactSHA256:    body.ArtifactSHA256,
		AllowSameDigest:   body.AllowSameDigest,
		Summary:           body.Summary,
		DesiredTopology:   body.DesiredTopology,
		CurrentServices:   body.CurrentServices,
		CurrentCartridges: body.CurrentCartridges,
		CurrentRoutes:     body.CurrentRoutes,
	})
	if err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"mode":         "shadow",
		"pipeline":     normalizeDeployPipeline(res.Pipeline),
		"release":      res.Release,
		"canary_check": res.CanaryCheck,
		"rollback":     res.Rollback,
	})
}

func (s *Server) serveDeployRollback(
	w http.ResponseWriter,
	r *http.Request,
	svc *deploysvc.Service,
	actor, id string,
) {
	var body deployRollbackPayload
	if err := decodeOptionalStrictDeployJSON(r, &body); err != nil {
		writeDeployError(w, err)
		return
	}
	ctx, cancel := s.beginDeployMutation(r.Context(), w)
	defer cancel()

	res, err := svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{
		PipelineID:      id,
		TargetReleaseID: body.TargetReleaseID,
		Actor:           actor,
		AutonomyTier:    body.AutonomyTier,
		ApprovalID:      body.ApprovalID,
		Reason:          body.Reason,
		VerifyCanary:    body.VerifyCanary,
	})
	if err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"mode":         "shadow",
		"pipeline":     normalizeDeployPipeline(res.Pipeline),
		"release":      res.Release,
		"canary_check": res.CanaryCheck,
		"rollback":     res.Rollback,
	})
}

func (s *Server) serveDeployTopologySign(
	w http.ResponseWriter,
	r *http.Request,
	svc *deploysvc.Service,
) {
	var body deployTopologySignPayload
	if r.Body == nil || deploysvc.DecodeJSON(r.Body, &body) != nil {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	projID, err := parseOptionalDeploySlug(body.ProjectID)
	if err != nil || projID == "" {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginDeployMutation(r.Context(), w)
	defer cancel()

	signed, err := svc.SignTopologyBundle(ctx, projID, body.Bundle)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	signed = normalizeDeployTopologyBundle(signed)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"mode":   "shadow",
		"bundle": signed,
	})
}

func (s *Server) serveDeployTopologyVerifyDrift(
	w http.ResponseWriter,
	r *http.Request,
	svc *deploysvc.Service,
) {
	var body deployTopologyVerifyDriftPayload
	if r.Body == nil || deploysvc.DecodeJSON(r.Body, &body) != nil {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	projID, err := parseOptionalDeploySlug(body.ProjectID)
	if err != nil || projID == "" {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginDeployMutation(r.Context(), w)
	defer cancel()

	drift, err := svc.VerifyTopologyDrift(ctx, projID, deploysvc.VerifyTopologyDriftInput{
		DesiredBundle:     body.DesiredBundle,
		CurrentServices:   body.CurrentServices,
		CurrentCartridges: body.CurrentCartridges,
		CurrentRoutes:     body.CurrentRoutes,
	})
	if err != nil {
		writeDeployError(w, err)
		return
	}
	drift = normalizeDeployDriftResponse(drift)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"mode":                 "shadow",
		"signature_valid":      drift.SignatureValid,
		"signer_fingerprint":   drift.SignerFingerprint,
		"drift_detected":       drift.DriftDetected,
		"services_to_add":      drift.ServicesToAdd,
		"services_to_update":   drift.ServicesToUpdate,
		"services_to_remove":   drift.ServicesToRemove,
		"services_unchanged":   drift.ServicesUnchanged,
		"cartridges_to_add":    drift.CartridgesToAdd,
		"cartridges_to_remove": drift.CartridgesToRemove,
		"routes_to_add":        drift.RoutesToAdd,
		"routes_to_update":     drift.RoutesToUpdate,
		"routes_to_remove":     drift.RoutesToRemove,
		"total_changes":        drift.TotalChanges,
		"verification":         drift,
	})
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func normalizeDeployTopologyBundle(b deploysvc.TopologyBundle) deploysvc.TopologyBundle {
	if b.Services == nil {
		b.Services = []deploysvc.TopologyService{}
	}
	b.ActiveCartridges = nonNilStrings(b.ActiveCartridges)
	if b.Routes == nil {
		b.Routes = []deploysvc.TopologyRoute{}
	}
	return b
}

func normalizeDeployDriftResponse(d deploysvc.VerifyTopologyDriftResponse) deploysvc.VerifyTopologyDriftResponse {
	d.ServicesToAdd = nonNilStrings(d.ServicesToAdd)
	d.ServicesToUpdate = nonNilStrings(d.ServicesToUpdate)
	d.ServicesToRemove = nonNilStrings(d.ServicesToRemove)
	d.ServicesUnchanged = nonNilStrings(d.ServicesUnchanged)
	d.CartridgesToAdd = nonNilStrings(d.CartridgesToAdd)
	d.CartridgesToRemove = nonNilStrings(d.CartridgesToRemove)
	d.RoutesToAdd = nonNilStrings(d.RoutesToAdd)
	d.RoutesToUpdate = nonNilStrings(d.RoutesToUpdate)
	d.RoutesToRemove = nonNilStrings(d.RoutesToRemove)
	return d
}

func writeDeployError(w http.ResponseWriter, err error) {
	code, msg := http.StatusBadGateway, "deploy target operation failed"
	switch {
	case errors.Is(err, deploysvc.ErrInvalidInput):
		code, msg = http.StatusBadRequest, "invalid deploy request input"
	case errors.Is(err, deploysvc.ErrNotFound):
		code, msg = http.StatusNotFound, "deploy resource not found"
	case errors.Is(err, deploysvc.ErrApprovalRequired):
		code, msg = http.StatusConflict, "approval required for TIER_3_SUPERVISED deploy operation"
	case errors.Is(err, deploysvc.ErrConflict):
		code, msg = http.StatusConflict, "deploy resource conflict"
	case errors.Is(err, deploysvc.ErrCapacity):
		code, msg = http.StatusConflict, "deploy resource limit reached"
	case errors.Is(err, deploysvc.ErrNoRollbackBaseline):
		code, msg = http.StatusConflict, "no rollback baseline available"
	case errors.Is(err, deploysvc.ErrValidationFailed):
		code, msg = http.StatusUnprocessableEntity, "deploy rollout validation failed"
	case errors.Is(err, deploysvc.ErrTopologySignatureInvalid):
		code, msg = http.StatusUnprocessableEntity, "invalid topology bundle signature"
	case errors.Is(err, deploysvc.ErrModuleUnavailable):
		code, msg = http.StatusServiceUnavailable, "deploy module unavailable"
	case errors.Is(err, deploysvc.ErrTargetsUnavailable):
		code, msg = http.StatusServiceUnavailable, "deploy target nodes unavailable"
	case errors.Is(err, deploysvc.ErrCheckpointFailed):
		code, msg = http.StatusServiceUnavailable, "pre-flight checkpoint unavailable"
	case errors.Is(err, deploysvc.ErrSubkeyUnavailable):
		code, msg = http.StatusServiceUnavailable, "deploy signing key unavailable"
	case errors.Is(err, deploysvc.ErrRollbackFailed):
		code, msg = http.StatusBadGateway, "deploy target rollback failed"
	}
	writeError(w, code, msg)
}
