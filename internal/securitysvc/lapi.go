package securitysvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxLAPINameRunes    = 120
	maxSummaryJSONBytes = 4096
)

var (
	validEndpointModes      = map[string]bool{"decisions": true, "alerts": true, "both": true}
	validLAPIAuthSchemes    = map[string]bool{"none": true, "api_key": true, "bearer": true}
	allowedLAPIErrorClasses = map[string]bool{
		"": true, "invalid_target": true, "blocked_address": true, "auth_error": true,
		"redirect_blocked": true, "timeout": true, "dns": true, "tls": true,
		"upstream_error": true, "bad_response": true,
		"module_unavailable": true, "vault_unavailable": true,
	}
)

type lapiVaultPayload struct {
	BaseURL   string `json:"base_url"`
	AuthToken string `json:"auth_token,omitempty"`
}

func lapiVaultKey(id string) string {
	return "lapi:" + id
}

func clampLAPIErrorClass(raw string) string {
	clean := strings.TrimSpace(raw)
	if allowedLAPIErrorClasses[clean] {
		return clean
	}
	return "bad_response"
}

func (s *Service) validateLAPIBaseURL(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if err := probeguard.ValidateTargetURL(clean); err != nil {
		return "", ErrInvalidInput
	}
	u, err := url.Parse(clean)
	if err != nil {
		return "", ErrInvalidInput
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", ErrInvalidInput
	}
	if u.Path != "" && u.Path != "/" {
		return "", ErrInvalidInput
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, "%") {
		return "", ErrInvalidInput
	}
	if _, lerr := probeguard.CheckLiteral(host); lerr != nil {
		return "", ErrInvalidInput
	}
	switch u.Scheme {
	case "https":
		return strings.TrimSuffix(clean, "/"), nil
	case "http":
		if s.allowLoopbackLAPIHTTP && (host == "127.0.0.1" || host == "::1" || host == "localhost") {
			return strings.TrimSuffix(clean, "/"), nil
		}
		return "", ErrInvalidInput
	default:
		return "", ErrInvalidInput
	}
}

func validateLAPICreds(scheme string, p lapiVaultPayload) error {
	switch scheme {
	case "none":
		if p.AuthToken != "" {
			return ErrInvalidInput
		}
	case "api_key", "bearer":
		if p.AuthToken == "" || hasControl(p.AuthToken) || hasWhitespace(p.AuthToken) {
			return ErrInvalidInput
		}
	default:
		return ErrInvalidInput
	}
	return nil
}

func (s *Service) readLAPIVault(ctx context.Context, id string) (lapiVaultPayload, bool, error) {
	if s.secrets == nil {
		return lapiVaultPayload{}, false, ErrVaultUnavailable
	}
	raw, err := s.secrets.Get(ctx, VaultPurposeCrowdSec, VaultScopeSecurity, lapiVaultKey(id))
	if errors.Is(err, store.ErrNotFound) {
		return lapiVaultPayload{}, false, nil
	}
	if err != nil {
		return lapiVaultPayload{}, false, ErrVaultUnavailable
	}
	defer clear(raw)
	var p lapiVaultPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return lapiVaultPayload{}, false, ErrVaultUnavailable
	}
	return p, true, nil
}

func (s *Service) writeLAPIVault(ctx context.Context, id string, p lapiVaultPayload) error {
	if s.secrets == nil {
		return ErrVaultUnavailable
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return ErrInvalidInput
	}
	defer clear(raw)
	if err := s.secrets.Set(ctx, VaultPurposeCrowdSec, VaultScopeSecurity, lapiVaultKey(id), raw); err != nil {
		return ErrVaultUnavailable
	}
	return nil
}

