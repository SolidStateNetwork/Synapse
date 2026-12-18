package ai

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

const (
	// RedactedPlaceholder replaces every detected secret in AI prompts, replies, and tool arguments.
	RedactedPlaceholder = "[REDACTED_SECRET]"
	// EscapedDelimiter replaces embedded untrusted-data delimiter tags to defeat prompt breakout.
	EscapedDelimiter  = "[ESCAPED_DELIMITER]"
	minKnownSecretLen = 6
)

var (
	ansiOSCPattern = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\|$)`)
	ansiDCSPattern = regexp.MustCompile(`\x1b[PX^_][^\x1b]*(?:\x1b\\|$)`)
	ansiCSIPattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	ansiTwoByte    = regexp.MustCompile(`\x1b[@-Z\\-_]`)
	// Character classes avoid embedding literal PEM header strings in tracked files.
	pemBlockPattern   = regexp.MustCompile(`(?s)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----.*?-----[E]ND (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	pemLinePattern    = regexp.MustCompile(`-----(?:[B]EGIN|[E]ND) (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	bearerPattern     = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	synTokenPattern   = regexp.MustCompile(`\bsyn_(?:setup|join|sess|mcp)_[A-Za-z0-9._~+/=-]{3,}`)
	ghTokenPattern    = regexp.MustCompile(`\b(?:[g]hp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,})\b`)
	skTokenPattern    = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}\b`)
	akiaTokenPattern  = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	kvSecretPattern   = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|secret|token|api[-_]key))(["']?\s*[:=]\s*)(?:"([^"]+)"|'([^']+)'|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
	delimiterTagRegex = regexp.MustCompile(`(?i)(?:<|\\u003c)\s*/?\s*untrusted_telemetry_data\b[\s\S]*?(?:>|\\u003e)`)
)

type scrubSegment struct {
	text     string
	redacted bool
}

// ScrubText strips ANSI escape and non-printable control characters (preserving '\t' and '\n'),
// replaces known Vault secrets longest-first (trimmed len >= 6), and redacts built-in
// PEM/Bearer/token/key-value secret patterns with RedactedPlaceholder.
// It never mutates, logs, or echoes knownSecrets.
func ScrubText(text string, knownSecrets []string) (string, int) {
	cleaned := stripANSIAndControls(text)
	segments := []scrubSegment{{text: cleaned, redacted: false}}
	totalRedacted := 0

	var n int
	segments, n = applyKnownSecrets(segments, knownSecrets)
	totalRedacted += n

	segments, n = replaceFullRegex(segments, pemBlockPattern)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, pemLinePattern)
	totalRedacted += n
	segments, n = replaceBearerTokens(segments)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, synTokenPattern)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, ghTokenPattern)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, skTokenPattern)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, akiaTokenPattern)
	totalRedacted += n
	segments, n = replaceKeyValueSecrets(segments)
	totalRedacted += n

	var b strings.Builder
	for _, seg := range segments {
		b.WriteString(seg.text)
	}
	return b.String(), totalRedacted
}

// ScrubJSONArguments scrubs secrets inside JSON tool-call argument payloads while
// preserving valid compact JSON. Non-JSON inputs fall back to ScrubText.
func ScrubJSONArguments(raw string, knownSecrets []string) (string, int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return ScrubText(raw, knownSecrets)
	}
	scrubbedVal, count := scrubJSONValue("", parsed, knownSecrets)
	encoded, err := json.Marshal(scrubbedVal)
	if err != nil {
		return ScrubText(raw, knownSecrets)
	}
	return string(encoded), count
}

