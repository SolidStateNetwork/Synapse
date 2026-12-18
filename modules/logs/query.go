package logs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const cursorPrefix = "v1:"

// QueryRequest is the JSON body accepted by POST /v1/query.
type QueryRequest struct {
	Source        SourceKind `json:"source"`
	Target        string     `json:"target"`
	Limit         int        `json:"limit,omitempty"`
	Since         string     `json:"since,omitempty"`
	Until         string     `json:"until,omitempty"`
	Level         string     `json:"level,omitempty"`
	Contains      string     `json:"contains,omitempty"`
	Cursor        string     `json:"cursor,omitempty"`
	RedactSecrets []string   `json:"redact_secrets,omitempty"`
}

// QueryEntry represents one scrubbed log entry returned by POST /v1/query.
type QueryEntry struct {
	TS            string `json:"ts"`
	Level         string `json:"level"`
	Message       string `json:"message"`
	RedactedCount int    `json:"redacted_count"`
}

// QueryResponse is returned by POST /v1/query.
type QueryResponse struct {
	OK            bool         `json:"ok"`
	Source        SourceKind   `json:"source"`
	Target        string       `json:"target"`
	Entries       []QueryEntry `json:"entries"`
	Truncated     bool         `json:"truncated"`
	RedactedTotal int          `json:"redacted_total"`
	NextCursor    string       `json:"next_cursor"`
	ErrorClass    string       `json:"error_class,omitempty"`
	Error         string       `json:"error,omitempty"`
}

type validatedQuery struct {
	source        SourceKind
	target        string
	limit         int
	limitCapped   bool
	since         *time.Time
	until         *time.Time
	level         string
	containsLower string
	cursorOffset  int
	redactSecrets []string
}

func (e *Engine) handleQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, ErrClassInvalidRequest, "method not allowed")
		return
	}
	var req QueryRequest
	if msg, ok := decodeStrictJSON(w, r, &req); !ok {
		writeError(w, http.StatusBadRequest, ErrClassInvalidRequest, msg)
		return
	}
	vq, errClass, errMsg := e.validateQueryRequest(req)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errClass, errMsg)
		return
	}
	writeJSON(w, http.StatusOK, e.executeQuery(r.Context(), vq))
}

// Query validates req and executes a bounded, secret-scrubbed read-only log query.
func (e *Engine) Query(ctx context.Context, req QueryRequest) (QueryResponse, error) {
	vq, errClass, errMsg := e.validateQueryRequest(req)
	if errMsg != "" {
		return QueryResponse{
			OK:         false,
			Source:     req.Source,
			Entries:    []QueryEntry{},
			ErrorClass: errClass,
			Error:      errMsg,
		}, errors.New(errMsg)
	}
	return e.executeQuery(ctx, vq), nil
}

func (e *Engine) validateQueryRequest(req QueryRequest) (validatedQuery, string, string) {
	if err := ValidateSource(req.Source); err != nil {
		return validatedQuery{}, ErrClassInvalidSource, "invalid log source"
	}
	if err := ValidateTarget(req.Source, req.Target); err != nil {
		return validatedQuery{}, ErrClassInvalidTarget, "invalid log target"
	}
	if req.Limit < 0 || req.Limit > DefaultMaxLines {
		return validatedQuery{}, ErrClassInvalidRequest, "limit must be between 1 and 500"
	}
	limit := req.Limit
	if limit == 0 {
		limit = DefaultQueryLimit
	}
	limitCapped := false
	if limit > e.maxLines {
		limit = e.maxLines
		limitCapped = true
	}

	level, ok := normalizeFilterLevel(req.Level)
	if !ok {
		return validatedQuery{}, ErrClassInvalidRequest, "invalid log level filter"
	}

	var sincePtr *time.Time
	if strings.TrimSpace(req.Since) != "" {
		ts, err := parseStrictRFC3339(req.Since)
		if err != nil {
			return validatedQuery{}, ErrClassInvalidRequest, "invalid since timestamp"
		}
		sincePtr = &ts
	}
	var untilPtr *time.Time
	if strings.TrimSpace(req.Until) != "" {
		ts, err := parseStrictRFC3339(req.Until)
		if err != nil {
			return validatedQuery{}, ErrClassInvalidRequest, "invalid until timestamp"
		}
		untilPtr = &ts
	}
	if sincePtr != nil && untilPtr != nil && sincePtr.After(*untilPtr) {
		return validatedQuery{}, ErrClassInvalidRequest, "since must not be after until"
	}

	offset, err := decodeCursor(req.Cursor)
	if err != nil {
		return validatedQuery{}, ErrClassInvalidRequest, "invalid query cursor"
	}

	return validatedQuery{
		source:        req.Source,
		target:        req.Target,
		limit:         limit,
		limitCapped:   limitCapped,
		since:         sincePtr,
		until:         untilPtr,
		level:         level,
		containsLower: strings.ToLower(strings.TrimSpace(req.Contains)),
		cursorOffset:  offset,
		redactSecrets: req.RedactSecrets,
	}, "", ""
}

