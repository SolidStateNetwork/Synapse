package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
)

// External DTOs omit actor, tenant_id, legacy_path, and source so DisallowUnknownFields
// rejects spoofed identity, tenant, path, or provenance fields with HTTP 400.
type edgeAdapterCreatePayload struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	NodeID           string `json:"node_id,omitempty"`
	AuthScheme       string `json:"auth_scheme,omitempty"`
	BaseURL          string `json:"base_url,omitempty"`
	AuthToken        string `json:"auth_token,omitempty"`
	AuthUser         string `json:"auth_user,omitempty"`
	AuthPassword     string `json:"auth_password,omitempty"`
	ClearCredentials bool   `json:"clear_credentials,omitempty"`
	Enabled          bool   `json:"enabled"`
}

type edgeAdapterPatchPayload struct {
	Name             *string `json:"name,omitempty"`
	NodeID           *string `json:"node_id,omitempty"`
	AuthScheme       *string `json:"auth_scheme,omitempty"`
	BaseURL          *string `json:"base_url,omitempty"`
	AuthToken        *string `json:"auth_token,omitempty"`
	AuthUser         *string `json:"auth_user,omitempty"`
	AuthPassword     *string `json:"auth_password,omitempty"`
	ClearCredentials *bool   `json:"clear_credentials,omitempty"`
	Enabled          *bool   `json:"enabled,omitempty"`
}

type edgeRoutePayload struct {
	ID              *string `json:"id,omitempty"`
	RouteID         *string `json:"route_id,omitempty"`
	ProjectID       string  `json:"project_id"`
	NodeID          string  `json:"node_id,omitempty"`
	Domain          string  `json:"domain"`
	PathPrefix      string  `json:"path_prefix,omitempty"`
	UpstreamService string  `json:"upstream_service"`
	UpstreamPort    int     `json:"upstream_port"`
	TLSMode         string  `json:"tls_mode,omitempty"`
	StripPrefix     bool    `json:"strip_prefix,omitempty"`
	ApprovalID      string  `json:"approval_id,omitempty"`
}

type edgeDNSPayload struct {
	ID         *string `json:"id,omitempty"`
	RecordID   *string `json:"record_id,omitempty"`
	ProjectID  string  `json:"project_id"`
	Zone       string  `json:"zone"`
	Name       string  `json:"name"`
	RecordType string  `json:"record_type"`
	Value      string  `json:"value"`
	TTLSeconds int     `json:"ttl_seconds,omitempty"`
	Proxied    bool    `json:"proxied,omitempty"`
	ApprovalID string  `json:"approval_id,omitempty"`
}

type edgeCertPayload struct {
	ID        *string `json:"id,omitempty"`
	ProjectID string  `json:"project_id,omitempty"`
	Domain    string  `json:"domain"`
	MonitorID string  `json:"monitor_id,omitempty"`
	NotAfter  string  `json:"not_after"`
	AutoRenew bool    `json:"auto_renew"`
}

type edgeDeleteApprovalPayload struct {
	ApprovalID string `json:"approval_id,omitempty"`
}

type edgeEvaluateCertsPayload struct {
	WarnDays     int `json:"warn_days,omitempty"`
	CriticalDays int `json:"critical_days,omitempty"`
}

type edgeRenewCertPayload struct {
	NotAfter string `json:"not_after"`
}

type edgeImportLegacyPayload struct {
	ProjectID string `json:"project_id"`
}

func resolveEdgeBodyID(pathID string, primary, alt *string) (string, bool) {
	if pathID != "" {
		if hasEdgeControl(pathID) || (primary != nil && *primary != pathID) || (alt != nil && *alt != pathID) {
			return "", false
		}
		return pathID, true
	}
	var chosen string
	if primary != nil {
		chosen = *primary
	}
	if alt != nil {
		if chosen != "" && chosen != *alt {
			return "", false
		}
		if chosen == "" {
			chosen = *alt
		}
	}
	return chosen, !hasEdgeControl(chosen)
}

func (s *Server) serveEdgeCreateAdapter(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor string) {
	var body edgeAdapterCreatePayload
	if err := decodeEdgeJSON(r, &body, false); err != nil {
		writeEdgeError(w, err)
		return
	}
	if hasEdgeControl(body.NodeID) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	created, err := svc.CreateAdapterTarget(ctx, edgesvc.AdapterTargetInput{
		ID: body.ID, Name: body.Name, Kind: body.Kind, NodeID: body.NodeID,
		AuthScheme: body.AuthScheme, BaseURL: body.BaseURL,
		AuthToken: body.AuthToken, AuthUser: body.AuthUser, AuthPassword: body.AuthPassword,
		ClearCredentials: body.ClearCredentials, Enabled: body.Enabled, Actor: actor,
	})
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "mode": "shadow", "adapter": created})
}

func (s *Server) serveEdgePatchAdapter(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	var body edgeAdapterPatchPayload
	if err := decodeEdgeJSON(r, &body, false); err != nil {
		writeEdgeError(w, err)
		return
	}
	if body.NodeID != nil && hasEdgeControl(*body.NodeID) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	clearCreds := false
	if body.ClearCredentials != nil {
		clearCreds = *body.ClearCredentials
	}
	updated, err := svc.PatchAdapterTarget(ctx, edgesvc.AdapterTargetPatchInput{
		ID: id, Name: body.Name, NodeID: body.NodeID, AuthScheme: body.AuthScheme,
		BaseURL: body.BaseURL, AuthToken: body.AuthToken, AuthUser: body.AuthUser,
		AuthPassword: body.AuthPassword, ClearCredentials: clearCreds, Enabled: body.Enabled, Actor: actor,
	})
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "adapter": updated})
}

