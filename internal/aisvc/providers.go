package aisvc

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type storedProviderEnvelope struct {
	ID                      string  `json:"id"`
	Kind                    string  `json:"kind"`
	BaseURL                 string  `json:"base_url"`
	BaseURLHost             string  `json:"base_url_host"`
	Model                   string  `json:"model"`
	APIKey                  string  `json:"api_key,omitempty"`
	Priority                int     `json:"priority"`
	Enabled                 bool    `json:"enabled"`
	TimeoutMS               int     `json:"timeout_ms,omitempty"`
	MaxRetries              *int    `json:"max_retries,omitempty"`
	InputCostPerMillionUSD  float64 `json:"input_cost_per_million_usd,omitempty"`
	OutputCostPerMillionUSD float64 `json:"output_cost_per_million_usd,omitempty"`
	UpdatedAt               string  `json:"updated_at"`
}

func (env storedProviderEnvelope) toStatus() ProviderStatus {
	return ProviderStatus{
		ID:               env.ID,
		Kind:             env.Kind,
		BaseURLHost:      env.BaseURLHost,
		Model:            env.Model,
		Priority:         env.Priority,
		Enabled:          env.Enabled,
		APIKeyConfigured: env.APIKey != "",
		UpdatedAt:        env.UpdatedAt,
	}
}

func (env storedProviderEnvelope) toWireTarget() wireProviderTarget {
	return wireProviderTarget{
		ID:                      env.ID,
		Kind:                    env.Kind,
		BaseURL:                 env.BaseURL,
		Model:                   env.Model,
		APIKey:                  env.APIKey,
		TimeoutMS:               env.TimeoutMS,
		MaxRetries:              env.MaxRetries,
		InputCostPerMillionUSD:  env.InputCostPerMillionUSD,
		OutputCostPerMillionUSD: env.OutputCostPerMillionUSD,
	}
}

func validateProviderInput(in ProviderInput) (string, error) {
	if err := ValidateID(in.ID); err != nil {
		return "", err
	}
	if in.Kind != ProviderOpenAICompat && in.Kind != ProviderAnthropic {
		return "", ErrInvalidInput
	}
	rawURL := strings.TrimSpace(in.BaseURL)
	if hasControl(rawURL) || strings.ContainsAny(rawURL, " \t") {
		return "", ErrInvalidInput
	}
	if err := probeguard.ValidateTargetURL(rawURL); err != nil {
		return "", ErrInvalidInput
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", ErrInvalidInput
	}
	if _, err := probeguard.CheckLiteral(parsed.Hostname()); err != nil {
		return "", ErrInvalidInput
	}
	model := strings.TrimSpace(in.Model)
	if model == "" || len(model) > 128 || hasControl(model) {
		return "", ErrInvalidInput
	}
	if hasControl(in.APIKey) || strings.ContainsAny(in.APIKey, " \t") {
		return "", ErrInvalidInput
	}
	if in.Priority < 0 || in.Priority > 10000 {
		return "", ErrInvalidInput
	}
	if in.TimeoutMS != 0 && (in.TimeoutMS < MinProviderTimeoutMS || in.TimeoutMS > MaxProviderTimeoutMS) {
		return "", ErrInvalidInput
	}
	if in.MaxRetries != nil && (*in.MaxRetries < 0 || *in.MaxRetries > MaxRetriesLimit) {
		return "", ErrInvalidInput
	}
	if !isNonNegativeFinite(in.InputCostPerMillionUSD) || !isNonNegativeFinite(in.OutputCostPerMillionUSD) {
		return "", ErrInvalidInput
	}
	return parsed.Host, nil
}

func isNonNegativeFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// SetProvider validates and stores an AI provider config encrypted in Vault under
// scope "ai" and purpose "module:ai:providers". Returns only secret-free ProviderStatus.
// Leaving APIKey empty without ClearAPIKey preserves the existing encrypted key on update.
func (s *Service) SetProvider(ctx context.Context, actor string, in ProviderInput) (ProviderStatus, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return ProviderStatus{}, err
	}
	host, err := validateProviderInput(in)
	if err != nil {
		return ProviderStatus{}, err
	}
	if isNilInterface(s.secrets) {
		return ProviderStatus{}, ErrSecretsUnavailable
	}

	s.providerMu.Lock()
	defer s.providerMu.Unlock()

	existingList, err := s.loadAllProvidersLocked(ctx)
	if err != nil {
		return ProviderStatus{}, err
	}
	var existing *storedProviderEnvelope
	activeCount := 0
	for i := range existingList {
		if existingList[i].ID == in.ID {
			cp := existingList[i]
			existing = &cp
		} else if existingList[i].Enabled {
			activeCount++
		}
	}
	if in.Enabled && activeCount >= MaxActiveProviders {
		return ProviderStatus{}, ErrCapacity
	}

	apiKey := in.APIKey
	switch {
	case in.ClearAPIKey:
		apiKey = ""
	case apiKey == "" && existing != nil:
		apiKey = existing.APIKey
	}

	timeoutMS := in.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = DefaultProviderTimeoutMS
	}
	updatedAt := stamp(s.clock())
	env := storedProviderEnvelope{
		ID:                      in.ID,
		Kind:                    in.Kind,
		BaseURL:                 strings.TrimSpace(in.BaseURL),
		BaseURLHost:             host,
		Model:                   strings.TrimSpace(in.Model),
		APIKey:                  apiKey,
		Priority:                in.Priority,
		Enabled:                 in.Enabled,
		TimeoutMS:               timeoutMS,
		MaxRetries:              in.MaxRetries,
		InputCostPerMillionUSD:  in.InputCostPerMillionUSD,
		OutputCostPerMillionUSD: in.OutputCostPerMillionUSD,
		UpdatedAt:               updatedAt,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return ProviderStatus{}, err
	}
	defer clear(raw)

	if err := s.secrets.Set(ctx, PurposeAIProviders, ScopeAI, env.ID, raw); err != nil {
		return ProviderStatus{}, err
	}
	if err := s.auditAction(ctx, cleanActor, "ai.provider.configured", env.ID, "AI provider configured", map[string]any{
		"provider_id": env.ID,
		"kind":        env.Kind,
		"enabled":     env.Enabled,
		"priority":    env.Priority,
	}); err != nil {
		return ProviderStatus{}, err
	}
	return env.toStatus(), nil
}

