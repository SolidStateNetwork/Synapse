package edgesvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxAdapterNameRunes = 120
	maxSummaryJSONBytes = 4096
)

var (
	validAdapterKinds          = map[string]bool{"traefik": true, "netbird": true, "adguard": true, "dns_api": true}
	validAuthSchemes           = map[string]bool{"none": true, "bearer": true, "basic": true}
	allowedAdapterErrorClasses = map[string]bool{
		"": true, "invalid_target": true, "blocked_address": true, "auth_error": true,
		"redirect_blocked": true, "timeout": true, "dns": true, "tls": true,
		"upstream_error": true, "bad_response": true,
		"module_unavailable": true, "vault_unavailable": true,
	}
)

type adapterVaultPayload struct {
	BaseURL      string `json:"base_url"`
	AuthToken    string `json:"auth_token,omitempty"`
	AuthUser     string `json:"auth_user,omitempty"`
	AuthPassword string `json:"auth_password,omitempty"`
}

func adapterVaultKey(id string) string {
	return "adapter:" + id
}

func clampAdapterErrorClass(raw string) string {
	clean := strings.TrimSpace(raw)
	if allowedAdapterErrorClasses[clean] {
		return clean
	}
	return "bad_response"
}

func (s *Service) validateAdapterBaseURL(raw string) (string, error) {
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
		if s.allowLoopbackAdapterHTTP && (host == "127.0.0.1" || host == "::1" || host == "localhost") {
			return strings.TrimSuffix(clean, "/"), nil
		}
		return "", ErrInvalidInput
	default:
		return "", ErrInvalidInput
	}
}

func hasWhitespace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func validateAdapterCreds(scheme string, p adapterVaultPayload) error {
	switch scheme {
	case "none":
		if p.AuthToken != "" || p.AuthUser != "" || p.AuthPassword != "" {
			return ErrInvalidInput
		}
	case "bearer":
		if p.AuthToken == "" || hasControl(p.AuthToken) || hasWhitespace(p.AuthToken) {
			return ErrInvalidInput
		}
		if p.AuthUser != "" || p.AuthPassword != "" {
			return ErrInvalidInput
		}
	case "basic":
		if strings.TrimSpace(p.AuthUser) == "" || hasControl(p.AuthUser) || strings.Contains(p.AuthUser, ":") {
			return ErrInvalidInput
		}
		if strings.TrimSpace(p.AuthPassword) == "" || hasControl(p.AuthPassword) {
			return ErrInvalidInput
		}
		if p.AuthToken != "" {
			return ErrInvalidInput
		}
	default:
		return ErrInvalidInput
	}
	return nil
}

func (s *Service) readAdapterVault(ctx context.Context, id string) (adapterVaultPayload, bool, error) {
	if s.secrets == nil {
		return adapterVaultPayload{}, false, ErrVaultUnavailable
	}
	raw, err := s.secrets.Get(ctx, VaultPurposeEdgeAdapters, VaultScopeEdge, adapterVaultKey(id))
	if errors.Is(err, store.ErrNotFound) {
		return adapterVaultPayload{}, false, nil
	}
	if err != nil {
		return adapterVaultPayload{}, false, ErrVaultUnavailable
	}
	defer clear(raw)
	var p adapterVaultPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return adapterVaultPayload{}, false, ErrVaultUnavailable
	}
	return p, true, nil
}

func (s *Service) writeAdapterVault(ctx context.Context, id string, p adapterVaultPayload) error {
	if s.secrets == nil {
		return ErrVaultUnavailable
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return ErrInvalidInput
	}
	defer clear(raw)
	if err := s.secrets.Set(ctx, VaultPurposeEdgeAdapters, VaultScopeEdge, adapterVaultKey(id), raw); err != nil {
		return ErrVaultUnavailable
	}
	return nil
}

func (s *Service) toAdapterView(ctx context.Context, rec store.EdgeAdapterTargetRecord) AdapterTargetView {
	view := AdapterTargetView{
		ID: rec.ID, TenantID: rec.TenantID, Name: rec.Name, Kind: rec.Kind,
		NodeID: rec.NodeID, AuthScheme: rec.AuthScheme, Enabled: rec.Enabled,
		LastReachable: rec.LastReachable, LastErrorClass: rec.LastErrorClass,
		LastCheckedAt: rec.LastCheckedAt, CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	}
	if rawSum := strings.TrimSpace(rec.LastSummaryJSON); rawSum != "" && rawSum != "{}" {
		var sum AdapterSummary
		if err := json.Unmarshal([]byte(rawSum), &sum); err == nil {
			view.LastSummary = &sum
		}
	}
	if p, ok, err := s.readAdapterVault(ctx, rec.ID); err == nil && ok {
		view.EndpointConfigured = p.BaseURL != ""
		view.CredentialsConfigured = p.AuthToken != "" || (p.AuthUser != "" && p.AuthPassword != "")
		p.BaseURL, p.AuthToken, p.AuthUser, p.AuthPassword = "", "", "", ""
	}
	return view
}

