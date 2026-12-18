package logsvc

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxJSONBodyBytes = 1 << 20
	maxNameRunes     = 128
	maxNoteRunes     = 280
	maxContainsRunes = 256
	maxCursorBytes   = 128
	cursorPrefix     = "v1:"
)

var (
	idPattern              = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	journaldUnitPattern    = regexp.MustCompile(`^[a-zA-Z0-9@_.:-]{1,128}$`)
	dockerContainerPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	workspacePathPattern   = regexp.MustCompile(`^[a-zA-Z0-9_./-]{1,256}$`)
	secretMarkers          = []string{
		"-----begin", "bearer ", "syn_setup_", "syn_join_", "syn_sess_", "syn_mcp_",
		"ghp_", "github_pat_", "sk-", "password=", "passwd=", "secret=", "token=", "api_key=", "apikey=",
	}
)

// DecodeJSON strictly decodes a JSON body capped at 1 MiB, rejecting null, unknown fields, and trailing data.
func DecodeJSON(r io.Reader, dst any) error {
	if r == nil {
		return ErrInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxJSONBodyBytes+1))
	if err != nil || len(raw) > maxJSONBodyBytes || strings.TrimSpace(string(raw)) == "null" {
		return ErrInvalidInput
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return ErrInvalidInput
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrInvalidInput
	}
	return nil
}

// ValidateID checks canonical saved-query and bookmark slug identifiers (^[a-z0-9][a-z0-9-]{1,47}$).
func ValidateID(id string) error {
	if !idPattern.MatchString(id) {
		return ErrInvalidInput
	}
	return nil
}

// ValidateSource verifies kind is one of journald, docker, or workspace.
func ValidateSource(source string) error {
	switch source {
	case SourceJournald, SourceDocker, SourceWorkspace:
		return nil
	default:
		return ErrInvalidInput
	}
}

