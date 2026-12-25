package securitysvc

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type nodeAnomalyPayload struct {
	ProjectID string `json:"project_id"`
	NodeID    string `json:"node_id"`
	EntityID  string `json:"entity_id"`
	Code      string `json:"code"`
	Severity  string `json:"severity"`
	Message   string `json:"message"`
	Summary   string `json:"summary"`
}

// GetFinding returns a single persisted security finding by ID (works offline per Z5).
func (s *Service) GetFinding(ctx context.Context, id string) (store.SecurityFindingRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.SecurityFindingRecord{}, err
	}
	return s.store.GetSecurityFinding(ctx, cleanID)
}

// ListFindings lists security findings optionally filtered by scope, category, and status.
func (s *Service) ListFindings(ctx context.Context, projectID, nodeID, category, status string, limit int) ([]store.SecurityFindingRecord, error) {
	return s.store.ListSecurityFindings(ctx, strings.TrimSpace(projectID), strings.TrimSpace(nodeID), strings.TrimSpace(category), strings.TrimSpace(status), limit)
}

// ResolveFinding marks an existing finding resolved and appends an audit record.
func (s *Service) ResolveFinding(ctx context.Context, id, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := s.store.ResolveSecurityFinding(ctx, cleanID, s.nowRFC3339()); err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "security.finding.resolved", cleanID, "success", "", "security finding resolved", map[string]any{})
	return nil
}

// DeleteFinding removes an existing security finding and appends an audit record.
func (s *Service) DeleteFinding(ctx context.Context, id, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := s.store.DeleteSecurityFinding(ctx, cleanID); err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "security.finding.deleted", cleanID, "success", "", "security finding deleted", map[string]any{})
	return nil
}

func normalizeFindingSeverity(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "critical":
		return "critical"
	case "high":
		return "high"
	case "medium", "warning":
		return "medium"
	default:
		return "low"
	}
}

// EvaluateIntrusion scrubs input events with a single Vault secret read, invokes
// POST /v1/evaluate-intrusion, persists scrubbed findings, and emits alertsvc-compatible events.
func (s *Service) EvaluateIntrusion(ctx context.Context, in IntrusionEvalInput) (EvaluateIntrusionResponse, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return EvaluateIntrusionResponse{}, err
	}
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return EvaluateIntrusionResponse{}, err
	}
	nodeID, err := validateSlug(defaultStr(strings.TrimSpace(in.NodeID), "local-node"))
	if err != nil {
		return EvaluateIntrusionResponse{}, err
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID != "" {
		if projectID, err = validateSlug(projectID); err != nil {
			return EvaluateIntrusionResponse{}, err
		}
	}
	if !s.ModuleAvailable(ctx) {
		return EvaluateIntrusionResponse{}, ErrModuleUnavailable
	}

	knownSecrets, cleanup := s.collectProjectSecrets(ctx, projectID)
	defer cleanup()

	scrubbedEvents := make([]IntrusionEventInput, 0, len(in.Events))
	for _, ev := range in.Events {
		scrubbedEvents = append(scrubbedEvents, IntrusionEventInput{
			Kind:          ev.Kind,
			Code:          scrubWithKnownSecrets(ev.Code, knownSecrets),
			Severity:      ev.Severity,
			Username:      scrubWithKnownSecrets(ev.Username, knownSecrets),
			Message:       scrubWithKnownSecrets(ev.Message, knownSecrets),
			OccurredAt:    ev.OccurredAt,
			TimestampUnix: ev.TimestampUnix,
		})
	}

	now := s.nowRFC3339()
	var resp EvaluateIntrusionResponse
	if err := s.callModule(ctx, "/v1/evaluate-intrusion", EvaluateIntrusionRequest{
		NodeID: nodeID, NowUTC: now,
		WindowSeconds: in.WindowSeconds, BurstThreshold: in.BurstThreshold,
		CriticalThreshold: in.CriticalThreshold, Events: scrubbedEvents, KnownSecrets: knownSecrets,
	}, &resp, DefaultPlanTimeout); err != nil {
		return EvaluateIntrusionResponse{}, err
	}
	if !resp.OK {
		return EvaluateIntrusionResponse{}, ErrValidationFailed
	}

	if len(resp.Findings) > 0 || resp.IntrusionDetected {
		findingSev := normalizeFindingSeverity(resp.Severity)
		summary := safeAlertSummaryWithKnown(
			fmt.Sprintf("Intrusion evaluation %s on node %s (%d events)", findingSev, sanitizeSlug(nodeID, 64), resp.InWindowEvents),
			"Intrusion activity detected", knownSecrets,
		)
		recID := derivedID("intr", nodeID, findingSev)
		rec := store.SecurityFindingRecord{
			ID: recID, TenantID: tenantID, ProjectID: projectID, NodeID: nodeID,
			Category: "intrusion", Code: "intrusion_burst", Severity: findingSev,
			Status: "open", Summary: truncateRunes(scrubWithKnownSecrets(summary, knownSecrets), maxReasonRunes),
			EventCount: max(1, resp.InWindowEvents), Source: "manual", FirstSeenAt: now, LastSeenAt: now,
		}
		var publishTx func(*sql.Tx) error
		if resp.IntrusionDetected {
			alertSev := alertSeverityForFinding(findingSev)
			entityID := sanitizeSlug(recID, 64)
			safeNodeID := sanitizeSlug(nodeID, 64)
			idemKey := fmt.Sprintf("security:intrusion:%s:%s:%s", safeNodeID, findingSev, randomIdemSuffix())
			publishTx = func(tx *sql.Tx) error {
				_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
					TenantID: tenantID, Topic: TopicSecurityIntrusionDetected, IdempotencyKey: idemKey,
					Payload: map[string]any{
						"finding_id": rec.ID, "project_id": projectID, "node_id": safeNodeID,
						"entity_id": entityID, "severity": alertSev, "finding_severity": findingSev,
						"event_count": resp.InWindowEvents, "summary": summary,
					},
				})
				return perr
			}
		}
		if _, err := s.store.CommitSecurityFindingsTx(ctx, []store.SecurityFindingRecord{rec}, publishTx); err != nil {
			return EvaluateIntrusionResponse{}, err
		}
	}

	s.appendAudit(ctx, actor, "security.intrusion.evaluated", nodeID, "success", projectID, "intrusion evaluation completed", map[string]any{
		"severity": resp.Severity, "intrusion_detected": resp.IntrusionDetected, "in_window_events": resp.InWindowEvents,
	})
	return resp, nil
}

