package security

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultWindowSeconds = 300
	minWindowSeconds     = 30
	maxWindowSeconds     = 3600

	defaultBurstThreshold = 5
	minBurstThreshold     = 2
	maxBurstThreshold     = 500

	maxCriticalThreshold = 1000
	futureSkewAllowance  = time.Minute

	maxIntrusionMessageRunes  = 240
	maxIntrusionCodeRunes     = 64
	maxIntrusionUsernameRunes = 64
)

// IntrusionEventInput represents a single SSH auth-failure or node-anomaly event.
type IntrusionEventInput struct {
	Kind          string `json:"kind,omitempty"`
	Code          string `json:"code,omitempty"`
	Severity      string `json:"severity,omitempty"`
	Username      string `json:"username,omitempty"`
	Message       string `json:"message,omitempty"`
	OccurredAt    string `json:"occurred_at,omitempty"`
	TimestampUnix int64  `json:"timestamp_unix,omitempty"`
}

// EvaluateIntrusionRequest is the JSON payload accepted by POST /v1/evaluate-intrusion.
type EvaluateIntrusionRequest struct {
	NodeID            string                `json:"node_id,omitempty"`
	NowUTC            string                `json:"now_utc"`
	WindowSeconds     int                   `json:"window_seconds,omitempty"`
	BurstThreshold    int                   `json:"burst_threshold,omitempty"`
	CriticalThreshold int                   `json:"critical_threshold,omitempty"`
	Events            []IntrusionEventInput `json:"events"`
	KnownSecrets      []string              `json:"known_secrets,omitempty"`
}

// IntrusionFinding is a secret-scrubbed, bounded in-window intrusion finding.
type IntrusionFinding struct {
	Kind       string `json:"kind"`
	Code       string `json:"code,omitempty"`
	Severity   string `json:"severity,omitempty"`
	Username   string `json:"username,omitempty"`
	Message    string `json:"message,omitempty"`
	OccurredAt string `json:"occurred_at"`
}

// EvaluateIntrusionResponse is the deterministic response returned by POST /v1/evaluate-intrusion.
type EvaluateIntrusionResponse struct {
	OK                bool               `json:"ok"`
	NodeID            string             `json:"node_id"`
	NowUTC            string             `json:"now_utc"`
	WindowSeconds     int                `json:"window_seconds"`
	BurstThreshold    int                `json:"burst_threshold"`
	CriticalThreshold int                `json:"critical_threshold"`
	Severity          string             `json:"severity"`
	IntrusionDetected bool               `json:"intrusion_detected"`
	TotalEvents       int                `json:"total_events"`
	InWindowEvents    int                `json:"in_window_events"`
	SSHFailures       int                `json:"ssh_failures"`
	RootSSHFailures   int                `json:"root_ssh_failures"`
	AnomalyEvents     int                `json:"anomaly_events"`
	Findings          []IntrusionFinding `json:"findings"`
}

