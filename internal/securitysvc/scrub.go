package securitysvc

import (
	"context"
	"net"
	"regexp"
	"sort"
	"strings"
)

const (
	maxAlertSummaryRunes = 160
	minRedactionLen      = 4
	redactLiteral        = "[REDACTED_SECRET]"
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
	urlUserRe     = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@]+)(@)`)
	urlSchemeRe   = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	ipv4LiteralRe = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?`)
	ipv6BracketRe = regexp.MustCompile(`\[[0-9A-Fa-f:%._-]+\](?:/\d{1,3})?`)
	kvSecretRe    = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|passphrase|secret|token|api[-_]?key|x[_-]api[_-]key))(["']?\s*[:=]\s*)(?:"((?:\\.|[^"\\])*)"|'((?:\\.|[^'\\])*)'|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
)

func isAuthSchemeWord(tok string) bool {
	switch strings.ToLower(strings.Trim(tok, `"'`)) {
	case "bearer", "basic", "token", "digest", "apikey":
		return true
	default:
		return false
	}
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

// scanAuthToken parses a single quoted or unquoted auth token at offset 0 of rest.
// Returns (tokEnd, quoteByte, ok) where ok=false means no valid closed token starts at 0.
func scanAuthToken(rest string) (int, byte, bool) {
	if len(rest) == 0 {
		return 0, 0, false
	}
	if rest[0] == '"' || rest[0] == '\'' {
		q := rest[0]
		esc := false
		for j := 1; j < len(rest); j++ {
			c := rest[j]
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == q {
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

// digestSegmentEnd returns the index of the first unquoted ';', '\r', or '\n' in rest.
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

// redactAuthHeaders redacts Bearer/Basic/Token/Digest/ApiKey values even when preceded by
// repeated scheme keywords (e.g. "basic Basic <val>", "failed auth token Bearer <val>",
// "Bearer token <val>") or optional ":"/"=" separators, and scrubs Digest auth parameters.
func redactAuthHeaders(s string) string {
	var b strings.Builder
	i := 0
	noDigestBefore := -1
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
				b.WriteString(scheme)
				b.WriteString(sep)
				b.WriteString(digestParamRe.ReplaceAllStringFunc(rest[:segEnd], func(m string) string {
					sm := digestParamRe.FindStringSubmatch(m)
					if len(sm) != 4 {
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
			b.WriteString(scheme)
			b.WriteString(sep)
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
		// Only skip an unquoted scheme keyword when it is immediately followed by another scheme
		// separator and non-redacted value (prevents skipping quoted values or comma/semicolon terms).
		if quote == 0 && isAuthSchemeWord(s[matchEnd:tokEnd]) {
			if nextSep := skipAuthSep(s[tokEnd:]); nextSep > 0 {
				nextTrim := strings.TrimLeft(s[tokEnd+nextSep:], " \t:=")
				if nextTrim != "" && !strings.HasPrefix(nextTrim, redactLiteral) {
					b.WriteString(scheme)
					b.WriteString(sep)
					i = matchEnd
					continue
				}
			}
		}
		b.WriteString(scheme)
		b.WriteString(sep)
		switch quote {
		case '"':
			b.WriteString(`"` + redactLiteral + `"`)
		case '\'':
			b.WriteString(`'` + redactLiteral + `'`)
		default:
			b.WriteString(redactLiteral)
		}
		i = tokEnd
	}
	b.WriteString(s[i:])
	return b.String()
}

func redactKVSecrets(s string) string {
	return kvSecretRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := kvSecretRe.FindStringSubmatchIndex(m)
		if len(sm) < 14 {
			return m
		}
		prefix := m[sm[2]:sm[3]]
		key := m[sm[4]:sm[5]]
		sep := m[sm[6]:sm[7]]
		switch {
		case sm[8] >= 0:
			return prefix + key + sep + `"` + redactLiteral + `"`
		case sm[10] >= 0:
			return prefix + key + sep + `'` + redactLiteral + `'`
		default:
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
	bufs := make([][]byte, 0, len(keys))
	vals := make([]string, 0, len(keys))
	for _, k := range keys {
		raw, gerr := s.secrets.Get(ctx, VaultPurposeProjectSecrets, projectID, k)
		if gerr != nil || len(raw) == 0 {
			continue
		}
		bufs = append(bufs, raw)
		vals = append(vals, string(raw))
		if len(vals) >= 64 {
			break
		}
	}
	sort.Slice(vals, func(i, j int) bool {
		if len(vals[i]) != len(vals[j]) {
			return len(vals[i]) > len(vals[j])
		}
		return vals[i] < vals[j]
	})
	cleanup := func() {
		for _, b := range bufs {
			clear(b)
		}
	}
	return vals, cleanup
}

func stripControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// scrubWithKnownSecrets applies structural secret redaction followed by caller-supplied
// known-secret literal replacement (sorted longest-first).
func scrubWithKnownSecrets(text string, knownSecrets []string) string {
	if text == "" {
		return ""
	}
	out := strings.ToValidUTF8(text, "")
	out = pemBlockRe.ReplaceAllString(out, redactLiteral)
	out = stripControlChars(out)
	out = pemLineRe.ReplaceAllString(out, redactLiteral)
	out = pemMarkerRe.ReplaceAllString(out, redactLiteral)
	out = urlUserRe.ReplaceAllString(out, "${1}"+redactLiteral+"${3}")
	out = redactAuthHeaders(out)
	for _, re := range []*regexp.Regexp{synTokRe, ghTokRe, glTokRe, slackTokRe, skTokRe, awsTokRe, gcpTokRe, jwtRe} {
		out = re.ReplaceAllString(out, redactLiteral)
	}
	out = redactKVSecrets(out)
	for _, v := range knownSecrets {
		if len(v) >= minRedactionLen && v != redactLiteral && strings.Contains(out, v) {
			out = strings.ReplaceAll(out, v, redactLiteral)
		}
	}
	return out
}

func (s *Service) scrubSecrets(ctx context.Context, projectID, text string) string {
	if text == "" {
		return ""
	}
	vals, cleanup := s.collectProjectSecrets(ctx, projectID)
	defer cleanup()
	return scrubWithKnownSecrets(text, vals)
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
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = scrubDetailValue(item, knownSecrets)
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

func isIPTokenRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == ':' || r == '.' || r == '[' || r == ']' || r == '%'
}

func stripIPsAndURLs(text string) string {
	out := urlSchemeRe.ReplaceAllString(text, "[url]")
	out = strings.ReplaceAll(out, "://", " ")
	out = ipv6BracketRe.ReplaceAllString(out, "[ip]")
	out = ipv4LiteralRe.ReplaceAllStringFunc(out, func(tok string) string {
		ipPart := tok
		if slash := strings.IndexByte(ipPart, '/'); slash > 0 {
			ipPart = ipPart[:slash]
		}
		if net.ParseIP(ipPart) != nil {
			return "[ip]"
		}
		return tok
	})
	// Match alertsvc.isCleanRoomSafeText tokenization so IPv6 literals after "=" or non-space chars are stripped.
	var b strings.Builder
	b.Grow(len(out))
	i := 0
	for i < len(out) {
		r := rune(out[i])
		if out[i] < 0x80 && isIPTokenRune(r) {
			j := i
			for j < len(out) && out[j] < 0x80 && isIPTokenRune(rune(out[j])) {
				j++
			}
			tok := out[i:j]
			cand := strings.Trim(tok, ".[]")
			if z := strings.IndexByte(cand, '%'); z >= 0 {
				cand = cand[:z]
			}
			if strings.Count(cand, ":") >= 2 && net.ParseIP(strings.TrimSuffix(cand, ":")) != nil {
				b.WriteString("[ip]")
			} else {
				b.WriteString(tok)
			}
			i = j
			continue
		}
		b.WriteByte(out[i])
		i++
	}
	return strings.TrimSpace(b.String())
}

func (s *Service) safeAlertSummary(ctx context.Context, projectID, text, fallback string) string {
	vals, cleanup := s.collectProjectSecrets(ctx, projectID)
	defer cleanup()
	return safeAlertSummaryWithKnown(text, fallback, vals)
}

func safeAlertSummaryWithKnown(text, fallback string, knownSecrets []string) string {
	cleaned := stripIPsAndURLs(scrubWithKnownSecrets(text, knownSecrets))
	lower := strings.ToLower(cleaned)
	for _, marker := range []string{
		"syn_mcp_", "syn_sess_", "bearer ", "basic ", "token ", "digest ",
		"apikey ", "api_key", "-----begin", "password=", "password:", "secret=", "secret:",
	} {
		if strings.Contains(lower, marker) {
			return truncateRunes(fallback, maxAlertSummaryRunes)
		}
	}
	if cleaned == "" {
		return truncateRunes(fallback, maxAlertSummaryRunes)
	}
	return truncateRunes(cleaned, maxAlertSummaryRunes)
}
