package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultCoreUpdateLimit      = 50
	maxCoreUpdateLimit          = 200
	coreUpdateMutationTimeout   = 30 * time.Second
	coreUpdateSocketGrace       = 5 * time.Second
	coreUpdatePersistTimeout    = 5 * time.Second
	defaultWatchdogTimeoutMs    = 15000
	minWatchdogTimeoutMs        = 100
	maxWatchdogTimeoutMs        = 25000
	maxCoreUpdateRollbackReason = 512
)

var (
	errCoreUpdateBodyTooLarge = errors.New("coreupdate: request body too large")
	errCoreUpdateInvalidInput = errors.New("coreupdate: invalid request input")
)

type coreUpdateCheckStagePayload struct {
	ManifestURL string `json:"manifest_url"`
	Channel     string `json:"channel"`
}

type coreUpdateConfirmPayload struct {
	HealthzURL string `json:"healthz_url,omitempty"`
	TimeoutMs  int    `json:"timeout_ms,omitempty"`
}

type coreUpdateRollbackPayload struct {
	Reason string `json:"reason,omitempty"`
}

func (s *Server) defaultCoreUpdateChannel() string {
	ch := strings.TrimSpace(s.deps.Config.CoreUpdateChannel)
	if ch == "" || coreupdate.ValidateChannel(ch) != nil {
		return coreupdate.ChannelStable
	}
	return ch
}

func (s *Server) beginCoreUpdateMutation(parent context.Context, w http.ResponseWriter) (context.Context, context.CancelFunc) {
	timeout := coreUpdateMutationTimeout
	if s != nil && s.coreUpdateMutationTimeoutOverride > 0 {
		timeout = s.coreUpdateMutationTimeoutOverride
	}
	rc := http.NewResponseController(w)
	dl := time.Now().Add(timeout + coreUpdateSocketGrace)
	_ = rc.SetReadDeadline(dl)
	_ = rc.SetWriteDeadline(dl)
	return context.WithTimeout(parent, timeout)
}

func parseCoreUpdateLimit(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultCoreUpdateLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxCoreUpdateLimit {
		return 0, errCoreUpdateInvalidInput
	}
	return n, nil
}

func (s *Server) failCoreUpdateEvent(ctx context.Context, w http.ResponseWriter, action, channel, actor string, status int, reasonClass, msg string) {
	outcome := outcomeForStatus(status)
	s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
		Action: action, Channel: channel, Outcome: outcome, Actor: actor, ReasonClass: reasonClass,
	}, outcome, msg)
	writeCoreUpdateReasonError(w, status, msg, reasonClass)
}

func (s *Server) writeWatchdogResult(ctx context.Context, w http.ResponseWriter, actor, fromVersion string, res coreupdate.WatchdogResult, err error) {
	if err == nil && res.Confirmed {
		outcome := "ok"
		if res.Outcome == "noop" {
			outcome = "noop"
		}
		s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
			Action: "confirm", Channel: res.State.Channel, Outcome: outcome,
			ActiveSlot: res.State.ActiveSlot, FromVersion: fromVersion, ToVersion: res.State.ActiveVersion,
			ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID,
			CheckpointID: res.State.CheckpointID, Actor: actor, ReasonClass: "none",
		}, outcome, "Core update confirmed by watchdog")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "watchdog", "result": res, "state": res.State})
		return
	}
	if res.RolledBack {
		s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
			Action: "auto_rollback", Channel: res.State.Channel, Outcome: "rolled_back",
			ActiveSlot: res.State.ActiveSlot, FromVersion: fromVersion, ToVersion: res.State.ActiveVersion,
			ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID,
			CheckpointID: res.State.CheckpointID, Actor: actor, ReasonClass: "health_check_failed",
		}, "rolled_back", "Health check failed; update rolled back")
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":           false,
			"error":        "health check failed; update rolled back",
			"reason_class": "health_check_failed",
			"rolled_back":  true,
			"outcome":      res.Outcome,
			"state":        res.State,
		})
		return
	}
	if errors.Is(err, coreupdate.ErrHealthCheckFailed) || res.Outcome == "rollback_failed" {
		s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
			Action: "confirm", Channel: res.State.Channel, Outcome: "failed",
			ActiveSlot: res.State.ActiveSlot, FromVersion: fromVersion, ToVersion: res.State.ActiveVersion,
			ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID,
			CheckpointID: res.State.CheckpointID, Actor: actor, ReasonClass: "rollback_failed",
		}, "failed", "Health check failed; automatic rollback failed")
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":           false,
			"error":        "health check failed; automatic rollback failed",
			"reason_class": "rollback_failed",
			"rolled_back":  false,
			"outcome":      res.Outcome,
			"state":        res.State,
		})
		return
	}
	code, reasonClass, msg := classifyCoreUpdateError(err)
	s.failCoreUpdateEvent(ctx, w, "confirm", "", actor, code, reasonClass, msg)
}

