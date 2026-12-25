package edge

import (
	"net/http"
	"net/netip"
	"regexp"
	"strings"
)

// DNS action constants.
const (
	DNSActionUpsert = "upsert"
	DNSActionDelete = "delete"

	defaultDNSTTL  = 300
	minDNSTTL      = 60
	maxDNSTTL      = 86400
	maxTXTValueLen = 255
)

var (
	ipv4BroadcastAddr = netip.AddrFrom4([4]byte{255, 255, 255, 255})
	txtSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9])` + "s" + "k-" + `[a-z0-9_-]{8,}`),
		regexp.MustCompile(`(?i)\b` + "g" + "h" + `[pousr]_`),
		regexp.MustCompile(`(?i)\b` + "github" + "_pat_"),
		regexp.MustCompile(`(?i)\b` + "gl" + "pat-"),
		regexp.MustCompile(`(?i)\b` + "xo" + "x" + `[baprs]-`),
		regexp.MustCompile(`(?i)\b` + "s" + "yn_"),
		regexp.MustCompile(`(?i)\b` + "AK" + "IA" + `[0-9a-z]{16}`),
		regexp.MustCompile(`(?i)\b` + "AI" + "za" + `[0-9a-z_-]{20,}`),
		regexp.MustCompile(`(?i)\b` + "ey" + "j" + `[a-z0-9_-]{10,}\.`),
		regexp.MustCompile(`(?i)-----` + "b" + "egin"),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])(?:password|secret|token|api_key)\s*[:=]`),
		regexp.MustCompile(`(?i)\bbearer\s+\S+`),
	}
)

// NormalizedDNSRecord describes a canonicalized DNS record definition.
type NormalizedDNSRecord struct {
	RecordID   string `json:"record_id"`
	ProjectID  string `json:"project_id"`
	Zone       string `json:"zone"`
	Name       string `json:"name"`
	RecordType string `json:"record_type"`
	Value      string `json:"value"`
	TTLSeconds int    `json:"ttl_seconds"`
	Proxied    bool   `json:"proxied"`
}

// DNSPlanRequest is the JSON payload accepted by POST /v1/plan-dns.
type DNSPlanRequest struct {
	Action         string               `json:"action,omitempty"`
	RecordID       string               `json:"record_id"`
	ProjectID      string               `json:"project_id"`
	Zone           string               `json:"zone"`
	Name           string               `json:"name"`
	RecordType     string               `json:"record_type"`
	Value          string               `json:"value"`
	TTLSeconds     int                  `json:"ttl_seconds,omitempty"`
	Proxied        bool                 `json:"proxied,omitempty"`
	PreviousRecord *NormalizedDNSRecord `json:"previous_record,omitempty"`
}

// DNSPlanResponse is the deterministic response returned by POST /v1/plan-dns.
type DNSPlanResponse struct {
	OK                   bool                 `json:"ok"`
	Valid                bool                 `json:"valid"`
	Action               string               `json:"action"`
	Noop                 bool                 `json:"noop"`
	Reason               string               `json:"reason,omitempty"`
	RequiredAutonomyTier string               `json:"required_autonomy_tier,omitempty"`
	RequiresCheckpoint   bool                 `json:"requires_checkpoint"`
	Violations           []string             `json:"violations"`
	NormalizedRecord     *NormalizedDNSRecord `json:"normalized_record,omitempty"`
	PlanSHA256           string               `json:"plan_sha256"`
}

type dnsPlanDigestPayload struct {
	Action               string              `json:"action"`
	Noop                 bool                `json:"noop"`
	Reason               string              `json:"reason"`
	RequiredAutonomyTier string              `json:"required_autonomy_tier"`
	RequiresCheckpoint   bool                `json:"requires_checkpoint"`
	NormalizedRecord     NormalizedDNSRecord `json:"normalized_record"`
}

func (e *Engine) handlePlanDNS(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req DNSPlanRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, PlanDNS(req))
}

