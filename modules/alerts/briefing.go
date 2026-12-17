package alerts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Briefing overall severities.
const (
	BriefingSeverityOK       = "ok"
	BriefingSeverityWarning  = "warning"
	BriefingSeverityCritical = "critical"
)

const (
	defaultWindowHours   = 24
	maxWindowHours       = 168
	maxBriefingIncidents = 200
	maxBriefingCerts     = 200
	maxBriefingTitleLen  = 160
	certCriticalDays     = 7
)

// BriefingIncident represents a sanitized open incident included in a morning briefing.
type BriefingIncident struct {
	ID       string `json:"id"`
	RuleID   string `json:"rule_id,omitempty"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	OpenedAt string `json:"opened_at"`
}

// BriefingExpiringCert represents a sanitized expiring TLS certificate entry.
type BriefingExpiringCert struct {
	MonitorID string `json:"monitor_id"`
	Name      string `json:"name,omitempty"`
	DaysLeft  int    `json:"days_left"`
	NotAfter  string `json:"not_after,omitempty"`
}

// BriefingSummaryInput is the raw summary payload passed to POST /v1/briefing.
type BriefingSummaryInput struct {
	NodesTotal       int                    `json:"nodes_total"`
	NodesOnline      int                    `json:"nodes_online"`
	MonitorsTotal    int                    `json:"monitors_total"`
	MonitorsDown     int                    `json:"monitors_down"`
	MonitorsDegraded int                    `json:"monitors_degraded"`
	OpenIncidents    []BriefingIncident     `json:"open_incidents"`
	ExpiringCerts    []BriefingExpiringCert `json:"expiring_certs"`
	BackupFailures   int                    `json:"backup_failures"`
}

// BriefingRequest is the JSON body accepted by POST /v1/briefing.
type BriefingRequest struct {
	GeneratedAt string               `json:"generated_at,omitempty"`
	WindowHours int                  `json:"window_hours"`
	Summary     BriefingSummaryInput `json:"summary"`
}

// BriefingSummary is the normalized, sorted structured summary returned by POST /v1/briefing.
type BriefingSummary struct {
	NodesTotal       int                    `json:"nodes_total"`
	NodesOnline      int                    `json:"nodes_online"`
	NodesOffline     int                    `json:"nodes_offline"`
	MonitorsTotal    int                    `json:"monitors_total"`
	MonitorsUp       int                    `json:"monitors_up"`
	MonitorsDown     int                    `json:"monitors_down"`
	MonitorsDegraded int                    `json:"monitors_degraded"`
	OpenIncidents    []BriefingIncident     `json:"open_incidents"`
	ExpiringCerts    []BriefingExpiringCert `json:"expiring_certs"`
	BackupFailures   int                    `json:"backup_failures"`
}

// BriefingResponse is returned by POST /v1/briefing.
type BriefingResponse struct {
	OK          bool            `json:"ok"`
	GeneratedAt string          `json:"generated_at"`
	WindowHours int             `json:"window_hours"`
	Severity    string          `json:"severity"`
	Subject     string          `json:"subject"`
	TextBody    string          `json:"text_body"`
	Summary     BriefingSummary `json:"summary"`
	ContentHash string          `json:"content_hash"`
}

type canonicalBriefing struct {
	WindowHours int             `json:"window_hours"`
	Severity    string          `json:"severity"`
	Subject     string          `json:"subject"`
	TextBody    string          `json:"text_body"`
	Summary     BriefingSummary `json:"summary"`
}

func (e *Engine) handleBriefing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req BriefingRequest
	if msg, ok := decodeStrictJSON(w, r, &req); !ok {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	resp, err := e.FormatBriefing(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// FormatBriefing validates req and deterministically builds a clean-room morning briefing.
func (e *Engine) FormatBriefing(req BriefingRequest) (BriefingResponse, error) {
	genTime, err := e.resolveNow(req.GeneratedAt)
	if err != nil {
		return BriefingResponse{}, errors.New("invalid generated_at timestamp")
	}
	window := req.WindowHours
	if window == 0 {
		window = defaultWindowHours
	}
	if window < 1 || window > maxWindowHours {
		return BriefingResponse{}, errors.New("window_hours must be between 1 and 168")
	}

	s := req.Summary
	if s.NodesTotal < 0 || s.NodesOnline < 0 || s.NodesOnline > s.NodesTotal {
		return BriefingResponse{}, errors.New("invalid node counts")
	}
	if s.MonitorsTotal < 0 || s.MonitorsDown < 0 || s.MonitorsDegraded < 0 || s.MonitorsDown+s.MonitorsDegraded > s.MonitorsTotal {
		return BriefingResponse{}, errors.New("invalid monitor counts")
	}
	if s.BackupFailures < 0 {
		return BriefingResponse{}, errors.New("invalid backup_failures count")
	}
	if len(s.OpenIncidents) > maxBriefingIncidents || len(s.ExpiringCerts) > maxBriefingCerts {
		return BriefingResponse{}, errors.New("briefing items exceed limit")
	}

	incidents, err := sanitizeAndSortIncidents(s.OpenIncidents)
	if err != nil {
		return BriefingResponse{}, err
	}
	certs, err := sanitizeAndSortCerts(s.ExpiringCerts)
	if err != nil {
		return BriefingResponse{}, err
	}

	nodesOffline := s.NodesTotal - s.NodesOnline
	monitorsUp := s.MonitorsTotal - s.MonitorsDown - s.MonitorsDegraded
	normSummary := BriefingSummary{
		NodesTotal:       s.NodesTotal,
		NodesOnline:      s.NodesOnline,
		NodesOffline:     nodesOffline,
		MonitorsTotal:    s.MonitorsTotal,
		MonitorsUp:       monitorsUp,
		MonitorsDown:     s.MonitorsDown,
		MonitorsDegraded: s.MonitorsDegraded,
		OpenIncidents:    incidents,
		ExpiringCerts:    certs,
		BackupFailures:   s.BackupFailures,
	}

	severity := classifyBriefingSeverity(normSummary)
	dateLabel := genTime.Format("2006-01-02")
	subject := buildBriefingSubject(dateLabel, window, severity, normSummary)
	textBody := buildBriefingText(genTime.Format(time.RFC3339), window, severity, normSummary)

	canon := canonicalBriefing{
		WindowHours: window,
		Severity:    severity,
		Subject:     subject,
		TextBody:    textBody,
		Summary:     normSummary,
	}
	rawCanon, err := json.Marshal(canon)
	if err != nil {
		return BriefingResponse{}, errors.New("failed to hash briefing")
	}
	sum := sha256.Sum256(rawCanon)

	return BriefingResponse{
		OK:          true,
		GeneratedAt: genTime.Format(time.RFC3339),
		WindowHours: window,
		Severity:    severity,
		Subject:     subject,
		TextBody:    textBody,
		Summary:     normSummary,
		ContentHash: hex.EncodeToString(sum[:]),
	}, nil
}

func classifyBriefingSeverity(s BriefingSummary) string {
	if s.NodesOffline > 0 || s.MonitorsDown > 0 || s.BackupFailures > 0 {
		return BriefingSeverityCritical
	}
	for _, inc := range s.OpenIncidents {
		if inc.Severity == SeverityCritical {
			return BriefingSeverityCritical
		}
	}
	for _, cert := range s.ExpiringCerts {
		if cert.DaysLeft <= certCriticalDays {
			return BriefingSeverityCritical
		}
	}
	if s.MonitorsDegraded > 0 || len(s.OpenIncidents) > 0 || len(s.ExpiringCerts) > 0 {
		return BriefingSeverityWarning
	}
	return BriefingSeverityOK
}

func buildBriefingSubject(dateLabel string, windowHours int, severity string, s BriefingSummary) string {
	tag := strings.ToUpper(severity)
	if severity == BriefingSeverityOK {
		return fmt.Sprintf("[Synapse Briefing][%s] %s (%dh): %d/%d nodes online, %d/%d monitors up",
			tag, dateLabel, windowHours, s.NodesOnline, s.NodesTotal, s.MonitorsUp, s.MonitorsTotal)
	}
	return fmt.Sprintf("[Synapse Briefing][%s] %s (%dh): %d down, %d incidents, %d expiring certs, %d backup failures",
		tag, dateLabel, windowHours, s.MonitorsDown, len(s.OpenIncidents), len(s.ExpiringCerts), s.BackupFailures)
}

func buildBriefingText(generatedAt string, windowHours int, severity string, s BriefingSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Synapse Morning Briefing (%dh window)\n", windowHours)
	fmt.Fprintf(&b, "Generated: %s\n", generatedAt)
	fmt.Fprintf(&b, "Overall Status: %s\n\n", strings.ToUpper(severity))
	fmt.Fprintf(&b, "Nodes: %d/%d online (%d offline)\n", s.NodesOnline, s.NodesTotal, s.NodesOffline)
	fmt.Fprintf(&b, "Monitors: %d/%d up (%d down, %d degraded)\n", s.MonitorsUp, s.MonitorsTotal, s.MonitorsDown, s.MonitorsDegraded)
	fmt.Fprintf(&b, "Backup Failures: %d\n", s.BackupFailures)

	fmt.Fprintf(&b, "\nOpen Incidents (%d):\n", len(s.OpenIncidents))
	if len(s.OpenIncidents) == 0 {
		b.WriteString("- None\n")
	} else {
		for _, inc := range s.OpenIncidents {
			fmt.Fprintf(&b, "- [%s] %s (%s, since %s)\n", strings.ToUpper(inc.Severity), inc.Title, inc.ID, inc.OpenedAt)
		}
	}

	fmt.Fprintf(&b, "\nExpiring Certificates (%d):\n", len(s.ExpiringCerts))
	if len(s.ExpiringCerts) == 0 {
		b.WriteString("- None\n")
	} else {
		for _, cert := range s.ExpiringCerts {
			label := cert.MonitorID
			if cert.Name != "" {
				label = fmt.Sprintf("%s (%s)", cert.Name, cert.MonitorID)
			}
			fmt.Fprintf(&b, "- %s: %d days remaining\n", label, cert.DaysLeft)
		}
	}
	return b.String()
}

func sanitizeAndSortIncidents(in []BriefingIncident) ([]BriefingIncident, error) {
	seen := make(map[string]bool, len(in))
	out := make([]BriefingIncident, 0, len(in))
	for _, inc := range in {
		if !idSlugPattern.MatchString(inc.ID) || seen[inc.ID] {
			return nil, errors.New("invalid or duplicate open_incident id")
		}
		seen[inc.ID] = true
		if inc.RuleID != "" && !idSlugPattern.MatchString(inc.RuleID) {
			return nil, errors.New("invalid open_incident rule_id")
		}
		if err := validateCleanRoomText(inc.Title, true); err != nil {
			return nil, err
		}
		if severityRank(inc.Severity) == 0 {
			return nil, errors.New("invalid open_incident severity")
		}
		openedAt, err := time.Parse(time.RFC3339Nano, inc.OpenedAt)
		if err != nil {
			return nil, errors.New("invalid open_incident opened_at")
		}
		norm := inc
		norm.OpenedAt = openedAt.UTC().Format(time.RFC3339)
		out = append(out, norm)
	}
	sort.SliceStable(out, func(a, b int) bool {
		ra, rb := severityRank(out[a].Severity), severityRank(out[b].Severity)
		if ra != rb {
			return ra > rb
		}
		if out[a].OpenedAt != out[b].OpenedAt {
			return out[a].OpenedAt < out[b].OpenedAt
		}
		return out[a].ID < out[b].ID
	})
	return out, nil
}

func sanitizeAndSortCerts(in []BriefingExpiringCert) ([]BriefingExpiringCert, error) {
	seen := make(map[string]bool, len(in))
	out := make([]BriefingExpiringCert, 0, len(in))
	for _, cert := range in {
		if !idSlugPattern.MatchString(cert.MonitorID) || seen[cert.MonitorID] {
			return nil, errors.New("invalid or duplicate expiring_cert monitor_id")
		}
		seen[cert.MonitorID] = true
		if err := validateCleanRoomText(cert.Name, false); err != nil {
			return nil, err
		}
		norm := cert
		if cert.NotAfter != "" {
			t, err := time.Parse(time.RFC3339Nano, cert.NotAfter)
			if err != nil {
				return nil, errors.New("invalid expiring_cert not_after")
			}
			norm.NotAfter = t.UTC().Format(time.RFC3339)
		}
		out = append(out, norm)
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].DaysLeft != out[b].DaysLeft {
			return out[a].DaysLeft < out[b].DaysLeft
		}
		return out[a].MonitorID < out[b].MonitorID
	})
	return out, nil
}

func validateCleanRoomText(value string, required bool) error {
	trimmed := strings.TrimSpace(value)
	if required && trimmed == "" {
		return errors.New("briefing text field is required")
	}
	if utf8.RuneCountInString(value) > maxBriefingTitleLen || hasControlChars(value) {
		return errors.New("briefing text field invalid")
	}
	if containsForbiddenCleanRoomRef(value) {
		return errors.New("briefing text contains forbidden URL, IP, or secret reference")
	}
	return nil
}

func containsForbiddenCleanRoomRef(s string) bool {
	if strings.Contains(s, "://") {
		return true
	}
	lower := strings.ToLower(s)
	for _, marker := range []string{"syn_mcp_", "syn_sess_", "bearer ", "-----begin", "password=", "secret="} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	tokens := strings.FieldsFunc(s, func(r rune) bool { return !isAddrTokenRune(r) })
	for _, tok := range tokens {
		if tokenContainsIPLiteral(tok) {
			return true
		}
	}
	return false
}

func isAddrTokenRune(r rune) bool {
	switch {
	case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		return true
	case r == ':', r == '.', r == '[', r == ']', r == '%':
		return true
	default:
		return false
	}
}

func tokenContainsIPLiteral(tok string) bool {
	parts := strings.FieldsFunc(tok, func(r rune) bool { return r == '[' || r == ']' })
	for _, part := range parts {
		if zone := strings.IndexByte(part, '%'); zone >= 0 {
			part = part[:zone]
		}
		clean := strings.Trim(part, ".")
		if strings.Count(clean, ":") >= 2 && net.ParseIP(strings.TrimSuffix(clean, ":")) != nil {
			return true
		}
		if strings.Contains(clean, ".") && hasIPv4Run(clean) {
			return true
		}
	}
	return false
}

func hasIPv4Run(part string) bool {
	runs := strings.FieldsFunc(part, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	for _, run := range runs {
		clean := strings.Trim(run, ".")
		octets := strings.Split(clean, ".")
		if len(octets) == 4 && net.ParseIP(clean) != nil {
			return true
		}
	}
	return false
}
