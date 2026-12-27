package cockpitsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type storedGatewaySecret struct {
	ID                string `json:"id"`
	Kind              string `json:"kind"`
	DisplayName       string `json:"display_name"`
	BaseURL           string `json:"base_url"`
	APIKey            string `json:"api_key"`
	AllowLoopbackHTTP bool   `json:"allow_loopback_http"`
	Enabled           bool   `json:"enabled"`
	UpdatedAt         string `json:"updated_at"`
}

// GatewayView is the public secret-free/URL-free representation returned by HTTP APIs.
type GatewayView struct {
	ID                string                     `json:"id"`
	Kind              string                     `json:"kind"`
	DisplayName       string                     `json:"display_name"`
	HasAPIKey         bool                       `json:"has_api_key"`
	AllowLoopbackHTTP bool                       `json:"allow_loopback_http"`
	Enabled           bool                       `json:"enabled"`
	UpdatedAt         string                     `json:"updated_at"`
	LastCheck         *store.CockpitGatewayCheck `json:"last_check,omitempty"`
}

// GatewayInput creates or updates a Vault-backed LiteLLM/Bifrost gateway target.
// Blank BaseURL/APIKey on PATCH preserve existing Vault values.
type GatewayInput struct {
	ID                string `json:"id"`
	Kind              string `json:"kind"`
	DisplayName       string `json:"display_name"`
	BaseURL           string `json:"base_url"`
	APIKey            string `json:"api_key"`
	AllowLoopbackHTTP *bool  `json:"allow_loopback_http"`
	Enabled           *bool  `json:"enabled"`
}

// GatewayProbeOutcome combines the live probe result with its persisted SQLite check record.
type GatewayProbeOutcome struct {
	Result GatewayProbeResult        `json:"result"`
	Check  store.CockpitGatewayCheck `json:"check"`
}

func (s *Service) readGateway(ctx context.Context, id string) (storedGatewaySecret, error) {
	if s.secrets == nil {
		return storedGatewaySecret{}, ErrVaultUnavailable
	}
	raw, err := s.secrets.Get(ctx, VaultPurposeGateways, VaultScopeGateways, VaultGatewayPrefix+id)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return storedGatewaySecret{}, ErrNotFound
		}
		return storedGatewaySecret{}, fmt.Errorf("cockpit: read gateway: %w", err)
	}
	defer clear(raw)
	var rec storedGatewaySecret
	if err := json.Unmarshal(raw, &rec); err != nil {
		return storedGatewaySecret{}, fmt.Errorf("cockpit: corrupt gateway record: %w", err)
	}
	return rec, nil
}

func (s *Service) writeGateway(ctx context.Context, rec storedGatewaySecret) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	defer clear(raw)
	return s.secrets.Set(ctx, VaultPurposeGateways, VaultScopeGateways, VaultGatewayPrefix+rec.ID, raw)
}

func toGatewayView(rec storedGatewaySecret, last *store.CockpitGatewayCheck) GatewayView {
	return GatewayView{
		ID:                rec.ID,
		Kind:              rec.Kind,
		DisplayName:       rec.DisplayName,
		HasAPIKey:         strings.TrimSpace(rec.APIKey) != "",
		AllowLoopbackHTTP: rec.AllowLoopbackHTTP,
		Enabled:           rec.Enabled,
		UpdatedAt:         rec.UpdatedAt,
		LastCheck:         last,
	}
}