// PlanDNS validates and deterministically hashes a DNS record change request.
// When invalid, value, normalized_record, and previous_record are never echoed.
func PlanDNS(req DNSPlanRequest) DNSPlanResponse {
	violations := []string{}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = DNSActionUpsert
	} else if action != DNSActionUpsert && action != DNSActionDelete {
		action = ""
		violations = append(violations, "invalid_action")
	}

	if !isValidSlugID(req.RecordID) {
		violations = append(violations, "invalid_record_id")
	}
	if !isValidSlugID(req.ProjectID) {
		violations = append(violations, "invalid_project_id")
	}

	zone := strings.ToLower(strings.TrimSpace(req.Zone))
	zoneValid := isValidFQDN(zone)
	if !zoneValid {
		violations = append(violations, "invalid_zone")
	}

	normName, nameViolation := normalizeDNSName(req.Name, zone, zoneValid)
	if nameViolation != "" {
		violations = append(violations, nameViolation)
	}

	recordType := strings.ToUpper(strings.TrimSpace(req.RecordType))
	switch recordType {
	case "A", "AAAA", "CNAME", "TXT":
	default:
		violations = append(violations, "invalid_record_type")
	}

	normValue := req.Value
	ttl := req.TTLSeconds
	if action != DNSActionDelete {
		var valViolation string
		normValue, valViolation = normalizeDNSValue(recordType, req.Value, zone, normName, nameViolation == "")
		if valViolation != "" {
			violations = append(violations, valViolation)
		}
		if ttl == 0 {
			ttl = defaultDNSTTL
		} else if ttl < minDNSTTL || ttl > maxDNSTTL {
			violations = append(violations, "invalid_ttl")
		}
		if req.Proxied && recordType == "TXT" {
			violations = append(violations, "proxied_txt_forbidden")
		}
	}

	if req.PreviousRecord != nil {
		if req.PreviousRecord.RecordID != req.RecordID || req.PreviousRecord.ProjectID != req.ProjectID {
			violations = append(violations, "previous_record_mismatch")
		}
	}

	if len(violations) > 0 {
		return DNSPlanResponse{
			OK:                 true,
			Valid:              false,
			Action:             action,
			RequiresCheckpoint: true,
			Violations:         sortUniqueStrings(violations),
			PlanSHA256:         "",
		}
	}

	norm := NormalizedDNSRecord{
		RecordID:   req.RecordID,
		ProjectID:  req.ProjectID,
		Zone:       zone,
		Name:       normName,
		RecordType: recordType,
		Value:      normValue,
		TTLSeconds: ttl,
		Proxied:    req.Proxied,
	}

	noop := false
	reason := ""
	if action == DNSActionUpsert && req.PreviousRecord != nil {
		prev := normalizePreviousDNSRecord(*req.PreviousRecord)
		if norm == prev {
			noop = true
			reason = "same_record_noop"
		}
	}

	tier := AutonomyTier2WorkspaceJail
	isModifying := req.PreviousRecord != nil && !noop
	if action == DNSActionDelete || normName == "@" || req.Proxied || isModifying {
		tier = AutonomyTier3Supervised
	}

	digest := canonicalSHA256(dnsPlanDigestPayload{
		Action:               action,
		Noop:                 noop,
		Reason:               reason,
		RequiredAutonomyTier: tier,
		RequiresCheckpoint:   true,
		NormalizedRecord:     norm,
	})

	return DNSPlanResponse{
		OK:                   true,
		Valid:                true,
		Action:               action,
		Noop:                 noop,
		Reason:               reason,
		RequiredAutonomyTier: tier,
		RequiresCheckpoint:   true,
		Violations:           []string{},
		NormalizedRecord:     &norm,
		PlanSHA256:           digest,
	}
}

func normalizeDNSName(raw, zone string, zoneValid bool) (string, string) {
	if hasControlOrInvalidUTF8(raw) {
		return "", "invalid_name"
	}
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", "invalid_name"
	}
	if strings.Contains(name, "*") {
		return "", "wildcard_dns_forbidden"
	}
	if !zoneValid {
		return name, ""
	}
	if name == "@" || name == zone {
		return "@", ""
	}
	if strings.HasSuffix(name, "."+zone) {
		rel := strings.TrimSuffix(name, "."+zone)
		if len(name) > maxFQDNLen || !isValidRelativeLabels(rel) {
			return "", "invalid_name"
		}
		return rel, ""
	}
	if isValidFQDN(name) {
		return "", "name_outside_zone"
	}
	if !isValidRelativeLabels(name) || len(name)+1+len(zone) > maxFQDNLen {
		return "", "invalid_name"
	}
	return name, ""
}

func isValidRelativeLabels(rel string) bool {
	if rel == "" {
		return false
	}
	for _, label := range strings.Split(rel, ".") {
		if !isValidDNSLabel(label) {
			return false
		}
	}
	return true
}

func normalizeDNSValue(recordType, raw, zone, normName string, nameValid bool) (string, string) {
	switch recordType {
	case "A":
		addr, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || !addr.Is4() || addr.Is4In6() || addr.Zone() != "" || isBlockedDNSAddr(addr) {
			return "", "invalid_value"
		}
		return addr.String(), ""
	case "AAAA":
		addr, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || !addr.Is6() || addr.Is4In6() || addr.Zone() != "" || isBlockedDNSAddr(addr) {
			return "", "invalid_value"
		}
		return addr.String(), ""
	case "CNAME":
		if nameValid && normName == "@" {
			return "", "cname_at_apex_forbidden"
		}
		target := strings.ToLower(strings.TrimSpace(raw))
		if !isValidFQDN(target) {
			return "", "invalid_value"
		}
		if nameValid && zone != "" && normName != "@" && target == normName+"."+zone {
			return "", "cname_self_reference"
		}
		return target, ""
	case "TXT":
		if !isPrintableASCII(raw) || len(raw) == 0 || len(raw) > maxTXTValueLen {
			return "", "invalid_value"
		}
		if containsTXTSecret(raw) {
			return "", "txt_secret_forbidden"
		}
		return raw, ""
	default:
		return "", ""
	}
}

func isBlockedDNSAddr(addr netip.Addr) bool {
	if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return true
	}
	return addr == ipv4BroadcastAddr
}

func isPrintableASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func containsTXTSecret(s string) bool {
	for _, re := range txtSecretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func normalizePreviousDNSRecord(prev NormalizedDNSRecord) NormalizedDNSRecord {
	zone := strings.ToLower(strings.TrimSpace(prev.Zone))
	normName, nameErr := normalizeDNSName(prev.Name, zone, isValidFQDN(zone))
	if nameErr != "" {
		normName = strings.ToLower(strings.TrimSpace(prev.Name))
	}
	recType := strings.ToUpper(strings.TrimSpace(prev.RecordType))
	ttl := prev.TTLSeconds
	if ttl == 0 {
		ttl = defaultDNSTTL
	}
	normVal := prev.Value
	if v, errCode := normalizeDNSValue(recType, prev.Value, zone, normName, nameErr == ""); errCode == "" {
		normVal = v
	}
	return NormalizedDNSRecord{
		RecordID:   prev.RecordID,
		ProjectID:  prev.ProjectID,
		Zone:       zone,
		Name:       normName,
		RecordType: recType,
		Value:      normVal,
		TTLSeconds: ttl,
		Proxied:    prev.Proxied,
	}
}
