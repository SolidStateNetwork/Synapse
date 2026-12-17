package alerts

import (
	"errors"
	"net/http"
	"slices"
	"time"
)

// Canonical alert severities.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// Canonical Core outbox topics consumed by the P4 alerting pipeline (ADR-028).
const (
	EventHealthCheckDown           = "health.check.down"
	EventHealthCheckRecovered      = "health.check.recovered"
	EventHealthCertExpiring        = "health.cert.expiring"
	EventHealthNodeAnomaly         = "health.node.anomaly"
	EventBackupRunFailed           = "backup.run.failed"
	EventSecurityIntrusionDetected = "security.intrusion.detected"
	EventPanicLockdownTriggered    = "panic.lockdown.triggered"
)

// Deterministic decision actions returned by POST /v1/evaluate.
const (
	ActionFire             = "fire"
	ActionResolve          = "resolve"
	ActionSuppressQuiet    = "suppress_quiet"
	ActionSuppressSilenced = "suppress_silenced"
	ActionEscalate         = "escalate"
	ActionNoop             = "noop"
)

// Delivery channel identifiers shared across rule decisions and POST /v1/deliver.
const (
	ChannelNtfy    = "ntfy"
	ChannelWebhook = "webhook"
	ChannelSMTP    = "smtp"
)

const (
	maxRulesPerEval     = 200
	maxSilencesPerEval  = 200
	maxIncidentsPerEval = 500
	maxIdentifierLen    = 64
)

