package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/tunnel"
	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

type stagedPlan struct {
	FromSlot      string `json:"from_slot"`
	FromSHA256    string `json:"from_sha256"`
	FromVersion   string `json:"from_version"`
	TargetSlot    string `json:"target_slot"`
	TargetSHA256  string `json:"target_sha256"`
	TargetVersion string `json:"target_version"`
	CheckpointID  string `json:"checkpoint_id"`
	SigVerified   bool   `json:"sig_verified"`
	StagedAt      string `json:"staged_at"`
}

func resolveKeys(opts updateOpts) ([]string, []string) {
	inline := append([]string(nil), opts.pubkeys...)
	if envPub := os.Getenv(axonUpdateMinisignPubEnv); envPub != "" {
		inline = append([]string{envPub}, inline...)
	}
	files := append([]string(nil), opts.pubkeyFiles...)
	if envFile := os.Getenv(axonUpdateMinisignFileEnv); envFile != "" {
		files = append([]string{envFile}, files...)
	}
	return inline, files
}

func buildSignatureVerifier(opts updateOpts, baseClient *http.Client, timeout time.Duration, requirePair bool) (updater.SignatureVerifier, error) {
	if strings.TrimSpace(opts.sigFile) != "" && strings.TrimSpace(opts.sigURL) != "" {
		return nil, fmt.Errorf("%w: --sig-file and --sig-url are mutually exclusive", updater.ErrInvalidConfig)
	}
	inline, files := resolveKeys(opts)
	ring, err := loadAxonMinisignKeyRing(inline, files)
	if err != nil {
		return nil, err
	}
	hasSig := strings.TrimSpace(opts.sigFile) != "" || strings.TrimSpace(opts.sigURL) != ""
	if len(ring) == 0 && hasSig {
		return nil, fmt.Errorf("%w: signature supplied without any trusted public key", updater.ErrSignatureInvalid)
	}
	if len(ring) > 0 && !hasSig {
		if requirePair {
			return nil, fmt.Errorf("%w: public key configured without --sig-file or --sig-url", updater.ErrSignatureInvalid)
		}
		return nil, nil
	}
	if len(ring) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(opts.sigURL) != "" {
		tp, err := prepareUpdateTransport(opts.sigURL, opts.caFile, opts.allowLoopback, baseClient, timeout)
		if err != nil {
			return nil, err
		}
		return newAxonSigVerifier(ring, "", tp.effectiveURL, tp.client, timeout), nil
	}
	return newAxonSigVerifier(ring, strings.TrimSpace(opts.sigFile), "", nil, timeout), nil
}

func ensureBootstrapped(ctx context.Context, mgr *updater.Manager, opts updateOpts) error {
	if strings.TrimSpace(opts.bootstrapFrom) == "" {
		return nil
	}
	if _, err := os.Lstat(updater.StateFilePath(opts.rootDir)); err == nil {
		return nil
	}
	bin, err := readBoundedRegular(strings.TrimSpace(opts.bootstrapFrom), updater.DefaultMaxDownloadBytes)
	if err != nil {
		return fmt.Errorf("%w: reading bootstrap binary: %w", updater.ErrInvalidConfig, err)
	}
	ver := strings.TrimSpace(opts.bootstrapVersion)
	if ver == "" {
		ver = version
	}
	_, err = mgr.Bootstrap(ctx, updater.SlotA, bin, ver)
	return err
}

