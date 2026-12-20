package api

import (
	"net/http"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
)

const panicWebSource = "webui"

// Request payloads intentionally omit actor and source so DisallowUnknownFields rejects
// spoofed identity fields with HTTP 400.
type panicTOTPEnrollPayload struct {
	NodeID      string `json:"node_id,omitempty"`
	CurrentCode string `json:"current_code,omitempty"`
}

type panicTOTPActivatePayload struct {
	NodeID string `json:"node_id,omitempty"`
	Code   string `json:"code"`
}

type panicTransitionPayload struct {
	ProjectID         string `json:"project_id,omitempty"`
	NodeID            string `json:"node_id,omitempty"`
	TargetLevel       string `json:"target_level"`
	Reason            string `json:"reason"`
	TOTPCode          string `json:"totp_code"`
	SSHPort           int    `json:"ssh_port,omitempty"`
	WireGuardPort     int    `json:"wireguard_port,omitempty"`
	CoreTunnelPort    int    `json:"core_tunnel_port,omitempty"`
	CandidateAppPorts []int  `json:"candidate_app_ports,omitempty"`
	ExtraShieldPorts  []int  `json:"extra_shield_ports,omitempty"`
}

type panicBundleExportPayload struct {
	NodeID   string `json:"node_id,omitempty"`
	TTLHours *int   `json:"ttl_hours,omitempty"`
}

type panicDrillRunPayload struct {
	NodeID string `json:"node_id,omitempty"`
}

func (s *Server) servePanicTOTPEnroll(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service, actor string) {
	var body panicTOTPEnrollPayload
	if err := decodeOptionalStrictPanicJSON(r, &body); err != nil {
		writePanicError(w, panicsvc.ErrInvalidInput)
		return
	}
	enrollment, err := svc.EnrollTOTP(r.Context(), actor, panicWebSource, body.NodeID, body.CurrentCode)
	if err != nil {
		writePanicError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":         true,
		"mode":       "shadow",
		"enrollment": enrollment,
	})
}

func (s *Server) servePanicTOTPActivate(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service, actor string) {
	var body panicTOTPActivatePayload
	if err := decodeStrictJSON(r, &body); err != nil {
		writePanicError(w, panicsvc.ErrInvalidInput)
		return
	}
	state, err := svc.ActivateTOTP(r.Context(), actor, panicWebSource, body.NodeID, body.Code)
	if err != nil {
		writePanicError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"mode":  "shadow",
		"state": state,
	})
}

func (s *Server) servePanicTransition(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service, actor string) {
	var body panicTransitionPayload
	if err := decodeStrictJSON(r, &body); err != nil {
		writePanicError(w, panicsvc.ErrInvalidInput)
		return
	}
	state, err := svc.TransitionLevel(r.Context(), panicsvc.TransitionInput{
		ProjectID:         body.ProjectID,
		NodeID:            body.NodeID,
		TargetLevel:       body.TargetLevel,
		Reason:            body.Reason,
		Actor:             actor,
		Source:            panicWebSource,
		TOTPCode:          body.TOTPCode,
		SSHPort:           body.SSHPort,
		WireGuardPort:     body.WireGuardPort,
		CoreTunnelPort:    body.CoreTunnelPort,
		CandidateAppPorts: body.CandidateAppPorts,
		ExtraShieldPorts:  body.ExtraShieldPorts,
	})
	if err != nil {
		writePanicError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"mode":  "shadow",
		"state": state,
	})
}

func (s *Server) servePanicBundleExport(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service, actor string) {
	var body panicBundleExportPayload
	if err := decodeOptionalStrictPanicJSON(r, &body); err != nil {
		writePanicError(w, panicsvc.ErrInvalidInput)
		return
	}
	var ttl time.Duration
	if body.TTLHours != nil {
		if *body.TTLHours < 1 || *body.TTLHours > 90*24 {
			writePanicError(w, panicsvc.ErrInvalidInput)
			return
		}
		ttl = time.Duration(*body.TTLHours) * time.Hour
	}
	bundle, err := svc.ExportBreakGlassBundle(r.Context(), actor, panicWebSource, body.NodeID, ttl)
	if err != nil {
		writePanicError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":     true,
		"mode":   "shadow",
		"bundle": bundle,
	})
}

func (s *Server) servePanicDrillRun(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service, actor string) {
	var body panicDrillRunPayload
	if err := decodeOptionalStrictPanicJSON(r, &body); err != nil {
		writePanicError(w, panicsvc.ErrInvalidInput)
		return
	}
	drill, err := svc.RunBreakGlassDrill(r.Context(), actor, panicWebSource, body.NodeID)
	if err != nil {
		writePanicError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":    true,
		"mode":  "shadow",
		"drill": drill,
	})
}
