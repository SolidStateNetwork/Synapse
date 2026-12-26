package archive

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// MinRedactionSecretLen prevents redacting overly short coincidental substrings.
	MinRedactionSecretLen = 6
	// RedactedPlaceholder replaces detected or caller-known secrets in text outputs.
	RedactedPlaceholder = "[REDACTED_SECRET]"
	// RedactedPathPlaceholder replaces local user home paths.
	RedactedPathPlaceholder = "[REDACTED_PATH]"
	// RedactedIPPlaceholder replaces IPv4 and IPv6 literals.
	RedactedIPPlaceholder = "[REDACTED_IP]"
)

var (
	pemBlockPattern = regexp.MustCompile(`(?s)-----` + `BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----.*?-----` + `END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)
	pemLinePattern  = regexp.MustCompile(`(?s)-----` + `BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*$`)
	pemMarkerRe     = regexp.MustCompile(`-----` + `(?:BEGIN|END) [A-Z0-9 ]+-----`)
	digestParamRe   = regexp.MustCompile(`(?i)\b(username|nonce|opaque|cnonce|response)(\s*=\s*)("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s,;]+)`)
	synTokenPattern = regexp.MustCompile(`\bsyn_[A-Za-z0-9_-]{8,}\b`)
	ghTokenPattern  = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,})\b`)
	glPatPattern    = regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{12,}\b`)
	xoxPattern      = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	skTokenPattern  = regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{12,}\b`)
	awsTokenPattern = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	aizaPattern     = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	jwtRe           = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	urlUserRe       = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s?#]+)(@)`)
	kvSecretRe      = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|passphrase|secret|token|api[-_]?key|x[_-]api[_-]key))(["']?\s*[:=]\s*)(?:"((?:\\.|[^"\\])*)"|'((?:\\.|[^'\\])*)'|"(\[REDACTED_SECRET\][^\s&',;}]*|[^\s&',;}\]]*)|'(\[REDACTED_SECRET\][^\s&",;}]*|[^\s&",;}\]]*)|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
	localPathRe     = regexp.MustCompile("(?i)(^|[\\s\"'(\\[=:;,/`<{|])(/(?:home|Users)/[A-Za-z0-9._-]+(?:/[^\\s\"'()\\[\\],;<>`|}]*)?)")

	archivePlaceholders = [...]string{RedactedPlaceholder, RedactedPathPlaceholder, RedactedIPPlaceholder}
	secretTokenPatterns = []*regexp.Regexp{
		synTokenPattern, ghTokenPattern, glPatPattern, xoxPattern,
		skTokenPattern, awsTokenPattern, aizaPattern, jwtRe,
	}
)

func isRedactedPlaceholder(val string) bool {
	u := strings.Trim(val, `"'`)
	return u == RedactedPlaceholder || u == RedactedPathPlaceholder || u == RedactedIPPlaceholder || u == "[REDACTED]"
}

