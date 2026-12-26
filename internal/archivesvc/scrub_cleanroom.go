package archivesvc

import (
	"net/netip"
	"regexp"
	"strings"
	"unicode"
)

var (
	localPathRe  = regexp.MustCompile("(?i)(^|[\\s\"'(\\[=:;,/`<{|])(/(?:home|Users)/[A-Za-z0-9._-]+(?:/[^\\s\"'()\\[\\],;<>`|}]*)?)")
	urlSchemeRe  = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	placeholders = [...]string{redactLiteral, redactPathLiteral, redactIPLiteral}
)

func isASCIIAlphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isAllDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func hasHexByte(s string) bool {
	for i := range len(s) {
		if isHexByte(s[i]) {
			return true
		}
	}
	return false
}

func redactIPLiterals(s string) (string, int) {
	var b strings.Builder
	redactions := 0
	for i := 0; i < len(s); {
		if end, ok := matchBracketedIPv6(s, i); ok {
			b.WriteString(redactIPLiteral)
			redactions++
			i = end
			continue
		}
		if end, ok := matchUnbracketedIPv6(s, i); ok {
			b.WriteString(redactIPLiteral)
			redactions++
			i = end
			continue
		}
		if end, ok := matchIPv4(s, i); ok {
			b.WriteString(redactIPLiteral)
			redactions++
			i = end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	if redactions == 0 {
		return s, 0
	}
	return b.String(), redactions
}

func matchBracketedIPv6(s string, i int) (int, bool) {
	if s[i] != '[' {
		return 0, false
	}
	limit := min(len(s), i+64)
	closeIdx := strings.IndexByte(s[i+1:limit], ']')
	if closeIdx <= 0 {
		return 0, false
	}
	inner := s[i+1 : i+1+closeIdx]
	if !strings.ContainsRune(inner, ':') || !hasHexByte(inner) {
		return 0, false
	}
	addr, err := netip.ParseAddr(inner)
	if err != nil || !addr.Is6() {
		return 0, false
	}
	return i + 1 + closeIdx + 1, true
}

func matchUnbracketedIPv6(s string, i int) (int, bool) {
	c := s[i]
	if !isHexByte(c) && c != ':' {
		return 0, false
	}
	if i > 0 {
		prev := s[i-1]
		if isASCIIAlphaNum(prev) || prev == '.' || prev == '_' {
			return 0, false
		}
		if prev == ':' && i >= 2 && s[i-2] == ':' {
			return 0, false
		}
	}
	j := i
	for j < len(s) && (isHexByte(s[j]) || s[j] == ':' || s[j] == '.') {
		j++
	}
	hasZone := false
	if j < len(s) && s[j] == '%' {
		z := j + 1
		for z < len(s) && (isASCIIAlphaNum(s[z]) || s[z] == '_' || s[z] == '.' || s[z] == '-') {
			z++
		}
		if z > j+1 {
			j = z
			hasZone = true
		}
	}
	if j < len(s) && (isASCIIAlphaNum(s[j]) || s[j] == '_') {
		return 0, false
	}
	cand := s[i:j]
	if !strings.ContainsRune(cand, ':') || !hasHexByte(cand) {
		return 0, false
	}
	if addr, err := netip.ParseAddr(cand); err == nil && addr.Is6() {
		return j, true
	}
	// Retry after stripping a trailing :port on unbracketed 8-group IPv6 literals.
	if !hasZone {
		if lastColon := strings.LastIndexByte(cand, ':'); lastColon > 0 {
			port := cand[lastColon+1:]
			if len(port) >= 1 && len(port) <= 5 && isAllDigits(port) {
				if addr, err := netip.ParseAddr(cand[:lastColon]); err == nil && addr.Is6() {
					return i + lastColon, true
				}
			}
		}
	}
	return 0, false
}

func matchIPv4(s string, i int) (int, bool) {
	if s[i] < '0' || s[i] > '9' {
		return 0, false
	}
	if i > 0 && (isASCIIAlphaNum(s[i-1]) || s[i-1] == '.' || s[i-1] == '_') {
		return 0, false
	}
	j := i
	for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == '.') {
		j++
	}
	if j < len(s) && (isASCIIAlphaNum(s[j]) || s[j] == '_') {
		return 0, false
	}
	cand := s[i:j]
	addr, err := netip.ParseAddr(cand)
	if err != nil || !addr.Is4() {
		return 0, false
	}
	return j, true
}

func stripControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func stripCleanRoom(text string) string {
	cleaned, _ := redactIPLiterals(text)
	cleaned = localPathRe.ReplaceAllStringFunc(cleaned, func(m string) string {
		sm := localPathRe.FindStringSubmatch(m)
		if len(sm) != 3 {
			return m
		}
		return sm[1] + redactPathLiteral
	})
	return strings.TrimSpace(cleaned)
}

func truncateRunesPlaceholderSafe(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	cut := maxRunes
	for _, ph := range placeholders {
		pr := []rune(ph)
		pLen := len(pr)
		startMin := max(0, cut-pLen+1)
		for pos := startMin; pos < cut && pos+pLen <= len(rs); pos++ {
			if string(rs[pos:pos+pLen]) == ph {
				cut = pos
				break
			}
		}
	}
	return string(rs[:cut])
}

func safeAlertSummaryWithKnown(text, fallback string, knownSecrets []string) string {
	cleaned := scrubStructuralSecrets(text)
	cleaned = urlSchemeRe.ReplaceAllString(cleaned, "[url]")
	cleaned = strings.ReplaceAll(cleaned, "://", " ")
	cleaned = stripCleanRoom(cleaned)
	cleaned = scrubKnownSecrets(cleaned, knownSecrets)
	lower := strings.ToLower(cleaned)
	for _, marker := range []string{
		"syn_mcp_", "syn_sess_", "bearer ", "basic ", "token ", "digest ",
		"apikey ", "api_key", "-----begin", "password=", "password:", "secret=", "secret:",
	} {
		if strings.Contains(lower, marker) {
			return truncateRunesPlaceholderSafe(fallback, maxAlertSummaryRunes)
		}
	}
	if cleaned == "" {
		return truncateRunesPlaceholderSafe(fallback, maxAlertSummaryRunes)
	}
	return truncateRunesPlaceholderSafe(cleaned, maxAlertSummaryRunes)
}
