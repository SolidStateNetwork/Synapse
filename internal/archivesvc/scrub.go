package archivesvc

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	maxAlertSummaryRunes = 160
	minRedactionLen      = 4
	maxCollectedSecrets  = 128
	redactLiteral        = "[REDACTED_SECRET]"
	redactPathLiteral    = "[REDACTED_PATH]"
	redactIPLiteral      = "[REDACTED_IP]"
)

var (
	pemBlockRe    = regexp.MustCompile(`(?s)-----` + `BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----.*?-----` + `END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)
	pemLineRe     = regexp.MustCompile(`(?s)-----` + `BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*$`)
	pemMarkerRe   = regexp.MustCompile(`-----` + `(?:BEGIN|END) [A-Z0-9 ]+-----`)
	digestParamRe = regexp.MustCompile(`(?i)\b(username|nonce|opaque|cnonce|response)(\s*=\s*)("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s,;]+)`)
	synTokRe      = regexp.MustCompile(`\bsyn_[A-Za-z0-9_-]{8,}\b`)
	ghTokRe       = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,})\b`)
	glTokRe       = regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{12,}\b`)
	slackTokRe    = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	skTokRe       = regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{12,}\b`)
	awsTokRe      = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	gcpTokRe      = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	jwtRe         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	urlUserRe     = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s?#]+)(@)`)
	kvSecretRe    = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|passphrase|secret|token|api[-_]?key|x[_-]api[_-]key))(["']?\s*[:=]\s*)(?:"((?:\\.|[^"\\])*)"|'((?:\\.|[^'\\])*)'|"(\[REDACTED_SECRET\][^\s&',;}]*|[^\s&',;}\]]*)|'(\[REDACTED_SECRET\][^\s&",;}]*|[^\s&",;}\]]*)|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
)

func isRedactedPlaceholder(val string) bool {
	u := strings.Trim(val, `"'`)
	return u == redactLiteral || u == redactPathLiteral || u == redactIPLiteral || u == "[REDACTED]"
}

func isAuthSchemeWord(tok string) bool {
	switch strings.ToLower(strings.Trim(tok, `"'`)) {
	case "bearer", "basic", "token", "digest", "apikey":
		return true
	}
	return false
}

func isASCIIWordByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func isASCIISpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v'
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
		if c := s[i] | 0x20; c != 'b' && c != 't' && c != 'd' && c != 'a' {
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
		q, esc := rest[0], false
		for j := 1; j < len(rest); j++ {
			if esc {
				esc = false
			} else if rest[j] == '\\' {
				esc = true
			} else if rest[j] == q {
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

func redactAuthHeaders(s string) string {
	var b strings.Builder
	i, noDigestBefore := 0, -1
	for i < len(s) {
		matchStart, schemeEnd, matchEnd, ok := findNextAuthScheme(s, i)
		if !ok {
			if i == 0 {
				return s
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
					val := sm[3]
					if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
						return sm[1] + sm[2] + string(val[0]) + redactLiteral + string(val[len(val)-1])
					}
					return sm[1] + sm[2] + redactLiteral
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
				b.WriteString(redactLiteral)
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
				if nextTrim != "" && !strings.HasPrefix(nextTrim, redactLiteral) {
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
			switch quote {
			case '"':
				b.WriteString(`"` + redactLiteral + `"`)
			case '\'':
				b.WriteString(`'` + redactLiteral + `'`)
			default:
				b.WriteString(redactLiteral)
			}
		}
		i = tokEnd
	}
	b.WriteString(s[i:])
	return b.String()
}

func redactKVSecrets(s string) string {
	return kvSecretRe.ReplaceAllStringFunc(s, func(m string) string {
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
			return prefix + key + sep + `"` + redactLiteral + `"`
		case sm[10] >= 0:
			if isRedactedPlaceholder(m[sm[10]:sm[11]]) {
				return m
			}
			return prefix + key + sep + `'` + redactLiteral + `'`
		case sm[12] >= 0:
			if isRedactedPlaceholder(m[sm[12]:sm[13]]) {
				return m
			}
			return prefix + key + sep + `"` + redactLiteral
		case sm[14] >= 0:
			if isRedactedPlaceholder(m[sm[14]:sm[15]]) {
				return m
			}
			return prefix + key + sep + `'` + redactLiteral
		default:
			if isRedactedPlaceholder(m[sm[16]:sm[17]]) {
				return m
			}
			return prefix + key + sep + redactLiteral
		}
	})
}

func (s *Service) collectProjectSecrets(ctx context.Context, projectID string) ([]string, func()) {
	noop := func() {}
	if s.secrets == nil || projectID == "" {
		return nil, noop
	}
	keys, err := s.secrets.ListKeys(ctx, projectID)
	if err != nil || len(keys) == 0 {
		return nil, noop
	}
	bufs := make([][]byte, 0, min(len(keys), maxCollectedSecrets))
	vals := make([]string, 0, min(len(keys), maxCollectedSecrets))
	seen := make(map[string]struct{}, min(len(keys), maxCollectedSecrets))
	for _, k := range keys {
		raw, gerr := s.secrets.Get(ctx, VaultPurposeProjectSecrets, projectID, k)
		if gerr != nil || len(raw) == 0 {
			continue
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		clear(raw)
		trimmed := strings.TrimSpace(string(cp))
		if utf8.RuneCountInString(trimmed) < minRedactionLen || isRedactedPlaceholder(trimmed) {
			clear(cp)
			continue
		}
		if _, dup := seen[trimmed]; dup {
			clear(cp)
			continue
		}
		seen[trimmed] = struct{}{}
		bufs = append(bufs, cp)
		vals = append(vals, trimmed)
		if len(vals) >= maxCollectedSecrets {
			break
		}
	}
	sort.Slice(vals, func(i, j int) bool {
		if len(vals[i]) != len(vals[j]) {
			return len(vals[i]) > len(vals[j])
		}
		return vals[i] < vals[j]
	})
	return vals, func() {
		for _, b := range bufs {
			clear(b)
		}
		clear(vals)
	}
}

func scrubStructuralSecrets(text string) string {
	out := strings.ToValidUTF8(text, "")
	out = pemBlockRe.ReplaceAllString(out, redactLiteral)
	// Run auth-header redaction before stripping newlines so multi-line Digest
	// segments terminate at CR/LF instead of swallowing following auth schemes.
	out = redactAuthHeaders(out)
	out = stripControlChars(out)
	out = pemLineRe.ReplaceAllString(out, redactLiteral)
	out = pemMarkerRe.ReplaceAllString(out, redactLiteral)
	out = urlUserRe.ReplaceAllStringFunc(out, func(m string) string {
		sm := urlUserRe.FindStringSubmatch(m)
		if len(sm) != 4 || isRedactedPlaceholder(sm[2]) {
			return m
		}
		return sm[1] + redactLiteral + sm[3]
	})
	for _, re := range []*regexp.Regexp{synTokRe, ghTokRe, glTokRe, slackTokRe, skTokRe, awsTokRe, gcpTokRe, jwtRe} {
		out = re.ReplaceAllString(out, redactLiteral)
	}
	return redactKVSecrets(out)
}

func scrubKnownSecrets(text string, knownSecrets []string) string {
	out := text
	for _, v := range knownSecrets {
		trimmed := strings.TrimSpace(v)
		if utf8.RuneCountInString(trimmed) >= minRedactionLen && !isRedactedPlaceholder(trimmed) && strings.Contains(out, trimmed) {
			out = strings.ReplaceAll(out, trimmed, redactLiteral)
		}
	}
	return out
}

func scrubWithKnownSecrets(text string, knownSecrets []string) string {
	if text == "" {
		return ""
	}
	// Aligned order with modules/archive: structural -> clean-room -> known_secrets.
	out := scrubStructuralSecrets(text)
	out = stripCleanRoom(out)
	return scrubKnownSecrets(out, knownSecrets)
}

func scrubDetailValue(v any, knownSecrets []string) any {
	switch tv := v.(type) {
	case string:
		return scrubWithKnownSecrets(tv, knownSecrets)
	case []string:
		out := make([]string, len(tv))
		for i, item := range tv {
			out[i] = scrubWithKnownSecrets(item, knownSecrets)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, item := range tv {
			out[k] = scrubDetailValue(item, knownSecrets)
		}
		return out
	default:
		return v
	}
}