func normalizeKnownSecrets(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		trimmed := strings.TrimSpace(s)
		if utf8.RuneCountInString(trimmed) < MinRedactionSecretLen || isRedactedPlaceholder(trimmed) {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func copyAndNormalizeKnownSecrets(raw []string) ([]string, func()) {
	if len(raw) == 0 {
		return nil, func() {}
	}
	bufs := make([][]byte, len(raw))
	copies := make([]string, len(raw))
	for i, s := range raw {
		b := []byte(s)
		bufs[i] = b
		copies[i] = string(b)
	}
	norm := normalizeKnownSecrets(copies)
	return norm, func() {
		for _, b := range bufs {
			clear(b)
		}
		clear(copies)
		clear(norm)
	}
}

func scrubStructuralSecrets(raw string) (string, int) {
	redactions := 0
	replaceCount := func(s string, re *regexp.Regexp) string {
		return re.ReplaceAllStringFunc(s, func(string) string {
			redactions++
			return RedactedPlaceholder
		})
	}

	cleaned := strings.ToValidUTF8(raw, "")
	cleaned = replaceCount(cleaned, pemBlockPattern)
	// Run auth-header redaction before stripping newlines so multi-line Digest
	// segments terminate at CR/LF instead of swallowing following auth schemes.
	var authN int
	cleaned, authN = redactAuthHeaders(cleaned)
	redactions += authN
	cleaned = stripControlChars(cleaned)
	cleaned = replaceCount(cleaned, pemLinePattern)
	cleaned = replaceCount(cleaned, pemMarkerRe)
	cleaned = urlUserRe.ReplaceAllStringFunc(cleaned, func(m string) string {
		sm := urlUserRe.FindStringSubmatch(m)
		if len(sm) != 4 || isRedactedPlaceholder(sm[2]) {
			return m
		}
		redactions++
		return sm[1] + RedactedPlaceholder + sm[3]
	})
	for _, re := range secretTokenPatterns {
		cleaned = replaceCount(cleaned, re)
	}
	var kvN int
	cleaned, kvN = redactKVSecrets(cleaned)
	redactions += kvN
	return cleaned, redactions
}

func scrubKnownSecrets(s string, normalizedSecrets []string) (string, int) {
	redactions := 0
	for _, secret := range normalizedSecrets {
		if n := strings.Count(s, secret); n > 0 {
			redactions += n
			s = strings.ReplaceAll(s, secret, RedactedPlaceholder)
		}
	}
	return s, redactions
}

func isASCIIWordByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func isASCIISpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v'
}

func isAuthSchemeWord(tok string) bool {
	switch strings.ToLower(strings.Trim(tok, `"'`)) {
	case "bearer", "basic", "token", "digest", "apikey":
		return true
	default:
		return false
	}
}

func skipAuthSep(s string) int {
	j := 0
	for j < len(s) && isASCIISpaceByte(s[j]) {
		j++
	}
	if j < len(s) && (s[j] == ':' || s[j] == '=') {
		j++
		for j < len(s) && isASCIISpaceByte(s[j]) {
			j++
		}
	}
	return j
}

func findNextAuthScheme(s string, from int) (start, schemeEnd, end int, ok bool) {
	for i := from; i < len(s); i++ {
		if i > 0 && isASCIIWordByte(s[i-1]) {
			continue
		}
		switch s[i] | 0x20 {
		case 'b', 't', 'd', 'a':
		default:
			continue
		}
		rem := len(s) - i
		for _, w := range [5]string{"bearer", "basic", "token", "digest", "apikey"} {
			if rem >= len(w) && strings.EqualFold(s[i:i+len(w)], w) {
				if sep := skipAuthSep(s[i+len(w):]); sep > 0 {
					return i, i + len(w), i + len(w) + sep, true
				}
				break
			}
		}
	}
	return 0, 0, 0, false
}

func scanAuthToken(rest string) (int, byte, bool) {
	if len(rest) == 0 {
		return 0, 0, false
	}
	if rest[0] == '"' || rest[0] == '\'' {
		q := rest[0]
		esc := false
		for j := 1; j < len(rest); j++ {
			if esc {
				esc = false
				continue
			}
			if rest[j] == '\\' {
				esc = true
				continue
			}
			if rest[j] == q {
				return j + 1, q, true
			}
		}
		return 0, q, false
	}
	j := 0
	for j < len(rest) {
		switch rest[j] {
		case ' ', '\t', '\r', '\n', '\f', '\v', '"', '\'', ';', ',':
			if j == 0 {
				return 0, 0, false
			}
			return j, 0, true
		}
		j++
	}
	return j, 0, j > 0
}

func digestSegmentEnd(rest string) int {
	var quote byte
	escaped := false
	for j := 0; j < len(rest); j++ {
		c := rest[j]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == ';' || c == '\r' || c == '\n' {
			return j
		}
	}
	return len(rest)
}

func redactAuthHeaders(s string) (string, int) {
	var b strings.Builder
	i, redactions, noDigestBefore := 0, 0, -1
	for i < len(s) {
		matchStart, schemeEnd, matchEnd, ok := findNextAuthScheme(s, i)
		if !ok {
			if i == 0 {
				return s, 0
			}
			break
		}
		if b.Cap() == 0 {
			b.Grow(len(s))
		}
		scheme, sep := s[matchStart:schemeEnd], s[schemeEnd:matchEnd]
		b.WriteString(s[i:matchStart])
		rest := s[matchEnd:]
		if strings.EqualFold(scheme, "digest") && matchEnd >= noDigestBefore {
			segEnd := digestSegmentEnd(rest)
			if digestParamRe.MatchString(rest[:segEnd]) {
				b.WriteString(scheme + sep)
				b.WriteString(digestParamRe.ReplaceAllStringFunc(rest[:segEnd], func(m string) string {
					sm := digestParamRe.FindStringSubmatch(m)
					if len(sm) != 4 || isRedactedPlaceholder(sm[3]) {
						return m
					}
					redactions++
					val := sm[3]
					if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
						return sm[1] + sm[2] + string(val[0]) + RedactedPlaceholder + string(val[len(val)-1])
					}
					return sm[1] + sm[2] + RedactedPlaceholder
				}))
				i = matchEnd + segEnd
				continue
			}
			noDigestBefore = matchEnd + segEnd
		}
		tokLen, quote, ok := scanAuthToken(rest)
		if !ok {
			b.WriteString(scheme + sep)
			if quote != 0 {
				end := strings.IndexAny(rest[1:], " \t\r\n,;")
				if end < 0 {
					end = len(rest) - 1
				}
				b.WriteByte(quote)
				b.WriteString(RedactedPlaceholder)
				redactions++
				i = matchEnd + 1 + end
				continue
			}
			i = matchEnd
			continue
		}
		tokEnd := matchEnd + tokLen
		tok := s[matchEnd:tokEnd]
		if quote == 0 && isAuthSchemeWord(tok) {
			if nextSep := skipAuthSep(s[tokEnd:]); nextSep > 0 {
				nextTrim := strings.TrimLeft(s[tokEnd+nextSep:], " \t:=")
				if nextTrim != "" && !strings.HasPrefix(nextTrim, RedactedPlaceholder) {
					b.WriteString(scheme + sep)
					i = matchEnd
					continue
				}
			}
		}
		b.WriteString(scheme + sep)
		if isRedactedPlaceholder(tok) {
			b.WriteString(tok)
		} else {
			redactions++
			switch quote {
			case '"':
				b.WriteString(`"` + RedactedPlaceholder + `"`)
			case '\'':
				b.WriteString(`'` + RedactedPlaceholder + `'`)
			default:
				b.WriteString(RedactedPlaceholder)
			}
		}
		i = tokEnd
	}
	b.WriteString(s[i:])
	return b.String(), redactions
}

