package aisvc

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func validateScope(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if err := ValidateID(clean); err != nil {
		return "", err
	}
	return clean, nil
}

// SetBudget validates, upserts, and audits an AI budget/rate-limit policy.
// Zero values leave the corresponding dimension unlimited.
func (s *Service) SetBudget(ctx context.Context, actor string, in BudgetInput) (Budget, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return Budget{}, err
	}
	scope, err := validateScope(in.Scope)
	if err != nil {
		return Budget{}, err
	}
	if in.MaxTokensDaily < 0 || in.MaxRequestsPerMin < 0 || !isNonNegativeFinite(in.MaxCostUSDDaily) {
		return Budget{}, ErrInvalidInput
	}
	rec := Budget{
		Scope:             scope,
		MaxTokensDaily:    in.MaxTokensDaily,
		MaxCostUSDDaily:   in.MaxCostUSDDaily,
		MaxRequestsPerMin: in.MaxRequestsPerMin,
		Enabled:           in.Enabled,
		UpdatedAt:         stamp(s.clock()),
	}
	if err := s.store.UpsertAIBudget(ctx, rec); err != nil {
		return Budget{}, err
	}
	if err := s.auditAction(ctx, cleanActor, "ai.budget.updated", scope, "AI budget policy updated", map[string]any{
		"scope":                scope,
		"enabled":              rec.Enabled,
		"max_tokens_daily":     rec.MaxTokensDaily,
		"max_requests_per_min": rec.MaxRequestsPerMin,
	}); err != nil {
		return Budget{}, err
	}
	return s.store.GetAIBudget(ctx, scope)
}

// GetBudget returns a single budget policy by scope.
func (s *Service) GetBudget(ctx context.Context, scope string) (Budget, error) {
	clean, err := validateScope(scope)
	if err != nil {
		return Budget{}, err
	}
	return s.store.GetAIBudget(ctx, clean)
}

// ListBudgets returns all configured AI budget policies ordered by scope ascending.
func (s *Service) ListBudgets(ctx context.Context) ([]Budget, error) {
	return s.store.ListAIBudgets(ctx)
}

// DeleteBudget removes a budget policy by scope and appends an audit entry.
func (s *Service) DeleteBudget(ctx context.Context, actor, scope string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	clean, err := validateScope(scope)
	if err != nil {
		return err
	}
	if err := s.store.DeleteAIBudget(ctx, clean); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "ai.budget.deleted", clean, "AI budget policy deleted", map[string]any{
		"scope": clean,
	})
}

// CheckBudget enforces enabled ai_budgets policies for both "global" and scope.
// Returns ErrRateLimited on per-minute cap or ErrBudgetExceeded on daily UTC token/cost cap.
func (s *Service) CheckBudget(ctx context.Context, scope string) error {
	cleanScope, err := validateScope(scope)
	if err != nil {
		return err
	}
	now := s.clock().UTC()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	minStart := now.Add(-time.Minute).Format(time.RFC3339Nano)

	scopes := []string{ScopeGlobal}
	if cleanScope != ScopeGlobal {
		scopes = append(scopes, cleanScope)
	}
	for _, sc := range scopes {
		budget, getErr := s.store.GetAIBudget(ctx, sc)
		if errors.Is(getErr, store.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return getErr
		}
		if !budget.Enabled {
			continue
		}
		if budget.MaxRequestsPerMin > 0 {
			minSum, sumErr := s.store.SumAIUsageSince(ctx, sc, minStart)
			if sumErr != nil {
				return sumErr
			}
			if minSum.RequestCount >= int64(budget.MaxRequestsPerMin) {
				return ErrRateLimited
			}
		}
		if budget.MaxTokensDaily > 0 || budget.MaxCostUSDDaily > 0 {
			daySum, sumErr := s.store.SumAIUsageSince(ctx, sc, dayStart)
			if sumErr != nil {
				return sumErr
			}
			if budget.MaxTokensDaily > 0 && daySum.TotalTokens >= budget.MaxTokensDaily {
				return ErrBudgetExceeded
			}
			if budget.MaxCostUSDDaily > 0 && daySum.EstimatedCostUSD >= budget.MaxCostUSDDaily {
				return ErrBudgetExceeded
			}
		}
	}
	return nil
}

// ListUsage returns newest sanitized usage accounting rows bounded to 1..500.
func (s *Service) ListUsage(ctx context.Context, scope string, limit int) ([]UsageRecord, error) {
	return s.store.ListAIProviderUsage(ctx, scope, limit)
}
