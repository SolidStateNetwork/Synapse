package security

import (
	"net/http"
	"net/netip"
	"strings"
	"unicode/utf8"
)

// Supported blocklist planning actions.
const (
	BlocklistActionUpsert = "upsert"
	BlocklistActionRemove = "remove"

	defaultBlocklistSSHPort = 22
	maxBlocklistReasonRunes = 240
	minIPv4BlockPrefixBits  = 24
	minIPv6BlockPrefixBits  = 48
)

var (
	protectedBlocklistPorts = map[int]bool{
		22:    true,
		51820: true,
		8443:  true,
	}

	v4MappedPrefix = netip.MustParsePrefix("::ffff:0:0/96")
	broadcastV4    = netip.MustParsePrefix("255.255.255.255/32")

	loopbackOrSpecialPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("224.0.0.0/4"),
		broadcastV4,
		netip.MustParsePrefix("::/128"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("ff00::/8"),
	}

	defaultProtectedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("fc00::/7"),
	}
)

// NormalizedBlocklistEntry describes a canonicalized threat blocklist rule.
type NormalizedBlocklistEntry struct {
	EntryID   string `json:"entry_id"`
	ProjectID string `json:"project_id"`
	NodeID    string `json:"node_id"`
	CIDROrIP  string `json:"cidr_or_ip"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
	Reason    string `json:"reason,omitempty"`
}

// BlocklistPlanRequest is the JSON payload accepted by POST /v1/plan-blocklist.
type BlocklistPlanRequest struct {
	Action         string                    `json:"action,omitempty"`
	EntryID        string                    `json:"entry_id"`
	ProjectID      string                    `json:"project_id"`
	NodeID         string                    `json:"node_id"`
	CIDROrIP       string                    `json:"cidr_or_ip"`
	Protocol       string                    `json:"protocol,omitempty"`
	Port           int                       `json:"port,omitempty"`
	SSHPort        int                       `json:"ssh_port,omitempty"`
	Reason         string                    `json:"reason,omitempty"`
	ProtectedCIDRs []string                  `json:"protected_cidrs,omitempty"`
	PreviousEntry  *NormalizedBlocklistEntry `json:"previous_entry,omitempty"`
}

// BlocklistPlanResponse is the deterministic response returned by POST /v1/plan-blocklist.
type BlocklistPlanResponse struct {
	OK                   bool                      `json:"ok"`
	Valid                bool                      `json:"valid"`
	Action               string                    `json:"action"`
	Noop                 bool                      `json:"noop"`
	Reason               string                    `json:"reason,omitempty"`
	RequiredAutonomyTier string                    `json:"required_autonomy_tier,omitempty"`
	RequiresCheckpoint   bool                      `json:"requires_checkpoint"`
	Violations           []string                  `json:"violations"`
	NormalizedEntry      *NormalizedBlocklistEntry `json:"normalized_entry,omitempty"`
	PlanSHA256           string                    `json:"plan_sha256"`
}

type blocklistPlanDigestPayload struct {
	Action               string                   `json:"action"`
	Noop                 bool                     `json:"noop"`
	Reason               string                   `json:"reason"`
	RequiredAutonomyTier string                   `json:"required_autonomy_tier"`
	RequiresCheckpoint   bool                     `json:"requires_checkpoint"`
	NormalizedEntry      NormalizedBlocklistEntry `json:"normalized_entry"`
}

func (e *Engine) handlePlanBlocklist(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req BlocklistPlanRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, PlanBlocklist(req))
}

// PlanBlocklist validates a blocklist upsert/remove request against ADR-002 anti-lockout rules.
func PlanBlocklist(req BlocklistPlanRequest) BlocklistPlanResponse {
	violations := []string{}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = BlocklistActionUpsert
	} else if action != BlocklistActionUpsert && action != BlocklistActionRemove {
		action = ""
		violations = append(violations, "invalid_action")
	}

	if !isValidSlugID(req.EntryID) {
		violations = append(violations, "invalid_entry_id")
	}
	if !isValidSlugID(req.ProjectID) {
		violations = append(violations, "invalid_project_id")
	}
	if !isValidSlugID(req.NodeID) {
		violations = append(violations, "invalid_node_id")
	}

	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	if protocol == "" {
		protocol = "any"
	} else if protocol != "any" && protocol != "tcp" && protocol != "udp" {
		violations = append(violations, "invalid_protocol")
	}

	sshPort := req.SSHPort
	if sshPort == 0 {
		sshPort = defaultBlocklistSSHPort
	} else if sshPort < 0 || sshPort > 65535 {
		violations = append(violations, "invalid_ssh_port")
	}

	if req.Port < 0 || req.Port > 65535 {
		violations = append(violations, "invalid_port")
	}

	if req.PreviousEntry != nil {
		if req.PreviousEntry.EntryID != req.EntryID || req.PreviousEntry.ProjectID != req.ProjectID ||
			(req.PreviousEntry.NodeID != "" && req.PreviousEntry.NodeID != req.NodeID) {
			violations = append(violations, "previous_entry_mismatch")
		}
	}

	canonicalTarget, targetPrefix, targetValid := parseNonMappedTarget(req.CIDROrIP, action == BlocklistActionRemove)
	if !targetValid {
		violations = append(violations, "invalid_cidr_or_ip")
	}

	cleanReason := ""
	if action == BlocklistActionRemove {
		// Relax reason validation on remove while never echoing potential secrets.
		cleanReason = truncateRunes(strings.TrimSpace(scrubSecurityText(req.Reason, nil)), maxBlocklistReasonRunes)
	} else {
		if req.Port > 0 && (protectedBlocklistPorts[req.Port] || (sshPort > 0 && req.Port == sshPort)) {
			violations = append(violations, "anti_lockout_protected_port")
		}

		extraProtected, ok := parseProtectedCIDRs(req.ProtectedCIDRs)
		if !ok {
			violations = append(violations, "invalid_protected_cidr")
		}

		if targetValid {
			violations = append(violations, checkUpsertTargetGuards(targetPrefix, extraProtected)...)
		}

		trimmedReason := strings.TrimSpace(req.Reason)
		if hasControlOrInvalidUTF8(trimmedReason) || utf8.RuneCountInString(trimmedReason) > maxBlocklistReasonRunes {
			violations = append(violations, "invalid_reason")
		} else if trimmedReason != "" && scrubSecurityText(trimmedReason, nil) != trimmedReason {
			violations = append(violations, "secret_in_reason")
		} else {
			cleanReason = trimmedReason
		}
	}

	if len(violations) > 0 {
		return BlocklistPlanResponse{
			OK:                 true,
			Valid:              false,
			Action:             action,
			RequiresCheckpoint: true,
			Violations:         sortUniqueStrings(violations),
			PlanSHA256:         "",
		}
	}

	norm := NormalizedBlocklistEntry{
		EntryID:   req.EntryID,
		ProjectID: req.ProjectID,
		NodeID:    req.NodeID,
		CIDROrIP:  canonicalTarget,
		Protocol:  protocol,
		Port:      req.Port,
		Reason:    cleanReason,
	}

	noop := false
	respReason := ""
	if action == BlocklistActionUpsert && req.PreviousEntry != nil {
		if norm == normalizePreviousEntry(*req.PreviousEntry) {
			noop = true
			respReason = "same_entry_noop"
		}
	}

	digest := canonicalSHA256(blocklistPlanDigestPayload{
		Action:               action,
		Noop:                 noop,
		Reason:               respReason,
		RequiredAutonomyTier: AutonomyTier3Supervised,
		RequiresCheckpoint:   true,
		NormalizedEntry:      norm,
	})

	return BlocklistPlanResponse{
		OK:                   true,
		Valid:                true,
		Action:               action,
		Noop:                 noop,
		Reason:               respReason,
		RequiredAutonomyTier: AutonomyTier3Supervised,
		RequiresCheckpoint:   true,
		Violations:           []string{},
		NormalizedEntry:      &norm,
		PlanSHA256:           digest,
	}
}

func parseNonMappedTarget(raw string, allowMappedOverlap bool) (string, netip.Prefix, bool) {
	if hasControlOrInvalidUTF8(raw) {
		return "", netip.Prefix{}, false
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "%") {
		return "", netip.Prefix{}, false
	}
	if strings.Contains(trimmed, "/") {
		p, err := netip.ParsePrefix(trimmed)
		if err != nil {
			return "", netip.Prefix{}, false
		}
		masked := p.Masked()
		if masked.Addr().Is6() {
			if masked.Addr().Is4In6() || v4MappedPrefix.Contains(masked.Addr()) {
				return "", netip.Prefix{}, false
			}
			if !allowMappedOverlap && masked.Overlaps(v4MappedPrefix) {
				return "", netip.Prefix{}, false
			}
		}
		return masked.String(), masked, true
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil || addr.Zone() != "" || addr.Is4In6() {
		return "", netip.Prefix{}, false
	}
	return addr.String(), netip.PrefixFrom(addr, addr.BitLen()), true
}

func parseProtectedCIDRs(rawList []string) ([]netip.Prefix, bool) {
	if len(rawList) > MaxProtectedCIDRs {
		return nil, false
	}
	out := make([]netip.Prefix, 0, len(rawList))
	for _, raw := range rawList {
		_, p, ok := parseNonMappedTarget(raw, false)
		if !ok {
			return nil, false
		}
		out = append(out, p)
	}
	return out, true
}

func checkUpsertTargetGuards(target netip.Prefix, extraProtected []netip.Prefix) []string {
	var violations []string
	if target.Bits() == 0 {
		violations = append(violations, "anti_lockout_loopback_or_unspecified")
	} else {
		for _, special := range loopbackOrSpecialPrefixes {
			if target.Overlaps(special) {
				violations = append(violations, "anti_lockout_loopback_or_unspecified")
				break
			}
		}
	}

	if (target.Addr().Is4() && target.Bits() < minIPv4BlockPrefixBits) ||
		(target.Addr().Is6() && target.Bits() < minIPv6BlockPrefixBits) {
		violations = append(violations, "anti_lockout_broad_supernet")
	}

	protectedHit := false
	for _, p := range defaultProtectedPrefixes {
		if target.Overlaps(p) {
			protectedHit = true
			break
		}
	}
	if !protectedHit {
		for _, p := range extraProtected {
			if target.Overlaps(p) {
				protectedHit = true
				break
			}
		}
	}
	if protectedHit {
		violations = append(violations, "anti_lockout_protected_network")
	}
	return violations
}

func normalizePreviousEntry(prev NormalizedBlocklistEntry) NormalizedBlocklistEntry {
	prev.Protocol = strings.ToLower(strings.TrimSpace(prev.Protocol))
	if prev.Protocol == "" {
		prev.Protocol = "any"
	}
	prev.Reason = strings.TrimSpace(prev.Reason)
	if canonical, _, ok := parseNonMappedTarget(prev.CIDROrIP, false); ok {
		prev.CIDROrIP = canonical
	}
	return prev
}
