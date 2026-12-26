package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

const (
	defaultAxonUpdaterRoot     = "/var/lib/axon/updater"
	defaultAxonSystemdUnit     = "axon.service"
	stagedPlanFileName         = "staged-plan.json"
	maxConfirmWatchdogTimeout  = 60 * time.Second
	maxDownloadClientTimeout   = 2 * time.Minute
	axonUpdateRootEnvVar       = "AXON_UPDATE_ROOT_DIR"
	axonUpdateMinisignPubEnv   = "AXON_UPDATE_MINISIGN_PUB"
	axonUpdateMinisignFileEnv  = "AXON_UPDATE_MINISIGN_PUB_FILE"
	axonUpdateAllowLoopbackEnv = "AXON_UPDATE_ALLOW_LOOPBACK_HTTP"
)

type stringSliceFlag []string

func (f *stringSliceFlag) String() string { return strings.Join(*f, ",") }
func (f *stringSliceFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

type updateHooks struct {
	Validator  updater.BinaryValidator
	Probe      updater.TunnelProbe
	Restart    updater.RestartTrigger
	Clock      func() time.Time
	HTTPClient *http.Client
}

type updateOpts struct {
	rootDir          string
	configDir        string
	url              string
	sha256           string
	targetVersion    string
	sigFile          string
	sigURL           string
	pubkeys          stringSliceFlag
	pubkeyFiles      stringSliceFlag
	caFile           string
	allowLoopback    bool
	bootstrapFrom    string
	bootstrapVersion string
	timeout          time.Duration
	reason           string
	restartSystemd   bool
	systemdUnit      string
	jsonOut          bool
}

func runUpdate(args []string) int {
	return runUpdateWithIO(context.Background(), args, os.Stdout, os.Stderr, updateHooks{})
}

func runUpdateWithIO(ctx context.Context, args []string, stdout, stderr io.Writer, hooks updateHooks) int {
	if len(args) == 0 {
		emitUpdateError(stderr, true, "usage: axon update <status|stage|apply|confirm|rollback> [flags]", "invalid_config")
		return 1
	}
	sub := strings.TrimSpace(args[0])
	switch sub {
	case "status", "stage", "apply", "confirm", "rollback":
	default:
		emitUpdateError(stderr, true, fmt.Sprintf("unknown update subcommand %q", sub), "invalid_config")
		return 1
	}
	opts, err := parseUpdateFlags(sub, args[1:], stderr)
	if err != nil {
		emitUpdateError(stderr, true, sanitizeUpdateErr(err).Error(), reasonClassForErr(err))
		return 1
	}
	res, exitCode, err := dispatchUpdateSubcommand(ctx, sub, opts, hooks)
	if err != nil {
		if res != nil {
			emitUpdateJSON(stderr, res)
		} else {
			emitUpdateError(stderr, opts.jsonOut, sanitizeUpdateErr(err).Error(), reasonClassForErr(err))
		}
		if exitCode == 0 {
			return 1
		}
		return exitCode
	}
	if opts.jsonOut {
		emitUpdateJSON(stdout, res)
	} else {
		_, _ = fmt.Fprintf(stdout, "axon update %s: ok\n", sub)
	}
	return exitCode
}

func parseUpdateFlags(sub string, args []string, stderr io.Writer) (updateOpts, error) {
	defaultRoot := strings.TrimSpace(os.Getenv(axonUpdateRootEnvVar))
	if defaultRoot == "" {
		defaultRoot = defaultAxonUpdaterRoot
	}
	defaultTimeout := maxDownloadClientTimeout
	if sub == "confirm" {
		defaultTimeout = updater.DefaultWatchdogTimeout
	}
	fs := flag.NewFlagSet("axon update "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts updateOpts
	fs.StringVar(&opts.rootDir, "root-dir", defaultRoot, "A/B updater root directory")
	fs.StringVar(&opts.configDir, "config-dir", defaultConfigDir, "Read-only mTLS config directory")
	fs.StringVar(&opts.url, "url", "", "Candidate binary HTTPS URL")
	fs.StringVar(&opts.sha256, "sha256", "", "Expected candidate SHA-256 hex digest")
	fs.StringVar(&opts.targetVersion, "target-version", "", "Expected candidate version string")
	fs.StringVar(&opts.sigFile, "sig-file", "", "Local path to detached .minisig file")
	fs.StringVar(&opts.sigURL, "sig-url", "", "HTTPS URL to detached .minisig file")
	fs.Var(&opts.pubkeys, "pubkey", "Pinned minisign public key (repeatable)")
	fs.Var(&opts.pubkeyFiles, "pubkey-file", "Path to minisign .pub file (repeatable)")
	fs.StringVar(&opts.caFile, "ca-file", "", "Optional PEM CA bundle for HTTPS server")
	fs.BoolVar(&opts.allowLoopback, "allow-loopback-http", false, "Allow plain HTTP strictly on loopback hosts")
	fs.StringVar(&opts.bootstrapFrom, "bootstrap-from", "", "Seed slot-a from an existing local binary if uninitialized")
	fs.StringVar(&opts.bootstrapVersion, "bootstrap-version", "", "Version label for --bootstrap-from")
	fs.DurationVar(&opts.timeout, "timeout", defaultTimeout, "Bounded operation timeout")
	fs.StringVar(&opts.reason, "reason", "", "Rollback reason (no URLs or secrets)")
	fs.BoolVar(&opts.restartSystemd, "restart-systemd", false, "Restart systemd unit after switching slot")
	fs.StringVar(&opts.systemdUnit, "systemd-unit", defaultAxonSystemdUnit, "Systemd unit for --restart-systemd")
	fs.BoolVar(&opts.jsonOut, "json", true, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if fs.NArg() > 0 {
		return opts, fmt.Errorf("%w: unexpected positional arguments", updater.ErrInvalidConfig)
	}
	loopbackFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "allow-loopback-http" {
			loopbackFlagSet = true
		}
	})
	if !loopbackFlagSet && strings.TrimSpace(os.Getenv(axonUpdateAllowLoopbackEnv)) == "1" {
		opts.allowLoopback = true
	}
	if err := validateNoSymlinkDir(opts.rootDir); err != nil {
		return opts, err
	}
	if err := validateNoSymlinkDir(opts.configDir); err != nil {
		return opts, err
	}
	if filepath.Clean(strings.TrimSpace(opts.rootDir)) == filepath.Clean(strings.TrimSpace(opts.configDir)) {
		return opts, fmt.Errorf("%w: --root-dir must differ from --config-dir", updater.ErrInvalidConfig)
	}
	if err := validateUpdaterSubdirs(opts.rootDir); err != nil {
		return opts, err
	}
	if opts.timeout <= 0 {
		return opts, fmt.Errorf("%w: timeout must be positive", updater.ErrInvalidConfig)
	}
	if sub == "confirm" && opts.timeout > maxConfirmWatchdogTimeout {
		return opts, fmt.Errorf("%w: confirm timeout exceeds 60s", updater.ErrInvalidConfig)
	}
	if (sub == "stage" || sub == "apply") && opts.timeout > maxDownloadClientTimeout {
		return opts, fmt.Errorf("%w: download timeout exceeds 2m", updater.ErrInvalidConfig)
	}
	if opts.restartSystemd {
		if err := validateSystemdUnit(opts.systemdUnit); err != nil {
			return opts, err
		}
	}
	return opts, nil
}

func makeRestartTrigger(opts updateOpts, hooks updateHooks) updater.RestartTrigger {
	if hooks.Restart != nil {
		return hooks.Restart
	}
	if !opts.restartSystemd {
		return nil
	}
	unit := strings.TrimSpace(opts.systemdUnit)
	return updater.RestartTriggerFunc(func(ctx context.Context, _, _ string) error {
		rCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		return exec.CommandContext(rCtx, "systemctl", "restart", "--", unit).Run()
	})
}

func newUpdaterManager(opts updateOpts, hooks updateHooks, cli *http.Client, sigV updater.SignatureVerifier) (*updater.Manager, error) {
	return updater.NewManager(updater.Config{
		RootDir: opts.rootDir, HTTPClient: cli, DownloadTimeout: opts.timeout,
		SignatureVerifier: sigV, BinaryValidator: hooks.Validator,
		RestartTrigger: makeRestartTrigger(opts, hooks), Clock: hooks.Clock,
	})
}

func nowUTCWithHook(clock func() time.Time) time.Time {
	if clock != nil {
		return clock().UTC()
	}
	return time.Now().UTC()
}

func dispatchUpdateSubcommand(ctx context.Context, sub string, opts updateOpts, hooks updateHooks) (map[string]any, int, error) {
	switch sub {
	case "status":
		return execAxonUpdateStatus(opts, hooks)
	case "stage":
		return execAxonUpdateStage(ctx, opts, hooks)
	case "apply":
		return execAxonUpdateApply(ctx, opts, hooks)
	case "confirm":
		return execAxonUpdateConfirm(ctx, opts, hooks)
	case "rollback":
		return execAxonUpdateRollback(ctx, opts, hooks)
	default:
		return nil, 1, fmt.Errorf("%w: unsupported subcommand", updater.ErrInvalidConfig)
	}
}

func execAxonUpdateStatus(opts updateOpts, hooks updateHooks) (map[string]any, int, error) {
	inline, files := resolveKeys(opts)
	keysConfigured := len(inline) > 0 || len(files) > 0
	if _, err := os.Lstat(updater.StateFilePath(opts.rootDir)); errors.Is(err, os.ErrNotExist) {
		return map[string]any{
			"ok": true, "command": "status", "initialized": false,
			"root_dir": opts.rootDir, "keys_configured": keysConfigured,
		}, 0, nil
	}
	mgr, err := newUpdaterManager(opts, hooks, nil, nil)
	if err != nil {
		return nil, 1, err
	}
	st, err := mgr.LoadState()
	if err != nil {
		return nil, 1, err
	}
	out := map[string]any{
		"ok": true, "command": "status", "initialized": true,
		"root_dir": opts.rootDir, "keys_configured": keysConfigured,
		"active_slot": st.ActiveSlot, "active_version": st.ActiveVersion,
		"active_sha256": st.ActiveSHA256, "previous_slot": st.PreviousSlot,
		"pending_confirmation": st.PendingConfirmation, "checkpoint_id": st.CheckpointID,
		"last_rollback_reason": st.LastRollbackReason, "updated_at": st.UpdatedAt,
	}
	planPath := filepath.Join(opts.rootDir, stagedPlanFileName)
	if _, statErr := os.Lstat(planPath); statErr == nil {
		if plan, err := readStagedPlan(opts.rootDir); err == nil {
			out["staged_plan"] = plan
		} else {
			out["staged_plan_error"] = sanitizeUpdateErr(err).Error()
		}
	}
	return out, 0, nil
}

func execAxonUpdateStage(ctx context.Context, opts updateOpts, hooks updateHooks) (map[string]any, int, error) {
	expectedSHA, err := updater.NormalizeSHA256Hex(opts.sha256)
	if err != nil {
		return nil, 1, err
	}
	targetVer := strings.TrimSpace(opts.targetVersion)
	if targetVer == "" {
		return nil, 1, fmt.Errorf("%w: --target-version is required", updater.ErrInvalidConfig)
	}
	tp, err := prepareUpdateTransport(opts.url, opts.caFile, opts.allowLoopback, hooks.HTTPClient, opts.timeout)
	if err != nil {
		return nil, 1, err
	}
	sigV, err := buildSignatureVerifier(opts, hooks.HTTPClient, opts.timeout, true)
	if err != nil {
		return nil, 1, err
	}
	mgr, err := newUpdaterManager(opts, hooks, tp.client, sigV)
	if err != nil {
		return nil, 1, err
	}
	if err := ensureBootstrapped(ctx, mgr, opts); err != nil {
		return nil, 1, err
	}
	cur, err := mgr.LoadState()
	if err != nil {
		return nil, 1, err
	}
	if !cur.PendingConfirmation && updater.EqualSHA256Hex(cur.ActiveSHA256, expectedSHA) {
		return map[string]any{"ok": true, "command": "stage", "no_op": true, "active_slot": cur.ActiveSlot, "active_sha256": cur.ActiveSHA256}, 0, nil
	}
	if cur.PendingConfirmation {
		return nil, 1, updater.ErrPendingConfirmation
	}
	targetSlot, _ := updater.InactiveSlot(cur.ActiveSlot)
	now := nowUTCWithHook(hooks.Clock)
	cpID, err := updater.NewCheckpointID(now)
	if err != nil {
		return nil, 1, err
	}
	cp := updater.Checkpoint{
		CheckpointID: cpID, ActiveSlot: cur.ActiveSlot, ActiveSHA256: cur.ActiveSHA256,
		ActiveVersion: cur.ActiveVersion, TargetVersion: targetVer, TargetSHA256: expectedSHA,
		CreatedAt: now.Format(time.RFC3339),
	}
	if err := updater.WriteCheckpointAtomic(opts.rootDir, cp); err != nil {
		return nil, 1, err
	}
	slotDir, _ := updater.SlotDir(opts.rootDir, targetSlot)
	destPath, _ := updater.SlotBinaryPath(opts.rootDir, targetSlot)
	if err := downloadAndVerifyToSlot(ctx, tp, destPath, slotDir, expectedSHA, targetVer, sigV, hooks.Validator); err != nil {
		return nil, 1, err
	}
	plan := stagedPlan{
		FromSlot: cur.ActiveSlot, FromSHA256: cur.ActiveSHA256, FromVersion: cur.ActiveVersion,
		TargetSlot: targetSlot, TargetSHA256: expectedSHA, TargetVersion: targetVer,
		CheckpointID: cpID, SigVerified: sigV != nil, StagedAt: now.Format(time.RFC3339),
	}
	if err := writeStagedPlanAtomic(opts.rootDir, plan); err != nil {
		return nil, 1, err
	}
	return map[string]any{
		"ok": true, "command": "stage", "staged": true, "no_op": false,
		"from_slot": plan.FromSlot, "target_slot": plan.TargetSlot,
		"target_version": plan.TargetVersion, "target_sha256": plan.TargetSHA256,
		"checkpoint_id": plan.CheckpointID, "sig_verified": plan.SigVerified,
	}, 0, nil
}

func execAxonUpdateApply(ctx context.Context, opts updateOpts, hooks updateHooks) (map[string]any, int, error) {
	if strings.TrimSpace(opts.url) == "" {
		return promoteStagedPlan(ctx, opts, hooks)
	}
	tp, err := prepareUpdateTransport(opts.url, opts.caFile, opts.allowLoopback, hooks.HTTPClient, opts.timeout)
	if err != nil {
		return nil, 1, err
	}
	sigV, err := buildSignatureVerifier(opts, hooks.HTTPClient, opts.timeout, true)
	if err != nil {
		return nil, 1, err
	}
	mgr, err := newUpdaterManager(opts, hooks, tp.client, sigV)
	if err != nil {
		return nil, 1, err
	}
	if err := ensureBootstrapped(ctx, mgr, opts); err != nil {
		return nil, 1, err
	}
	res, err := mgr.StageAndSwitch(ctx, updater.Request{DownloadURL: tp.effectiveURL, ExpectedSHA256: opts.sha256, TargetVersion: opts.targetVersion})
	if err != nil {
		return nil, 1, err
	}
	_ = os.Remove(filepath.Join(opts.rootDir, stagedPlanFileName))
	return map[string]any{
		"ok": true, "command": "apply", "no_op": res.NoOp,
		"previous_slot": res.PreviousSlot, "active_slot": res.ActiveSlot,
		"active_version": res.ActiveVersion, "active_sha256": res.ActiveSHA256,
		"checkpoint_id": res.CheckpointID, "pending_confirmation": res.PendingConfirmation,
	}, 0, nil
}

func execAxonUpdateConfirm(ctx context.Context, opts updateOpts, hooks updateHooks) (map[string]any, int, error) {
	mgr, err := newUpdaterManager(opts, hooks, nil, nil)
	if err != nil {
		return nil, 1, err
	}
	probe := hooks.Probe
	if probe == nil {
		probe = diagnosticsTunnelProbe(opts.configDir)
	}
	res, err := mgr.ConfirmOrRollback(ctx, probe, opts.timeout)
	payload := map[string]any{
		"ok": err == nil && res.Confirmed && !res.RolledBack, "command": "confirm",
		"confirmed": res.Confirmed, "rolled_back": res.RolledBack,
		"no_pending_update": res.NoPendingUpdate, "active_slot": res.ActiveSlot,
		"failed_slot": res.FailedSlot, "active_version": res.ActiveVersion,
		"active_sha256": res.ActiveSHA256, "checkpoint_id": res.CheckpointID,
		"rollback_reason": res.RollbackReason, "can_proceed_fleet_rollout": updater.CanProceedFleetRollout(res),
	}
	if err != nil {
		payload["error"] = sanitizeUpdateErr(err).Error()
		payload["reason_class"] = reasonClassForErr(err)
		return payload, 1, err
	}
	if !res.Confirmed || res.RolledBack {
		return payload, 1, errors.New("update rolled back by watchdog")
	}
	return payload, 0, nil
}

func execAxonUpdateRollback(ctx context.Context, opts updateOpts, hooks updateHooks) (map[string]any, int, error) {
	if err := validateReason(opts.reason); err != nil {
		return nil, 1, err
	}
	mgr, err := newUpdaterManager(opts, hooks, nil, nil)
	if err != nil {
		return nil, 1, err
	}
	res, err := mgr.Rollback(ctx, opts.reason)
	if err != nil {
		return nil, 1, err
	}
	_ = os.Remove(filepath.Join(opts.rootDir, stagedPlanFileName))
	return map[string]any{
		"ok": true, "command": "rollback", "from_slot": res.FromSlot,
		"restored_slot": res.RestoredSlot, "restored_version": res.RestoredVer,
		"restored_sha256": res.RestoredSHA256, "reason": res.Reason,
	}, 0, nil
}

func emitUpdateJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func emitUpdateError(w io.Writer, jsonOut bool, msg, class string) {
	if jsonOut {
		emitUpdateJSON(w, map[string]any{"ok": false, "error": msg, "reason_class": class})
		return
	}
	_, _ = fmt.Fprintf(w, "error (%s): %s\n", class, msg)
}