func promoteStagedPlan(ctx context.Context, opts updateOpts, hooks updateHooks) (map[string]any, int, error) {
	plan, err := readStagedPlan(opts.rootDir)
	if err != nil {
		return nil, 1, fmt.Errorf("%w: loading staged plan: %w", updater.ErrCorruptState, err)
	}
	inline, files := resolveKeys(opts)
	keysSet := len(inline) > 0 || len(files) > 0
	sigV, err := buildSignatureVerifier(opts, hooks.HTTPClient, opts.timeout, keysSet)
	if err != nil {
		return nil, 1, err
	}
	mgr, err := newUpdaterManager(opts, hooks, nil, sigV)
	if err != nil {
		return nil, 1, err
	}
	cur, err := mgr.LoadState()
	if err != nil {
		return nil, 1, err
	}
	if cur.PendingConfirmation {
		return nil, 1, updater.ErrPendingConfirmation
	}
	if cur.ActiveSlot != plan.FromSlot || !updater.EqualSHA256Hex(cur.ActiveSHA256, plan.FromSHA256) {
		return nil, 1, fmt.Errorf("%w: active slot changed since stage", updater.ErrCorruptState)
	}
	cp, err := mgr.LoadCheckpoint(plan.CheckpointID)
	if err != nil {
		return nil, 1, err
	}
	if cp.ActiveSlot != plan.FromSlot || !updater.EqualSHA256Hex(cp.ActiveSHA256, plan.FromSHA256) ||
		cp.ActiveVersion != plan.FromVersion || !updater.EqualSHA256Hex(cp.TargetSHA256, plan.TargetSHA256) ||
		cp.TargetVersion != plan.TargetVersion {
		return nil, 1, fmt.Errorf("%w: staged plan does not match checkpoint %s", updater.ErrCorruptState, plan.CheckpointID)
	}
	destPath, err := updater.SlotBinaryPath(opts.rootDir, plan.TargetSlot)
	if err != nil {
		return nil, 1, err
	}
	diskDigest, err := updater.ComputeFileSHA256(destPath)
	if err != nil || !updater.EqualSHA256Hex(diskDigest, plan.TargetSHA256) {
		return nil, 1, fmt.Errorf("%w: staged binary digest mismatch", updater.ErrChecksumMismatch)
	}
	if sigV != nil {
		if err := sigV.Verify(ctx, destPath, plan.TargetSHA256); err != nil {
			return nil, 1, fmt.Errorf("%w: %w", updater.ErrSignatureInvalid, err)
		}
	}
	val := hooks.Validator
	if val == nil {
		val = updater.NewExecBinaryValidator(10 * time.Second)
	}
	if err := val.Validate(ctx, destPath, plan.TargetVersion); err != nil {
		return nil, 1, fmt.Errorf("%w: %w", updater.ErrCandidateValidation, err)
	}
	if err := updater.WriteCurrentPointer(opts.rootDir, plan.TargetSlot, updater.PointerModeAuto); err != nil {
		return nil, 1, err
	}
	now := nowUTCWithHook(hooks.Clock)
	switched := updater.UpdateState{
		ActiveSlot: plan.TargetSlot, PreviousSlot: cur.ActiveSlot,
		ActiveSHA256: plan.TargetSHA256, ActiveVersion: plan.TargetVersion,
		PreviousSHA256: cur.ActiveSHA256, PreviousVersion: cur.ActiveVersion,
		PendingConfirmation: true, CheckpointID: plan.CheckpointID,
		UpdatedAt: now.Format(time.RFC3339),
	}
	if err := updater.WriteStateAtomic(opts.rootDir, switched); err != nil {
		_ = updater.WriteCurrentPointer(opts.rootDir, cur.ActiveSlot, updater.PointerModeAuto)
		return nil, 1, err
	}
	_ = os.Remove(filepath.Join(opts.rootDir, stagedPlanFileName))
	if rt := makeRestartTrigger(opts, hooks); rt != nil {
		if rErr := rt.TriggerRestart(ctx, plan.TargetSlot, plan.TargetVersion); rErr != nil {
			ptrErr := updater.WriteCurrentPointer(opts.rootDir, cur.ActiveSlot, updater.PointerModeAuto)
			cur.PendingConfirmation = false
			cur.CheckpointID = plan.CheckpointID
			cur.UpdatedAt = now.Format(time.RFC3339)
			cur.LastRollbackReason = "restart trigger failed"
			stateErr := updater.WriteStateAtomic(opts.rootDir, cur)
			if ptrErr != nil || stateErr != nil {
				return nil, 1, fmt.Errorf("restart trigger failed (rollback incomplete): %w", errors.Join(rErr, ptrErr, stateErr))
			}
			return nil, 1, fmt.Errorf("restart trigger failed (rolled back): %w", rErr)
		}
	}
	return map[string]any{
		"ok": true, "command": "apply", "no_op": false,
		"previous_slot": cur.ActiveSlot, "active_slot": plan.TargetSlot,
		"active_version": plan.TargetVersion, "active_sha256": plan.TargetSHA256,
		"checkpoint_id": plan.CheckpointID, "pending_confirmation": true,
	}, 0, nil
}