// CreateGateway validates and stores a new Vault-backed LiteLLM/Bifrost gateway.
func (s *Service) CreateGateway(ctx context.Context, actor string, in GatewayInput) (GatewayView, error) {
	if s.secrets == nil {
		return GatewayView{}, ErrVaultUnavailable
	}
	s.gatewayMu.Lock()
	defer s.gatewayMu.Unlock()

	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind != GatewayKindLiteLLM && kind != GatewayKindBifrost {
		return GatewayView{}, fmt.Errorf("%w: kind must be litellm or bifrost", ErrInvalidInput)
	}
	display, err := sanitizeDisplayName(in.DisplayName)
	if err != nil || display == "" {
		if err != nil {
			return GatewayView{}, err
		}
		return GatewayView{}, fmt.Errorf("%w: display_name required", ErrInvalidInput)
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = randomID("gw")
	} else if !isValidSlug(id) {
		return GatewayView{}, fmt.Errorf("%w: invalid gateway id", ErrInvalidInput)
	}
	keys, err := s.secrets.ListKeys(ctx, VaultScopeGateways)
	if err != nil {
		return GatewayView{}, err
	}
	gwCount := 0
	for _, k := range keys {
		if k == VaultGatewayPrefix+id {
			return GatewayView{}, ErrConflict
		}
		if strings.HasPrefix(k, VaultGatewayPrefix) {
			gwCount++
		}
	}
	if gwCount >= MaxGateways {
		return GatewayView{}, ErrCapExceeded
	}
	allowLB := false
	if in.AllowLoopbackHTTP != nil {
		allowLB = *in.AllowLoopbackHTTP && s.allowLoopbackHTTP
		if *in.AllowLoopbackHTTP && !s.allowLoopbackHTTP {
			return GatewayView{}, fmt.Errorf("%w: loopback HTTP opt-in disabled", ErrInvalidInput)
		}
	}
	baseURL := strings.TrimSpace(in.BaseURL)
	if _, _, vErr := ValidateGatewayBaseURL(baseURL, allowLB); vErr != nil {
		if errors.Is(vErr, probeguard.ErrBlocked) {
			return GatewayView{}, fmt.Errorf("%w: blocked gateway address", ErrInvalidInput)
		}
		return GatewayView{}, fmt.Errorf("%w: invalid gateway base url", ErrInvalidInput)
	}
	if hasControlOrInvalidUTF8(in.APIKey) {
		return GatewayView{}, fmt.Errorf("%w: invalid api key", ErrInvalidInput)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	rec := storedGatewaySecret{
		ID:                id,
		Kind:              kind,
		DisplayName:       display,
		BaseURL:           baseURL,
		APIKey:            strings.TrimSpace(in.APIKey),
		AllowLoopbackHTTP: allowLB,
		Enabled:           enabled,
		UpdatedAt:         s.nowRFC3339(),
	}
	if err := s.writeGateway(ctx, rec); err != nil {
		return GatewayView{}, err
	}
	s.appendAudit(ctx, actor, "cockpit.gateway.create", rec.ID, "ok", map[string]any{
		"kind":         rec.Kind,
		"display_name": rec.DisplayName,
		"has_api_key":  rec.APIKey != "",
	})
	return toGatewayView(rec, nil), nil
}

// PatchGateway updates mutable fields while preserving blank write-only BaseURL/APIKey values.
func (s *Service) PatchGateway(ctx context.Context, actor, id string, in GatewayInput) (GatewayView, error) {
	if s.secrets == nil {
		return GatewayView{}, ErrVaultUnavailable
	}
	if !isValidSlug(id) {
		return GatewayView{}, fmt.Errorf("%w: invalid gateway id", ErrInvalidInput)
	}
	s.gatewayMu.Lock()
	defer s.gatewayMu.Unlock()

	rec, err := s.readGateway(ctx, id)
	if err != nil {
		return GatewayView{}, err
	}
	if in.ID != "" && strings.TrimSpace(in.ID) != id {
		return GatewayView{}, fmt.Errorf("%w: gateway id is immutable", ErrInvalidInput)
	}
	if in.Kind != "" && strings.ToLower(strings.TrimSpace(in.Kind)) != rec.Kind {
		return GatewayView{}, fmt.Errorf("%w: gateway kind is immutable", ErrInvalidInput)
	}
	if in.DisplayName != "" && strings.TrimSpace(in.DisplayName) == "" {
		return GatewayView{}, fmt.Errorf("%w: display_name cannot be blank", ErrInvalidInput)
	}
	if in.BaseURL != "" && strings.TrimSpace(in.BaseURL) == "" {
		return GatewayView{}, fmt.Errorf("%w: base_url cannot be blank", ErrInvalidInput)
	}
	if strings.TrimSpace(in.DisplayName) != "" {
		display, dErr := sanitizeDisplayName(in.DisplayName)
		if dErr != nil {
			return GatewayView{}, dErr
		}
		rec.DisplayName = display
	}
	if in.AllowLoopbackHTTP != nil {
		if *in.AllowLoopbackHTTP && !s.allowLoopbackHTTP {
			return GatewayView{}, fmt.Errorf("%w: loopback HTTP opt-in disabled", ErrInvalidInput)
		}
		rec.AllowLoopbackHTTP = *in.AllowLoopbackHTTP
	}
	if in.APIKey != "" && strings.TrimSpace(in.APIKey) == "" {
		return GatewayView{}, fmt.Errorf("%w: api_key cannot be blank", ErrInvalidInput)
	}
	if strings.TrimSpace(in.BaseURL) != "" {
		candidate := strings.TrimSpace(in.BaseURL)
		if _, _, vErr := ValidateGatewayBaseURL(candidate, rec.AllowLoopbackHTTP && s.allowLoopbackHTTP); vErr != nil {
			return GatewayView{}, fmt.Errorf("%w: invalid gateway base url", ErrInvalidInput)
		}
		rec.BaseURL = candidate
	}
	if strings.TrimSpace(in.APIKey) != "" {
		if hasControlOrInvalidUTF8(in.APIKey) {
			return GatewayView{}, fmt.Errorf("%w: invalid api key", ErrInvalidInput)
		}
		rec.APIKey = strings.TrimSpace(in.APIKey)
	}
	if in.Enabled != nil {
		rec.Enabled = *in.Enabled
	}
	// Re-validate effective BaseURL after any AllowLoopbackHTTP downgrade.
	if _, _, vErr := ValidateGatewayBaseURL(rec.BaseURL, rec.AllowLoopbackHTTP && s.allowLoopbackHTTP); vErr != nil {
		return GatewayView{}, fmt.Errorf("%w: invalid gateway base url", ErrInvalidInput)
	}
	rec.UpdatedAt = s.nowRFC3339()
	if err := s.writeGateway(ctx, rec); err != nil {
		return GatewayView{}, err
	}
	s.appendAudit(ctx, actor, "cockpit.gateway.update", rec.ID, "ok", map[string]any{
		"kind":        rec.Kind,
		"has_api_key": rec.APIKey != "",
		"enabled":     rec.Enabled,
	})
	checks, _ := s.store.ListCockpitGatewayChecks(ctx, rec.ID, 1)
	var last *store.CockpitGatewayCheck
	if len(checks) > 0 {
		last = &checks[0]
	}
	return toGatewayView(rec, last), nil
}

// DeleteGateway removes a Vault gateway entry.
func (s *Service) DeleteGateway(ctx context.Context, actor, id string) error {
	if s.secrets == nil {
		return ErrVaultUnavailable
	}
	if !isValidSlug(id) {
		return fmt.Errorf("%w: invalid gateway id", ErrInvalidInput)
	}
	s.gatewayMu.Lock()
	defer s.gatewayMu.Unlock()
	if _, err := s.readGateway(ctx, id); err != nil {
		return err
	}
	if err := s.secrets.Delete(ctx, VaultScopeGateways, VaultGatewayPrefix+id); err != nil {
		return err
	}
	s.appendAudit(ctx, actor, "cockpit.gateway.delete", id, "ok", nil)
	return nil
}

// ListGateways returns secret-free/URL-free views of registered gateways with their latest check.
func (s *Service) ListGateways(ctx context.Context) ([]GatewayView, error) {
	if s.secrets == nil {
		return []GatewayView{}, nil
	}
	s.gatewayMu.Lock()
	keys, err := s.secrets.ListKeys(ctx, VaultScopeGateways)
	if err != nil {
		s.gatewayMu.Unlock()
		return nil, err
	}
	recs := make([]storedGatewaySecret, 0, len(keys))
	for _, k := range keys {
		if !strings.HasPrefix(k, VaultGatewayPrefix) {
			continue
		}
		id := strings.TrimPrefix(k, VaultGatewayPrefix)
		rec, rErr := s.readGateway(ctx, id)
		if rErr != nil {
			continue
		}
		recs = append(recs, rec)
	}
	s.gatewayMu.Unlock()
	out := make([]GatewayView, 0, len(recs))
	for _, rec := range recs {
		checks, _ := s.store.ListCockpitGatewayChecks(ctx, rec.ID, 1)
		var last *store.CockpitGatewayCheck
		if len(checks) > 0 {
			last = &checks[0]
		}
		out = append(out, toGatewayView(rec, last))
	}
	slices.SortFunc(out, func(a, b GatewayView) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// ListGatewayChecks returns recent persisted gateway checks newest first.
func (s *Service) ListGatewayChecks(ctx context.Context, gatewayID string, limit int) ([]store.CockpitGatewayCheck, error) {
	return s.store.ListCockpitGatewayChecks(ctx, strings.TrimSpace(gatewayID), limit)
}

// ProbeRegisteredGateway executes a read-only /health + /v1/models check on an enabled Vault-stored gateway
// using DefaultGatewayTimeout and persists a secret-free/URL-free check row in cockpit_gateway_checks.
func (s *Service) ProbeRegisteredGateway(ctx context.Context, actor, id string) (GatewayProbeOutcome, error) {
	return s.ProbeRegisteredGatewayWithTimeout(ctx, actor, id, 0)
}

// ProbeRegisteredGatewayWithTimeout verifies an enabled Vault-backed gateway with an optional timeout override (ms).
func (s *Service) ProbeRegisteredGatewayWithTimeout(ctx context.Context, actor, id string, timeoutMS int) (GatewayProbeOutcome, error) {
	if s.secrets == nil {
		return GatewayProbeOutcome{}, ErrVaultUnavailable
	}
	if !isValidSlug(id) {
		return GatewayProbeOutcome{}, fmt.Errorf("%w: invalid gateway id", ErrInvalidInput)
	}
	s.gatewayMu.Lock()
	rec, err := s.readGateway(ctx, id)
	s.gatewayMu.Unlock()
	if err != nil {
		return GatewayProbeOutcome{}, err
	}
	if !rec.Enabled {
		return GatewayProbeOutcome{}, ErrGatewayDisabled
	}
	if timeoutMS <= 0 {
		timeoutMS = DefaultGatewayTimeout
	}
	var keyBytes []byte
	if rec.APIKey != "" {
		keyBytes = []byte(rec.APIKey)
	}
	allowLB := rec.AllowLoopbackHTTP && s.allowLoopbackHTTP
	res := ProbeGateway(ctx, GatewayProbeRequest{
		Kind:              rec.Kind,
		BaseURL:           rec.BaseURL,
		APIKey:            keyBytes,
		TimeoutMS:         timeoutMS,
		AllowLoopbackHTTP: allowLB,
	}, GatewayVerifierConfig{Lookup: s.lookup, Now: s.now})

	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return GatewayProbeOutcome{}, err
	}
	check, err := s.store.InsertCockpitGatewayCheckTx(ctx, tx, store.CockpitGatewayCheck{
		ID:           randomID("gwc"),
		GatewayID:    rec.ID,
		GatewayKind:  rec.Kind,
		DisplayName:  rec.DisplayName,
		Reachable:    res.Reachable,
		HealthStatus: res.HealthStatus,
		ModelsStatus: res.ModelsStatus,
		LatencyMS:    res.LatencyMS,
		ModelCount:   res.ModelCount,
		ErrorClass:   res.ErrorClass,
		CheckedAt:    s.nowRFC3339(),
	})
	if err != nil {
		_ = tx.Rollback()
		return GatewayProbeOutcome{}, err
	}
	if _, _, pErr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
		TenantID: "default",
		Topic:    "cockpit.gateway.checked",
		Payload: map[string]any{
			"gateway_id":  rec.ID,
			"kind":        rec.Kind,
			"ok":          res.OK,
			"reachable":   res.Reachable,
			"error_class": res.ErrorClass,
			"model_count": res.ModelCount,
		},
	}); pErr != nil {
		_ = tx.Rollback()
		return GatewayProbeOutcome{}, pErr
	}
	if err := tx.Commit(); err != nil {
		return GatewayProbeOutcome{}, err
	}
	resultLabel := "ok"
	if !res.OK {
		resultLabel = "failed"
	}
	s.appendAudit(ctx, actor, "cockpit.gateway.probe", rec.ID, resultLabel, map[string]any{
		"kind":        rec.Kind,
		"reachable":   res.Reachable,
		"error_class": res.ErrorClass,
		"model_count": res.ModelCount,
	})
	return GatewayProbeOutcome{Result: res, Check: check}, nil
}
