package alertsvc

import (
	"encoding/json"
	"io"
	"net"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	maxJSONBodyBytes    = 1 << 20
	maxRuleNameRunes    = 80
	maxSummaryRunes     = 160
	maxEventTypesPerRul = 32
	maxEscalationSteps  = 10
	maxEscalateAfterSec = 604800
	maxSMTPRecipients   = 50
)

var (
	idPattern        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	eventTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)
	entitySlugPat    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	hhmmPattern      = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)
	ntfyTopicPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

// DecodeJSON strictly decodes a JSON body capped at 1 MiB, rejecting null, unknown fields, and trailing data.
func DecodeJSON(r io.Reader, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r, maxJSONBodyBytes+1))
	if err != nil || len(raw) > maxJSONBodyBytes {
		return ErrInvalidInput
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return ErrInvalidInput
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return ErrInvalidInput
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrInvalidInput
	}
	return nil
}

// ValidateID checks canonical rule and silence identifiers (^[a-z0-9][a-z0-9-]{1,47}$).
func ValidateID(id string) error {
	if !idPattern.MatchString(id) {
		return ErrInvalidInput
	}
	return nil
}

func validateActor(actor string) (string, error) {
	clean := strings.TrimSpace(actor)
	if clean == "" || utf8.RuneCountInString(clean) > 80 || hasControl(clean) {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

func isValidSeverity(s string) bool {
	return s == SeverityInfo || s == SeverityWarning || s == SeverityCritical
}

func isValidChannel(ch string) bool {
	return ch == ChannelNtfy || ch == ChannelWebhook || ch == ChannelSMTP
}

func isValidEventType(et string) bool {
	return len(et) <= 64 && !strings.HasPrefix(et, "alerts.") && eventTypePattern.MatchString(et)
}

func isValidEntitySlug(id string) bool {
	return entitySlugPat.MatchString(id) && !strings.Contains(id, ":")
}

func dedupPreserveOrder(items []string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if !slices.Contains(out, it) {
			out = append(out, it)
		}
	}
	return out
}

func validateEntityFilter(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", nil
	}
	if kind, val, ok := strings.Cut(clean, ":"); ok {
		if (kind != "monitor" && kind != "node" && kind != "tag") || !isValidEntitySlug(val) {
			return "", ErrInvalidInput
		}
		return kind + ":" + val, nil
	}
	if !isValidEntitySlug(clean) {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateQuietHoursInput(qh *QuietHours) (*QuietHours, error) {
	if qh == nil {
		return nil, nil
	}
	startMin, ok1 := parseHHMM(qh.Start)
	endMin, ok2 := parseHHMM(qh.End)
	if !ok1 || !ok2 || startMin == endMin {
		return nil, ErrInvalidInput
	}
	for _, sev := range qh.BypassSeverities {
		if !isValidSeverity(sev) {
			return nil, ErrInvalidInput
		}
	}
	return &QuietHours{
		Start:            qh.Start,
		End:              qh.End,
		BypassSeverities: dedupPreserveOrder(qh.BypassSeverities),
	}, nil
}

func parseHHMM(raw string) (int, bool) {
	m := hhmmPattern.FindStringSubmatch(raw)
	if len(m) != 3 {
		return 0, false
	}
	hh, _ := strconv.Atoi(m[1])
	mm, _ := strconv.Atoi(m[2])
	return hh*60 + mm, true
}

func normalizeRuleInput(in RuleInput) (Rule, error) {
	if err := ValidateID(in.ID); err != nil {
		return Rule{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxRuleNameRunes || hasControl(name) {
		return Rule{}, ErrInvalidInput
	}
	if len(in.EventTypes) == 0 || len(in.EventTypes) > maxEventTypesPerRul {
		return Rule{}, ErrInvalidInput
	}
	for _, et := range in.EventTypes {
		if !isValidEventType(et) {
			return Rule{}, ErrInvalidInput
		}
	}
	for _, sev := range in.Severities {
		if !isValidSeverity(sev) {
			return Rule{}, ErrInvalidInput
		}
	}
	entityFilter, err := validateEntityFilter(in.EntityFilter)
	if err != nil {
		return Rule{}, err
	}
	for _, ch := range in.Channels {
		if !isValidChannel(ch) {
			return Rule{}, ErrInvalidInput
		}
	}
	qh, err := validateQuietHoursInput(in.QuietHours)
	if err != nil {
		return Rule{}, err
	}
	if len(in.Escalation) > maxEscalationSteps {
		return Rule{}, ErrInvalidInput
	}
	steps := make([]EscalationStep, 0, len(in.Escalation))
	prevStep := -1
	for _, esc := range in.Escalation {
		if esc.Step < 0 || esc.Step <= prevStep || len(esc.Channels) == 0 {
			return Rule{}, ErrInvalidInput
		}
		if (esc.Step == 0 && esc.EscalateAfterS < 0) || (esc.Step > 0 && (esc.EscalateAfterS < 1 || esc.EscalateAfterS > maxEscalateAfterSec)) {
			return Rule{}, ErrInvalidInput
		}
		for _, ch := range esc.Channels {
			if !isValidChannel(ch) {
				return Rule{}, ErrInvalidInput
			}
		}
		prevStep = esc.Step
		steps = append(steps, EscalationStep{
			Step:           esc.Step,
			EscalateAfterS: esc.EscalateAfterS,
			Channels:       dedupPreserveOrder(esc.Channels),
		})
	}
	return Rule{
		ID:           in.ID,
		Name:         name,
		Enabled:      in.Enabled,
		EventTypes:   dedupPreserveOrder(in.EventTypes),
		Severities:   dedupPreserveOrder(in.Severities),
		EntityFilter: entityFilter,
		Channels:     dedupPreserveOrder(in.Channels),
		QuietHours:   qh,
		Escalation:   steps,
	}, nil
}

func normalizeSilenceInput(actor string, now time.Time, in SilenceInput) (Silence, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return Silence{}, err
	}
	if err := ValidateID(in.ID); err != nil {
		return Silence{}, err
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxSummaryRunes || hasControl(reason) {
		return Silence{}, ErrInvalidInput
	}
	startsAt, err1 := time.Parse(time.RFC3339Nano, strings.TrimSpace(in.StartsAt))
	endsAt, err2 := time.Parse(time.RFC3339Nano, strings.TrimSpace(in.EndsAt))
	if err1 != nil || err2 != nil || !endsAt.After(startsAt) {
		return Silence{}, ErrInvalidInput
	}
	m := in.Matcher
	if m.RuleID == "" && m.EventType == "" && m.EntityID == "" && m.MonitorID == "" && m.NodeID == "" && m.Severity == "" && len(m.Tags) == 0 {
		return Silence{}, ErrInvalidInput
	}
	if m.RuleID != "" && ValidateID(m.RuleID) != nil {
		return Silence{}, ErrInvalidInput
	}
	if m.EventType != "" && !isValidEventType(m.EventType) {
		return Silence{}, ErrInvalidInput
	}
	for _, slug := range []string{m.EntityID, m.MonitorID, m.NodeID} {
		if slug != "" && !isValidEntitySlug(slug) {
			return Silence{}, ErrInvalidInput
		}
	}
	if m.Severity != "" && !isValidSeverity(m.Severity) {
		return Silence{}, ErrInvalidInput
	}
	for _, tag := range m.Tags {
		if strings.TrimSpace(tag) == "" || len(tag) > 64 || hasControl(tag) || strings.Contains(tag, ",") {
			return Silence{}, ErrInvalidInput
		}
	}
	m.Tags = dedupPreserveOrder(m.Tags)
	return Silence{
		ID:        in.ID,
		Reason:    reason,
		Matcher:   m,
		StartsAt:  stamp(startsAt),
		EndsAt:    stamp(endsAt),
		CreatedBy: cleanActor,
		CreatedAt: stamp(now),
	}, nil
}

func validateChannelTimeout(ms int) bool {
	return ms == 0 || (ms >= 1000 && ms <= 10000)
}

func validateGuardedChannelURL(raw string) error {
	if hasControl(raw) || strings.ContainsFunc(raw, unicode.IsSpace) {
		return ErrInvalidInput
	}
	if err := probeguard.ValidateTargetURL(raw); err != nil {
		return ErrInvalidInput
	}
	u, _ := url.Parse(raw)
	if _, err := probeguard.CheckLiteral(u.Hostname()); err != nil {
		return ErrInvalidInput
	}
	return nil
}

func parseSafeEmail(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 254 || hasControl(trimmed) {
		return "", false
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address == "" || hasControl(addr.Address) || strings.ContainsAny(addr.Address, " \t<>") {
		return "", false
	}
	return addr.Address, true
}

func validateChannelConfigInput(channel string, in ChannelConfigInput) (ChannelConfigInput, error) {
	switch channel {
	case ChannelNtfy:
		if in.Ntfy == nil || in.Webhook != nil || in.SMTP != nil {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		c := *in.Ntfy
		if err := validateGuardedChannelURL(c.URL); err != nil || !validateChannelTimeout(c.TimeoutMS) {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		if c.Topic != "" && !ntfyTopicPattern.MatchString(c.Topic) {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		if hasControl(c.BearerToken) || strings.ContainsAny(c.BearerToken, " \t") {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		return ChannelConfigInput{Ntfy: &c}, nil

	case ChannelWebhook:
		if in.Webhook == nil || in.Ntfy != nil || in.SMTP != nil {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		c := *in.Webhook
		if err := validateGuardedChannelURL(c.URL); err != nil || !validateChannelTimeout(c.TimeoutMS) || hasControl(c.SigningSecret) {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		return ChannelConfigInput{Webhook: &c}, nil

	case ChannelSMTP:
		if in.SMTP == nil || in.Ntfy != nil || in.Webhook != nil {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		c := *in.SMTP
		host := strings.TrimSpace(strings.TrimSuffix(c.Host, "."))
		if host == "" || len(host) > 253 || hasControl(host) || strings.ContainsAny(host, " \t/@?#%\\") {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		if _, err := probeguard.CheckLiteral(host); err != nil {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		if c.Port < 1 || c.Port > 65535 || !validateChannelTimeout(c.TimeoutMS) {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		if (c.Username == "") != (c.Password == "") || hasControl(c.Username) || hasControl(c.Subject) {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		fromAddr, ok := parseSafeEmail(c.From)
		if !ok || len(c.To) == 0 || len(c.To) > maxSMTPRecipients {
			return ChannelConfigInput{}, ErrInvalidInput
		}
		toAddrs := make([]string, 0, len(c.To))
		for _, rcpt := range c.To {
			parsed, valid := parseSafeEmail(rcpt)
			if !valid {
				return ChannelConfigInput{}, ErrInvalidInput
			}
			toAddrs = append(toAddrs, parsed)
		}
		c.Host = host
		c.From = fromAddr
		c.To = dedupPreserveOrder(toAddrs)
		return ChannelConfigInput{SMTP: &c}, nil

	default:
		return ChannelConfigInput{}, ErrInvalidInput
	}
}

func isCleanRoomSafeText(s string) bool {
	if utf8.RuneCountInString(s) > maxSummaryRunes || hasControl(s) || strings.Contains(s, "://") {
		return false
	}
	lower := strings.ToLower(s)
	for _, marker := range []string{"syn_mcp_", "syn_sess_", "bearer ", "-----begin", "password=", "secret="} {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	tokens := strings.FieldsFunc(s, func(r rune) bool {
		return !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == ':' || r == '.' || r == '[' || r == ']' || r == '%')
	})
	for _, tok := range tokens {
		for _, part := range strings.FieldsFunc(tok, func(r rune) bool { return r == '[' || r == ']' }) {
			if z := strings.IndexByte(part, '%'); z >= 0 {
				part = part[:z]
			}
			clean := strings.Trim(part, ".")
			if strings.Count(clean, ":") >= 2 && net.ParseIP(strings.TrimSuffix(clean, ":")) != nil {
				return false
			}
			if strings.Contains(clean, ".") {
				for _, run := range strings.FieldsFunc(clean, func(r rune) bool { return (r < '0' || r > '9') && r != '.' }) {
					trimmed := strings.Trim(run, ".")
					if len(strings.Split(trimmed, ".")) == 4 && net.ParseIP(trimmed) != nil {
						return false
					}
				}
			}
		}
	}
	return true
}
