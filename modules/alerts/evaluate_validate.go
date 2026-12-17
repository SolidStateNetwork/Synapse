package alerts

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	eventTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)
	idSlugPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	hhmmPattern      = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)
)

type parsedSilence struct {
	raw      Silence
	startsAt time.Time
	endsAt   time.Time
}

type parsedIncident struct {
	raw      ActiveIncident
	openedAt time.Time
}

func (e *Engine) resolveNow(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return e.clock().UTC(), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, errors.New("invalid now timestamp")
	}
	return parsed.UTC(), nil
}

func resolveEntityID(ev EvalEvent) string {
	switch {
	case strings.TrimSpace(ev.EntityID) != "":
		return strings.TrimSpace(ev.EntityID)
	case strings.TrimSpace(ev.MonitorID) != "":
		return strings.TrimSpace(ev.MonitorID)
	case strings.TrimSpace(ev.NodeID) != "":
		return strings.TrimSpace(ev.NodeID)
	default:
		return "global"
	}
}

func formatDedupKey(ruleID, eventType, entityID string) string {
	return fmt.Sprintf("%s:%s:%s", ruleID, eventType, entityID)
}

func isRecoveryEvent(ev EvalEvent) (string, bool) {
	if ev.Type == EventHealthCheckRecovered {
		return EventHealthCheckDown, true
	}
	if strings.HasSuffix(ev.Type, ".recovered") {
		return strings.TrimSuffix(ev.Type, ".recovered") + ".down", true
	}
	if ev.Resolved {
		return ev.Type, true
	}
	return "", false
}

func validateEvalEvent(ev EvalEvent) error {
	if !eventTypePattern.MatchString(ev.Type) || len(ev.Type) > maxIdentifierLen {
		return errors.New("invalid event type")
	}
	if severityRank(ev.Severity) == 0 {
		return errors.New("invalid event severity")
	}
	for _, id := range []string{ev.EntityID, ev.MonitorID, ev.NodeID} {
		if id != "" && (!idSlugPattern.MatchString(id) || strings.Contains(id, ":")) {
			return errors.New("invalid event entity identifier")
		}
	}
	return nil
}

func validateEvalRule(rule EvalRule, seen map[string]bool) error {
	if !idSlugPattern.MatchString(rule.ID) || seen[rule.ID] {
		return errors.New("invalid or duplicate rule id")
	}
	seen[rule.ID] = true
	if len(rule.EventTypes) == 0 {
		return errors.New("rule event_types required")
	}
	for _, et := range rule.EventTypes {
		if !eventTypePattern.MatchString(et) {
			return errors.New("invalid rule event_type")
		}
	}
	for _, sev := range rule.Severities {
		if severityRank(sev) == 0 {
			return errors.New("invalid rule severity filter")
		}
	}
	if rule.MinSeverity != "" && severityRank(rule.MinSeverity) == 0 {
		return errors.New("invalid rule min_severity")
	}
	if rule.Severity != "" && severityRank(rule.Severity) == 0 {
		return errors.New("invalid rule severity override")
	}
	if rule.QuietHours != nil {
		if err := validateQuietHours(*rule.QuietHours); err != nil {
			return err
		}
	}
	for _, esc := range rule.Escalation {
		if esc.Step < 0 || esc.EscalateAfterS < 0 {
			return errors.New("invalid escalation step")
		}
	}
	return nil
}

func validateQuietHours(qh QuietHours) error {
	startMin, err := parseHHMM(qh.Start)
	if err != nil {
		return err
	}
	endMin, err := parseHHMM(qh.End)
	if err != nil {
		return err
	}
	if startMin == endMin {
		return errors.New("quiet_hours start and end must differ")
	}
	for _, sev := range qh.BypassSeverities {
		if severityRank(sev) == 0 {
			return errors.New("invalid quiet_hours bypass severity")
		}
	}
	return nil
}

func parseHHMM(raw string) (int, error) {
	m := hhmmPattern.FindStringSubmatch(raw)
	if len(m) != 3 {
		return 0, errors.New("invalid quiet_hours HH:MM format")
	}
	hh, _ := strconv.Atoi(m[1])
	mm, _ := strconv.Atoi(m[2])
	return hh*60 + mm, nil
}

func parseSilences(in []Silence) ([]parsedSilence, error) {
	seen := make(map[string]bool, len(in))
	out := make([]parsedSilence, 0, len(in))
	for _, s := range in {
		if !idSlugPattern.MatchString(s.ID) || seen[s.ID] {
			return nil, errors.New("invalid or duplicate silence id")
		}
		seen[s.ID] = true
		startsAt, err1 := time.Parse(time.RFC3339Nano, s.StartsAt)
		endsAt, err2 := time.Parse(time.RFC3339Nano, s.EndsAt)
		if err1 != nil || err2 != nil || !endsAt.After(startsAt) {
			return nil, errors.New("invalid silence window")
		}
		m := s.Matcher
		if m.RuleID == "" && m.EventType == "" && m.EntityID == "" && m.MonitorID == "" && m.NodeID == "" && m.Severity == "" && len(m.Tags) == 0 {
			return nil, errors.New("silence matcher requires at least one constraint")
		}
		out = append(out, parsedSilence{raw: s, startsAt: startsAt.UTC(), endsAt: endsAt.UTC()})
	}
	return out, nil
}

func parseActiveIncidents(in []ActiveIncident) (map[string]parsedIncident, error) {
	out := make(map[string]parsedIncident, len(in))
	for _, inc := range in {
		if !idSlugPattern.MatchString(inc.RuleID) || strings.TrimSpace(inc.DedupKey) == "" || inc.CurrentStep < 0 {
			return nil, errors.New("invalid active_incident")
		}
		openedAt, err := time.Parse(time.RFC3339Nano, inc.OpenedAt)
		if err != nil {
			return nil, errors.New("invalid active_incident opened_at")
		}
		out[inc.DedupKey] = parsedIncident{raw: inc, openedAt: openedAt.UTC()}
	}
	return out, nil
}

func cloneStrings(src []string) []string {
	if len(src) == 0 {
		return []string{}
	}
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}