// ValidateTarget enforces strict per-source allowlists matching ADR-029 (no leading '-', no shell metacharacters, no '..').
func ValidateTarget(source, target string) error {
	if err := ValidateSource(source); err != nil {
		return err
	}
	if target == "" || hasControl(target) || strings.Contains(target, "..") {
		return ErrInvalidInput
	}
	switch source {
	case SourceJournald:
		if strings.HasPrefix(target, "-") || !journaldUnitPattern.MatchString(target) {
			return ErrInvalidInput
		}
		return nil
	case SourceDocker:
		if !dockerContainerPattern.MatchString(target) {
			return ErrInvalidInput
		}
		return nil
	default: // SourceWorkspace (validated by ValidateSource above)
		hasPathEscapePrefix := strings.HasPrefix(target, "-") || strings.HasPrefix(target, "/")
		hasForbiddenSep := strings.Contains(target, `\`) || strings.Contains(target, ":")
		if hasPathEscapePrefix || hasForbiddenSep || filepath.IsAbs(target) || filepath.VolumeName(target) != "" || !workspacePathPattern.MatchString(target) {
			return ErrInvalidInput
		}
		for _, seg := range strings.Split(target, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return ErrInvalidInput
			}
		}
		return nil
	}
}

func validateActor(actor string) (string, error) {
	clean := strings.TrimSpace(actor)
	if clean == "" || utf8.RuneCountInString(clean) > 80 || hasControl(clean) {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateName(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(clean)
	if n < 1 || n > maxNameRunes || hasControl(clean) {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateNote(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if utf8.RuneCountInString(clean) > maxNoteRunes || hasControl(clean) || containsSecretMarker(clean) {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func containsSecretMarker(s string) bool {
	lower := strings.ToLower(s)
	for _, m := range secretMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

func normalizeLevel(raw string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	switch clean {
	case "", LevelInfo, LevelWarn, LevelError:
		return clean, nil
	default:
		return "", ErrInvalidInput
	}
}

func normalizeLimitLines(limit int) (int, error) {
	if limit < 0 || limit > MaxQueryLimit {
		return 0, ErrInvalidInput
	}
	if limit == 0 {
		return DefaultQueryLimit, nil
	}
	return limit, nil
}

func parseUTCFromRFC3339(raw string) (time.Time, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, "", ErrInvalidInput
	}
	ts, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, "", ErrInvalidInput
	}
	utc := ts.UTC()
	return utc, utc.Format(time.RFC3339Nano), nil
}

func validateCursor(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > maxCursorBytes || hasControl(trimmed) {
		return "", ErrInvalidInput
	}
	decoded, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil || !strings.HasPrefix(string(decoded), cursorPrefix) {
		return "", ErrInvalidInput
	}
	numPart := strings.TrimPrefix(string(decoded), cursorPrefix)
	if numPart == "" || strings.HasPrefix(numPart, "+") || strings.HasPrefix(numPart, "-") {
		return "", ErrInvalidInput
	}
	offset, err := strconv.Atoi(numPart)
	if err != nil || offset < 0 || offset > 1_000_000 {
		return "", ErrInvalidInput
	}
	return trimmed, nil
}

func normalizeSavedQueryInput(actor string, in SavedQueryInput) (SavedQuery, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return SavedQuery{}, err
	}
	if err := ValidateID(in.ID); err != nil {
		return SavedQuery{}, err
	}
	name, err := validateName(in.Name)
	if err != nil {
		return SavedQuery{}, err
	}
	if err := ValidateTarget(in.Source, in.Target); err != nil {
		return SavedQuery{}, err
	}
	level, err := normalizeLevel(in.Level)
	if err != nil {
		return SavedQuery{}, err
	}
	contains := strings.TrimSpace(in.Contains)
	if utf8.RuneCountInString(contains) > maxContainsRunes || hasControl(contains) || containsSecretMarker(contains) {
		return SavedQuery{}, ErrInvalidInput
	}
	limitLines, err := normalizeLimitLines(in.LimitLines)
	if err != nil {
		return SavedQuery{}, err
	}
	return SavedQuery{
		ID: in.ID, Name: name, Source: in.Source, Target: in.Target,
		Level: level, Contains: contains, LimitLines: limitLines, CreatedBy: cleanActor,
	}, nil
}

func normalizeBookmarkInput(actor string, in BookmarkInput) (Bookmark, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return Bookmark{}, err
	}
	if err := ValidateID(in.ID); err != nil {
		return Bookmark{}, err
	}
	name, err := validateName(in.Name)
	if err != nil {
		return Bookmark{}, err
	}
	if err := ValidateTarget(in.Source, in.Target); err != nil {
		return Bookmark{}, err
	}
	_, anchorUTC, err := parseUTCFromRFC3339(in.AnchorTS)
	if err != nil {
		return Bookmark{}, err
	}
	note, err := validateNote(in.Note)
	if err != nil {
		return Bookmark{}, err
	}
	return Bookmark{
		ID: in.ID, Name: name, Source: in.Source, Target: in.Target,
		AnchorTS: anchorUTC, Note: note, CreatedBy: cleanActor,
	}, nil
}

func normalizeQueryInput(in QueryInput) (QueryInput, error) {
	if err := ValidateTarget(in.Source, in.Target); err != nil {
		return QueryInput{}, err
	}
	limit, err := normalizeLimitLines(in.Limit)
	if err != nil {
		return QueryInput{}, err
	}
	level, err := normalizeLevel(in.Level)
	if err != nil {
		return QueryInput{}, err
	}
	contains := strings.TrimSpace(in.Contains)
	if utf8.RuneCountInString(contains) > maxContainsRunes || hasControl(contains) {
		return QueryInput{}, ErrInvalidInput
	}
	cursor, err := validateCursor(in.Cursor)
	if err != nil {
		return QueryInput{}, err
	}

	var sinceTime, untilTime time.Time
	var sinceStr, untilStr string
	if strings.TrimSpace(in.Since) != "" {
		t, s, pErr := parseUTCFromRFC3339(in.Since)
		if pErr != nil {
			return QueryInput{}, pErr
		}
		sinceTime, sinceStr = t, s
	}
	if strings.TrimSpace(in.Until) != "" {
		t, s, pErr := parseUTCFromRFC3339(in.Until)
		if pErr != nil {
			return QueryInput{}, pErr
		}
		untilTime, untilStr = t, s
	}
	if sinceStr != "" && untilStr != "" && sinceTime.After(untilTime) {
		return QueryInput{}, ErrInvalidInput
	}
	return QueryInput{
		Source: in.Source, Target: in.Target, Limit: limit, Since: sinceStr,
		Until: untilStr, Level: level, Contains: contains, Cursor: cursor, RedactSecrets: in.RedactSecrets,
	}, nil
}

type normalizedBurst struct {
	source, target, nowStr string
	now                    time.Time
	windowSeconds          int
	threshold              int
	entries                []BurstInputEntry
	redactSecrets          []string
}

func normalizeDetectBurstInput(defaultNow time.Time, in DetectBurstInput) (normalizedBurst, error) {
	if err := ValidateTarget(in.Source, in.Target); err != nil {
		return normalizedBurst{}, err
	}
	if in.WindowSeconds < 0 || in.WindowSeconds > MaxBurstWindowSeconds || in.Threshold < 0 || in.Threshold > MaxBurstThreshold || len(in.Entries) > MaxBurstEntries {
		return normalizedBurst{}, ErrInvalidInput
	}
	winSec := in.WindowSeconds
	if winSec == 0 {
		winSec = DefaultBurstWindowSeconds
	}
	thresh := in.Threshold
	if thresh == 0 {
		thresh = DefaultBurstThreshold
	}
	nowUTC := defaultNow.UTC()
	nowStr := nowUTC.Format(time.RFC3339)
	if strings.TrimSpace(in.Now) != "" {
		parsedNow, formattedNow, err := parseUTCFromRFC3339(in.Now)
		if err != nil {
			return normalizedBurst{}, err
		}
		nowUTC, nowStr = parsedNow, formattedNow
	}
	entries := make([]BurstInputEntry, 0, len(in.Entries))
	for _, e := range in.Entries {
		_, tsStr, err := parseUTCFromRFC3339(e.TS)
		if err != nil {
			return normalizedBurst{}, err
		}
		entries = append(entries, BurstInputEntry{TS: tsStr, Level: strings.TrimSpace(e.Level), Message: e.Message})
	}
	return normalizedBurst{
		source: in.Source, target: in.Target, now: nowUTC, nowStr: nowStr,
		windowSeconds: winSec, threshold: thresh, entries: entries, redactSecrets: in.RedactSecrets,
	}, nil
}

// burstEntityID converts (source, target) into a clean-room entity slug matching alertsvc (^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$).
func burstEntityID(source, target string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range source + "-" + target {
		isAllowed := (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if isAllowed {
			if r == '-' && prevDash {
				continue
			}
			b.WriteRune(r)
			prevDash = r == '-'
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.TrimLeftFunc(b.String(), func(r rune) bool {
		return !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	slug = strings.TrimRight(slug, "-._")
	if len(slug) > 64 {
		slug = strings.TrimRight(slug[:64], "-._")
	}
	if slug == "" {
		return "logs"
	}
	return slug
}

func sanitizeSourceError(errClass string) (string, string) {
	switch errClass {
	case "invalid_request":
		return "invalid_request", "invalid log query request"
	case "invalid_source":
		return "invalid_source", "invalid log source"
	case "invalid_target":
		return "invalid_target", "invalid log target"
	case "not_found":
		return "not_found", "log target not found"
	case "unavailable":
		return "unavailable", "log source unavailable"
	case "timeout":
		return "timeout", "log source timed out"
	default:
		return "read_error", "log source read failed"
	}
}