func (e *Engine) executeQuery(ctx context.Context, vq validatedQuery) QueryResponse {
	src, ok := e.sources[vq.source]
	if !ok || src == nil {
		return failedQueryResponse(vq.source, vq.target, ErrClassUnavailable, "log source unavailable")
	}

	rawEntries, sourceTruncated, err := src.Fetch(ctx, SourceRequest{
		Source:   vq.source,
		Target:   vq.target,
		Limit:    vq.limit,
		Since:    vq.since,
		Until:    vq.until,
		Level:    vq.level,
		Contains: vq.containsLower,
		Cursor:   vq.cursorOffset,
	})
	if err != nil {
		errClass, msg := classifySourceFetchError(err)
		return failedQueryResponse(vq.source, vq.target, errClass, msg)
	}

	fallbackTS := e.clock().UTC().Format(time.RFC3339)
	filtered := make([]QueryEntry, 0, len(rawEntries))
	for _, raw := range rawEntries {
		ts, hasTS := resolveEntryTimestamp(raw)
		if vq.since != nil && (!hasTS || ts.Before(*vq.since)) {
			continue
		}
		if vq.until != nil && (!hasTS || ts.After(*vq.until)) {
			continue
		}

		lvl := normalizeEntryLevel(raw.Level, raw.Message)
		if vq.level != "" && lvl != vq.level {
			continue
		}

		scrubbedMsg, redactedCount := ScrubLine(raw.Message, vq.redactSecrets)
		if vq.containsLower != "" && !strings.Contains(strings.ToLower(scrubbedMsg), vq.containsLower) {
			continue
		}

		tsStr := fallbackTS
		if hasTS {
			tsStr = ts.UTC().Format(time.RFC3339)
		}
		filtered = append(filtered, QueryEntry{
			TS:            tsStr,
			Level:         lvl,
			Message:       scrubbedMsg,
			RedactedCount: redactedCount,
		})
	}

	if vq.cursorOffset >= len(filtered) {
		return QueryResponse{
			OK:            true,
			Source:        vq.source,
			Target:        vq.target,
			Entries:       []QueryEntry{},
			Truncated:     sourceTruncated,
			RedactedTotal: 0,
			NextCursor:    "",
		}
	}

	selected := make([]QueryEntry, 0, vq.limit)
	redactedTotal := 0
	const envelopeBudgetOverhead = 512
	payloadBudget := e.maxBytes - envelopeBudgetOverhead
	if payloadBudget < 256 {
		payloadBudget = 256
	}
	usedBytes := 0
	byteCapped := false
	nextIdx := vq.cursorOffset

	for nextIdx < len(filtered) && len(selected) < vq.limit {
		cand := filtered[nextIdx]
		encoded, _ := json.Marshal(cand)
		entryCost := len(encoded) + 1

		if usedBytes+entryCost > payloadBudget {
			if len(selected) == 0 {
				cand.Message = capUTF8Bytes(cand.Message, payloadBudget/2)
				selected = append(selected, cand)
				redactedTotal += cand.RedactedCount
				nextIdx++
			}
			byteCapped = true
			break
		}

		usedBytes += entryCost
		selected = append(selected, cand)
		redactedTotal += cand.RedactedCount
		nextIdx++
	}

	hasMore := nextIdx < len(filtered)
	nextCursor := ""
	if hasMore {
		nextCursor = encodeCursor(nextIdx)
	}
	truncated := sourceTruncated || byteCapped || hasMore || (vq.limitCapped && len(selected) == vq.limit)

	return QueryResponse{
		OK:            true,
		Source:        vq.source,
		Target:        vq.target,
		Entries:       selected,
		Truncated:     truncated,
		RedactedTotal: redactedTotal,
		NextCursor:    nextCursor,
	}
}

