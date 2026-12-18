package logs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	// TopicErrorBurstDetected is the canonical Core outbox topic emitted on error bursts.
	TopicErrorBurstDetected = "logs.error_burst.detected"

	// DefaultBurstWindowSeconds is the default evaluation window (5 minutes).
	DefaultBurstWindowSeconds = 300
	// MaxBurstWindowSeconds is the maximum supported evaluation window (24 hours).
	MaxBurstWindowSeconds = 86400
	// DefaultBurstThreshold is the default minimum error count triggering a burst event.
	DefaultBurstThreshold = 5
	// MaxBurstThreshold is the maximum supported error threshold.
	MaxBurstThreshold = 500
	// MaxBurstEntries caps the number of input entries evaluated per detect-burst call.
	MaxBurstEntries = 1000
	// MaxBurstSampleLen caps sample_message length in logs.error_burst.detected events.
	MaxBurstSampleLen = 240
)

// BurstInputEntry represents one candidate log entry passed to POST /v1/detect-burst.
type BurstInputEntry struct {
	TS      string `json:"ts"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message"`
}

// DetectBurstRequest is the JSON body accepted by POST /v1/detect-burst.
type DetectBurstRequest struct {
	Source        SourceKind        `json:"source"`
	Target        string            `json:"target"`
	Now           string            `json:"now,omitempty"`
	WindowSeconds int               `json:"window_seconds,omitempty"`
	Threshold     int               `json:"threshold,omitempty"`
	Entries       []BurstInputEntry `json:"entries"`
	RedactSecrets []string          `json:"redact_secrets,omitempty"`
}

// BurstEvent is the scrubbed event payload produced when error_count >= threshold.
type BurstEvent struct {
	Topic          string     `json:"topic"`
	Source         SourceKind `json:"source"`
	Target         string     `json:"target"`
	ErrorCount     int        `json:"error_count"`
	WindowSeconds  int        `json:"window_seconds"`
	SampleMessage  string     `json:"sample_message"`
	DetectedAt     string     `json:"detected_at"`
	IdempotencyKey string     `json:"idempotency_key"`
}

// DetectBurstResponse is returned by POST /v1/detect-burst.
type DetectBurstResponse struct {
	OK            bool        `json:"ok"`
	BurstDetected bool        `json:"burst_detected"`
	ErrorCount    int         `json:"error_count"`
	Threshold     int         `json:"threshold"`
	WindowSeconds int         `json:"window_seconds"`
	Event         *BurstEvent `json:"event,omitempty"`
}

func (e *Engine) handleDetectBurst(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, ErrClassInvalidRequest, "method not allowed")
		return
	}
	var req DetectBurstRequest
	if msg, ok := decodeStrictJSON(w, r, &req); !ok {
		writeError(w, http.StatusBadRequest, ErrClassInvalidRequest, msg)
		return
	}
	resp, errClass, err := e.detectBurstChecked(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, errClass, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// DetectBurst scrubs req.Entries and deterministically evaluates whether an error burst occurred.
func (e *Engine) DetectBurst(req DetectBurstRequest) (DetectBurstResponse, error) {
	resp, _, err := e.detectBurstChecked(req)
	return resp, err
}

func (e *Engine) detectBurstChecked(req DetectBurstRequest) (DetectBurstResponse, string, error) {
	if err := ValidateSource(req.Source); err != nil {
		return DetectBurstResponse{}, ErrClassInvalidSource, errors.New("invalid log source")
	}
	if err := ValidateTarget(req.Source, req.Target); err != nil {
		return DetectBurstResponse{}, ErrClassInvalidTarget, errors.New("invalid log target")
	}
	if req.WindowSeconds < 0 || req.WindowSeconds > MaxBurstWindowSeconds {
		return DetectBurstResponse{}, ErrClassInvalidRequest, errors.New("window_seconds must be between 1 and 86400")
	}
	if req.Threshold < 0 || req.Threshold > MaxBurstThreshold {
		return DetectBurstResponse{}, ErrClassInvalidRequest, errors.New("threshold must be between 1 and 500")
	}
	if len(req.Entries) > MaxBurstEntries {
		return DetectBurstResponse{}, ErrClassInvalidRequest, errors.New("entries exceed maximum batch size")
	}

	windowSeconds := req.WindowSeconds
	if windowSeconds == 0 {
		windowSeconds = DefaultBurstWindowSeconds
	}
	threshold := req.Threshold
	if threshold == 0 {
		threshold = DefaultBurstThreshold
	}

	nowUTC := e.clock().UTC()
	if strings.TrimSpace(req.Now) != "" {
		parsedNow, err := parseStrictRFC3339(req.Now)
		if err != nil {
			return DetectBurstResponse{}, ErrClassInvalidRequest, errors.New("invalid now timestamp")
		}
		nowUTC = parsedNow
	}
	windowStart := nowUTC.Add(-time.Duration(windowSeconds) * time.Second)

	errorCount := 0
	var latestSample string
	var latestTS time.Time

	for _, entry := range req.Entries {
		scrubbedMsg, _ := ScrubLine(entry.Message, req.RedactSecrets)
		ts, err := parseStrictRFC3339(entry.TS)
		if err != nil {
			return DetectBurstResponse{}, ErrClassInvalidRequest, errors.New("invalid entry timestamp")
		}
		if ts.Before(windowStart) || ts.After(nowUTC) {
			continue
		}
		if normalizeEntryLevel(entry.Level, scrubbedMsg) != "error" {
			continue
		}
		errorCount++
		trimmed := strings.TrimSpace(scrubbedMsg)
		if trimmed != "" && (latestSample == "" || !ts.Before(latestTS)) {
			latestTS = ts
			latestSample = capUTF8Bytes(trimmed, MaxBurstSampleLen)
		}
	}

	resp := DetectBurstResponse{
		OK:            true,
		BurstDetected: errorCount >= threshold,
		ErrorCount:    errorCount,
		Threshold:     threshold,
		WindowSeconds: windowSeconds,
	}
	if !resp.BurstDetected {
		return resp, "", nil
	}

	detectedAt := nowUTC.Format(time.RFC3339)
	resp.Event = &BurstEvent{
		Topic:          TopicErrorBurstDetected,
		Source:         req.Source,
		Target:         req.Target,
		ErrorCount:     errorCount,
		WindowSeconds:  windowSeconds,
		SampleMessage:  latestSample,
		DetectedAt:     detectedAt,
		IdempotencyKey: buildBurstIdempotencyKey(req.Source, req.Target, windowSeconds, threshold, detectedAt),
	}
	return resp, "", nil
}

func buildBurstIdempotencyKey(source SourceKind, target string, windowSeconds, threshold int, detectedAt string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%s", source, target, windowSeconds, threshold, detectedAt)))
	return fmt.Sprintf("logs:burst:%s:%s", source, hex.EncodeToString(sum[:16]))
}