func redactKVSecrets(s string) (string, int) {
	redactions := 0
	out := kvSecretRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := kvSecretRe.FindStringSubmatchIndex(m)
		if len(sm) < 18 {
			return m
		}
		prefix, key, sep := m[sm[2]:sm[3]], m[sm[4]:sm[5]], m[sm[6]:sm[7]]
		switch {
		case sm[8] >= 0:
			if isRedactedPlaceholder(m[sm[8]:sm[9]]) {
				return m
			}
			redactions++
			return prefix + key + sep + `"` + RedactedPlaceholder + `"`
		case sm[10] >= 0:
			if isRedactedPlaceholder(m[sm[10]:sm[11]]) {
				return m
			}
			redactions++
			return prefix + key + sep + `'` + RedactedPlaceholder + `'`
		case sm[12] >= 0:
			if isRedactedPlaceholder(m[sm[12]:sm[13]]) {
				return m
			}
			redactions++
			return prefix + key + sep + `"` + RedactedPlaceholder
		case sm[14] >= 0:
			if isRedactedPlaceholder(m[sm[14]:sm[15]]) {
				return m
			}
			redactions++
			return prefix + key + sep + `'` + RedactedPlaceholder
		default:
			if isRedactedPlaceholder(m[sm[16]:sm[17]]) {
				return m
			}
			redactions++
			return prefix + key + sep + RedactedPlaceholder
		}
	})
	return out, redactions
}