func validateAdapterMeta(in AdapterTargetInput) (id, name, kind, scheme, tenantID, nodeID, actor string, err error) {
	id, err = validateSlug(in.ID)
	if err != nil || hasControl(in.Name) {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	name = strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxAdapterNameRunes {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	kind = strings.ToLower(strings.TrimSpace(in.Kind))
	scheme = defaultStr(strings.ToLower(strings.TrimSpace(in.AuthScheme)), "none")
	if !validAdapterKinds[kind] || !validAuthSchemes[scheme] {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	tenantID = defaultStr(strings.TrimSpace(in.TenantID), "default")
	if hasControl(in.NodeID) {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	if nodeID, err = validateSlug(defaultStr(strings.TrimSpace(in.NodeID), "local-node")); err != nil {
		return "", "", "", "", "", "", "", ErrInvalidInput
	}
	if actor, err = validateActor(in.Actor); err != nil {
		return "", "", "", "", "", "", "", err
	}
	return id, name, kind, scheme, tenantID, nodeID, actor, nil
}

// CreateAdapterTarget validates config, writes secrets to Vault first, then inserts SQLite metadata.
func (s *Service) CreateAdapterTarget(ctx context.Context, in AdapterTargetInput) (AdapterTargetView, error) {
	id, name, kind, scheme, tenantID, nodeID, actor, err := validateAdapterMeta(in)
	if err != nil {
		return AdapterTargetView{}, err
	}
	if in.ClearCredentials && scheme != "none" {
		return AdapterTargetView{}, ErrInvalidInput
	}
	baseURL, err := s.validateAdapterBaseURL(in.BaseURL)
	if err != nil {
		return AdapterTargetView{}, err
	}
	payload := adapterVaultPayload{BaseURL: baseURL, AuthToken: in.AuthToken, AuthUser: in.AuthUser, AuthPassword: in.AuthPassword}
	if err := validateAdapterCreds(scheme, payload); err != nil {
		return AdapterTargetView{}, err
	}
	if s.secrets == nil {
		return AdapterTargetView{}, ErrVaultUnavailable
	}
	s.adapterMu.Lock()
	defer s.adapterMu.Unlock()
	if _, gerr := s.store.GetEdgeAdapterTarget(ctx, id); gerr == nil {
		return AdapterTargetView{}, ErrConflict
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return AdapterTargetView{}, gerr
	}
	if err := s.writeAdapterVault(ctx, id, payload); err != nil {
		return AdapterTargetView{}, err
	}
	now := s.nowRFC3339()
	rec := store.EdgeAdapterTargetRecord{
		ID: id, TenantID: tenantID, Name: name, Kind: kind, NodeID: nodeID,
		AuthScheme: scheme, Enabled: in.Enabled, LastSummaryJSON: "{}",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateEdgeAdapterTarget(ctx, rec); err != nil {
		if !errors.Is(err, store.ErrConflict) {
			_ = s.secrets.Delete(ctx, VaultScopeEdge, adapterVaultKey(id))
		}
		return AdapterTargetView{}, err
	}
	s.appendAudit(ctx, actor, "edge.adapter.created", id, "success", "", "edge adapter target created", map[string]any{
		"kind": kind, "auth_scheme": scheme, "enabled": in.Enabled,
	})
	return s.toAdapterView(ctx, rec), nil
}

// UpdateAdapterTarget updates config while preserving omitted write-only URL and credentials.
func (s *Service) UpdateAdapterTarget(ctx context.Context, in AdapterTargetInput) (AdapterTargetView, error) {
	id, name, kind, scheme, tenantID, nodeID, actor, err := validateAdapterMeta(in)
	if err != nil {
		return AdapterTargetView{}, err
	}
	s.adapterMu.Lock()
	defer s.adapterMu.Unlock()
	existing, err := s.store.GetEdgeAdapterTarget(ctx, id)
	if err != nil {
		return AdapterTargetView{}, err
	}
	return s.updateAdapterTargetLocked(ctx, existing, in, name, kind, scheme, tenantID, nodeID, actor)
}

func mergeOptString(dst *string, src *string) {
	if src != nil {
		*dst = *src
	}
}

// PatchAdapterTarget atomically reads, merges non-nil fields, and updates an adapter target under adapterMu.
func (s *Service) PatchAdapterTarget(ctx context.Context, in AdapterTargetPatchInput) (AdapterTargetView, error) {
	cleanID, err := validateSlug(in.ID)
	if err != nil {
		return AdapterTargetView{}, err
	}
	cleanActor, err := validateActor(in.Actor)
	if err != nil {
		return AdapterTargetView{}, err
	}
	s.adapterMu.Lock()
	defer s.adapterMu.Unlock()
	existing, err := s.store.GetEdgeAdapterTarget(ctx, cleanID)
	if err != nil {
		return AdapterTargetView{}, err
	}
	merged := AdapterTargetInput{
		ID: existing.ID, TenantID: existing.TenantID, Name: existing.Name, Kind: existing.Kind,
		NodeID: existing.NodeID, AuthScheme: existing.AuthScheme, ClearCredentials: in.ClearCredentials,
		Enabled: existing.Enabled, Actor: cleanActor,
	}
	mergeOptString(&merged.Name, in.Name)
	mergeOptString(&merged.NodeID, in.NodeID)
	mergeOptString(&merged.AuthScheme, in.AuthScheme)
	mergeOptString(&merged.BaseURL, in.BaseURL)
	mergeOptString(&merged.AuthToken, in.AuthToken)
	mergeOptString(&merged.AuthUser, in.AuthUser)
	mergeOptString(&merged.AuthPassword, in.AuthPassword)
	if in.Enabled != nil {
		merged.Enabled = *in.Enabled
	}
	_, name, kind, scheme, tenantID, nodeID, actor, err := validateAdapterMeta(merged)
	if err != nil {
		return AdapterTargetView{}, err
	}
	return s.updateAdapterTargetLocked(ctx, existing, merged, name, kind, scheme, tenantID, nodeID, actor)
}

func (s *Service) updateAdapterTargetLocked(ctx context.Context, existing store.EdgeAdapterTargetRecord, in AdapterTargetInput, name, kind, scheme, tenantID, nodeID, actor string) (AdapterTargetView, error) {
	oldPayload, ok, err := s.readAdapterVault(ctx, existing.ID)
	if err != nil {
		return AdapterTargetView{}, err
	}
	if !ok {
		return AdapterTargetView{}, ErrVaultUnavailable
	}
	newPayload := oldPayload
	if strings.TrimSpace(in.BaseURL) != "" {
		baseURL, uerr := s.validateAdapterBaseURL(in.BaseURL)
		if uerr != nil {
			return AdapterTargetView{}, uerr
		}
		newPayload.BaseURL = baseURL
	}
	newCredProvided := in.AuthToken != "" || in.AuthUser != "" || in.AuthPassword != ""
	switch {
	case in.ClearCredentials && !newCredProvided:
		if scheme != "none" {
			return AdapterTargetView{}, ErrInvalidInput
		}
		newPayload.AuthToken, newPayload.AuthUser, newPayload.AuthPassword = "", "", ""
	case newCredProvided:
		newPayload.AuthToken, newPayload.AuthUser, newPayload.AuthPassword = in.AuthToken, in.AuthUser, in.AuthPassword
	case scheme == "none":
		newPayload.AuthToken, newPayload.AuthUser, newPayload.AuthPassword = "", "", ""
	}
	if err := validateAdapterCreds(scheme, newPayload); err != nil {
		return AdapterTargetView{}, err
	}
	if err := s.writeAdapterVault(ctx, existing.ID, newPayload); err != nil {
		return AdapterTargetView{}, err
	}
	updated := existing
	updated.TenantID, updated.Name, updated.Kind = tenantID, name, kind
	updated.NodeID, updated.AuthScheme, updated.Enabled = nodeID, scheme, in.Enabled
	updated.UpdatedAt = s.nowRFC3339()
	if err := s.store.UpdateEdgeAdapterTarget(ctx, updated); err != nil {
		if rerr := s.writeAdapterVault(ctx, existing.ID, oldPayload); rerr != nil {
			s.appendAudit(ctx, actor, "edge.adapter.vault_restore_failed", existing.ID, "error", "", "failed restoring vault secret after DB update error", map[string]any{"kind": kind})
		}
		return AdapterTargetView{}, err
	}
	s.appendAudit(ctx, actor, "edge.adapter.updated", existing.ID, "success", "", "edge adapter target updated", map[string]any{
		"kind": kind, "auth_scheme": scheme, "enabled": in.Enabled,
	})
	return s.toAdapterView(ctx, updated), nil
}

// DeleteAdapterTarget removes DB metadata and its Vault entry (tolerating already-absent secrets).
func (s *Service) DeleteAdapterTarget(ctx context.Context, id, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	s.adapterMu.Lock()
	defer s.adapterMu.Unlock()
	if err := s.store.DeleteEdgeAdapterTarget(ctx, cleanID); err != nil {
		return err
	}
	if s.secrets != nil {
		if derr := s.secrets.Delete(ctx, VaultScopeEdge, adapterVaultKey(cleanID)); derr != nil && !errors.Is(derr, store.ErrNotFound) {
			return ErrVaultUnavailable
		}
	}
	s.appendAudit(ctx, cleanActor, "edge.adapter.deleted", cleanID, "success", "", "edge adapter target deleted", map[string]any{})
	return nil
}

// GetAdapterTarget returns a secret-free, URL-free adapter target view.
func (s *Service) GetAdapterTarget(ctx context.Context, id string) (AdapterTargetView, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return AdapterTargetView{}, err
	}
	rec, err := s.store.GetEdgeAdapterTarget(ctx, cleanID)
	if err != nil {
		return AdapterTargetView{}, err
	}
	return s.toAdapterView(ctx, rec), nil
}

// ListAdapterTargets lists secret-free adapter target views optionally filtered by kind.
func (s *Service) ListAdapterTargets(ctx context.Context, kind string, limit int) ([]AdapterTargetView, error) {
	recs, err := s.store.ListEdgeAdapterTargets(ctx, strings.ToLower(strings.TrimSpace(kind)), limit)
	if err != nil {
		return nil, err
	}
	out := make([]AdapterTargetView, 0, len(recs))
	for _, r := range recs {
		out = append(out, s.toAdapterView(ctx, r))
	}
	return out, nil
}

// ProbeAdapterTarget checks reachability via POST /v1/adapter-status and persists sanitized results.
func (s *Service) ProbeAdapterTarget(ctx context.Context, id, actor string) (AdapterTargetView, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return AdapterTargetView{}, err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return AdapterTargetView{}, err
	}
	rec, err := s.store.GetEdgeAdapterTarget(ctx, cleanID)
	if err != nil {
		return AdapterTargetView{}, err
	}
	now := s.nowRFC3339()
	if !s.ModuleAvailable(ctx) {
		_ = s.store.UpdateEdgeAdapterProbeResult(ctx, cleanID, false, "module_unavailable", "{}", now)
		s.appendAudit(ctx, cleanActor, "edge.adapter.probed", cleanID, "error", "", "edge module unavailable for adapter probe", map[string]any{"error_class": "module_unavailable"})
		return AdapterTargetView{}, ErrModuleUnavailable
	}
	creds, ok, verr := s.readAdapterVault(ctx, cleanID)
	if verr != nil || !ok || creds.BaseURL == "" {
		_ = s.store.UpdateEdgeAdapterProbeResult(ctx, cleanID, false, "vault_unavailable", "{}", now)
		s.appendAudit(ctx, cleanActor, "edge.adapter.probed", cleanID, "error", "", "vault credentials unavailable for adapter probe", map[string]any{"error_class": "vault_unavailable"})
		return AdapterTargetView{}, ErrVaultUnavailable
	}
	req := AdapterStatusRequest{
		Kind: rec.Kind, BaseURL: creds.BaseURL, AuthScheme: rec.AuthScheme,
		AuthToken: creds.AuthToken, AuthUser: creds.AuthUser, AuthPassword: creds.AuthPassword, TimeoutMS: 5000,
	}
	creds.BaseURL, creds.AuthToken, creds.AuthUser, creds.AuthPassword = "", "", "", ""
	var resp AdapterStatusResponse
	if err := s.callModule(ctx, "/v1/adapter-status", req, &resp, DefaultAdapterTimeout); err != nil {
		_ = s.store.UpdateEdgeAdapterProbeResult(ctx, cleanID, false, "module_unavailable", "{}", now)
		s.appendAudit(ctx, cleanActor, "edge.adapter.probed", cleanID, "error", "", "edge module call failed during adapter probe", map[string]any{"error_class": "module_unavailable"})
		return AdapterTargetView{}, err
	}
	errClass, reachable := clampAdapterErrorClass(resp.ErrorClass), resp.Reachable
	if !resp.OK {
		reachable, errClass = false, "bad_response"
	}
	summaryJSON := "{}"
	if resp.Summary != nil {
		if raw, merr := json.Marshal(resp.Summary); merr == nil && len(raw) <= maxSummaryJSONBytes {
			summaryJSON = string(raw)
		}
	}
	if err := s.store.UpdateEdgeAdapterProbeResult(ctx, cleanID, reachable, errClass, summaryJSON, now); err != nil {
		return AdapterTargetView{}, err
	}
	status := "success"
	if !reachable {
		status = "error"
	}
	s.appendAudit(ctx, cleanActor, "edge.adapter.probed", cleanID, status, "", "edge adapter probed", map[string]any{"kind": rec.Kind, "reachable": reachable, "error_class": errClass})
	return s.GetAdapterTarget(ctx, cleanID)
}