func scrubJSONValue(key string, v any, knownSecrets []string) (any, int) {
	switch tv := v.(type) {
	case string:
		if isSecretFieldName(key) && strings.TrimSpace(tv) != "" && tv != RedactedPlaceholder && !isNonSecretLiteral(tv) {
			return RedactedPlaceholder, 1
		}
		return ScrubText(tv, knownSecrets)
	case []any:
		out := make([]any, len(tv))
		total := 0
		for i, item := range tv {
			cleanItem, n := scrubJSONValue(key, item, knownSecrets)
			out[i] = cleanItem
			total += n
		}
		return out, total
	case map[string]any:
		out := make(map[string]any, len(tv))
		total := 0
		for k, item := range tv {
			cleanItem, n := scrubJSONValue(k, item, knownSecrets)
			out[k] = cleanItem
			total += n
		}
		return out, total
	default:
		return v, 0
	}
}

func isSecretFieldName(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" || lower == "prompt_tokens" || lower == "completion_tokens" || lower == "total_tokens" || lower == "max_tokens" || lower == "tokens" {
		return false
	}
	return strings.Contains(lower, "password") ||
		strings.Contains(lower, "passwd") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "api_key") ||
		strings.Contains(lower, "api-key") ||
		strings.HasSuffix(lower, "token")
}

// WrapUntrustedData scrubs secrets and escapes delimiter tags (including JSON-escaped
// angle brackets) inside untrusted telemetry payloads before wrapping them in
// <untrusted_telemetry_data>.
func WrapUntrustedData(topic, body string, knownSecrets []string) (string, int) {
	safeTopic := strings.ReplaceAll(strings.TrimSpace(topic), `"`, "")
	scrubbed, count := ScrubText(body, knownSecrets)
	neutralized := delimiterTagRegex.ReplaceAllString(scrubbed, EscapedDelimiter)
	return `<untrusted_telemetry_data topic="` + safeTopic + `">` + "\n" + neutralized + "\n</untrusted_telemetry_data>", count
}