func (e *Engine) handleEvaluateIntrusion(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req EvaluateIntrusionRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	resp, err := EvaluateIntrusion(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// EvaluateIntrusion evaluates SSH auth-failure and node-anomaly events within a clamped time window.
func EvaluateIntrusion(req EvaluateIntrusionRequest) (EvaluateIntrusionResponse, error) {
	nodeID := req.NodeID
	if nodeID == "" {
		nodeID = DefaultNodeID
	} else if !isValidSlugID(nodeID) {
		return EvaluateIntrusionResponse{}, errors.New("invalid node_id")
	}

	now, err := parseRFC3339Timestamp(req.NowUTC)
	if err != nil {
		return EvaluateIntrusionResponse{}, errors.New("invalid now_utc timestamp")
	}
	if req.WindowSeconds < 0 {
		return EvaluateIntrusionResponse{}, errors.New("window_seconds must be non-negative")
	}
	if req.BurstThreshold < 0 {
		return EvaluateIntrusionResponse{}, errors.New("burst_threshold must be non-negative")
	}
	if req.CriticalThreshold < 0 {
		return EvaluateIntrusionResponse{}, errors.New("critical_threshold must be non-negative")
	}
	if len(req.Events) > MaxIntrusionEvents {
		return EvaluateIntrusionResponse{}, errors.New("too many intrusion events")
	}
	if len(req.KnownSecrets) > MaxKnownSecrets {
		return EvaluateIntrusionResponse{}, errors.New("too many known_secrets")
	}

	// Copy caller-supplied secrets into mutable buffers and clear them on exit.
	// Note: Go encoding/json strings backing req.KnownSecrets remain GC-managed.
	secretBufs := make([][]byte, len(req.KnownSecrets))
	secretsCopy := make([]string, 0, len(req.KnownSecrets))
	for i, s := range req.KnownSecrets {
		buf := []byte(s)
		secretBufs[i] = buf
		defer clear(secretBufs[i])
		trimmed := strings.TrimSpace(string(buf))
		if utf8.RuneCountInString(trimmed) >= MinRedactionSecretLen && trimmed != RedactedPlaceholder {
			secretsCopy = append(secretsCopy, trimmed)
		}
	}
	secretsCopy = normalizeKnownSecrets(secretsCopy)

	windowSec := clampInt(req.WindowSeconds, defaultWindowSeconds, minWindowSeconds, maxWindowSeconds)
	burst := clampInt(req.BurstThreshold, defaultBurstThreshold, minBurstThreshold, maxBurstThreshold)
	defaultCrit := max(10, burst*2)
	crit := clampInt(req.CriticalThreshold, defaultCrit, burst, maxCriticalThreshold)

	windowStart := now.Add(-time.Duration(windowSec) * time.Second)
	windowEnd := now.Add(futureSkewAllowance)

	findings := make([]IntrusionFinding, 0)
	sshFailures := 0
	rootSSHFailures := 0
	anomalyEvents := 0
	hasEventCritical := false
	hasEventHigh := false
	hasAnomalyWarnOrMed := false

	for _, ev := range req.Events {
		kind := strings.ToLower(strings.TrimSpace(ev.Kind))
		if kind == "" {
			kind = "ssh_auth_failure"
		}
		if kind != "ssh_auth_failure" && kind != "node_anomaly" {
			return EvaluateIntrusionResponse{}, errors.New("invalid event kind")
		}
		sev, ok := normalizeEventSeverity(ev.Severity)
		if !ok {
			return EvaluateIntrusionResponse{}, errors.New("invalid event severity")
		}
		ts, tsErr := parseEventTimestamp(ev)
		if tsErr != nil {
			return EvaluateIntrusionResponse{}, tsErr
		}
		if ts.Before(windowStart) || ts.After(windowEnd) {
			continue
		}

		// Scrub before truncating so secrets crossing the rune boundary are fully redacted.
		cleanCode := truncateRunes(scrubSecurityTextNormalized(ev.Code, secretsCopy), maxIntrusionCodeRunes)
		cleanUser := truncateRunes(scrubSecurityTextNormalized(ev.Username, secretsCopy), maxIntrusionUsernameRunes)
		cleanMsg := truncateRunes(scrubSecurityTextNormalized(ev.Message, secretsCopy), maxIntrusionMessageRunes)

		if sev == "critical" {
			hasEventCritical = true
		}
		if sev == "high" {
			hasEventHigh = true
		}
		if kind == "ssh_auth_failure" {
			sshFailures++
			if strings.EqualFold(strings.TrimSpace(ev.Username), "root") {
				rootSSHFailures++
			}
		} else {
			anomalyEvents++
			if sev == "medium" || sev == "warning" {
				hasAnomalyWarnOrMed = true
			}
		}

		findings = append(findings, IntrusionFinding{
			Kind:       kind,
			Code:       cleanCode,
			Severity:   sev,
			Username:   cleanUser,
			Message:    cleanMsg,
			OccurredAt: ts.Format(time.RFC3339),
		})
	}

	inWindow := len(findings)
	severity := "none"
	switch {
	case inWindow >= crit || hasEventCritical:
		severity = "critical"
	case inWindow >= burst || rootSSHFailures >= 2 || hasEventHigh:
		severity = "high"
	case rootSSHFailures >= 1 || sshFailures >= 3 || (anomalyEvents >= 1 && hasAnomalyWarnOrMed):
		severity = "medium"
	case inWindow > 0:
		severity = "low"
	}

	return EvaluateIntrusionResponse{
		OK:                true,
		NodeID:            nodeID,
		NowUTC:            now.Format(time.RFC3339),
		WindowSeconds:     windowSec,
		BurstThreshold:    burst,
		CriticalThreshold: crit,
		Severity:          severity,
		IntrusionDetected: severity == "medium" || severity == "high" || severity == "critical",
		TotalEvents:       len(req.Events),
		InWindowEvents:    inWindow,
		SSHFailures:       sshFailures,
		RootSSHFailures:   rootSSHFailures,
		AnomalyEvents:     anomalyEvents,
		Findings:          findings,
	}, nil
}

func parseEventTimestamp(ev IntrusionEventInput) (time.Time, error) {
	if strings.TrimSpace(ev.OccurredAt) != "" {
		t, err := parseRFC3339Timestamp(ev.OccurredAt)
		if err != nil {
			return time.Time{}, errors.New("invalid event occurred_at timestamp")
		}
		return t, nil
	}
	if ev.TimestampUnix > 0 {
		return time.Unix(ev.TimestampUnix, 0).UTC(), nil
	}
	return time.Time{}, errors.New("event requires occurred_at or positive timestamp_unix")
}

func normalizeEventSeverity(raw string) (string, bool) {
	if hasControlOrInvalidUTF8(raw) {
		return "", false
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "info", "low", "warning", "medium", "high", "critical":
		return s, true
	default:
		return "", false
	}
}

func clampInt(val, defaultVal, minVal, maxVal int) int {
	if val == 0 {
		val = defaultVal
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}