// PublishNodeAnomaly publishes a scrubbed node-anomaly event attributed to "system".
func (s *Service) PublishNodeAnomaly(ctx context.Context, topic, projectID, nodeID, code, severity, message string) error {
	return s.PublishNodeAnomalyBy(ctx, "system", topic, projectID, nodeID, code, severity, message)
}

// PublishNodeAnomalyBy publishes a scrubbed node-anomaly event on core.node.anomaly or health.node.anomaly
// with alertsvc-compatible severity ("info"|"warning"|"critical"), scrubbed idempotency key, and audit attribution.
func (s *Service) PublishNodeAnomalyBy(ctx context.Context, actor, topic, projectID, nodeID, code, severity, message string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	cleanTopic := strings.TrimSpace(topic)
	if cleanTopic != TopicCoreNodeAnomaly && cleanTopic != TopicHealthNodeAnomaly {
		return ErrInvalidInput
	}
	cleanNode, err := validateSlug(defaultStr(strings.TrimSpace(nodeID), "local-node"))
	if err != nil {
		return err
	}
	cleanProject := strings.TrimSpace(projectID)
	if cleanProject != "" {
		if cleanProject, err = validateSlug(cleanProject); err != nil {
			return err
		}
	}
	findingSev := normalizeFindingSeverity(severity)
	alertSev := alertSeverityForFinding(findingSev)
	vals, cleanup := s.collectProjectSecrets(ctx, cleanProject)
	defer cleanup()
	cleanCode := truncateRunes(scrubWithKnownSecrets(code, vals), 64)
	safeMsg := safeAlertSummaryWithKnown(message, "node anomaly detected", vals)
	_, _, err = s.outbox.Publish(ctx, events.PublishInput{
		TenantID:       "default",
		Topic:          cleanTopic,
		IdempotencyKey: fmt.Sprintf("%s:%s:%s:%s", cleanTopic, cleanNode, sanitizeSlug(cleanCode, 32), randomIdemSuffix()),
		Payload: map[string]any{
			"project_id":       cleanProject,
			"node_id":          cleanNode,
			"entity_id":        cleanNode,
			"code":             cleanCode,
			"severity":         alertSev,
			"finding_severity": findingSev,
			"message":          safeMsg,
		},
	})
	if err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "security.anomaly.published", cleanNode, "success", cleanProject, "node anomaly event published", map[string]any{
		"topic": cleanTopic, "code": cleanCode, "severity": findingSev,
	})
	return nil
}

func anomalyIdempotencyKey(env modulecontract.EventEnvelope, topic, nodeID, code, occurredAt, cleanMsg string) string {
	if env.EventID > 0 {
		return fmt.Sprintf("security:intrusion:anom:%d", env.EventID)
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{topic, nodeID, code, occurredAt, cleanMsg}, "\x00")))
	return "security:intrusion:anom:" + hex.EncodeToString(sum[:])[:24]
}