// EvalEvent describes a single incoming domain event evaluated against rules.
type EvalEvent struct {
	Type      string   `json:"type"`
	Severity  string   `json:"severity"`
	EntityID  string   `json:"entity_id,omitempty"`
	MonitorID string   `json:"monitor_id,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Resolved  bool     `json:"resolved,omitempty"`
}

// QuietHours defines a UTC HH:MM-HH:MM window (supporting overnight wrap) and severity bypasses.
type QuietHours struct {
	Start            string   `json:"start"`
	End              string   `json:"end"`
	BypassSeverities []string `json:"bypass_severities,omitempty"`
}

// EscalationStep defines one step in an unacknowledged escalation chain.
type EscalationStep struct {
	Step           int      `json:"step"`
	EscalateAfterS int64    `json:"escalate_after_s"`
	Channels       []string `json:"channels"`
}

// EvalRule defines one deterministic alert evaluation rule.
type EvalRule struct {
	ID          string           `json:"id"`
	Enabled     *bool            `json:"enabled,omitempty"`
	EventTypes  []string         `json:"event_types"`
	Severities  []string         `json:"severities,omitempty"`
	MinSeverity string           `json:"min_severity,omitempty"`
	Severity    string           `json:"severity,omitempty"`
	MonitorIDs  []string         `json:"monitor_ids,omitempty"`
	NodeIDs     []string         `json:"node_ids,omitempty"`
	Tags        []string         `json:"tags,omitempty"`
	Channels    []string         `json:"channels,omitempty"`
	QuietHours  *QuietHours      `json:"quiet_hours,omitempty"`
	Escalation  []EscalationStep `json:"escalation,omitempty"`
}

// SilenceMatcher scopes an active silence window to matching alerts.
type SilenceMatcher struct {
	RuleID    string   `json:"rule_id,omitempty"`
	EventType string   `json:"event_type,omitempty"`
	EntityID  string   `json:"entity_id,omitempty"`
	MonitorID string   `json:"monitor_id,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	Severity  string   `json:"severity,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// Silence suppresses notifications while starts_at <= now < ends_at and Matcher matches.
type Silence struct {
	ID       string         `json:"id"`
	StartsAt string         `json:"starts_at"`
	EndsAt   string         `json:"ends_at"`
	Matcher  SilenceMatcher `json:"matcher"`
}

// ActiveIncident represents an open incident passed from Core persistence.
type ActiveIncident struct {
	RuleID       string `json:"rule_id"`
	DedupKey     string `json:"dedup_key"`
	OpenedAt     string `json:"opened_at"`
	Acknowledged bool   `json:"acknowledged,omitempty"`
	CurrentStep  int    `json:"current_step"`
}

// EvaluateRequest is the JSON body accepted by POST /v1/evaluate.
type EvaluateRequest struct {
	Now             string           `json:"now,omitempty"`
	Event           EvalEvent        `json:"event"`
	Rules           []EvalRule       `json:"rules"`
	Silences        []Silence        `json:"silences,omitempty"`
	ActiveIncidents []ActiveIncident `json:"active_incidents,omitempty"`
	QuietHours      *QuietHours      `json:"quiet_hours,omitempty"`
}

// Decision is the deterministic evaluation result for a single rule.
type Decision struct {
	RuleID   string   `json:"rule_id"`
	Action   string   `json:"action"`
	DedupKey string   `json:"dedup_key"`
	Severity string   `json:"severity"`
	Step     int      `json:"step"`
	Channels []string `json:"channels"`
	Reason   string   `json:"reason"`
}

// EvaluateResponse is returned by POST /v1/evaluate.
type EvaluateResponse struct {
	OK        bool       `json:"ok"`
	Decisions []Decision `json:"decisions"`
}

func severityRank(s string) int {
	switch s {
	case SeverityInfo:
		return 1
	case SeverityWarning:
		return 2
	case SeverityCritical:
		return 3
	default:
		return 0
	}
}

func (e *Engine) handleEvaluate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req EvaluateRequest
	if msg, ok := decodeStrictJSON(w, r, &req); !ok {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	decisions, err := e.Evaluate(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, EvaluateResponse{
		OK:        true,
		Decisions: decisions,
	})
}

// Evaluate deterministically evaluates req.Event across req.Rules in input order.
func (e *Engine) Evaluate(req EvaluateRequest) ([]Decision, error) {
	now, err := e.resolveNow(req.Now)
	if err != nil {
		return nil, err
	}
	if err := validateEvalEvent(req.Event); err != nil {
		return nil, err
	}
	if len(req.Rules) > maxRulesPerEval || len(req.Silences) > maxSilencesPerEval || len(req.ActiveIncidents) > maxIncidentsPerEval {
		return nil, errors.New("evaluation batch exceeds limit")
	}
	if req.QuietHours != nil {
		if err := validateQuietHours(*req.QuietHours); err != nil {
			return nil, err
		}
	}

	seenRules := make(map[string]bool, len(req.Rules))
	for _, rule := range req.Rules {
		if err := validateEvalRule(rule, seenRules); err != nil {
			return nil, err
		}
	}

	silences, err := parseSilences(req.Silences)
	if err != nil {
		return nil, err
	}
	incidents, err := parseActiveIncidents(req.ActiveIncidents)
	if err != nil {
		return nil, err
	}

	entityID := resolveEntityID(req.Event)
	decisions := make([]Decision, 0, len(req.Rules))
	for _, rule := range req.Rules {
		decisions = append(decisions, evaluateSingleRule(now, req.Event, entityID, rule, req.QuietHours, silences, incidents))
	}
	return decisions, nil
}

func evaluateSingleRule(
	now time.Time,
	ev EvalEvent,
	entityID string,
	rule EvalRule,
	globalQuiet *QuietHours,
	silences []parsedSilence,
	incidents map[string]parsedIncident,
) Decision {
	effSeverity := ev.Severity
	if rule.Severity != "" {
		effSeverity = rule.Severity
	}
	defaultDedup := formatDedupKey(rule.ID, ev.Type, entityID)

	if rule.Enabled != nil && !*rule.Enabled {
		return noopDecision(rule.ID, defaultDedup, effSeverity, 0, "rule_disabled")
	}

	if pairedType, recovery := isRecoveryEvent(ev); recovery {
		watchesEvent := slices.Contains(rule.EventTypes, ev.Type) || slices.Contains(rule.EventTypes, pairedType)
		if !watchesEvent || !matchesScopeFilters(ev, rule) {
			return noopDecision(rule.ID, defaultDedup, effSeverity, 0, "rule_mismatch")
		}
		for _, cand := range []string{formatDedupKey(rule.ID, pairedType, entityID), defaultDedup} {
			if inc, ok := incidents[cand]; ok {
				return Decision{
					RuleID:   rule.ID,
					Action:   ActionResolve,
					DedupKey: inc.raw.DedupKey,
					Severity: effSeverity,
					Step:     inc.raw.CurrentStep,
					Channels: channelsForStep(rule, inc.raw.CurrentStep),
					Reason:   "incident_recovered",
				}
			}
		}
		return noopDecision(rule.ID, defaultDedup, effSeverity, 0, "no_active_incident")
	}

	if !matchesTriggerRule(ev, rule) {
		return noopDecision(rule.ID, defaultDedup, effSeverity, 0, "rule_mismatch")
	}

	action := ActionFire
	step := 0
	channels := channelsForStep(rule, 0)
	reason := "rule_matched"

	if inc, exists := incidents[defaultDedup]; exists {
		if inc.raw.Acknowledged {
			return noopDecision(rule.ID, defaultDedup, effSeverity, inc.raw.CurrentStep, "incident_acknowledged")
		}
		nextStep, nextChans, due := nextEscalationStep(now, inc, rule.Escalation)
		if !due {
			return noopDecision(rule.ID, defaultDedup, effSeverity, inc.raw.CurrentStep, "deduplicated")
		}
		action = ActionEscalate
		step = nextStep
		channels = nextChans
		reason = "escalation_due"
	}

	if silID, silenced := matchingActiveSilence(now, ev, entityID, rule.ID, effSeverity, silences); silenced {
		return Decision{
			RuleID:   rule.ID,
			Action:   ActionSuppressSilenced,
			DedupKey: defaultDedup,
			Severity: effSeverity,
			Step:     step,
			Channels: []string{},
			Reason:   "silenced:" + silID,
		}
	}

	qh := rule.QuietHours
	if qh == nil {
		qh = globalQuiet
	}
	if qh != nil && isQuietHoursSuppressed(now, effSeverity, *qh) {
		return Decision{
			RuleID:   rule.ID,
			Action:   ActionSuppressQuiet,
			DedupKey: defaultDedup,
			Severity: effSeverity,
			Step:     step,
			Channels: []string{},
			Reason:   "quiet_hours",
		}
	}

	return Decision{
		RuleID:   rule.ID,
		Action:   action,
		DedupKey: defaultDedup,
		Severity: effSeverity,
		Step:     step,
		Channels: channels,
		Reason:   reason,
	}
}

func noopDecision(ruleID, dedupKey, severity string, step int, reason string) Decision {
	return Decision{
		RuleID:   ruleID,
		Action:   ActionNoop,
		DedupKey: dedupKey,
		Severity: severity,
		Step:     step,
		Channels: []string{},
		Reason:   reason,
	}
}

func matchesTriggerRule(ev EvalEvent, rule EvalRule) bool {
	if !slices.Contains(rule.EventTypes, ev.Type) {
		return false
	}
	if len(rule.Severities) > 0 && !slices.Contains(rule.Severities, ev.Severity) {
		return false
	}
	if rule.MinSeverity != "" && severityRank(ev.Severity) < severityRank(rule.MinSeverity) {
		return false
	}
	return matchesScopeFilters(ev, rule)
}

func matchesScopeFilters(ev EvalEvent, rule EvalRule) bool {
	if len(rule.MonitorIDs) > 0 && !slices.Contains(rule.MonitorIDs, ev.MonitorID) {
		return false
	}
	if len(rule.NodeIDs) > 0 && !slices.Contains(rule.NodeIDs, ev.NodeID) {
		return false
	}
	for _, requiredTag := range rule.Tags {
		if !slices.Contains(ev.Tags, requiredTag) {
			return false
		}
	}
	return true
}

func channelsForStep(rule EvalRule, step int) []string {
	for _, esc := range rule.Escalation {
		if esc.Step == step {
			return cloneStrings(esc.Channels)
		}
	}
	if len(rule.Escalation) > 0 {
		return cloneStrings(rule.Escalation[0].Channels)
	}
	return cloneStrings(rule.Channels)
}

func nextEscalationStep(now time.Time, inc parsedIncident, steps []EscalationStep) (int, []string, bool) {
	if len(steps) == 0 {
		return 0, nil, false
	}
	elapsed := now.Sub(inc.openedAt)
	bestStep := inc.raw.CurrentStep
	var bestChans []string
	found := false
	for _, s := range steps {
		if s.Step <= inc.raw.CurrentStep {
			continue
		}
		if elapsed >= time.Duration(s.EscalateAfterS)*time.Second && s.Step >= bestStep {
			bestStep = s.Step
			bestChans = cloneStrings(s.Channels)
			found = true
		}
	}
	return bestStep, bestChans, found
}

func isQuietHoursSuppressed(now time.Time, severity string, qh QuietHours) bool {
	if slices.Contains(qh.BypassSeverities, severity) {
		return false
	}
	startMin, _ := parseHHMM(qh.Start)
	endMin, _ := parseHHMM(qh.End)
	utc := now.UTC()
	nowMin := utc.Hour()*60 + utc.Minute()
	if startMin < endMin {
		return nowMin >= startMin && nowMin < endMin
	}
	return nowMin >= startMin || nowMin < endMin
}

func matchingActiveSilence(
	now time.Time,
	ev EvalEvent,
	entityID, ruleID, effSeverity string,
	silences []parsedSilence,
) (string, bool) {
	for _, s := range silences {
		if now.Before(s.startsAt) || !now.Before(s.endsAt) {
			continue
		}
		m := s.raw.Matcher
		if m.RuleID != "" && m.RuleID != ruleID {
			continue
		}
		if m.EventType != "" && m.EventType != ev.Type {
			continue
		}
		if m.EntityID != "" && m.EntityID != entityID {
			continue
		}
		if m.MonitorID != "" && m.MonitorID != ev.MonitorID {
			continue
		}
		if m.NodeID != "" && m.NodeID != ev.NodeID {
			continue
		}
		if m.Severity != "" && m.Severity != effSeverity && m.Severity != ev.Severity {
			continue
		}
		allTags := true
		for _, tag := range m.Tags {
			if !slices.Contains(ev.Tags, tag) {
				allTags = false
				break
			}
		}
		if allTags {
			return s.raw.ID, true
		}
	}
	return "", false
}
