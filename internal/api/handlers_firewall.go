package api

import (
	"net/http"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
)

func (s *Server) handleFirewallRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", s.serveFirewallGet)
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, s.serveFirewallAction)
	default:
		w.Header().Set("Allow", "GET, POST")
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	}
}

func (s *Server) serveFirewallGet(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if s.deps.OpsGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "firewall service unavailable")
		return
	}
	q := r.URL.Query()
	state, err := s.deps.OpsGuard.GetFirewall(r.Context(), q.Get("project_id"), q.Get("node_id"))
	if err != nil {
		writeOpsGuardError(w, err)
		return
	}
	rules := state.IPRules
	if rules == nil {
		rules = []opsguard.FirewallIPRuleView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"project_id": state.ProjectID,
		"node_id":    state.NodeID,
		"policy":     state.Policy,
		"ip_rules":   rules,
		"summary":    state.Summary,
	})
}

func (s *Server) serveFirewallAction(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.OpsGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "firewall service unavailable")
		return
	}
	var body opsguard.FirewallActionInput
	if err := decodeStrictJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	state, err := s.deps.OpsGuard.ApplyFirewallAction(r.Context(), "user:"+sess.User.Username, body)
	if err != nil {
		writeOpsGuardError(w, err)
		return
	}
	rules := state.IPRules
	if rules == nil {
		rules = []opsguard.FirewallIPRuleView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"checkpoint_id": state.CheckpointID,
		"project_id":    state.ProjectID,
		"node_id":       state.NodeID,
		"policy":        state.Policy,
		"ip_rules":      rules,
		"summary":       state.Summary,
	})
}
