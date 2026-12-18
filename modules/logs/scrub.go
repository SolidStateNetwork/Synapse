package logs

import (
	"regexp"
	"sort"
	"strings"
)

const (
	// RedactedPlaceholder replaces every detected secret in log output and burst samples.
	RedactedPlaceholder = "[REDACTED_SECRET]"
	minKnownSecretLen   = 6
)

var (
	ansiOSCPattern  = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\|$)`)
	ansiDCSPattern  = regexp.MustCompile(`\x1b[PX^_][^\x1b]*(?:\x1b\\|$)`)
	ansiCSIPattern  = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	ansiTwoByte     = regexp.MustCompile(`\x1b[@-Z\\-_]`)
	pemBlockPattern = regexp.MustCompile(`(?s)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----.*?-----[E]ND (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	pemLinePattern  = regexp.MustCompile(`-----(?:[B]EGIN|[E]ND) (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	bearerPattern   = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	synTokenPattern = regexp.MustCompile(`\bsyn_(?:setup|join|sess|mcp)_[A-Za-z0-9._~+/=-]{3,}`)
	ghTokenPattern  = regexp.MustCompile(`\b(?:[g]hp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,})\b`)
	skTokenPattern  = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}\b`)
	kvSecretPattern = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|secret|token|api[-_]key))(["']?\s*[:=]\s*)(?:"([^"]+)"|'([^']+)'|([^\s&"',;}\]]+))`)
)

type scrubSegment struct {
	text     string
	redacted bool
}

// ScrubLine strips ANSI/control escape sequences (preserving '\t') and applies
// two-layer secret scrubbing (Layer 1: longest-first known Vault secrets with
// trimmed len >= 6; Layer 2: deterministic stdlib token/PEM/key-value patterns).
// It never mutates, logs, or echoes knownSecrets.
func ScrubLine(line string, knownSecrets []string) (string, int) {
	cleaned := stripANSIAndControls(line)
	segments := []scrubSegment{{text: cleaned, redacted: false}}
	totalRedacted := 0

	var n int
	segments, n = applyKnownSecrets(segments, knownSecrets)
	totalRedacted += n

	segments, n = replaceFullRegex(segments, pemBlockPattern)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, pemLinePattern)
	totalRedacted += n

	flattenNewlines(segments)

	segments, n = replaceBearerTokens(segments)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, synTokenPattern)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, ghTokenPattern)
	totalRedacted += n
	segments, n = replaceFullRegex(segments, skTokenPattern)
	totalRedacted += n
	segments, n = replaceKeyValueSecrets(segments)
	totalRedacted += n

	var b strings.Builder
	for _, seg := range segments {
		b.WriteString(seg.text)
	}
	return b.String(), totalRedacted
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
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func flattenNewlines(segments []scrubSegment) {
	for i := range segments {
		if segments[i].redacted {
			continue
		}
		t := strings.ReplaceAll(segments[i].text, "\r\n", " ")
		t = strings.ReplaceAll(t, "\r", " ")
		t = strings.ReplaceAll(t, "\n", " ")
		segments[i].text = t
	}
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
				next = append(next,
					scrubSegment{text: prefix + delim + key + sep + `"`, redacted: false},
					scrubSegment{text: RedactedPlaceholder, redacted: true},
					scrubSegment{text: `"`, redacted: false},
				)
				count++
			case loc[10] >= 0:
				next = append(next,
					scrubSegment{text: prefix + delim + key + sep + `'`, redacted: false},
					scrubSegment{text: RedactedPlaceholder, redacted: true},
					scrubSegment{text: `'`, redacted: false},
				)
				count++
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