// GetProvider returns secret-free metadata for a single configured provider.
func (s *Service) GetProvider(ctx context.Context, id string) (ProviderStatus, error) {
	if err := ValidateID(id); err != nil {
		return ProviderStatus{}, err
	}
	if isNilInterface(s.secrets) {
		return ProviderStatus{}, ErrSecretsUnavailable
	}
	env, err := s.loadProvider(ctx, id)
	if err != nil {
		return ProviderStatus{}, err
	}
	return env.toStatus(), nil
}

// ListProviders returns all configured providers sorted by Priority ASC, ID ASC without secrets.
func (s *Service) ListProviders(ctx context.Context) ([]ProviderStatus, error) {
	if isNilInterface(s.secrets) {
		return nil, ErrSecretsUnavailable
	}
	envs, err := s.loadAllProvidersLocked(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProviderStatus, 0, len(envs))
	for _, env := range envs {
		out = append(out, env.toStatus())
	}
	return out, nil
}

// DeleteProvider removes an encrypted provider configuration from Vault and records an audit entry.
func (s *Service) DeleteProvider(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	if isNilInterface(s.secrets) {
		return ErrSecretsUnavailable
	}

	s.providerMu.Lock()
	defer s.providerMu.Unlock()

	if err := s.secrets.Delete(ctx, ScopeAI, id); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "ai.provider.deleted", id, "AI provider deleted", map[string]any{
		"provider_id": id,
	})
}

func (s *Service) loadProvider(ctx context.Context, id string) (storedProviderEnvelope, error) {
	raw, err := s.secrets.Get(ctx, PurposeAIProviders, ScopeAI, id)
	if err != nil {
		return storedProviderEnvelope{}, err
	}
	defer clear(raw)
	var env storedProviderEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return storedProviderEnvelope{}, err
	}
	return env, nil
}

func (s *Service) loadAllProvidersLocked(ctx context.Context) ([]storedProviderEnvelope, error) {
	keys, err := s.secrets.ListKeys(ctx, ScopeAI)
	if err != nil {
		return nil, err
	}
	envs := make([]storedProviderEnvelope, 0, len(keys))
	for _, key := range keys {
		env, getErr := s.loadProvider(ctx, key)
		if errors.Is(getErr, store.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return nil, getErr
		}
		envs = append(envs, env)
	}
	sort.Slice(envs, func(i, j int) bool {
		if envs[i].Priority != envs[j].Priority {
			return envs[i].Priority < envs[j].Priority
		}
		return envs[i].ID < envs[j].ID
	})
	return envs, nil
}

// loadOrderedActiveTargets loads enabled providers sorted by priority and collects their API keys for redaction.
func (s *Service) loadOrderedActiveTargets(ctx context.Context) ([]wireProviderTarget, []string, time.Duration, error) {
	if isNilInterface(s.secrets) {
		return nil, nil, 0, ErrSecretsUnavailable
	}
	envs, err := s.loadAllProvidersLocked(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	targets := make([]wireProviderTarget, 0, MaxActiveProviders)
	keys := make([]string, 0, MaxActiveProviders)
	var totalBudget time.Duration
	for _, env := range envs {
		if !env.Enabled {
			continue
		}
		targets = append(targets, env.toWireTarget())
		if env.APIKey != "" {
			keys = append(keys, env.APIKey)
		}
		perMS := env.TimeoutMS
		if perMS <= 0 {
			perMS = DefaultProviderTimeoutMS
		}
		retries := 1
		if env.MaxRetries != nil {
			retries = *env.MaxRetries
		}
		totalBudget += time.Duration(perMS*(retries+1)) * time.Millisecond
		if len(targets) >= MaxActiveProviders {
			break
		}
	}
	if len(targets) == 0 {
		return nil, nil, 0, ErrNoProvidersConfigured
	}
	budget := totalBudget + CallTimeoutPad
	if budget < DefaultCallTimeout {
		budget = DefaultCallTimeout
	}
	return targets, keys, budget, nil
}