func failedQueryResponse(source SourceKind, target, errClass, msg string) QueryResponse {
	return QueryResponse{
		OK:         false,
		Source:     source,
		Target:     target,
		Entries:    []QueryEntry{},
		Truncated:  false,
		NextCursor: "",
		ErrorClass: errClass,
		Error:      msg,
	}
}

func classifySourceFetchError(err error) (string, string) {
	switch {
	case errors.Is(err, ErrInvalidSource):
		return ErrClassInvalidSource, "invalid log source"
	case errors.Is(err, ErrInvalidTarget):
		return ErrClassInvalidTarget, "invalid log target"
	case errors.Is(err, ErrTargetNotFound):
		return ErrClassNotFound, "log target not found"
	case errors.Is(err, ErrSourceUnavailable):
		return ErrClassUnavailable, "log source unavailable"
	case errors.Is(err, ErrSourceTimeout):
		return ErrClassTimeout, "log source timed out"
	default:
		return ErrClassReadError, "log source read failed"
	}
}

func resolveEntryTimestamp(raw RawEntry) (time.Time, bool) {
	if !raw.Timestamp.IsZero() {
		return raw.Timestamp.UTC(), true
	}
	if strings.TrimSpace(raw.RawTS) != "" {
		if ts, err := parseStrictRFC3339(raw.RawTS); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func normalizeFilterLevel(raw string) (string, bool) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	switch clean {
	case "", "info", "warn", "error":
		return clean, true
	default:
		return "", false
	}
}

func normalizeEntryLevel(rawLevel, message string) string {
	switch strings.ToLower(strings.TrimSpace(rawLevel)) {
	case "error", "err", "fatal", "crit", "critical", "panic", "alert", "emerg":
		return "error"
	case "warn", "warning":
		return "warn"
	case "info", "notice", "debug", "trace":
		return "info"
	default:
		return detectLogLevel(message)
	}
}

func parseStrictRFC3339(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts.UTC(), nil
	}
	ts, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return time.Time{}, err
	}
	return ts.UTC(), nil
}

func encodeCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(cursorPrefix + strconv.Itoa(offset)))
}

func decodeCursor(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return 0, err
	}
	str := string(decoded)
	if !strings.HasPrefix(str, cursorPrefix) {
		return 0, errors.New("invalid cursor prefix")
	}
	numPart := strings.TrimPrefix(str, cursorPrefix)
	if numPart == "" || strings.HasPrefix(numPart, "+") || strings.HasPrefix(numPart, "-") {
		return 0, errors.New("invalid cursor offset")
	}
	offset, err := strconv.Atoi(numPart)
	if err != nil || offset < 0 || offset > 1_000_000 {
		return 0, errors.New("cursor offset out of range")
	}
	return offset, nil
}

func capUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "..."
	if maxBytes <= len(suffix) {
		return suffix[:maxBytes]
	}
	target := maxBytes - len(suffix)
	for target > 0 && !utf8.RuneStart(s[target]) {
		target--
	}
	return s[:target] + suffix
}
