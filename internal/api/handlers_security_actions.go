package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
)

// External DTOs omit actor, tenant_id, and source so DisallowUnknownFields
// rejects spoofed identity, tenant, or provenance fields with HTTP 400.
type securityLAPICreatePayload struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	NodeID           string `json:"node_id,omitempty"`
	EndpointMode     string `json:"endpoint_mode,omitempty"`
	AuthScheme       string `json:"auth_scheme,omitempty"`
	BaseURL          string `json:"base_url,omitempty"`
	AuthToken        string `json:"auth_token,omitempty"`
	ClearCredentials bool   `json:"clear_credentials,omitempty"`
	Enabled          bool   `json:"enabled"`
}

type securityLAPIPatchPayload struct {
	Name             *string `json:"name,omitempty"`
	NodeID           *string `json:"node_id,omitempty"`
	EndpointMode     *string `json:"endpoint_mode,omitempty"`
	AuthScheme       *string `json:"auth_scheme,omitempty"`
	BaseURL          *string `json:"base_url,omitempty"`
	AuthToken        *string `json:"auth_token,omitempty"`
	ClearCredentials *bool   `json:"clear_credentials,omitempty"`
	Enabled          *bool   `json:"enabled,omitempty"`
}

type securityFIMPayload struct {
	ID        *string                    `json:"id,omitempty"`
	ProjectID string                     `json:"project_id"`
	NodeID    string                     `json:"node_id,omitempty"`
	Name      string                     `json:"name"`
	Files     []securitysvc.FIMFileEntry `json:"files"`
}

type securityFIMEvalPayload struct {
	Observed []securitysvc.FIMFileEntry `json:"observed"`
}

type securityBlocklistPayload struct {
	ID             *string  `json:"id,omitempty"`
	EntryID        *string  `json:"entry_id,omitempty"`
	ProjectID      string   `json:"project_id"`
	NodeID         string   `json:"node_id,omitempty"`
	CIDROrIP       string   `json:"cidr_or_ip"`
	Protocol       string   `json:"protocol,omitempty"`
	Port           int      `json:"port,omitempty"`
	SSHPort        int      `json:"ssh_port,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	ProtectedCIDRs []string `json:"protected_cidrs,omitempty"`
	ApprovalID     string   `json:"approval_id,omitempty"`
}

type securityDeleteApprovalPayload struct {
	ApprovalID string `json:"approval_id,omitempty"`
}

type securityIntrusionEvalPayload struct {
	ProjectID         string                            `json:"project_id,omitempty"`
	NodeID            string                            `json:"node_id,omitempty"`
	WindowSeconds     int                               `json:"window_seconds,omitempty"`
	BurstThreshold    int                               `json:"burst_threshold,omitempty"`
	CriticalThreshold int                               `json:"critical_threshold,omitempty"`
	Events            []securitysvc.IntrusionEventInput `json:"events"`
}

type securityAnomalyPayload struct {
	Topic     string `json:"topic,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	NodeID    string `json:"node_id,omitempty"`
	Code      string `json:"code,omitempty"`
	Severity  string `json:"severity,omitempty"`
	Message   string `json:"message,omitempty"`
}

type securityScoreEvalPayload struct {
	ProjectID         string `json:"project_id"`
	NodeID            string `json:"node_id,omitempty"`
	AntiLockoutActive *bool  `json:"anti_lockout_active,omitempty"`
}

func (s *Server) serveSecurityCreateLAPI(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string) {
	var body securityLAPICreatePayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	if hasEdgeControl(body.NodeID) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	created, err := svc.CreateLAPITarget(ctx, securitysvc.LAPITargetInput{
		ID: body.ID, Name: body.Name, NodeID: body.NodeID,
		EndpointMode: body.EndpointMode, AuthScheme: body.AuthScheme,
		BaseURL: body.BaseURL, AuthToken: body.AuthToken,
		ClearCredentials: body.ClearCredentials, Enabled: body.Enabled, Actor: actor,
	})
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "mode": "shadow", "target": created})
}

