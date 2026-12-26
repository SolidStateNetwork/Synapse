package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/minisign"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const updatePersistTimeout = 5 * time.Second

func parseBoolEnv(name, raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("invalid %s: must be 0, 1, false, or true", name)
	}
}

func splitKeyList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if strings.Contains(strings.ToLower(trimmed), "untrusted comment:") {
		return []string{trimmed}
	}
	return strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

func loadUpdateKeyRingSanitized(inlineKeys, keyFiles []string) (minisign.KeyRing, error) {
	if len(inlineKeys) == 0 && len(keyFiles) == 0 {
		return nil, nil
	}
	ring := make(minisign.KeyRing, 0, len(inlineKeys)+len(keyFiles))
	for _, raw := range inlineKeys {
		pk, err := minisign.ParsePublicKey(raw)
		if err != nil {
			return nil, errors.New("invalid minisign public key configuration")
		}
		ring = append(ring, pk)
	}
	for _, path := range keyFiles {
		pk, err := minisign.LoadPublicKeyFile(path)
		if err != nil {
			return nil, errors.New("failed to load minisign public key file")
		}
		ring = append(ring, pk)
	}
	return ring, nil
}

func logUpdatePersistWarning(stderr io.Writer, msg string) {
	if stderr != nil {
		_, _ = fmt.Fprintf(stderr, "[coreupdate] %s\n", msg)
		return
	}
	log.Printf("[coreupdate] %s", msg)
}

func persistUpdateEventIfDBExists(ctx context.Context, stderr io.Writer, dataDir string, ev store.CoreUpdateEvent, auditStatus, summary string) {
	dbPath := filepath.Join(dataDir, "synapse.db")
	if _, err := os.Stat(dbPath); err != nil {
		return
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), updatePersistTimeout)
	defer cancel()
	st, err := store.OpenDataDir(persistCtx, dataDir)
	if err != nil {
		logUpdatePersistWarning(stderr, "failed to open store for update event")
		return
	}
	defer st.Close()
	aud, err := audit.New(st)
	if err != nil {
		logUpdatePersistWarning(stderr, "failed to initialize audit logger for update event")
		return
	}
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	ev.ID = fmt.Sprintf("cu-%s-%s", time.Now().UTC().Format("20060102T150405Z"), hex.EncodeToString(buf[:]))
	ev.FromVersion = cliSafeASCII(ev.FromVersion, 64)
	ev.ToVersion = cliSafeASCII(ev.ToVersion, 64)
	ev.ArtifactSHA256 = cliLowerHex64(ev.ArtifactSHA256)
	ev.SignerID = cliUpperHex16(ev.SignerID)
	ev.CheckpointID = cliSafeASCII(ev.CheckpointID, 128)
	ev.Actor = cliSafeASCII(ev.Actor, 96)
	ev.ReasonClass = cliSafeASCII(ev.ReasonClass, 64)
	ev.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := st.AppendCoreUpdateEvent(persistCtx, &ev); err != nil {
		logUpdatePersistWarning(stderr, "failed to persist core update event")
	}
	if _, err := aud.Append(persistCtx, audit.EntryInput{
		Actor:   ev.Actor,
		Action:  "core_update." + ev.Action,
		Target:  "core_update",
		Status:  auditStatus,
		Summary: summary,
		Details: map[string]any{
			"action": ev.Action, "channel": ev.Channel, "outcome": ev.Outcome,
			"active_slot": ev.ActiveSlot, "target_slot": ev.TargetSlot,
			"from_version": ev.FromVersion, "to_version": ev.ToVersion,
			"checkpoint_id": ev.CheckpointID, "reason_class": ev.ReasonClass,
		},
	}); err != nil {
		logUpdatePersistWarning(stderr, "failed to persist core update audit entry")
	}
}

var updateCLIErrMap = []struct {
	target      error
	reasonClass string
	msg         string
}{
	{coreupdate.ErrPendingConfirmation, "pending_confirmation", "core update is awaiting confirmation or rollback"},
	{coreupdate.ErrNoRollbackSlot, "no_rollback_slot", "no previous core slot is available for rollback"},
	{coreupdate.ErrNoStagedUpdate, "no_staged_update", "no staged core update is available to apply"},
	{coreupdate.ErrLockBusy, "lock_busy", "core update lock is currently held"},
	{coreupdate.ErrStateMissing, "state_missing", "core update state is not initialized"},
	{coreupdate.ErrInvalidConfig, "invalid_config", "core update configuration is invalid"},
	{coreupdate.ErrInvalidManifest, "invalid_manifest", "core update channel manifest is invalid"},
	{coreupdate.ErrNoEligibleRelease, "no_eligible_release", "no eligible core release matches this platform"},
	{coreupdate.ErrMinVersionNotMet, "min_version_not_met", "active version does not meet minimum upgrade requirement"},
	{coreupdate.ErrDowngradeBlocked, "downgrade_blocked", "core update downgrade is blocked"},
	{coreupdate.ErrSignatureInvalid, "signature_invalid", "core update signature verification failed"},
	{coreupdate.ErrChecksumMismatch, "checksum_mismatch", "core update checksum verification failed"},
	{coreupdate.ErrInsecureTransport, "insecure_transport", "core update transport URL is not permitted"},
	{coreupdate.ErrRedirectBlocked, "redirect_blocked", "core update HTTP redirect was blocked"},
	{coreupdate.ErrDownloadTooLarge, "download_too_large", "core update payload exceeds size limit"},
	{coreupdate.ErrCandidateValidation, "candidate_validation_failed", "candidate core binary self-test failed"},
	{coreupdate.ErrHealthCheckFailed, "health_check_failed", "health check failed"},
	{coreupdate.ErrUpstreamHTTP, "upstream_http_error", "upstream release server returned an error"},
	{coreupdate.ErrPathViolation, "path_violation", "core update path policy violation"},
	{coreupdate.ErrCorruptState, "corrupt_state", "core update state is corrupt"},
}

func classifyUpdateCLIError(err error) (string, string) {
	for _, entry := range updateCLIErrMap {
		if errors.Is(err, entry.target) {
			return entry.reasonClass, entry.msg
		}
	}
	return "internal_error", "core update operation failed"
}

func cliOutcomeForReasonClass(reasonClass string) string {
	if reasonClass == "internal_error" || reasonClass == "rollback_failed" {
		return "failed"
	}
	return "rejected"
}

func sanitizeCoreUpdateCLIError(err error) error {
	_, msg := classifyUpdateCLIError(err)
	return errors.New(msg)
}

func cliHasControlOrFormat(raw string) bool {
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

func cliLowerHex64(raw string) string {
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

func cliUpperHex16(raw string) string {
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

func cliSafeASCII(raw string, maxBytes int) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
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

func writeCLIJSON(w io.Writer, v any) error {
	enc, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", string(enc))
	return err
}
