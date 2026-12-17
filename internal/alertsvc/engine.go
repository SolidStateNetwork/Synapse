package alertsvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const entitySyntheticTagPrefix = "__entity_"

// EventInput represents a domain event evaluated by HandleEvent.
type EventInput struct {
	Type       string   `json:"type"`
	Severity   string   `json:"severity,omitempty"`
	EntityID   string   `json:"entity_id,omitempty"`
	MonitorID  string   `json:"monitor_id,omitempty"`
	NodeID     string   `json:"node_id,omitempty"`
	Summary    string   `json:"summary,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Resolved   bool     `json:"resolved,omitempty"`
	OccurredAt string   `json:"occurred_at,omitempty"`
}

// DecisionOutcome summarizes the persisted incident and sanitized delivery state for one evaluated rule.
type DecisionOutcome struct {
	RuleID     string     `json:"rule_id"`
	Action     string     `json:"action"`
	DedupKey   string     `json:"dedup_key"`
	Severity   string     `json:"severity"`
	Step       int        `json:"step"`
	Reason     string     `json:"reason"`
	Incident   *Incident  `json:"incident,omitempty"`
	Deliveries []Delivery `json:"deliveries"`
}

// HandleResult contains the evaluation timestamp and per-rule outcomes returned by HandleEvent.
type HandleResult struct {
	EvaluatedAt string            `json:"evaluated_at"`
	Decisions   []DecisionOutcome `json:"decisions"`
}

func inferDefaultSeverity(topic string, resolved bool) string {
	if resolved || topic == EventHealthCheckRecovered || strings.HasSuffix(topic, ".recovered") {
		return SeverityInfo
	}
	switch topic {
	case EventHealthCertExpiring, EventHealthNodeAnomaly:
		return SeverityWarning
	default:
		return SeverityCritical
	}
}

func resolveEventEntityID(in EventInput) string {
	switch {
	case strings.TrimSpace(in.EntityID) != "":
		return strings.TrimSpace(in.EntityID)
	case strings.TrimSpace(in.MonitorID) != "":
		return strings.TrimSpace(in.MonitorID)
	case strings.TrimSpace(in.NodeID) != "":
		return strings.TrimSpace(in.NodeID)
	default:
		return "global"
	}
}

func sanitizeSummaryForIncident(raw, eventType, entityID string) string {
	fallback := fmt.Sprintf("%s (%s)", eventType, entityID)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !isCleanRoomSafeText(trimmed) {
		return fallback
	}
	return trimmed
}

func normalizeEventInput(defaultNow time.Time, in EventInput) (EventInput, time.Time, string, error) {
	if !isValidEventType(in.Type) {
		return EventInput{}, time.Time{}, "", ErrInvalidInput
	}
	if in.Severity == "" {
		in.Severity = inferDefaultSeverity(in.Type, in.Resolved)
	} else if !isValidSeverity(in.Severity) {
		return EventInput{}, time.Time{}, "", ErrInvalidInput
	}
	for _, id := range []string{in.EntityID, in.MonitorID, in.NodeID} {
		if id != "" && !isValidEntitySlug(id) {
			return EventInput{}, time.Time{}, "", ErrInvalidInput
		}
	}
	for _, tag := range in.Tags {
		if strings.TrimSpace(tag) == "" || len(tag) > 64 || hasControl(tag) || strings.Contains(tag, ",") || strings.HasPrefix(tag, entitySyntheticTagPrefix) {
			return EventInput{}, time.Time{}, "", ErrInvalidInput
		}
	}
	now := defaultNow.UTC()
	if trimmedAt := strings.TrimSpace(in.OccurredAt); trimmedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, trimmedAt)
		if err != nil {
			return EventInput{}, time.Time{}, "", ErrInvalidInput
		}
		now = parsed.UTC()
	}
	entityID := resolveEventEntityID(in)
	in.Tags = dedupPreserveOrder(in.Tags)
	in.Summary = sanitizeSummaryForIncident(in.Summary, in.Type, entityID)
	return in, now, entityID, nil
}

func toWireRule(r Rule) wireEvalRule {
	enabled := r.Enabled
	wr := wireEvalRule{
		ID:         r.ID,
		Enabled:    &enabled,
		EventTypes: r.EventTypes,
		Severities: r.Severities,
		Channels:   r.Channels,
	}
	if r.EntityFilter != "" {
		if kind, val, ok := strings.Cut(r.EntityFilter, ":"); ok {
			switch kind {
			case "monitor":
				wr.MonitorIDs = []string{val}
			case "node":
				wr.NodeIDs = []string{val}
			case "tag":
				wr.Tags = []string{val}
			}
		} else {
			wr.Tags = []string{entitySyntheticTagPrefix + r.EntityFilter}
		}
	}
	if r.QuietHours != nil {
		wr.QuietHours = &wireQuietHours{
			Start:            r.QuietHours.Start,
			End:              r.QuietHours.End,
			BypassSeverities: r.QuietHours.BypassSeverities,
		}
	}
	if len(r.Escalation) > 0 {
		wr.Escalation = make([]wireEscalationStep, 0, len(r.Escalation))
		for _, esc := range r.Escalation {
			wr.Escalation = append(wr.Escalation, wireEscalationStep{
				Step:           esc.Step,
				EscalateAfterS: esc.EscalateAfterS,
				Channels:       esc.Channels,
			})
		}
	}
	return wr
}

// HandleEvent evaluates an incoming event via modules/alerts, commits incident/outbox transitions
// atomically, and dispatches notifications over configured Vault-backed channels.
func (s *Service) HandleEvent(ctx context.Context, in EventInput) (HandleResult, error) {
	norm, now, entityID, err := normalizeEventInput(s.clock(), in)
	if err != nil {
		return HandleResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.ModuleAvailable(ctx) {
		return HandleResult{}, ErrModuleUnavailable
	}
	nowStr := stamp(now)

	rules, err := s.store.ListAlertRules(ctx)
	if err != nil {
		return HandleResult{}, err
	}
	wireRules := make([]wireEvalRule, 0, len(rules))
	for _, r := range rules {
		if r.Enabled {
			wireRules = append(wireRules, toWireRule(r))
		}
	}

	silences, err := s.store.ListActiveAlertSilences(ctx, nowStr)
	if err != nil {
		return HandleResult{}, err
	}
	wireSils := make([]wireSilence, 0, len(silences))
	for _, sil := range silences {
		wireSils = append(wireSils, wireSilence{
			ID:       sil.ID,
			StartsAt: sil.StartsAt,
			EndsAt:   sil.EndsAt,
			Matcher: wireSilenceMatcher{
				RuleID:    sil.Matcher.RuleID,
				EventType: sil.Matcher.EventType,
				EntityID:  sil.Matcher.EntityID,
				MonitorID: sil.Matcher.MonitorID,
				NodeID:    sil.Matcher.NodeID,
				Severity:  sil.Matcher.Severity,
				Tags:      sil.Matcher.Tags,
			},
		})
	}

	activeIncs, err := s.store.ListAlertIncidents(ctx, "active", 500)
	if err != nil {
		return HandleResult{}, err
	}
	wireIncs := make([]wireActiveIncident, 0, len(activeIncs))
	for _, inc := range activeIncs {
		wireIncs = append(wireIncs, wireActiveIncident{
			RuleID:       inc.RuleID,
			DedupKey:     inc.DedupKey,
			OpenedAt:     inc.OpenedAt,
			Acknowledged: inc.State == "acknowledged",
			CurrentStep:  inc.Step,
		})
	}

	evalTags := append(slices.Clone(norm.Tags), entitySyntheticTagPrefix+entityID)
	evalReq := wireEvaluateRequest{
		Now: nowStr,
		Event: wireEvalEvent{
			Type:      norm.Type,
			Severity:  norm.Severity,
			EntityID:  norm.EntityID,
			MonitorID: norm.MonitorID,
			NodeID:    norm.NodeID,
			Tags:      evalTags,
			Resolved:  norm.Resolved,
		},
		Rules:           wireRules,
		Silences:        wireSils,
		ActiveIncidents: wireIncs,
	}

	callCtx, cancel := context.WithTimeout(ctx, DefaultCallTimeout)
	var evalResp wireEvaluateResponse
	callErr := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/evaluate", evalReq, &evalResp, DefaultCallTimeout)
	cancel()
	if callErr != nil {
		return HandleResult{}, ErrModuleUnavailable
	}
	if !evalResp.OK || len(evalResp.Decisions) != len(wireRules) {
		return HandleResult{}, ErrInvalidResult
	}

	outcomes := make([]DecisionOutcome, 0, len(evalResp.Decisions))
	for _, d := range evalResp.Decisions {
		outcome, applyErr := s.applyDecision(ctx, norm, entityID, now, nowStr, d)
		if applyErr != nil {
			return HandleResult{}, applyErr
		}
		outcomes = append(outcomes, outcome)
	}
	return HandleResult{EvaluatedAt: nowStr, Decisions: outcomes}, nil
}

func (s *Service) applyDecision(
	ctx context.Context,
	ev EventInput,
	entityID string,
	now time.Time,
	nowStr string,
	d wireDecision,
) (DecisionOutcome, error) {
	base := DecisionOutcome{
		RuleID:     d.RuleID,
		Action:     d.Action,
		DedupKey:   d.DedupKey,
		Severity:   d.Severity,
		Step:       d.Step,
		Reason:     d.Reason,
		Deliveries: []Delivery{},
	}
	if d.Action == ActionNoop {
		return base, nil
	}

	var mutKind store.AlertTransitionKind
	switch d.Action {
	case ActionFire:
		mutKind = store.AlertTransitionOpen
	case ActionEscalate:
		mutKind = store.AlertTransitionEscalate
	case ActionSuppressQuiet, ActionSuppressSilenced:
		mutKind = store.AlertTransitionSuppress
	case ActionResolve:
		mutKind = store.AlertTransitionResolve
	default:
		return DecisionOutcome{}, ErrInvalidResult
	}

	unixTS := now.Unix()
	txOut, err := s.store.CommitAlertTransition(ctx, store.AlertTransitionMutation{
		Kind:      mutKind,
		DedupKey:  d.DedupKey,
		RuleID:    d.RuleID,
		EventType: ev.Type,
		EntityID:  entityID,
		Severity:  d.Severity,
		Step:      d.Step,
		Summary:   ev.Summary,
		Channels:  d.Channels,
		NowUTC:    nowStr,
	}, func(ctx context.Context, tx *sql.Tx, out store.AlertTransitionOutcome) error {
		if !out.Changed {
			return nil
		}
		inc := out.Incident
		switch d.Action {
		case ActionFire, ActionSuppressQuiet, ActionSuppressSilenced:
			openedKey := fmt.Sprintf("alerts:%s:opened:%d", d.DedupKey, unixTS)
			if _, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{
				Topic:          TopicIncidentOpened,
				IdempotencyKey: openedKey,
				Payload: IncidentEventPayload{
					IncidentID: inc.ID, DedupKey: inc.DedupKey, RuleID: inc.RuleID, EventType: inc.EventType,
					EntityID: inc.EntityID, Severity: inc.Severity, State: inc.State, Step: inc.Step,
					Summary: inc.Summary, OccurredAt: nowStr,
				},
			}); err != nil {
				return err
			}
			if d.Action == ActionFire && len(out.Deliveries) > 0 {
				queuedKey := fmt.Sprintf("alerts:%s:queued:%d", d.DedupKey, unixTS)
				if _, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{
					Topic:          TopicNotificationQueued,
					IdempotencyKey: queuedKey,
					Payload: NotificationQueuedPayload{
						IncidentID: inc.ID, DedupKey: inc.DedupKey, RuleID: inc.RuleID,
						Severity: inc.Severity, Step: inc.Step, Channels: d.Channels, QueuedAt: nowStr,
					},
				}); err != nil {
					return err
				}
			}
		case ActionEscalate:
			if len(out.Deliveries) > 0 {
				escKey := fmt.Sprintf("alerts:%s:escalate:%d", d.DedupKey, unixTS)
				if _, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{
					Topic:          TopicNotificationQueued,
					IdempotencyKey: escKey,
					Payload: NotificationQueuedPayload{
						IncidentID: inc.ID, DedupKey: inc.DedupKey, RuleID: inc.RuleID,
						Severity: inc.Severity, Step: inc.Step, Channels: d.Channels, QueuedAt: nowStr,
					},
				}); err != nil {
					return err
				}
			}
		case ActionResolve:
			resKey := fmt.Sprintf("alerts:%s:resolved:%d", d.DedupKey, unixTS)
			if _, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{
				Topic:          TopicIncidentResolved,
				IdempotencyKey: resKey,
				Payload: IncidentEventPayload{
					IncidentID: inc.ID, DedupKey: inc.DedupKey, RuleID: inc.RuleID, EventType: inc.EventType,
					EntityID: inc.EntityID, Severity: inc.Severity, State: inc.State, Step: inc.Step,
					Summary: inc.Summary, OccurredAt: nowStr,
				},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return DecisionOutcome{}, err
	}

	if txOut.Incident.ID > 0 {
		incCopy := txOut.Incident
		base.Incident = &incCopy
	}
	if (d.Action == ActionFire || d.Action == ActionEscalate) && len(txOut.Deliveries) > 0 {
		msg := wireDeliverMessage{
			Title:    fmt.Sprintf("[%s] %s", strings.ToUpper(d.Severity), ev.Summary),
			Body:     fmt.Sprintf("Rule: %s\nEvent: %s\nEntity: %s\nSeverity: %s\nStep: %d\nSummary: %s", d.RuleID, ev.Type, entityID, d.Severity, d.Step, ev.Summary),
			Severity: d.Severity,
			DedupKey: d.DedupKey,
			Tags:     ev.Tags,
		}
		dispatched, dispErr := s.dispatchQueuedDeliveries(ctx, txOut.Deliveries, msg, nowStr)
		if dispErr != nil {
			return DecisionOutcome{}, dispErr
		}
		base.Deliveries = dispatched
	}
	return base, nil
}

// ConsumeEnvelope adapts an outbox EventEnvelope into EventInput and delegates to HandleEvent.
// Self-emitted alerts.* topics and malformed foreign payloads are acknowledged as no-ops to prevent retry storms or feedback loops.
func (s *Service) ConsumeEnvelope(ctx context.Context, env modulecontract.EventEnvelope) (HandleResult, error) {
	if strings.HasPrefix(strings.TrimSpace(env.Topic), "alerts.") {
		return HandleResult{Decisions: []DecisionOutcome{}}, nil
	}
	var body struct {
		Severity  string   `json:"severity"`
		EntityID  string   `json:"entity_id"`
		MonitorID string   `json:"monitor_id"`
		NodeID    string   `json:"node_id"`
		Summary   string   `json:"summary"`
		Tags      []string `json:"tags"`
		Resolved  bool     `json:"resolved"`
	}
	if len(env.Payload) > 0 {
		_ = json.Unmarshal(env.Payload, &body)
	}
	res, err := s.HandleEvent(ctx, EventInput{
		Type:       env.Topic,
		Severity:   body.Severity,
		EntityID:   body.EntityID,
		MonitorID:  body.MonitorID,
		NodeID:     body.NodeID,
		Summary:    body.Summary,
		Tags:       body.Tags,
		Resolved:   body.Resolved,
		OccurredAt: env.CreatedAt,
	})
	if errors.Is(err, ErrInvalidInput) {
		return HandleResult{Decisions: []DecisionOutcome{}}, nil
	}
	return res, err
}

// AcknowledgeIncident marks an open incident acknowledged and appends a sanitized audit record.
func (s *Service) AcknowledgeIncident(ctx context.Context, actor string, incidentID int64) (Incident, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return Incident{}, err
	}
	if incidentID <= 0 {
		return Incident{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	out, err := s.store.CommitAlertTransition(ctx, store.AlertTransitionMutation{
		Kind:       store.AlertTransitionAcknowledge,
		IncidentID: incidentID,
		NowUTC:     stamp(s.clock()),
	}, nil)
	if err != nil {
		return Incident{}, err
	}
	target := strconv.FormatInt(incidentID, 10)
	if err := s.auditAction(ctx, cleanActor, "alerts.incident.acknowledged", target, "Alert incident acknowledged", map[string]any{
		"incident_id": incidentID,
		"dedup_key":   out.Incident.DedupKey,
		"rule_id":     out.Incident.RuleID,
	}); err != nil {
		return Incident{}, err
	}
	return out.Incident, nil
}