func downloadAndVerifyToSlot(ctx context.Context, tp transportPlan, destPath, slotDir, expectedSHA, targetVer string, sigV updater.SignatureVerifier, val updater.BinaryValidator) error {
	if err := os.MkdirAll(slotDir, 0o750); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tp.effectiveURL, nil)
	if err != nil {
		return sanitizeUpdateErr(err)
	}
	resp, err := tp.client.Do(req)
	if err != nil {
		return sanitizeUpdateErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned unexpected HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > updater.DefaultMaxDownloadBytes {
		return fmt.Errorf("%w: Content-Length %d exceeds limit %d", updater.ErrDownloadTooLarge, resp.ContentLength, updater.DefaultMaxDownloadBytes)
	}
	tmp, err := os.CreateTemp(slotDir, ".axon-stage-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, updater.DefaultMaxDownloadBytes+1))
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if copyErr != nil {
		return fmt.Errorf("streaming candidate binary: %w", copyErr)
	}
	if syncErr != nil || closeErr != nil {
		return fmt.Errorf("persisting staged candidate: %w", errors.Join(syncErr, closeErr))
	}
	if written > updater.DefaultMaxDownloadBytes {
		return fmt.Errorf("%w: downloaded more than %d bytes", updater.ErrDownloadTooLarge, updater.DefaultMaxDownloadBytes)
	}
	if written <= 0 {
		return fmt.Errorf("%w: candidate binary response body is empty", updater.ErrChecksumMismatch)
	}
	if !updater.EqualSHA256Hex(hex.EncodeToString(h.Sum(nil)), expectedSHA) {
		return updater.ErrChecksumMismatch
	}
	if sigV != nil {
		if err := sigV.Verify(ctx, tmpPath, expectedSHA); err != nil {
			return fmt.Errorf("%w: %w", updater.ErrSignatureInvalid, err)
		}
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return err
	}
	if val == nil {
		val = updater.NewExecBinaryValidator(10 * time.Second)
	}
	if err := val.Validate(ctx, tmpPath, targetVer); err != nil {
		return fmt.Errorf("%w: %w", updater.ErrCandidateValidation, err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	committed = true
	return nil
}

func writeStagedPlanAtomic(rootDir string, plan stagedPlan) error {
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(rootDir, ".staged-plan-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil || tmp.Chmod(0o600) != nil || tmp.Sync() != nil || tmp.Close() != nil {
		_ = tmp.Close()
		return errors.New("writing staged-plan.json failed")
	}
	if err := os.Rename(tmpPath, filepath.Join(rootDir, stagedPlanFileName)); err != nil {
		return err
	}
	ok = true
	return nil
}

func readStagedPlan(rootDir string) (stagedPlan, error) {
	raw, err := readBoundedRegular(filepath.Join(rootDir, stagedPlanFileName), 64*1024)
	if err != nil {
		return stagedPlan{}, err
	}
	var plan stagedPlan
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&plan); err != nil {
		return stagedPlan{}, err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return stagedPlan{}, errors.New("unexpected trailing JSON content in staged plan")
	}
	if err := updater.ValidateSlot(plan.FromSlot); err != nil {
		return stagedPlan{}, err
	}
	if err := updater.ValidateSlot(plan.TargetSlot); err != nil || plan.TargetSlot == plan.FromSlot {
		return stagedPlan{}, errors.New("invalid target slot in staged plan")
	}
	if _, err := updater.NormalizeSHA256Hex(plan.FromSHA256); err != nil {
		return stagedPlan{}, err
	}
	if _, err := updater.NormalizeSHA256Hex(plan.TargetSHA256); err != nil {
		return stagedPlan{}, err
	}
	if strings.TrimSpace(plan.FromVersion) == "" || strings.TrimSpace(plan.TargetVersion) == "" {
		return stagedPlan{}, errors.New("staged plan versions must not be empty")
	}
	if !strings.HasPrefix(plan.CheckpointID, "chk-axon-") {
		return stagedPlan{}, errors.New("invalid checkpoint_id in staged plan")
	}
	if _, err := time.Parse(time.RFC3339, plan.StagedAt); err != nil {
		return stagedPlan{}, errors.New("invalid staged_at timestamp")
	}
	return plan, nil
}

// diagnosticsTunnelProbe performs a strict, side-effect-free, context-aware mTLS 1.3
// handshake against every active CoreTarget (never InsecureSkipVerify or disk writes).
func diagnosticsTunnelProbe(configDir string) updater.TunnelProbe {
	return updater.TunnelProbeFunc(func(ctx context.Context) error {
		cfg, err := tunnel.LoadIdentity(configDir)
		if err != nil {
			return fmt.Errorf("%w: identity configuration invalid", updater.ErrProbeFatal)
		}
		targets := cfg.ActiveCoreTargets()
		if len(targets) == 0 {
			return fmt.Errorf("%w: no active core targets configured", updater.ErrProbeFatal)
		}
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		for _, t := range targets {
			if err := ctx.Err(); err != nil {
				return err
			}
			caPEM, err := readBoundedRegular(t.CACertFile, 2*1024*1024)
			if err != nil {
				return fmt.Errorf("%w: reading CA cert for target %q", updater.ErrProbeFatal, t.Name)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(caPEM) {
				return fmt.Errorf("%w: invalid CA cert PEM for target %q", updater.ErrProbeFatal, t.Name)
			}
			cert, err := tls.LoadX509KeyPair(t.CertFile, t.KeyFile)
			if err != nil {
				return fmt.Errorf("%w: loading mTLS keypair for target %q", updater.ErrProbeFatal, t.Name)
			}
			tlsCfg := &tls.Config{
				MinVersion:       tls.VersionTLS13,
				MaxVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256},
				ServerName:       "synapse-core-gateway",
				RootCAs:          pool,
				Certificates:     []tls.Certificate{cert},
			}
			conn, err := (&tls.Dialer{NetDialer: dialer, Config: tlsCfg}).DialContext(ctx, "tcp", t.CoreGateway)
			if err != nil {
				return fmt.Errorf("mTLS 1.3 handshake to %q failed", t.Name)
			}
			_ = conn.Close()
		}
		return nil
	})
}

func reasonClassForErr(err error) string {
	switch {
	case errors.Is(err, updater.ErrInsecureTransport):
		return "insecure_transport"
	case errors.Is(err, updater.ErrSignatureInvalid):
		return "signature_invalid"
	case errors.Is(err, updater.ErrChecksumMismatch):
		return "checksum_mismatch"
	case errors.Is(err, updater.ErrCandidateValidation):
		return "candidate_validation"
	case errors.Is(err, updater.ErrPendingConfirmation):
		return "pending_confirmation"
	case errors.Is(err, updater.ErrNoRollbackSlot):
		return "no_rollback_slot"
	case errors.Is(err, updater.ErrCorruptState):
		return "corrupt_state"
	case errors.Is(err, updater.ErrDownloadTooLarge):
		return "download_too_large"
	case errors.Is(err, updater.ErrProbeFatal):
		return "probe_fatal"
	default:
		return "invalid_config"
	}
}