func (s *Server) serveSecurityPatchLAPI(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	var body securityLAPIPatchPayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	if body.NodeID != nil && hasEdgeControl(*body.NodeID) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	clearCreds := false
	if body.ClearCredentials != nil {
		clearCreds = *body.ClearCredentials
	}
	updated, err := svc.PatchLAPITarget(ctx, securitysvc.LAPITargetPatchInput{
		ID: id, Name: body.Name, NodeID: body.NodeID,
		EndpointMode: body.EndpointMode, AuthScheme: body.AuthScheme,
		BaseURL: body.BaseURL, AuthToken: body.AuthToken,
		ClearCredentials: clearCreds, Enabled: body.Enabled, Actor: actor,
	})
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "target": updated})
}

func (s *Server) serveSecurityProbeLAPI(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	var empty struct{}
	if err := decodeSecurityJSON(r, &empty, true); err != nil {
		writeSecurityError(w, err)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	view, err := svc.ProbeLAPITarget(ctx, id, actor)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "target": view})
}

func (s *Server) serveSecurityDeleteSimple(w http.ResponseWriter, r *http.Request, id, actor string, del func(context.Context, string, string) error) {
	if hasEdgeControl(id) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	var empty struct{}
	if err := decodeSecurityJSON(r, &empty, true); err != nil {
		writeSecurityError(w, err)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	if err := del(ctx, id, actor); err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "deleted": id})
}

func (s *Server) serveSecurityUpsertFIM(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor, pathID string) {
	var body securityFIMPayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	id, ok := resolveEdgeBodyID(pathID, body.ID, nil)
	if !ok || hasEdgeControl(body.NodeID) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	saved, err := svc.UpsertFIMBaseline(ctx, securitysvc.FIMBaselineInput{
		ID: id, ProjectID: body.ProjectID, NodeID: body.NodeID,
		Name: body.Name, Files: body.Files, Actor: actor,
	})
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "baseline": saved})
}

func (s *Server) serveSecurityEvaluateFIM(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	var body securityFIMEvalPayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	resp, err := svc.EvaluateFIMBaseline(ctx, id, body.Observed, actor)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if resp.Results == nil {
		resp.Results = []securitysvc.FIMEntryResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "evaluation": resp})
}

func (s *Server) serveSecurityUpsertBlocklist(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor, pathID string) {
	var body securityBlocklistPayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	entryID, ok := resolveEdgeBodyID(pathID, body.EntryID, body.ID)
	if !ok || hasEdgeControl(body.NodeID) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.UpsertBlocklistEntry(ctx, securitysvc.BlocklistUpsertInput{
		EntryID: entryID, ProjectID: body.ProjectID, NodeID: body.NodeID,
		CIDROrIP: body.CIDROrIP, Protocol: body.Protocol, Port: body.Port,
		SSHPort: body.SSHPort, Reason: body.Reason, ProtectedCIDRs: body.ProtectedCIDRs,
		ApprovalID: body.ApprovalID, Actor: actor,
	})
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "entry": rec})
}

