package aisvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// ConsumeEnvelope handles read-only sentinel triage strictly for alerts.incident.opened
// and logs.error_burst.detected. Self-emitted ai.* topics, unrelated topics, and malformed
// payloads are ignored as O(1) no-ops to prevent outbox feedback loops.
func (s *Service) ConsumeEnvelope(ctx context.Context, env modulecontract.EventEnvelope) (TriageResult, error) {
	topic := strings.TrimSpace(env.Topic)
	base := TriageResult{
		SourceTopic:             topic,
		SourceEventID:           env.EventID,
		ProbableCauses:          []string{},
		SuggestedReadOnlyChecks: []string{},
	}
	if topic != TopicAlertsIncidentOpened && topic != TopicLogsErrorBurst {
		base.Skipped = true
		return base, nil
	}
	if len(env.Payload) == 0 || !json.Valid(env.Payload) {
		base.Skipped = true
		return base, nil
	}
	var idemKey string
	switch {
	case env.EventID > 0:
		idemKey = fmt.Sprintf("ai:triage:%d", env.EventID)
	case strings.TrimSpace(env.IdempotencyKey) != "":
		idemKey = "ai:triage:" + strings.TrimSpace(env.IdempotencyKey)
	default:
		base.Skipped = true
		return base, nil
	}

	if err := s.CheckBudget(ctx, ScopeTriage); err != nil {
		return TriageResult{}, err
	}
	targets, providerKeys, callBudget, err := s.loadOrderedActiveTargets(ctx)
	if err != nil {
		return TriageResult{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return TriageResult{}, ErrModuleUnavailable
	}
	redactSecrets, err := s.resolveRedactSecrets(ctx, providerKeys)
	if err != nil {
		return TriageResult{}, err
	}

	wireReq := wireTriageRequest{
		Topic:         topic,
		Payload:       env.Payload,
		Providers:     targets,
		RedactSecrets: redactSecrets,
	}
	callCtx, cancel := context.WithTimeout(ctx, callBudget)
	var wireResp wireTriageResponse
	callErr := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/triage", wireReq, &wireResp, callBudget)
	cancel()
	if callErr != nil {
		_, _ = s.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
			Scope:        ScopeTriage,
			ProviderID:   targets[0].ID,
			ProviderKind: targets[0].Kind,
			Model:        targets[0].Model,
			ErrorClass:   "upstream_error",
			RecordedAt:   stamp(s.clock()),
		})
		return TriageResult{}, ErrModuleUnavailable
	}

	cleanErrClass := sanitizeErrorClass(wireResp.ErrorClass)
	usageKind := wireResp.ProviderKind
	if usageKind != ProviderOpenAICompat && usageKind != ProviderAnthropic {
		usageKind = targets[0].Kind
	}
	usageProvID := wireResp.ProviderID
	if usageProvID == "" {
		usageProvID = targets[0].ID
	}
	usageModel := wireResp.Model
	if usageModel == "" {
		usageModel = targets[0].Model
	}
	doneAt := stamp(s.clock())
	if _, err := s.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
		Scope:            ScopeTriage,
		ProviderID:       usageProvID,
		ProviderKind:     usageKind,
		Model:            usageModel,
		PromptTokens:     maxInt(wireResp.Usage.PromptTokens, 0),
		CompletionTokens: maxInt(wireResp.Usage.CompletionTokens, 0),
		TotalTokens:      maxInt(wireResp.Usage.TotalTokens, 0),
		EstimatedCostUSD: maxFloat(wireResp.Usage.EstimatedCostUSD, 0),
		ErrorClass:       cleanErrClass,
		RecordedAt:       doneAt,
	}); err != nil {
		return TriageResult{}, err
	}

	if !wireResp.OK {
		base.ErrorClass = cleanErrClass
		base.Error = "ai triage failed"
		base.RedactedTotal = wireResp.RedactedTotal
		return base, nil
	}

	summary, sRed := scrubMessageText(wireResp.Summary, redactSecrets)
	extra := sRed
	causes := make([]string, 0, len(wireResp.ProbableCauses))
	for _, c := range wireResp.ProbableCauses {
		clean, n := scrubMessageText(c, redactSecrets)
		extra += n
		if strings.TrimSpace(clean) != "" {
			causes = append(causes, strings.TrimSpace(clean))
		}
	}
	checks := make([]string, 0, len(wireResp.SuggestedReadOnlyChecks))
	for _, chk := range wireResp.SuggestedReadOnlyChecks {
		clean, n := scrubMessageText(chk, redactSecrets)
		extra += n
		if strings.TrimSpace(clean) != "" {
			checks = append(checks, strings.TrimSpace(clean))
		}
	}
	totalRedacted := wireResp.RedactedTotal + extra

	pubEv, dedup, err := s.outbox.Publish(ctx, events.PublishInput{
		Topic:          TopicTriageCompleted,
		IdempotencyKey: idemKey,
		Payload: TriageCompletedOutboxPayload{
			SourceTopic:             topic,
			SourceEventID:           env.EventID,
			ProviderID:              usageProvID,
			Model:                   usageModel,
			Summary:                 strings.TrimSpace(summary),
			ProbableCauses:          causes,
			SuggestedReadOnlyChecks: checks,
			RedactedTotal:           totalRedacted,
			CompletedAt:             doneAt,
		},
	})
	if err != nil {
		return TriageResult{}, err
	}

	if err := s.auditAction(ctx, "system:ai-triage", "ai.triage.completed", idemKey, "AI sentinel triage completed", map[string]any{
		"source_topic":    topic,
		"source_event_id": env.EventID,
		"provider_id":     usageProvID,
		"model":           usageModel,
		"total_tokens":    wireResp.Usage.TotalTokens,
		"redacted_total":  totalRedacted,
		"deduplicated":    dedup,
	}); err != nil {
		return TriageResult{}, err
	}

	return TriageResult{
		OK:                      true,
		SourceTopic:             topic,
		SourceEventID:           env.EventID,
		ProviderID:              usageProvID,
		ProviderKind:            usageKind,
		Model:                   usageModel,
		Summary:                 strings.TrimSpace(summary),
		ProbableCauses:          causes,
		SuggestedReadOnlyChecks: checks,
		TotalTokens:             wireResp.Usage.TotalTokens,
		EstimatedCostUSD:        wireResp.Usage.EstimatedCostUSD,
		RedactedTotal:           totalRedacted,
		OutboxEventID:           pubEv.ID,
		OutboxDeduplicated:      dedup,
	}, nil
}
