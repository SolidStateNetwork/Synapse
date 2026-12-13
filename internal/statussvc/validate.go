package statussvc

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxTitleRunes = 80
	maxBodyRunes  = 2000
	maxHealthRef  = 64

	sourceManual = "manual"
	sourceWidget = "widget"
	sourceHealth = "health"

	stateOperational = "operational"
	stateMajorOutage = "major_outage"
	stateUnknown     = "unknown"

	incidentOpen     = "open"
	incidentResolved = "resolved"
)

var (
	slugPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	healthRefPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]*$`)

	componentStates = map[string]bool{
		stateOperational: true, "degraded": true, "partial_outage": true,
		stateMajorOutage: true, "maintenance": true, stateUnknown: true,
	}
	sourceKinds = map[string]bool{sourceManual: true, sourceWidget: true, sourceHealth: true}
	severities  = map[string]bool{"minor": true, "major": true, "maintenance": true}
	incStates   = map[string]bool{incidentOpen: true, incidentResolved: true}
)

// invalid wraps ErrInvalidInput with a short, safe reason that never echoes the offending value.
func invalid(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, reason)
}

func validateSlug(slug string) error {
	if !slugPattern.MatchString(slug) {
		return invalid("slug must be 2-48 lowercase letters, digits, or hyphens")
	}
	return nil
}

// normalizeLabel trims and validates a required single-line label (page title, component name, incident title).
func normalizeLabel(field, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if !utf8.ValidString(v) {
		return "", invalid(field + " must be valid UTF-8")
	}
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxTitleRunes {
		return "", invalid(fmt.Sprintf("%s must be 1-%d characters", field, maxTitleRunes))
	}
	if ContainsForbiddenReference(v) {
		return "", invalid(field + " must not contain URLs or IP addresses")
	}
	return v, nil
}

// normalizeBody trims and validates an optional incident body.
func normalizeBody(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if !utf8.ValidString(v) {
		return "", invalid("body must be valid UTF-8")
	}
	if utf8.RuneCountInString(v) > maxBodyRunes {
		return "", invalid(fmt.Sprintf("body must be at most %d characters", maxBodyRunes))
	}
	if ContainsForbiddenReference(v) {
		return "", invalid("body must not contain URLs or IP addresses")
	}
	return v, nil
}

// normalizeSource validates source_kind / source_ref and applies the manual default.
func normalizeSource(kind, ref string) (string, string, error) {
	kind = strings.TrimSpace(kind)
	ref = strings.TrimSpace(ref)
	if kind == "" {
		kind = sourceManual
	}
	if !sourceKinds[kind] {
		return "", "", invalid("source_kind must be manual, widget, or health")
	}
	switch kind {
	case sourceManual:
		if ref != "" {
			return "", "", invalid("source_ref must be empty for manual components")
		}
	case sourceWidget:
		if !slugPattern.MatchString(ref) {
			return "", "", invalid("source_ref must be a widget tile id for widget components")
		}
	case sourceHealth:
		if len(ref) > maxHealthRef || !healthRefPattern.MatchString(ref) {
			return "", "", invalid("source_ref must be at most 64 characters of [A-Za-z0-9._:-] for health components")
		}
	}
	return kind, ref, nil
}

// normalizeManualState applies the unknown default and validates the state enum.
func normalizeManualState(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		v = stateUnknown
	}
	if !componentStates[v] {
		return "", invalid("manual_state must be a valid component state")
	}
	return v, nil
}

func validateSeverity(v string) error {
	if !severities[v] {
		return invalid("severity must be minor, major, or maintenance")
	}
	return nil
}

func validateIncidentState(v string) error {
	if !incStates[v] {
		return invalid("state must be open or resolved")
	}
	return nil
}

// ContainsForbiddenReference reports whether s contains a URL scheme separator ("://") or an
// IPv4/IPv6 address literal. Times such as "10:30" and versions such as "1.2.3" are not flagged.
func ContainsForbiddenReference(s string) bool {
	if strings.Contains(s, "://") {
		return true
	}
	tokens := strings.FieldsFunc(s, func(r rune) bool { return !isAddressRune(r) })
	for _, tok := range tokens {
		for _, cand := range addressCandidates(tok) {
			if looksLikeIP(cand) {
				return true
			}
		}
	}
	return false
}

func isAddressRune(r rune) bool {
	switch {
	case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		return true
	case r == ':', r == '.', r == '[', r == ']', r == '%':
		return true
	}
	return false
}

// addressCandidates returns the token without brackets plus every bracketed segment (e.g. "[2001:db8::1]:443").
func addressCandidates(tok string) []string {
	out := []string{strings.NewReplacer("[", "", "]", "").Replace(tok)}
	rest := tok
	for {
		open := strings.IndexByte(rest, '[')
		if open < 0 {
			break
		}
		rest = rest[open+1:]
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			out = append(out, rest)
			break
		}
		out = append(out, rest[:end])
		rest = rest[end+1:]
	}
	return out
}

func looksLikeIP(cand string) bool {
	if zone := strings.IndexByte(cand, '%'); zone >= 0 {
		cand = cand[:zone]
	}
	cand = strings.Trim(cand, ".")
	if strings.Count(cand, ":") >= 2 {
		if net.ParseIP(cand) != nil || net.ParseIP(strings.TrimRight(cand, ":.")) != nil {
			return true
		}
	}
	// IPv4, optionally followed or preceded by a port or other colon-separated text.
	for _, part := range strings.Split(cand, ":") {
		if isDottedQuad(strings.Trim(part, ".")) {
			return true
		}
	}
	return false
}

// isDottedQuad accepts four numeric octets <= 255, including leading-zero forms that net.ParseIP rejects.
func isDottedQuad(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}