func (s *Server) serveEdgeDeleteSimple(w http.ResponseWriter, r *http.Request, id, actor string, del func(context.Context, string, string) error) {
	if hasEdgeControl(id) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	var empty struct{}
	if err := decodeEdgeJSON(r, &empty, true); err != nil {
		writeEdgeError(w, err)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	if err := del(ctx, id, actor); err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "deleted": id})
}

func (s *Server) serveEdgeDeleteWithApproval(w http.ResponseWriter, r *http.Request, id, actor string, del func(context.Context, string, string, string) error) {
	if hasEdgeControl(id) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	var body edgeDeleteApprovalPayload
	if err := decodeEdgeJSON(r, &body, true); err != nil {
		writeEdgeError(w, err)
		return
	}
	if hasEdgeControl(body.ApprovalID) || len(strings.TrimSpace(body.ApprovalID)) > maxEdgeApprovalLen {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	if err := del(ctx, id, strings.TrimSpace(body.ApprovalID), actor); err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "deleted": id})
}

func (s *Server) serveEdgeDeleteAdapter(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, id string) {
	s.serveEdgeDeleteSimple(w, r, id, actor, svc.DeleteAdapterTarget)
}
func (s *Server) serveEdgeDeleteCert(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, id string) {
	s.serveEdgeDeleteSimple(w, r, id, actor, svc.DeleteCertificate)
}
func (s *Server) serveEdgeDeleteRoute(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, id string) {
	s.serveEdgeDeleteWithApproval(w, r, id, actor, svc.DeleteRoute)
}
func (s *Server) serveEdgeDeleteDNS(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, id string) {
	s.serveEdgeDeleteWithApproval(w, r, id, actor, svc.DeleteDNSRecord)
}

func (s *Server) serveEdgeProbeAdapter(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	var empty struct{}
	if err := decodeEdgeJSON(r, &empty, true); err != nil {
		writeEdgeError(w, err)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	view, err := svc.ProbeAdapterTarget(ctx, id, actor)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "adapter": view})
}

func (s *Server) serveEdgeUpsertRoute(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, pathID string) {
	var body edgeRoutePayload
	if err := decodeEdgeJSON(r, &body, false); err != nil {
		writeEdgeError(w, err)
		return
	}
	routeID, ok := resolveEdgeBodyID(pathID, body.RouteID, body.ID)
	if !ok || hasEdgeControl(body.NodeID) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.UpsertRoute(ctx, edgesvc.RouteUpsertInput{
		RouteID: routeID, ProjectID: body.ProjectID, NodeID: body.NodeID,
		Domain: body.Domain, PathPrefix: body.PathPrefix,
		UpstreamService: body.UpstreamService, UpstreamPort: body.UpstreamPort,
		TLSMode: body.TLSMode, StripPrefix: body.StripPrefix,
		ApprovalID: body.ApprovalID, Actor: actor,
	})
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "route": rec})
}

func (s *Server) serveEdgeUpsertDNS(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, pathID string) {
	var body edgeDNSPayload
	if err := decodeEdgeJSON(r, &body, false); err != nil {
		writeEdgeError(w, err)
		return
	}
	recID, ok := resolveEdgeBodyID(pathID, body.RecordID, body.ID)
	if !ok {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.UpsertDNSRecord(ctx, edgesvc.DNSRecordUpsertInput{
		RecordID: recID, ProjectID: body.ProjectID, Zone: body.Zone,
		Name: body.Name, RecordType: body.RecordType, Value: body.Value,
		TTLSeconds: body.TTLSeconds, Proxied: body.Proxied,
		ApprovalID: body.ApprovalID, Actor: actor,
	})
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "record": rec})
}

func (s *Server) serveEdgeUpsertCert(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, pathID string) {
	var body edgeCertPayload
	if err := decodeEdgeJSON(r, &body, false); err != nil {
		writeEdgeError(w, err)
		return
	}
	certID, ok := resolveEdgeBodyID(pathID, body.ID, nil)
	if !ok || hasEdgeControl(body.ProjectID) || hasEdgeControl(body.MonitorID) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.UpsertCertificate(ctx, edgesvc.CertificateUpsertInput{
		ID: certID, ProjectID: body.ProjectID, Domain: body.Domain,
		MonitorID: body.MonitorID, NotAfter: body.NotAfter,
		AutoRenew: body.AutoRenew, Actor: actor,
	})
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "certificate": rec})
}

func (s *Server) serveEdgeEvaluateCerts(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor string) {
	var body edgeEvaluateCertsPayload
	if err := decodeEdgeJSON(r, &body, true); err != nil {
		writeEdgeError(w, err)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	eval, err := svc.EvaluateCertificates(ctx, body.WarnDays, body.CriticalDays, actor)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	if eval.Results == nil {
		eval.Results = []edgesvc.CertificateResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "evaluation": eval})
}

func (s *Server) serveEdgeRenewCert(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor, id string) {
	if hasEdgeControl(id) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	var body edgeRenewCertPayload
	if err := decodeEdgeJSON(r, &body, false); err != nil {
		writeEdgeError(w, err)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.RecordCertificateRenewal(ctx, id, body.NotAfter, actor)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "certificate": rec})
}

func (s *Server) serveEdgeImportLegacy(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor string) {
	var body edgeImportLegacyPayload
	if err := decodeEdgeJSON(r, &body, false); err != nil {
		writeEdgeError(w, err)
		return
	}
	if hasEdgeControl(body.ProjectID) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginEdgeMutation(r.Context(), w)
	defer cancel()
	res, err := svc.ImportLegacyDomains(ctx, body.ProjectID, actor)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	// Omit filesystem SourceFile from the HTTP response per R19.
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "project_id": strings.TrimSpace(body.ProjectID),
		"imported": res.Imported, "skipped": res.Skipped,
	})
}
