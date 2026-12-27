package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
)

const (
	cockpitDefaultLimit     = 50
	cockpitMaxLimit         = 200
	cockpitMaxQueryValueLen = 256
	cockpitMutationTimeout  = 30 * time.Second
	cockpitSocketGrace      = 5 * time.Second
)

var (
	errCockpitBodyTooLarge = errors.New("cockpit: request body too large")
	errCockpitInvalidInput = errors.New("cockpit: invalid request input")
	cockpitSafeSlugRx      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

func (s *Server) ensureCockpitService(w http.ResponseWriter) *cockpitsvc.Service {
	if s.deps.Cockpit == nil {
		writeError(w, http.StatusServiceUnavailable, "cockpit service unavailable")
		return nil
	}
	return s.deps.Cockpit
}

func (s *Server) beginCockpitMutation(parent context.Context, w http.ResponseWriter) (context.Context, context.CancelFunc) {
	timeout := cockpitMutationTimeout
	if s != nil && s.cockpitMutationTimeoutOverride > 0 {
		timeout = s.cockpitMutationTimeoutOverride
	}
	rc := http.NewResponseController(w)
	dl := time.Now().Add(timeout + cockpitSocketGrace)
	_ = rc.SetReadDeadline(dl)
	_ = rc.SetWriteDeadline(dl)
	return context.WithTimeout(parent, timeout)
}

func hasCockpitControlOrFormat(raw string) bool {
	if !utf8.ValidString(raw) {
		return true
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

func parseStrictCockpitQuery(r *http.Request, allowedKeys ...string) (url.Values, error) {
	if r.URL.ForceQuery || hasCockpitControlOrFormat(r.URL.Path) || hasCockpitControlOrFormat(r.URL.RawQuery) {
		return nil, errCockpitInvalidInput
	}
	if r.URL.RawQuery == "" {
		return url.Values{}, nil
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, errCockpitInvalidInput
	}
	allowed := make(map[string]bool, len(allowedKeys))
	for _, k := range allowedKeys {
		allowed[k] = true
	}
	for k, vals := range q {
		if !allowed[k] || len(vals) != 1 || hasCockpitControlOrFormat(vals[0]) || len(vals[0]) > cockpitMaxQueryValueLen {
			return nil, errCockpitInvalidInput
		}
	}
	return q, nil
}

func parseCockpitLimit(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return cockpitDefaultLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > cockpitMaxLimit {
		return 0, errCockpitInvalidInput
	}
	return n, nil
}

func decodeCockpitJSON(r *http.Request, dst any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return errCockpitInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	defer clear(raw)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errCockpitBodyTooLarge
		}
		return errCockpitInvalidInput
	}
	if len(raw) > maxJSONBytes {
		return errCockpitBodyTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return errCockpitInvalidInput
	}
	if string(trimmed) == "null" {
		return errCockpitInvalidInput
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errCockpitInvalidInput
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errCockpitInvalidInput
	}
	return nil
}

func writeCockpitDecodeError(w http.ResponseWriter, err error) {
	if errors.Is(err, errCockpitBodyTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid JSON request body")
}

// writeCockpitError maps cockpitsvc sentinel errors without ever emitting HTTP 401.
func writeCockpitError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, cockpitsvc.ErrAntiLockout):
		writeError(w, http.StatusUnprocessableEntity, "life-support unit protected by anti-lockout guard")
	case errors.Is(err, cockpitsvc.ErrGatewayDisabled):
		writeError(w, http.StatusUnprocessableEntity, "gateway is disabled")
	case errors.Is(err, cockpitsvc.ErrCleanRoomViolation):
		writeError(w, http.StatusUnprocessableEntity, "clean-room policy violation")
	case errors.Is(err, cockpitsvc.ErrOverflow):
		writeError(w, http.StatusUnprocessableEntity, "numeric accumulation overflow")
	case errors.Is(err, cockpitsvc.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid cockpit request input")
	case errors.Is(err, cockpitsvc.ErrNotFound):
		writeError(w, http.StatusNotFound, "cockpit resource not found")
	case errors.Is(err, cockpitsvc.ErrApprovalRequired):
		writeError(w, http.StatusConflict, "TIER_3_SUPERVISED approval required")
	case errors.Is(err, cockpitsvc.ErrConflict):
		writeError(w, http.StatusConflict, "cockpit state conflict")
	case errors.Is(err, cockpitsvc.ErrCapExceeded):
		writeError(w, http.StatusConflict, "cockpit capacity limit reached")
	case errors.Is(err, cockpitsvc.ErrRuntimeUnavailable):
		writeError(w, http.StatusServiceUnavailable, "cockpit runtime applier unavailable")
	case errors.Is(err, cockpitsvc.ErrCheckpointUnavailable):
		writeError(w, http.StatusServiceUnavailable, "cockpit pre-flight checkpoint unavailable")
	case errors.Is(err, cockpitsvc.ErrVaultUnavailable):
		writeError(w, http.StatusServiceUnavailable, "vault secret store unavailable")
	case errors.Is(err, cockpitsvc.ErrApplierFailed):
		writeError(w, http.StatusBadGateway, "cockpit runtime applier failed")
	default:
		writeError(w, http.StatusInternalServerError, "cockpit operation failed")
	}
}

func cockpitActor(sess *auth.AuthenticatedSession) string {
	if sess == nil || strings.TrimSpace(sess.User.Username) == "" {
		return "cockpit:operator"
	}
	return "user:" + sess.User.Username
}

func parseCockpitTimestamp(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errCockpitInvalidInput
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errCockpitInvalidInput
}

func sanitizeDownloadSlug(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if cockpitSafeSlugRx.MatchString(lower) && !strings.Contains(lower, "..") {
		return lower
	}
	return "default"
}