func (s *Service) toLAPIView(ctx context.Context, rec store.SecurityLAPITargetRecord) LAPITargetView {
	view := LAPITargetView{
		ID: rec.ID, TenantID: rec.TenantID, Name: rec.Name, NodeID: rec.NodeID,
		EndpointMode: rec.EndpointMode, AuthScheme: rec.AuthScheme, Enabled: rec.Enabled,
		LastReachable: rec.LastReachable, LastErrorClass: rec.LastErrorClass,
		LastCheckedAt: rec.LastCheckedAt, CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	}
	if rawSum := strings.TrimSpace(rec.LastSummaryJSON); rawSum != "" && rawSum != "{}" {
		var sum LAPISummary
		if err := json.Unmarshal([]byte(rawSum), &sum); err == nil {
			view.LastSummary = &sum
		}
	}
	if p, ok, err := s.readLAPIVault(ctx, rec.ID); err == nil && ok {
		view.EndpointConfigured = p.BaseURL != ""
		view.CredentialsConfigured = p.AuthToken != ""
		p.BaseURL, p.AuthToken = "", ""
	}
	return view
}

func validateLAPIMeta(in LAPITargetInput) (id, name, mode, scheme, tenantID, nodeID, actor string, err error) {
	if id, err = validateSlug(in.ID); err != nil || hasControl(in.Name) {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	name = strings.TrimSpace(in.Name)
	mode = defaultStr(strings.ToLower(strings.TrimSpace(in.EndpointMode)), "both")
	scheme = defaultStr(strings.ToLower(strings.TrimSpace(in.AuthScheme)), "api_key")
	if name == "" || utf8.RuneCountInString(name) > maxLAPINameRunes || !validEndpointModes[mode] || !validLAPIAuthSchemes[scheme] {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	if tenantID, err = validateTenantID(in.TenantID); err != nil {
		return "", "", "", "", "", "", "", err
	}
	if nodeID, err = validateSlug(defaultStr(strings.TrimSpace(in.NodeID), "local-node")); err != nil {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	if actor, err = validateActor(in.Actor); err != nil {
		return "", "", "", "", "", "", "", err
	}
	return id, name, mode, scheme, tenantID, nodeID, actor, nil
}

// CreateLAPITarget validates target URL/token, stores secrets in Vault first, then inserts SQLite metadata.
func (s *Service) CreateLAPITarget(ctx context.Context, in LAPITargetInput) (LAPITargetView, error) {
	id, name, mode, scheme, tenantID, nodeID, actor, err := validateLAPIMeta(in)
	if err != nil {
		return LAPITargetView{}, err
	}
	if in.ClearCredentials && scheme != "none" {
		return LAPITargetView{}, ErrInvalidInput
	}
	baseURL, err := s.validateLAPIBaseURL(in.BaseURL)
	if err != nil {
		return LAPITargetView{}, err
	}
	payload := lapiVaultPayload{BaseURL: baseURL, AuthToken: in.AuthToken}
	if err := validateLAPICreds(scheme, payload); err != nil {
		return LAPITargetView{}, err
	}
	if s.secrets == nil {
		return LAPITargetView{}, ErrVaultUnavailable
	}
	s.lapiMu.Lock()
	defer s.lapiMu.Unlock()
	if _, gerr := s.store.GetSecurityLAPITarget(ctx, id); gerr == nil {
		return LAPITargetView{}, ErrConflict
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return LAPITargetView{}, gerr
	}
	if err := s.writeLAPIVault(ctx, id, payload); err != nil {
		return LAPITargetView{}, err
	}
	now := s.nowRFC3339()
	rec := store.SecurityLAPITargetRecord{
		ID: id, TenantID: tenantID, Name: name, NodeID: nodeID, EndpointMode: mode, AuthScheme: scheme,
		Enabled: in.Enabled, LastSummaryJSON: "{}", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateSecurityLAPITarget(ctx, rec); err != nil {
		if !errors.Is(err, store.ErrConflict) {
			if derr := s.secrets.Delete(ctx, VaultScopeSecurity, lapiVaultKey(id)); derr != nil && !errors.Is(derr, store.ErrNotFound) {
				s.appendAudit(ctx, actor, "security.lapi.vault_rollback_failed", id, "error", "", "failed removing vault secret after DB insert error", map[string]any{"auth_scheme": scheme})
			}
		}
		return LAPITargetView{}, err
	}
	s.appendAudit(ctx, actor, "security.lapi.created", id, "success", "", "security LAPI target created", map[string]any{
		"endpoint_mode": mode, "auth_scheme": scheme, "enabled": in.Enabled,
	})
	return s.toLAPIView(ctx, rec), nil
}

// UpdateLAPITarget updates target metadata while preserving omitted URL/token values.
func (s *Service) UpdateLAPITarget(ctx context.Context, in LAPITargetInput) (LAPITargetView, error) {
	id, name, mode, scheme, tenantID, nodeID, actor, err := validateLAPIMeta(in)
	if err != nil {
		return LAPITargetView{}, err
	}
	s.lapiMu.Lock()
	defer s.lapiMu.Unlock()
	existing, err := s.store.GetSecurityLAPITarget(ctx, id)
	if err != nil {
		return LAPITargetView{}, err
	}
	return s.updateLAPITargetLocked(ctx, existing, in, name, mode, scheme, tenantID, nodeID, actor)
}

func mergeOptStr(dst, src *string) {
	if src != nil {
		*dst = *src
	}
}

// PatchLAPITarget atomically reads, merges non-nil fields, and updates a LAPI target under lapiMu.
func (s *Service) PatchLAPITarget(ctx context.Context, in LAPITargetPatchInput) (LAPITargetView, error) {
	cleanID, err := validateSlug(in.ID)
	if err != nil {
		return LAPITargetView{}, err
	}
	cleanActor, err := validateActor(in.Actor)
	if err != nil {
		return LAPITargetView{}, err
	}
	if in.BaseURL != nil && strings.TrimSpace(*in.BaseURL) == "" {
		return LAPITargetView{}, ErrInvalidInput
	}
	s.lapiMu.Lock()
	defer s.lapiMu.Unlock()
	existing, err := s.store.GetSecurityLAPITarget(ctx, cleanID)
	if err != nil {
		return LAPITargetView{}, err
	}
	merged := LAPITargetInput{
		ID: existing.ID, TenantID: existing.TenantID, Name: existing.Name, NodeID: existing.NodeID,
		EndpointMode: existing.EndpointMode, AuthScheme: existing.AuthScheme,
		ClearCredentials: in.ClearCredentials, Enabled: existing.Enabled, Actor: cleanActor,
	}
	mergeOptStr(&merged.Name, in.Name)
	mergeOptStr(&merged.NodeID, in.NodeID)
	mergeOptStr(&merged.EndpointMode, in.EndpointMode)
	mergeOptStr(&merged.AuthScheme, in.AuthScheme)
	mergeOptStr(&merged.BaseURL, in.BaseURL)
	mergeOptStr(&merged.AuthToken, in.AuthToken)
	if in.Enabled != nil {
		merged.Enabled = *in.Enabled
	}
	_, name, mode, scheme, tenantID, nodeID, actor, err := validateLAPIMeta(merged)
	if err != nil {
		return LAPITargetView{}, err
	}
	return s.updateLAPITargetLocked(ctx, existing, merged, name, mode, scheme, tenantID, nodeID, actor)
}

func (s *Service) updateLAPITargetLocked(ctx context.Context, existing store.SecurityLAPITargetRecord, in LAPITargetInput, name, mode, scheme, tenantID, nodeID, actor string) (LAPITargetView, error) {
	if (in.ClearCredentials && scheme != "none") || ((in.ClearCredentials || scheme == "none") && in.AuthToken != "") {
		return LAPITargetView{}, ErrInvalidInput
	}
	oldPayload, ok, err := s.readLAPIVault(ctx, existing.ID)
	if err != nil {
		return LAPITargetView{}, err
	}
	if !ok {
		return LAPITargetView{}, ErrVaultUnavailable
	}
	newPayload := oldPayload
	if strings.TrimSpace(in.BaseURL) != "" {
		newPayload.BaseURL = in.BaseURL
	}
	// Re-validate even unchanged URLs so policy flips (e.g. AllowLoopbackLAPIHTTP=false) are enforced.
	validatedURL, uerr := s.validateLAPIBaseURL(newPayload.BaseURL)
	if uerr != nil {
		return LAPITargetView{}, uerr
	}
	newPayload.BaseURL = validatedURL
	switch {
	case in.ClearCredentials, scheme == "none" && in.AuthToken == "":
		newPayload.AuthToken = ""
	case in.AuthToken != "":
		newPayload.AuthToken = in.AuthToken
	}
	if err := validateLAPICreds(scheme, newPayload); err != nil {
		return LAPITargetView{}, err
	}
	if err := s.writeLAPIVault(ctx, existing.ID, newPayload); err != nil {
		return LAPITargetView{}, err
	}
	updated := existing
	updated.TenantID, updated.Name, updated.NodeID = tenantID, name, nodeID
	updated.EndpointMode, updated.AuthScheme, updated.Enabled = mode, scheme, in.Enabled
	updated.UpdatedAt = s.nowRFC3339()
	if err := s.store.UpdateSecurityLAPITarget(ctx, updated); err != nil {
		if rerr := s.writeLAPIVault(ctx, existing.ID, oldPayload); rerr != nil {
			s.appendAudit(ctx, actor, "security.lapi.vault_restore_failed", existing.ID, "error", "", "failed restoring vault secret after DB update error", map[string]any{"auth_scheme": scheme})
		}
		return LAPITargetView{}, err
	}
	s.appendAudit(ctx, actor, "security.lapi.updated", existing.ID, "success", "", "security LAPI target updated", map[string]any{
		"endpoint_mode": mode, "auth_scheme": scheme, "enabled": in.Enabled,
	})
	return s.toLAPIView(ctx, updated), nil
}

// DeleteLAPITarget removes DB metadata (cascading findings) and its Vault entry.
func (s *Service) DeleteLAPITarget(ctx context.Context, id, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	s.lapiMu.Lock()
	defer s.lapiMu.Unlock()
	if err := s.store.DeleteSecurityLAPITarget(ctx, cleanID); err != nil {
		return err
	}
	if s.secrets != nil {
		if derr := s.secrets.Delete(ctx, VaultScopeSecurity, lapiVaultKey(cleanID)); derr != nil && !errors.Is(derr, store.ErrNotFound) {
			s.appendAudit(ctx, cleanActor, "security.lapi.vault_delete_failed", cleanID, "error", "", "failed removing vault secret after LAPI target delete", map[string]any{})
			return ErrVaultUnavailable
		}
	}
	s.appendAudit(ctx, cleanActor, "security.lapi.deleted", cleanID, "success", "", "security LAPI target deleted", map[string]any{})
	return nil
}

// GetLAPITarget returns a secret-free, URL-free CrowdSec LAPI target view.
func (s *Service) GetLAPITarget(ctx context.Context, id string) (LAPITargetView, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return LAPITargetView{}, err
	}
	rec, err := s.store.GetSecurityLAPITarget(ctx, cleanID)
	if err != nil {
		return LAPITargetView{}, err
	}
	return s.toLAPIView(ctx, rec), nil
}

// ListLAPITargets lists secret-free CrowdSec LAPI target views optionally filtered by nodeID.
func (s *Service) ListLAPITargets(ctx context.Context, nodeID string, limit int) ([]LAPITargetView, error) {
	recs, err := s.store.ListSecurityLAPITargets(ctx, strings.TrimSpace(nodeID), limit)
	if err != nil {
		return nil, err
	}
	out := make([]LAPITargetView, 0, len(recs))
	for _, r := range recs {
		out = append(out, s.toLAPIView(ctx, r))
	}
	return out, nil
}

func makeLAPIFinding(rec store.SecurityLAPITargetRecord, errClass, now string) *store.SecurityFindingRecord {
	return &store.SecurityFindingRecord{
		ID: derivedID("lapi", rec.ID), TenantID: rec.TenantID, NodeID: rec.NodeID,
		Category: "lapi", LAPITargetID: rec.ID, Code: errClass, Severity: "medium",
		Status: "open", Source: "lapi_probe", FirstSeenAt: now, LastSeenAt: now,
		Summary: safeAlertSummaryWithKnown("CrowdSec LAPI target unreachable ("+errClass+")", "LAPI target unreachable", nil),
	}
}

func (s *Service) failLAPIProbe(ctx context.Context, rec store.SecurityLAPITargetRecord, actor, errClass, msg, now string, retErr error) error {
	if err := s.store.UpdateSecurityLAPIProbeAndFindingTx(ctx, rec.ID, false, errClass, "{}", now, makeLAPIFinding(rec, errClass, now)); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.appendAudit(ctx, actor, "security.lapi.probe_persist_failed", rec.ID, "error", "", "failed persisting LAPI probe failure", map[string]any{"error_class": errClass})
	}
	s.appendAudit(ctx, actor, "security.lapi.probed", rec.ID, "error", "", msg, map[string]any{"error_class": errClass})
	return retErr
}

// ProbeLAPITarget snapshots metadata/creds under lapiMu, checks reachability outside the lock
// via POST /v1/lapi-status, and atomically persists probe results + finding state.
func (s *Service) ProbeLAPITarget(ctx context.Context, id, actor string) (LAPITargetView, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return LAPITargetView{}, err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return LAPITargetView{}, err
	}
	s.lapiMu.Lock()
	rec, err := s.store.GetSecurityLAPITarget(ctx, cleanID)
	if err != nil {
		s.lapiMu.Unlock()
		return LAPITargetView{}, err
	}
	creds, ok, verr := s.readLAPIVault(ctx, cleanID)
	s.lapiMu.Unlock()

	now := s.nowRFC3339()
	if !s.ModuleAvailable(ctx) {
		return LAPITargetView{}, s.failLAPIProbe(ctx, rec, cleanActor, "module_unavailable", "security module unavailable for LAPI probe", now, ErrModuleUnavailable)
	}
	if verr != nil || !ok || creds.BaseURL == "" {
		return LAPITargetView{}, s.failLAPIProbe(ctx, rec, cleanActor, "vault_unavailable", "vault credentials unavailable for LAPI probe", now, ErrVaultUnavailable)
	}
	validURL, uerr := s.validateLAPIBaseURL(creds.BaseURL)
	if uerr != nil {
		creds.BaseURL, creds.AuthToken = "", ""
		return LAPITargetView{}, s.failLAPIProbe(ctx, rec, cleanActor, "invalid_target", "stored LAPI target URL failed policy validation", now, ErrInvalidInput)
	}
	req := LAPIStatusRequest{BaseURL: validURL, AuthScheme: rec.AuthScheme, AuthToken: creds.AuthToken, Endpoint: rec.EndpointMode, TimeoutMS: 5000}
	creds.BaseURL, creds.AuthToken = "", ""
	var resp LAPIStatusResponse
	if err := s.callModule(ctx, "/v1/lapi-status", req, &resp, DefaultLAPITimeout); err != nil {
		return LAPITargetView{}, s.failLAPIProbe(ctx, rec, cleanActor, "module_unavailable", "security module call failed during LAPI probe", now, err)
	}
	errClass, reachable := clampLAPIErrorClass(resp.ErrorClass), resp.Reachable
	if !resp.OK {
		reachable, errClass = false, "bad_response"
	} else if !reachable && errClass == "" {
		errClass = "bad_response"
	}
	summaryJSON := "{}"
	if resp.Summary != nil {
		if raw, merr := json.Marshal(resp.Summary); merr == nil && len(raw) <= maxSummaryJSONBytes {
			summaryJSON = string(raw)
		}
	}
	if err := s.store.UpdateSecurityLAPIProbeAndFindingTx(ctx, cleanID, reachable, errClass, summaryJSON, now, makeLAPIFinding(rec, errClass, now)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return LAPITargetView{}, store.ErrNotFound
		}
		return LAPITargetView{}, err
	}
	status := "success"
	if !reachable {
		status = "error"
	}
	s.appendAudit(ctx, cleanActor, "security.lapi.probed", cleanID, status, "", "security LAPI probed", map[string]any{"reachable": reachable, "error_class": errClass})
	return s.GetLAPITarget(ctx, cleanID)
}