func decodeCoreUpdateJSON(r *http.Request, dst any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return errCoreUpdateInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errCoreUpdateBodyTooLarge
		}
		return errCoreUpdateInvalidInput
	}
	if len(raw) > maxJSONBytes {
		return errCoreUpdateBodyTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return errCoreUpdateInvalidInput
	}
	if string(trimmed) == "null" || strictUnmarshal(trimmed, dst) != nil {
		return errCoreUpdateInvalidInput
	}
	return nil
}

func writeCoreUpdateDecodeError(w http.ResponseWriter, err error) {
	if errors.Is(err, errCoreUpdateBodyTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid JSON request body")
}

func writeCoreUpdateError(w http.ResponseWriter, err error) {
	code, reasonClass, msg := classifyCoreUpdateError(err)
	writeCoreUpdateReasonError(w, code, msg, reasonClass)
}

func writeCoreUpdateReasonError(w http.ResponseWriter, status int, msg, reasonClass string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg, "reason_class": reasonClass})
}

func outcomeForStatus(code int) string {
	if code == http.StatusInternalServerError {
		return "failed"
	}
	return "rejected"
}

func isAllowedCoreUpdateActionFilter(action string) bool {
	switch action {
	case "", "check", "stage", "apply", "confirm", "rollback", "auto_rollback":
		return true
	default:
		return false
	}
}

func isAllowedCoreUpdateOutcomeFilter(outcome string) bool {
	switch outcome {
	case "", "ok", "noop", "rejected", "failed", "rolled_back":
		return true
	default:
		return false
	}
}

var coreUpdateErrMap = []struct {
	target      error
	status      int
	reasonClass string
	msg         string
}{
	{coreupdate.ErrPendingConfirmation, http.StatusConflict, "pending_confirmation", "core update is awaiting confirmation or rollback"},
	{coreupdate.ErrNoRollbackSlot, http.StatusConflict, "no_rollback_slot", "no previous core slot is available for rollback"},
	{coreupdate.ErrNoStagedUpdate, http.StatusConflict, "no_staged_update", "no staged core update is available to apply"},
	{coreupdate.ErrLockBusy, http.StatusConflict, "lock_busy", "core update lock is currently held by another operation"},
	{coreupdate.ErrStateMissing, http.StatusConflict, "state_missing", "core update state is not initialized"},
	{coreupdate.ErrInvalidConfig, http.StatusUnprocessableEntity, "invalid_config", "core update configuration is invalid"},
	{coreupdate.ErrInvalidManifest, http.StatusUnprocessableEntity, "invalid_manifest", "core update channel manifest is invalid"},
	{coreupdate.ErrNoEligibleRelease, http.StatusUnprocessableEntity, "no_eligible_release", "no eligible core release matches this platform"},
	{coreupdate.ErrMinVersionNotMet, http.StatusUnprocessableEntity, "min_version_not_met", "active version does not meet minimum upgrade requirement"},
	{coreupdate.ErrDowngradeBlocked, http.StatusUnprocessableEntity, "downgrade_blocked", "core update downgrade is blocked"},
	{coreupdate.ErrSignatureInvalid, http.StatusUnprocessableEntity, "signature_invalid", "core update signature verification failed"},
	{coreupdate.ErrChecksumMismatch, http.StatusUnprocessableEntity, "checksum_mismatch", "core update checksum verification failed"},
	{coreupdate.ErrInsecureTransport, http.StatusUnprocessableEntity, "insecure_transport", "core update transport URL is not permitted"},
	{coreupdate.ErrRedirectBlocked, http.StatusUnprocessableEntity, "redirect_blocked", "core update HTTP redirect was blocked"},
	{coreupdate.ErrDownloadTooLarge, http.StatusUnprocessableEntity, "download_too_large", "core update payload exceeds size limit"},
	{coreupdate.ErrCandidateValidation, http.StatusUnprocessableEntity, "candidate_validation_failed", "candidate core binary self-test failed"},
	{coreupdate.ErrHealthCheckFailed, http.StatusUnprocessableEntity, "health_check_failed", "health check failed"},
	{coreupdate.ErrUpstreamHTTP, http.StatusUnprocessableEntity, "upstream_http_error", "upstream release server returned an error"},
	{coreupdate.ErrPathViolation, http.StatusUnprocessableEntity, "path_violation", "core update path policy violation"},
	{coreupdate.ErrCorruptState, http.StatusUnprocessableEntity, "corrupt_state", "core update state is corrupt"},
}