// ConsumeEnvelope handles core.node.anomaly and health.node.anomaly events.
// Self-emitted security.* topics, unrelated topics, JSON null/empty objects, and malformed JSON
// are acknowledged as no-ops. Structural redaction is used without decrypting Vault secrets from
// untrusted event payload.project_id values to prevent cross-project Vault DoS or weak-secret oracles.
func (s *Service) ConsumeEnvelope(ctx context.Context, env modulecontract.EventEnvelope) error {
	topic := strings.TrimSpace(env.Topic)
	if strings.HasPrefix(topic, "security.") || (topic != TopicCoreNodeAnomaly && topic != TopicHealthNodeAnomaly) {
		return nil
	}
	trimmed := strings.TrimSpace(string(env.Payload))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var payload nodeAnomalyPayload
	if json.Unmarshal(env.Payload, &payload) != nil {
		return nil
	}
	if strings.TrimSpace(payload.Code) == "" && strings.TrimSpace(payload.Message) == "" && strings.TrimSpace(payload.Summary) == "" {
		return nil
	}

	rawNode := defaultStr(strings.TrimSpace(payload.NodeID), strings.TrimSpace(payload.EntityID))
	nodeID := sanitizeSlug(defaultStr(rawNode, "local-node"), 64)
	projectID := strings.TrimSpace(payload.ProjectID)
	if projectID != "" {
		projectID = sanitizeSlug(projectID, 64)
	}
	code := truncateRunes(scrubWithKnownSecrets(defaultStr(strings.TrimSpace(payload.Code), "node_anomaly"), nil), 64)
	rawMsg := defaultStr(strings.TrimSpace(payload.Message), strings.TrimSpace(payload.Summary))
	cleanMsg := safeAlertSummaryWithKnown(rawMsg, "node anomaly observed", nil)
	rawSev := defaultStr(strings.TrimSpace(payload.Severity), "medium")

	now := s.nowRFC3339()
	occurredAt := now
	if rawCreated := strings.TrimSpace(env.CreatedAt); rawCreated != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, rawCreated); err == nil {
			occurredAt = parsed.UTC().Format(time.RFC3339)
		}
	}

	findingSev := normalizeFindingSeverity(rawSev)
	detected := findingSev == "medium" || findingSev == "high" || findingSev == "critical"

	if s.ModuleAvailable(ctx) {
		var resp EvaluateIntrusionResponse
		// Evaluate with OccurredAt=now so delayed/retried critical anomaly envelopes are not
		// suppressed by the 300s burst window, while keeping occurredAt in FirstSeenAt.
		err := s.callModule(ctx, "/v1/evaluate-intrusion", EvaluateIntrusionRequest{
			NodeID: nodeID, NowUTC: now,
			Events: []IntrusionEventInput{{
				Kind: "node_anomaly", Code: code, Severity: rawSev,
				Message: cleanMsg, OccurredAt: now,
			}},
		}, &resp, DefaultPlanTimeout)
		if err == nil && resp.OK {
			if resp.Severity != "" && resp.Severity != "none" {
				findingSev = normalizeFindingSeverity(resp.Severity)
			}
			detected = resp.IntrusionDetected
			if len(resp.Findings) > 0 && strings.TrimSpace(resp.Findings[0].Message) != "" {
				cleanMsg = safeAlertSummaryWithKnown(resp.Findings[0].Message, cleanMsg, nil)
			}
		}
	}

	tenantID, err := validateTenantID(env.TenantID)
	if err != nil {
		tenantID = "default"
	}
	recID := derivedID("anom", nodeID, code)
	rec := store.SecurityFindingRecord{
		ID: recID, TenantID: tenantID, ProjectID: projectID, NodeID: nodeID,
		Category: "intrusion", Code: code, Severity: findingSev, Status: "open",
		Summary: truncateRunes(cleanMsg, maxReasonRunes), EventCount: 1,
		Source: "anomaly_event", FirstSeenAt: occurredAt, LastSeenAt: now,
	}

	var publishTx func(*sql.Tx) error
	if detected {
		alertSev := alertSeverityForFinding(findingSev)
		entityID := sanitizeSlug(recID, 64)
		idemKey := anomalyIdempotencyKey(env, topic, nodeID, code, occurredAt, cleanMsg)
		publishTx = func(tx *sql.Tx) error {
			_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
				TenantID: tenantID, Topic: TopicSecurityIntrusionDetected, IdempotencyKey: idemKey,
				Payload: map[string]any{
					"finding_id": rec.ID, "project_id": projectID, "node_id": nodeID,
					"entity_id": entityID, "severity": alertSev, "finding_severity": findingSev,
					"source_topic": topic, "summary": cleanMsg,
				},
			})
			return perr
		}
	}

	if _, err := s.store.CommitSecurityFindingsTx(ctx, []store.SecurityFindingRecord{rec}, publishTx); err != nil {
		return err
	}
	s.appendAudit(ctx, "system", "security.anomaly.consumed", rec.ID, "success", "", "node anomaly processed", map[string]any{
		"topic": topic, "node_id": nodeID, "severity": findingSev, "intrusion_detected": detected,
	})
	return nil
}