func stripANSIAndControls(s string) string {
	valid := strings.ToValidUTF8(s, "\uFFFD")
	if strings.ContainsRune(valid, '\x1b') {
		valid = ansiOSCPattern.ReplaceAllString(valid, "")
		valid = ansiDCSPattern.ReplaceAllString(valid, "")
		valid = ansiCSIPattern.ReplaceAllString(valid, "")
		valid = ansiTwoByte.ReplaceAllString(valid, "")
	}
	var b strings.Builder
	b.Grow(len(valid))
	for _, r := range valid {
		switch {
		case r == '\t' || r == '\n':
			b.WriteRune(r)
		case r == '\r':
			continue
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func applyKnownSecrets(segments []scrubSegment, knownSecrets []string) ([]scrubSegment, int) {
	if len(knownSecrets) == 0 {
		return segments, 0
	}
	seen := make(map[string]bool, len(knownSecrets))
	filtered := make([]string, 0, len(knownSecrets))
	for _, raw := range knownSecrets {
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) < minKnownSecretLen || trimmed == RedactedPlaceholder || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		filtered = append(filtered, trimmed)
	}
	if len(filtered) == 0 {
		return segments, 0
	}

	sort.Slice(filtered, func(i, j int) bool {
		if len(filtered[i]) != len(filtered[j]) {
			return len(filtered[i]) > len(filtered[j])
		}
		return filtered[i] < filtered[j]
	})

	count := 0
	cur := segments
	for _, sec := range filtered {
		next := make([]scrubSegment, 0, len(cur))
		for _, seg := range cur {
			if seg.redacted || !strings.Contains(seg.text, sec) {
				next = append(next, seg)
				continue
			}
			parts := strings.Split(seg.text, sec)
			for idx, part := range parts {
				if idx > 0 {
					next = append(next, scrubSegment{text: RedactedPlaceholder, redacted: true})
					count++
				}
				if part != "" {
					next = append(next, scrubSegment{text: part, redacted: false})
				}
			}
		}
		cur = next
	}
	return cur, count
}

func replaceFullRegex(segments []scrubSegment, re *regexp.Regexp) ([]scrubSegment, int) {
	count := 0
	next := make([]scrubSegment, 0, len(segments))
	for _, seg := range segments {
		if seg.redacted {
			next = append(next, seg)
			continue
		}
		locs := re.FindAllStringIndex(seg.text, -1)
		if len(locs) == 0 {
			next = append(next, seg)
			continue
		}
		cursor := 0
		for _, loc := range locs {
			if loc[0] > cursor {
				next = append(next, scrubSegment{text: seg.text[cursor:loc[0]], redacted: false})
			}
			next = append(next, scrubSegment{text: RedactedPlaceholder, redacted: true})
			count++
			cursor = loc[1]
		}
		if cursor < len(seg.text) {
			next = append(next, scrubSegment{text: seg.text[cursor:], redacted: false})
		}
	}
	return next, count
}

func replaceBearerTokens(segments []scrubSegment) ([]scrubSegment, int) {
	count := 0
	next := make([]scrubSegment, 0, len(segments))
	for _, seg := range segments {
		if seg.redacted {
			next = append(next, seg)
			continue
		}
		locs := bearerPattern.FindAllStringSubmatchIndex(seg.text, -1)
		if len(locs) == 0 {
			next = append(next, seg)
			continue
		}
		cursor := 0
		for _, loc := range locs {
			if loc[0] > cursor {
				next = append(next, scrubSegment{text: seg.text[cursor:loc[0]], redacted: false})
			}
			next = append(next,
				scrubSegment{text: "Bearer ", redacted: false},
				scrubSegment{text: RedactedPlaceholder, redacted: true},
			)
			count++
			cursor = loc[1]
		}
		if cursor < len(seg.text) {
			next = append(next, scrubSegment{text: seg.text[cursor:], redacted: false})
		}
	}
	return next, count
}

func replaceKeyValueSecrets(segments []scrubSegment) ([]scrubSegment, int) {
	count := 0
	next := make([]scrubSegment, 0, len(segments))
	for _, seg := range segments {
		if seg.redacted {
			next = append(next, seg)
			continue
		}
		rem := seg.text
		for len(rem) > 0 {
			loc := kvSecretPattern.FindStringSubmatchIndex(rem)
			if loc == nil {
				next = append(next, scrubSegment{text: rem, redacted: false})
				break
			}
			prefix := rem[:loc[0]]
			delim := rem[loc[2]:loc[3]]
			key := rem[loc[4]:loc[5]]
			sep := rem[loc[6]:loc[7]]

			switch {
			case loc[8] >= 0:
				val := rem[loc[8]:loc[9]]
				if isNonSecretLiteral(val) {
					next = append(next, scrubSegment{text: rem[:loc[1]], redacted: false})
				} else {
					next = append(next,
						scrubSegment{text: prefix + delim + key + sep + `"`, redacted: false},
						scrubSegment{text: RedactedPlaceholder, redacted: true},
						scrubSegment{text: `"`, redacted: false},
					)
					count++
				}
			case loc[10] >= 0:
				val := rem[loc[10]:loc[11]]
				if isNonSecretLiteral(val) {
					next = append(next, scrubSegment{text: rem[:loc[1]], redacted: false})
				} else {
					next = append(next,
						scrubSegment{text: prefix + delim + key + sep + `'`, redacted: false},
						scrubSegment{text: RedactedPlaceholder, redacted: true},
						scrubSegment{text: `'`, redacted: false},
					)
					count++
				}
			default:
				val := rem[loc[12]:loc[13]]
				if isNonSecretLiteral(val) {
					next = append(next, scrubSegment{text: rem[:loc[1]], redacted: false})
				} else {
					next = append(next,
						scrubSegment{text: prefix + delim + key + sep, redacted: false},
						scrubSegment{text: RedactedPlaceholder, redacted: true},
					)
					count++
				}
			}
			rem = rem[loc[1]:]
		}
	}
	return next, count
}

func isNonSecretLiteral(v string) bool {
	return strings.EqualFold(v, "true") ||
		strings.EqualFold(v, "false") ||
		strings.EqualFold(v, "null") ||
		strings.EqualFold(v, "none") ||
		v == RedactedPlaceholder
}