func classifyCoreUpdateError(err error) (int, string, string) {
	for _, entry := range coreUpdateErrMap {
		if errors.Is(err, entry.target) {
			return entry.status, entry.reasonClass, entry.msg
		}
	}
	return http.StatusInternalServerError, "internal_error", "core update operation failed"
}

func (s *Server) recordCoreUpdateEventAndAudit(ctx context.Context, ev store.CoreUpdateEvent, auditStatus, summary string) {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), coreUpdatePersistTimeout)
	defer cancel()
	if ev.ID == "" {
		var buf [6]byte
		_, _ = rand.Read(buf[:])
		ev.ID = fmt.Sprintf("cu-%s-%s", time.Now().UTC().Format("20060102T150405Z"), hex.EncodeToString(buf[:]))
	}
	ev.FromVersion = truncateSafeASCII(ev.FromVersion, 64)
	ev.ToVersion = truncateSafeASCII(ev.ToVersion, 64)
	ev.ArtifactSHA256 = normalizeLowerHex64(ev.ArtifactSHA256)
	ev.SignerID = normalizeUpperHex16(ev.SignerID)
	ev.CheckpointID = truncateSafeASCII(ev.CheckpointID, 128)
	ev.Actor = truncateSafeASCII(ev.Actor, 96)
	ev.ReasonClass = truncateSafeASCII(ev.ReasonClass, 64)
	if ev.CreatedAt == "" {
		ev.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := s.deps.Store.AppendCoreUpdateEvent(persistCtx, &ev); err != nil {
		log.Printf("[coreupdate] failed to persist core update event")
	}
	if _, err := s.deps.Audit.Append(persistCtx, audit.EntryInput{
		Actor:   ev.Actor,
		Action:  "core_update." + ev.Action,
		Target:  "core_update",
		Status:  auditStatus,
		Summary: summary,
		Details: map[string]any{
			"action":        ev.Action,
			"channel":       ev.Channel,
			"outcome":       ev.Outcome,
			"active_slot":   ev.ActiveSlot,
			"target_slot":   ev.TargetSlot,
			"from_version":  ev.FromVersion,
			"to_version":    ev.ToVersion,
			"checkpoint_id": ev.CheckpointID,
			"reason_class":  ev.ReasonClass,
		},
	}); err != nil {
		log.Printf("[coreupdate] failed to persist core update audit entry")
	}
}

func normalizeLowerHex64(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != 64 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if !((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'f')) {
			return ""
		}
	}
	return s
}

func normalizeUpperHex16(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if len(s) != 16 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if !((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'A' && s[i] <= 'F')) {
			return ""
		}
	}
	return s
}

func truncateSafeASCII(raw string, maxBytes int) string {
	s := strings.TrimSpace(raw)
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			continue
		}
		if b.Len()+1 > maxBytes {
			break
		}
		b.WriteByte(byte(r))
	}
	return b.String()
}
