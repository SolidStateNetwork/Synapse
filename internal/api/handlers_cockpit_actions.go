package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) dispatchCockpitServices(w http.ResponseWriter, r *http.Request, sub string) {
	if sub == "services" {
		switch r.Method {
		case http.MethodGet:
			s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
				s.serveCockpitListServices(rw, req)
			})
		case http.MethodPost:
			s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.serveCockpitCreateService(rw, req, sess)
			})
		default:
			s.requireMethodNotAllowed(w, r, "GET, POST")
		}
		return
	}
	rest := strings.TrimPrefix(sub, "services/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] != "" {
		if r.Method != http.MethodDelete {
			s.requireMethodNotAllowed(w, r, http.MethodDelete)
			return
		}
		id := parts[0]
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveCockpitDeleteService(rw, req, sess, id)
		})
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "action" {
		if r.Method != http.MethodPost {
			s.requireMethodNotAllowed(w, r, http.MethodPost)
			return
		}
		id := parts[0]
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveCockpitServiceAction(rw, req, sess, id)
		})
		return
	}
	s.notFoundAfterAuth(w, r)
}

func (s *Server) dispatchCockpitUpgrades(w http.ResponseWriter, r *http.Request, sub string) {
	if sub == "upgrades" {
		switch r.Method {
		case http.MethodGet:
			s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
				s.serveCockpitListUpgrades(rw, req)
			})
		case http.MethodPost:
			s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.serveCockpitCreateUpgrade(rw, req, sess)
			})
		default:
			s.requireMethodNotAllowed(w, r, "GET, POST")
		}
		return
	}
	rest := strings.TrimPrefix(sub, "upgrades/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] != "" {
		if r.Method != http.MethodDelete {
			s.requireMethodNotAllowed(w, r, http.MethodDelete)
			return
		}
		id := parts[0]
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveCockpitDeleteUpgrade(rw, req, sess, id)
		})
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "apply" {
		if r.Method != http.MethodPost {
			s.requireMethodNotAllowed(w, r, http.MethodPost)
			return
		}
		id := parts[0]
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveCockpitApplyUpgrade(rw, req, sess, id)
		})
		return
	}
	s.notFoundAfterAuth(w, r)
}

func (s *Server) dispatchCockpitGateways(w http.ResponseWriter, r *http.Request, sub string) {
	if sub == "gateways" {
		switch r.Method {
		case http.MethodGet:
			s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
				s.serveCockpitListGateways(rw, req)
			})
		case http.MethodPost:
			s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.serveCockpitCreateGateway(rw, req, sess)
			})
		default:
			s.requireMethodNotAllowed(w, r, "GET, POST")
		}
		return
	}
	rest := strings.TrimPrefix(sub, "gateways/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] != "" {
		id := parts[0]
		switch r.Method {
		case http.MethodPatch:
			s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.serveCockpitPatchGateway(rw, req, sess, id)
			})
		case http.MethodDelete:
			s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.serveCockpitDeleteGateway(rw, req, sess, id)
			})
		default:
			s.requireMethodNotAllowed(w, r, "PATCH, DELETE")
		}
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "probe" {
		if r.Method != http.MethodPost {
			s.requireMethodNotAllowed(w, r, http.MethodPost)
			return
		}
		id := parts[0]
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveCockpitProbeGateway(rw, req, sess, id)
		})
		return
	}
	s.notFoundAfterAuth(w, r)
}

func (s *Server) serveCockpitListServices(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	q, err := parseStrictCockpitQuery(r, "project_id", "node_id", "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	limit, err := parseCockpitLimit(q.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	services, err := svc.ListServiceUnits(r.Context(), q.Get("project_id"), q.Get("node_id"), limit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	if services == nil {
		services = []store.CockpitServiceUnit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "services": services})
}

func (s *Server) serveCockpitCreateService(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body cockpitsvc.RegisterServiceUnitInput
	if err := decodeCockpitJSON(r, &body, false); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	unit, err := svc.RegisterServiceUnit(ctx, cockpitActor(sess), body)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "service": unit})
}

func (s *Server) serveCockpitDeleteService(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	if err := svc.DeleteServiceUnit(ctx, cockpitActor(sess), id); err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
}