func (s *Server) serveSecurityDeleteBlocklist(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	q, err := parseStrictSecurityQuery(r.URL.RawQuery)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	rawQueryVals, hasQueryApr := q["approval_id"]
	var rawQueryApr string
	if hasQueryApr {
		rawQueryApr = rawQueryVals[0]
		if hasEdgeControl(rawQueryApr) || len(rawQueryApr) > maxSecurityApprovalLen {
			writeSecurityError(w, securitysvc.ErrInvalidInput)
			return
		}
	}
	var body securityDeleteApprovalPayload
	if err := decodeSecurityJSON(r, &body, true); err != nil {
		writeSecurityError(w, err)
		return
	}
	if hasEdgeControl(body.ApprovalID) || len(body.ApprovalID) > maxSecurityApprovalLen {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	qApr := strings.TrimSpace(rawQueryApr)
	if hasQueryApr && qApr == "" {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	bApr := strings.TrimSpace(body.ApprovalID)
	if qApr != "" && bApr != "" && qApr != bApr {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	approvalID := bApr
	if approvalID == "" {
		approvalID = qApr
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	if err := svc.DeleteBlocklistEntry(ctx, id, approvalID, actor); err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "deleted": id})
}

func (s *Server) serveSecurityResolveFinding(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	var empty struct{}
	if err := decodeSecurityJSON(r, &empty, true); err != nil {
		writeSecurityError(w, err)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	if err := svc.ResolveFinding(ctx, id, actor); err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "resolved": id})
}

func (s *Server) serveSecurityEvaluateIntrusion(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string) {
	var body securityIntrusionEvalPayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	if hasEdgeControl(body.NodeID) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	resp, err := svc.EvaluateIntrusion(ctx, securitysvc.IntrusionEvalInput{
		ProjectID: body.ProjectID, NodeID: body.NodeID,
		WindowSeconds: body.WindowSeconds, BurstThreshold: body.BurstThreshold,
		CriticalThreshold: body.CriticalThreshold, Events: body.Events, Actor: actor,
	})
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if resp.Findings == nil {
		resp.Findings = []securitysvc.IntrusionFinding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "evaluation": resp})
}

func (s *Server) serveSecurityPublishAnomaly(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string) {
	var body securityAnomalyPayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	if hasEdgeControl(body.Topic) || hasEdgeControl(body.ProjectID) || hasEdgeControl(body.NodeID) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	topic := strings.TrimSpace(body.Topic)
	if topic == "" {
		topic = securitysvc.TopicCoreNodeAnomaly
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	if err := svc.PublishNodeAnomalyBy(ctx, actor, topic, body.ProjectID, body.NodeID, body.Code, body.Severity, body.Message); err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "mode": "shadow", "published": true})
}

func (s *Server) serveSecurityEvaluateScore(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string) {
	var body securityScoreEvalPayload
	if err := decodeSecurityJSON(r, &body, false); err != nil {
		writeSecurityError(w, err)
		return
	}
	if hasEdgeControl(body.NodeID) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginSecurityMutation(r.Context(), w)
	defer cancel()
	saved, err := svc.EvaluateScore(ctx, securitysvc.ScoreEvalInput{
		ProjectID: body.ProjectID, NodeID: body.NodeID,
		AntiLockoutActive: body.AntiLockoutActive, Actor: actor,
	})
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "score": saved})
}

func parseStrictSecurityQuery(rawQuery string) (url.Values, error) {
	if rawQuery == "" {
		return url.Values{}, nil
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, securitysvc.ErrInvalidInput
	}
	for _, vals := range q {
		if len(vals) > 1 {
			return nil, securitysvc.ErrInvalidInput
		}
	}
	return q, nil
}

func parseSecurityOptionalQuery(raw string) (string, error) {
	if hasEdgeControl(raw) {
		return "", securitysvc.ErrInvalidInput
	}
	return strings.TrimSpace(raw), nil
}

func parseSecurityQueryLimit(raw string) (int, error) {
	if hasEdgeControl(raw) {
		return 0, securitysvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultSecurityListLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxSecurityListLimit {
		return 0, securitysvc.ErrInvalidInput
	}
	return n, nil
}

func parseSecurityQueryFields(r *http.Request, keys ...string) ([]string, int, error) {
	q, err := parseStrictSecurityQuery(r.URL.RawQuery)
	if err != nil {
		return nil, 0, err
	}
	vals := make([]string, len(keys))
	for i, k := range keys {
		v, err := parseSecurityOptionalQuery(q.Get(k))
		if err != nil {
			return nil, 0, err
		}
		vals[i] = v
	}
	limit, err := parseSecurityQueryLimit(q.Get("limit"))
	return vals, limit, err
}
