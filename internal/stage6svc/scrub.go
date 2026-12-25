package stage6svc

import (
	"context"
	"net"
	"regexp"
	"sort"
	"strings"
)

const (
	// MinRedactionSecretLen skips trivial short strings during literal redaction.
	MinRedactionSecretLen = 4
	maxAlertSummaryRunes  = 160
	redactLiteral         = "[REDACTED_SECRET]"
)

var (
	pemBlockRe    = regexp.MustCompile(`(?s)-----` + `BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----.*?-----` + `END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)
	pemLineRe     = regexp.MustCompile(`(?s)-----` + `BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*$`)
	synTokRe      = regexp.MustCompile(`\bsyn_[A-Za-z0-9_-]{8,}\b`)
	ghTokRe       = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,})\b`)
	glTokRe       = regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{12,}\b`)
	slackTokRe    = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	skTokRe       = regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{12,}\b`)
	awsTokRe      = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	gcpTokRe      = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	jwtRe         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	authHeaderRe  = regexp.MustCompile(`(?i)\b(bearer|basic|token|apikey)(\s*[:=]?\s+)("[^"]*"|'[^']*'|[^\s,;]+)`)
	urlUserRe     = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@]+)(@)`)
	urlSchemeRe   = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	ipv4LiteralRe = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?`)
	ipv6BracketRe = regexp.MustCompile(`\[[0-9A-Fa-f:%._-]+\](?:/\d{1,3})?`)
	kvSecretRe    = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|passphrase|secret|token|api[-_]?key|x[_-]api[_-]key))(["']?\s*[:=]\s*)(?:"([^"]*)"|'([^']*)'|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
	homePathRe    = regexp.MustCompile(`(?i)/(?:home|Users)/[A-Za-z0-9._-]+/`)
)

var (
	_, cidrDocV4A, _    = net.ParseCIDR("192.0.2.0/24")
	_, cidrDocV4B, _    = net.ParseCIDR("198.51.100.0/24")
	_, cidrDocV4C, _    = net.ParseCIDR("203.0.113.0/24")
	_, cidrDocV6, _     = net.ParseCIDR("2001:db8::/32")
	_, cidrCGNAT, _     = net.ParseCIDR("100.64.0.0/10")
	_, cidrULA, _       = net.ParseCIDR("fc00::/7")
	_, cidrRFC1918A, _  = net.ParseCIDR("10.0.0.0/8")
	_, cidrRFC1918B, _  = net.ParseCIDR("172.16.0.0/12")
	_, cidrRFC1918C, _  = net.ParseCIDR("192.168.0.0/16")
	_, cidrLoopback4, _ = net.ParseCIDR("127.0.0.0/8")
	_, cidrZeroV4, _    = net.ParseCIDR("0.0.0.0/8")
	_, cidrIETFProto, _ = net.ParseCIDR("192.0.0.0/24")
	_, cidrBenchV4, _   = net.ParseCIDR("198.18.0.0/15")
	_, cidrReserved4, _ = net.ParseCIDR("240.0.0.0/4")
	_, cidrNAT64A, _    = net.ParseCIDR("64:ff9b::/96")
	_, cidrNAT64B, _    = net.ParseCIDR("64:ff9b:1::/48")
	_, cidr6to4, _      = net.ParseCIDR("2002::/16")
)

// collectKnownSecrets queries Vault for both project-secrets (scoped to projectID)
// and stage6:playbook-webhooks (scoped to stage6). Working []byte buffers are cleared
// via the returned cleanup func; note that Go strings are immutable and cannot be zeroed.
func (s *Service) collectKnownSecrets(ctx context.Context, projectID string) ([]string, func()) {
	noop := func() {}
	if s.secrets == nil {
		return nil, noop
	}
	var bufs [][]byte
	var vals []string
	load := func(purpose, scope string) {
		if scope == "" {
			return
		}
		keys, err := s.secrets.ListKeys(ctx, scope)
		if err != nil {
			return
		}
		loaded := 0
		for _, k := range keys {
			if loaded >= 128 {
				return
			}
			raw, gerr := s.secrets.Get(ctx, purpose, scope, k)
			if gerr != nil || len(raw) == 0 {
				continue
			}
			bufs = append(bufs, raw)
			vals = append(vals, string(raw))
			loaded++
		}
	}
	load(VaultPurposeProjectSecrets, projectID)
	load(VaultPurposePlaybookWebhooks, VaultScopeStage6)
	if len(vals) == 0 {
		return nil, noop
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

func (s *Service) scrubSecrets(ctx context.Context, projectID, text string) string {
	if text == "" {
		return ""
	}
	vals, cleanup := s.collectKnownSecrets(ctx, projectID)
	defer cleanup()
	return scrubWithKnownSecrets(text, vals)
}

func scrubWithKnownSecrets(text string, knownSecrets []string) string {
	if text == "" {
		return ""
	}
	out := strings.ToValidUTF8(text, "")
	out = pemBlockRe.ReplaceAllString(out, redactLiteral)
	out = pemLineRe.ReplaceAllString(out, redactLiteral)
	out = urlUserRe.ReplaceAllString(out, "${1}"+redactLiteral+"${3}")
	out = authHeaderRe.ReplaceAllString(out, "${1}${2}"+redactLiteral)
	for _, re := range []*regexp.Regexp{synTokRe, ghTokRe, glTokRe, slackTokRe, skTokRe, awsTokRe, gcpTokRe, jwtRe} {
		out = re.ReplaceAllString(out, redactLiteral)
	}
	out = kvSecretRe.ReplaceAllStringFunc(out, func(m string) string {
		sm := kvSecretRe.FindStringSubmatchIndex(m)
		if len(sm) < 14 {
			return m
		}
		prefix, key, sep := m[sm[2]:sm[3]], m[sm[4]:sm[5]], m[sm[6]:sm[7]]
		switch {
		case sm[8] >= 0:
			return prefix + key + sep + `"` + redactLiteral + `"`
		case sm[10] >= 0:
			return prefix + key + sep + `'` + redactLiteral + `'`
		default:
			return prefix + key + sep + redactLiteral
		}
	})
	for _, v := range knownSecrets {
		if len(v) >= MinRedactionSecretLen && v != redactLiteral && strings.Contains(out, v) {
			out = strings.ReplaceAll(out, v, redactLiteral)
		}
	}
	return out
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

func isIPTokenRune(r byte) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == ':' || r == '.' || r == '[' || r == ']' || r == '%'
}

func stripIPsAndURLs(text string) string {
	out := urlSchemeRe.ReplaceAllString(text, "[url]")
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
	var b strings.Builder
	b.Grow(len(out))
	i := 0
	for i < len(out) {
		if isIPTokenRune(out[i]) {
			j := i
			for j < len(out) && isIPTokenRune(out[j]) {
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

// safeAlertSummaryWithSecrets scrubs known and structural secrets, URLs, and IP literals
// BEFORE truncating to maxRunes (default 160), so secrets straddling the boundary cannot leak.
func safeAlertSummaryWithSecrets(msg string, knownSecrets []string, maxRunes int) string {
	if maxRunes <= 0 || maxRunes > maxAlertSummaryRunes {
		maxRunes = maxAlertSummaryRunes
	}
	cleaned := stripIPsAndURLs(scrubWithKnownSecrets(msg, knownSecrets))
	return truncateRunes(cleaned, maxRunes)
}

// safeAlertSummary scrubs structural secrets, URLs, and IP literals and caps output at maxRunes.
func safeAlertSummary(msg string, maxRunes int) string {
	return safeAlertSummaryWithSecrets(msg, nil, maxRunes)
}

func isAllowedCleanRoomIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		s := v4.String()
		if s == "127.0.0.1" || s == "0.0.0.0" {
			return true
		}
		return cidrDocV4A.Contains(v4) || cidrDocV4B.Contains(v4) || cidrDocV4C.Contains(v4)
	}
	if ip.Equal(net.IPv6loopback) {
		return true
	}
	return cidrDocV6.Contains(ip)
}

func isAllowedCleanRoomCIDR(ipNet *net.IPNet) bool {
	ones, bits := ipNet.Mask.Size()
	if bits == 0 {
		return false
	}
	masked := ipNet.IP.Mask(ipNet.Mask)
	if v4 := masked.To4(); v4 != nil && bits == 32 {
		if ones == 32 {
			return isAllowedCleanRoomIP(v4)
		}
		for _, allowed := range []*net.IPNet{cidrDocV4A, cidrDocV4B, cidrDocV4C} {
			aOnes, _ := allowed.Mask.Size()
			if ones >= aOnes && allowed.Contains(v4) {
				return true
			}
		}
		return false
	}
	if ones == 128 && masked.Equal(net.IPv6loopback) {
		return true
	}
	aOnes, _ := cidrDocV6.Mask.Size()
	return bits == 128 && ones >= aOnes && cidrDocV6.Contains(masked)
}

// checkCleanRoomContent enforces public clean-room rules per ADR-038:
// rejects local home paths (/home/<user>/, /Users/<user>/), RFC1918, CGNAT, ULA,
// link-local, public IPs, and CIDRs extending outside allowed doc prefixes.
func checkCleanRoomContent(text string) error {
	if homePathRe.MatchString(text) {
		return ErrCleanRoomViolation
	}
	for _, tok := range ipv4LiteralRe.FindAllString(text, -1) {
		if strings.ContainsRune(tok, '/') {
			_, ipNet, err := net.ParseCIDR(tok)
			if err != nil {
				continue
			}
			if !isAllowedCleanRoomCIDR(ipNet) {
				return ErrCleanRoomViolation
			}
			continue
		}
		ip := net.ParseIP(tok)
		if ip == nil {
			continue
		}
		if !isAllowedCleanRoomIP(ip) {
			return ErrCleanRoomViolation
		}
	}
	for i := 0; i < len(text); {
		if !isIPTokenRune(text[i]) && text[i] != '/' {
			i++
			continue
		}
		j := i
		for j < len(text) && (isIPTokenRune(text[j]) || text[j] == '/') {
			j++
		}
		rawTok := strings.Trim(text[i:j], ".[]")
		if z := strings.IndexByte(rawTok, '%'); z >= 0 {
			rawTok = rawTok[:z]
		}
		if strings.Count(rawTok, ":") >= 2 {
			if strings.ContainsRune(rawTok, '/') {
				if _, ipNet, err := net.ParseCIDR(rawTok); err == nil && !isAllowedCleanRoomCIDR(ipNet) {
					return ErrCleanRoomViolation
				}
			} else if ip := net.ParseIP(strings.TrimSuffix(rawTok, ":")); ip != nil && !isAllowedCleanRoomIP(ip) {
				return ErrCleanRoomViolation
			}
		}
		i = j
	}
	return nil
}

func isDeprecatedIPv4CompatV6(ip net.IP) bool {
	ip16 := ip.To16()
	if ip16 == nil || ip.To4() != nil {
		return false
	}
	for i := 0; i < 12; i++ {
		if ip16[i] != 0 {
			return false
		}
	}
	return !ip.IsUnspecified() && !ip.IsLoopback()
}

func isPrivateOrReservedExternalIP(ip net.IP) bool {
	if len(ip) != net.IPv4len && len(ip) != net.IPv6len {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		return ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.Equal(net.IPv4bcast) ||
			cidrZeroV4.Contains(v4) || cidrLoopback4.Contains(v4) ||
			cidrRFC1918A.Contains(v4) || cidrRFC1918B.Contains(v4) ||
			cidrRFC1918C.Contains(v4) || cidrCGNAT.Contains(v4) ||
			cidrIETFProto.Contains(v4) || cidrBenchV4.Contains(v4) ||
			cidrReserved4.Contains(v4)
	}
	return ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsLoopback() || cidrULA.Contains(ip) ||
		cidrNAT64A.Contains(ip) || cidrNAT64B.Contains(ip) ||
		cidr6to4.Contains(ip) || isDeprecatedIPv4CompatV6(ip)
}

// isNonCanonicalIPv4 rejects single-integer, hex (0x), leading-zero octal, and short (<4 part)
// numeric IPv4 host representations that bypass net.ParseIP checks.
func isNonCanonicalIPv4(host string) bool {
	clean := strings.TrimSuffix(host, ".")
	if clean == "" {
		return false
	}
	parts := strings.Split(clean, ".")
	allNumeric := true
	for _, p := range parts {
		if p == "" {
			return false
		}
		if strings.HasPrefix(p, "0x") || strings.HasPrefix(p, "0X") {
			for _, c := range p[2:] {
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
					allNumeric = false
					break
				}
			}
			continue
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				allNumeric = false
				break
			}
		}
	}
	if !allNumeric {
		return false
	}
	if len(parts) != 4 {
		return true
	}
	for _, p := range parts {
		if strings.HasPrefix(p, "0x") || strings.HasPrefix(p, "0X") {
			return true
		}
		if len(p) > 1 && p[0] == '0' {
			return true
		}
	}
	return false
}