type cockpitServiceActionPayload struct {
	Action     string `json:"action"`
	ApprovalID string `json:"approval_id,omitempty"`
}

func (s *Server) serveCockpitServiceAction(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body cockpitServiceActionPayload
	if err := decodeCockpitJSON(r, &body, false); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	outcome, err := svc.ExecuteServiceAction(ctx, cockpitActor(sess), cockpitsvc.ServiceActionInput{
		UnitID:     id,
		Action:     body.Action,
		ApprovalID: body.ApprovalID,
	})
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": outcome})
}

func (s *Server) serveCockpitListUpgrades(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	q, err := parseStrictCockpitQuery(r, "project_id", "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	limit, err := parseCockpitLimit(q.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	upgrades, err := svc.ListUpgradePlans(r.Context(), q.Get("project_id"), limit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	if upgrades == nil {
		upgrades = []store.CockpitUpgradePlan{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "upgrades": upgrades})
}

func (s *Server) serveCockpitCreateUpgrade(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body cockpitsvc.CreateUpgradePlanInput
	if err := decodeCockpitJSON(r, &body, false); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	plan, err := svc.CreateUpgradePlan(ctx, cockpitActor(sess), body)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "upgrade": plan})
}

func (s *Server) serveCockpitDeleteUpgrade(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	if err := svc.DeleteUpgradePlan(ctx, cockpitActor(sess), id); err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
}

type cockpitUpgradeApplyPayload struct {
	ApprovalID string `json:"approval_id,omitempty"`
}

func (s *Server) serveCockpitApplyUpgrade(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body cockpitUpgradeApplyPayload
	if err := decodeCockpitJSON(r, &body, true); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	plan, err := svc.ApplyUpgradePlan(ctx, cockpitActor(sess), id, body.ApprovalID)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "upgrade": plan})
}

func (s *Server) serveCockpitListGateways(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	q, err := parseStrictCockpitQuery(r, "gateway_id", "check_limit", "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	rawLim := q.Get("check_limit")
	if rawLim == "" {
		rawLim = q.Get("limit")
	}
	checkLimit, err := parseCockpitLimit(rawLim)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	gateways := []cockpitsvc.GatewayView{}
	list, err := svc.ListGateways(r.Context())
	if err != nil && !errors.Is(err, cockpitsvc.ErrVaultUnavailable) {
		writeCockpitError(w, err)
		return
	}
	if list != nil {
		gateways = list
	}
	checks, err := svc.ListGatewayChecks(r.Context(), q.Get("gateway_id"), checkLimit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	if checks == nil {
		checks = []store.CockpitGatewayCheck{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "gateways": gateways, "checks": checks})
}

func (s *Server) serveCockpitCreateGateway(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body cockpitsvc.GatewayInput
	if err := decodeCockpitJSON(r, &body, false); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	defer func() { body.APIKey = "" }()
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	gw, err := svc.CreateGateway(ctx, cockpitActor(sess), body)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "gateway": gw})
}

func (s *Server) serveCockpitPatchGateway(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body cockpitsvc.GatewayInput
	if err := decodeCockpitJSON(r, &body, false); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	defer func() { body.APIKey = "" }()
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	gw, err := svc.PatchGateway(ctx, cockpitActor(sess), id, body)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "gateway": gw})
}

func (s *Server) serveCockpitDeleteGateway(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	if err := svc.DeleteGateway(ctx, cockpitActor(sess), id); err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
}

type cockpitGatewayProbePayload struct {
	TimeoutMS int `json:"timeout_ms,omitempty"`
}

func (s *Server) serveCockpitProbeGateway(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body cockpitGatewayProbePayload
	if err := decodeCockpitJSON(r, &body, true); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	if body.TimeoutMS != 0 && (body.TimeoutMS < cockpitsvc.MinGatewayTimeoutMS || body.TimeoutMS > cockpitsvc.MaxGatewayTimeoutMS) {
		writeError(w, http.StatusBadRequest, "timeout_ms must be between 1000 and 15000")
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	// Always return HTTP 200 on upstream auth/timeout/5xx errors (result.ok=false, never 401).
	outcome, err := svc.ProbeRegisteredGatewayWithTimeout(ctx, cockpitActor(sess), id, body.TimeoutMS)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": outcome.Result, "check": outcome.Check})
}
