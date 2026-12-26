package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// CoreUpdateMinisignPubEnvVar configures one or more comma/whitespace-separated minisign public keys or a two-line .pub block.
	CoreUpdateMinisignPubEnvVar = "SYNAPSE_COREUPDATE_MINISIGN_PUB"
	// CoreUpdateMinisignPubFileEnvVar configures a path to a minisign .pub file.
	CoreUpdateMinisignPubFileEnvVar = "SYNAPSE_COREUPDATE_MINISIGN_PUB_FILE"
	// CoreUpdateAllowLoopbackEnvVar allows plain HTTP on loopback hosts for local testing only.
	CoreUpdateAllowLoopbackEnvVar = "SYNAPSE_COREUPDATE_ALLOW_LOOPBACK_HTTP"
	// CoreUpdateChannelEnvVar configures the default release channel (stable|beta|canary).
	CoreUpdateChannelEnvVar = "SYNAPSE_COREUPDATE_CHANNEL"

	defaultUpdateWatchdogTimeout = 15 * time.Second
	maxCLIWatchdogTimeout        = 60 * time.Second
	maxUpdateReasonBytes         = 512
)

func initCoreUpdateFromEnv(dataDir string) (*coreupdate.Manager, api.ServerConfig, error) {
	inlineRaw := strings.TrimSpace(os.Getenv(CoreUpdateMinisignPubEnvVar))
	fileRaw := strings.TrimSpace(os.Getenv(CoreUpdateMinisignPubFileEnvVar))
	allowRaw := strings.TrimSpace(os.Getenv(CoreUpdateAllowLoopbackEnvVar))
	channel := strings.TrimSpace(os.Getenv(CoreUpdateChannelEnvVar))
	if channel == "" {
		channel = coreupdate.ChannelStable
	}
	if err := coreupdate.ValidateChannel(channel); err != nil {
		return nil, api.ServerConfig{}, fmt.Errorf("invalid %s: must be stable, beta, or canary", CoreUpdateChannelEnvVar)
	}
	allowLoopback, err := parseBoolEnv(CoreUpdateAllowLoopbackEnvVar, allowRaw)
	if err != nil {
		return nil, api.ServerConfig{}, err
	}
	var keyFiles []string
	if fileRaw != "" {
		keyFiles = []string{fileRaw}
	}
	ring, err := loadUpdateKeyRingSanitized(splitKeyList(inlineRaw), keyFiles)
	if err != nil {
		return nil, api.ServerConfig{}, err
	}
	mgr, err := coreupdate.NewManager(coreupdate.Config{
		DataDir:           dataDir,
		Channel:           channel,
		KeyRing:           ring,
		AllowLoopbackHTTP: allowLoopback,
	})
	if err != nil {
		return nil, api.ServerConfig{}, err
	}
	return mgr, api.ServerConfig{
		CoreUpdateKeysConfigured:    len(ring) > 0,
		CoreUpdateAllowLoopbackHTTP: allowLoopback,
		CoreUpdateChannel:           channel,
	}, nil
}

type updateCLIOptions struct {
	channel       string
	manifestURL   string
	pubkeys       stringSliceFlag
	pubkeyFiles   stringSliceFlag
	dataDirFlag   string
	allowLoopback bool
	healthzURL    string
	timeout       time.Duration
	reason        string
	jsonOut       bool
}

func runUpdateSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runUpdateSubcommandWithValidator(ctx, args, stdout, stderr, nil)
}

func runUpdateSubcommandWithValidator(ctx context.Context, args []string, stdout, stderr io.Writer, validator coreupdate.BinaryValidator) error {
	if len(args) == 0 {
		return errors.New("usage: synapse update <status|check|stage|apply|confirm|rollback> [flags]")
	}
	sub := strings.TrimSpace(args[0])
	switch sub {
	case "status", "check", "stage", "apply", "confirm", "rollback":
	default:
		return fmt.Errorf("unknown update subcommand %q (expected status, check, stage, apply, confirm, or rollback)", sub)
	}

	fs := flag.NewFlagSet("synapse update "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts updateCLIOptions
	fs.StringVar(&opts.channel, "channel", "", "Release channel (stable|beta|canary)")
	fs.StringVar(&opts.manifestURL, "manifest-url", "", "Channel manifest URL")
	fs.Var(&opts.pubkeys, "pubkey", "Pinned minisign public key (repeatable)")
	fs.Var(&opts.pubkeyFiles, "pubkey-file", "Path to minisign .pub file (repeatable)")
	fs.StringVar(&opts.dataDirFlag, "data-dir", "", "Override SYNAPSE_DATA_DIR path")
	fs.BoolVar(&opts.allowLoopback, "allow-loopback-http", false, "Allow plain HTTP on loopback hosts for testing")
	fs.StringVar(&opts.healthzURL, "healthz-url", "", "Optional loopback /healthz URL for confirm watchdog")
	fs.DurationVar(&opts.timeout, "timeout", defaultUpdateWatchdogTimeout, "Watchdog timeout for confirm --healthz-url (max 60s)")
	fs.StringVar(&opts.reason, "reason", "", "Optional rollback reason (no URLs)")
	fs.BoolVar(&opts.jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("unexpected positional arguments")
	}

	var (
		dataDir string
		err     error
	)
	if sub == "status" {
		dataDir, err = resolveDataDirReadOnly(opts.dataDirFlag)
	} else {
		dataDir, err = resolveOrCreateDataDir(opts.dataDirFlag)
	}
	if err != nil {
		return err
	}
	envAllow, err := parseBoolEnv(CoreUpdateAllowLoopbackEnvVar, os.Getenv(CoreUpdateAllowLoopbackEnvVar))
	if err != nil {
		return err
	}
	allowLoopback := opts.allowLoopback || envAllow
	channel := strings.TrimSpace(opts.channel)
	if channel == "" {
		channel = strings.TrimSpace(os.Getenv(CoreUpdateChannelEnvVar))
	}
	if channel == "" {
		channel = coreupdate.ChannelStable
	}
	if err := coreupdate.ValidateChannel(channel); err != nil {
		return errors.New("invalid channel: must be stable, beta, or canary")
	}
	inlineKeys := append(splitKeyList(os.Getenv(CoreUpdateMinisignPubEnvVar)), opts.pubkeys...)
	keyFiles := []string(opts.pubkeyFiles)
	if envFile := strings.TrimSpace(os.Getenv(CoreUpdateMinisignPubFileEnvVar)); envFile != "" {
		keyFiles = append([]string{envFile}, keyFiles...)
	}
	ring, err := loadUpdateKeyRingSanitized(inlineKeys, keyFiles)
	if err != nil {
		return err
	}
	mgr, err := coreupdate.NewManager(coreupdate.Config{
		DataDir:           dataDir,
		Channel:           channel,
		KeyRing:           ring,
		AllowLoopbackHTTP: allowLoopback,
		Validator:         validator,
	})
	if err != nil {
		return sanitizeCoreUpdateCLIError(err)
	}
	if sub == "status" {
		return execUpdateStatus(stdout, mgr, channel, len(ring) > 0, allowLoopback, opts.jsonOut)
	}
	return execUpdateMutation(ctx, stdout, stderr, dataDir, mgr, sub, channel, len(ring) > 0, allowLoopback, opts)
}

func resolveDataDirReadOnly(flagVal string) (string, error) {
	if trimmed := strings.TrimSpace(flagVal); trimmed != "" {
		return trimmed, nil
	}
	if env := strings.TrimSpace(os.Getenv(store.DataDirEnvVar)); env != "" {
		return env, nil
	}
	return store.DefaultDataDir, nil
}

func execUpdateStatus(stdout io.Writer, mgr *coreupdate.Manager, channel string, keysConfigured, allowLoopback, jsonOut bool) error {
	stateInitialized := true
	var statePtr *coreupdate.UpdateState
	st, err := mgr.Status()
	if errors.Is(err, coreupdate.ErrStateMissing) {
		stateInitialized = false
	} else if err != nil {
		return sanitizeCoreUpdateCLIError(err)
	} else {
		statePtr = &st
	}
	cps, err := mgr.ListCheckpoints(20)
	if err != nil {
		return sanitizeCoreUpdateCLIError(err)
	}
	if cps == nil {
		cps = []coreupdate.Checkpoint{}
	}
	if jsonOut {
		return writeCLIJSON(stdout, map[string]any{
			"ok": true, "keys_configured": keysConfigured, "allow_loopback_http": allowLoopback,
			"default_channel": channel, "state_initialized": stateInitialized, "state": statePtr, "checkpoints": cps,
		})
	}
	if !stateInitialized {
		_, _ = fmt.Fprintf(stdout, "state: uninitialized (channel=%s keys_configured=%t)\n", channel, keysConfigured)
		return nil
	}
	_, _ = fmt.Fprintf(stdout, "state: slot=%s version=%s channel=%s pending_confirmation=%t checkpoints=%d\n",
		st.ActiveSlot, st.ActiveVersion, st.Channel, st.PendingConfirmation, len(cps))
	return nil
}

func execUpdateMutation(ctx context.Context, stdout, stderr io.Writer, dataDir string, mgr *coreupdate.Manager, sub, channel string, keysConfigured, allowLoopback bool, opts updateCLIOptions) error {
	switch sub {
	case "check", "stage":
		if strings.TrimSpace(opts.manifestURL) == "" {
			return errors.New("--manifest-url is required")
		}
		if !keysConfigured {
			persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
				Action: sub, Channel: channel, Outcome: "rejected", Actor: "cli:local", ReasonClass: "keys_not_configured",
			}, "rejected", "Core update signing keys are not configured")
			return errors.New("core update signing keys are not configured")
		}
		if _, err := coreupdate.ValidateFetchURL(strings.TrimSpace(opts.manifestURL), allowLoopback); err != nil {
			rc, msg := classifyUpdateCLIError(err)
			outcome := cliOutcomeForReasonClass(rc)
			persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
				Action: sub, Channel: channel, Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
			}, outcome, msg)
			return errors.New(msg)
		}
		return execUpdateCheckOrStage(ctx, stdout, stderr, dataDir, mgr, sub, strings.TrimSpace(opts.manifestURL), channel, opts.jsonOut)
	case "apply":
		res, err := mgr.Apply(ctx)
		if err != nil {
			rc, msg := classifyUpdateCLIError(err)
			outcome := cliOutcomeForReasonClass(rc)
			persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
				Action: "apply", Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
			}, outcome, msg)
			return errors.New(msg)
		}
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "apply", Channel: res.State.Channel, Outcome: "ok", ActiveSlot: res.ActiveSlot, TargetSlot: res.ActiveSlot,
			FromVersion: res.State.PreviousVersion, ToVersion: res.ActiveVersion, ArtifactSHA256: res.State.ActiveSHA256,
			SignerID: res.State.ActiveKeyID, CheckpointID: res.State.CheckpointID, Actor: "cli:local", ReasonClass: "none",
		}, "ok", "Core update applied; awaiting confirmation")
		if opts.jsonOut {
			return writeCLIJSON(stdout, map[string]any{"ok": true, "result": res})
		}
		_, _ = fmt.Fprintf(stdout, "applied: slot=%s version=%s previous_slot=%s\n", res.ActiveSlot, res.ActiveVersion, res.PreviousSlot)
		return nil
	case "confirm":
		return execUpdateConfirm(ctx, stdout, stderr, dataDir, mgr, allowLoopback, opts)
	default:
		return execUpdateRollback(ctx, stdout, stderr, dataDir, mgr, opts)
	}
}

func execUpdateCheckOrStage(ctx context.Context, stdout, stderr io.Writer, dataDir string, mgr *coreupdate.Manager, sub, manifestURL, channel string, jsonOut bool) error {
	if sub == "check" {
		res, err := mgr.Check(ctx, manifestURL, channel)
		if err != nil {
			rc, msg := classifyUpdateCLIError(err)
			outcome := cliOutcomeForReasonClass(rc)
			persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
				Action: "check", Channel: channel, Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
			}, outcome, msg)
			return errors.New(msg)
		}
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "check", Channel: res.Channel, Outcome: "ok", FromVersion: res.CurrentVersion, ToVersion: res.TargetVersion,
			ArtifactSHA256: res.ArtifactSHA256, Actor: "cli:local", ReasonClass: "none",
		}, "ok", "Core update check completed")
		if jsonOut {
			return writeCLIJSON(stdout, map[string]any{"ok": true, "result": res})
		}
		_, _ = fmt.Fprintf(stdout, "check: channel=%s current=%s target=%s update_available=%t\n",
			res.Channel, res.CurrentVersion, res.TargetVersion, res.UpdateAvailable)
		return nil
	}
	res, err := mgr.Stage(ctx, manifestURL, channel)
	if err != nil {
		rc, msg := classifyUpdateCLIError(err)
		outcome := cliOutcomeForReasonClass(rc)
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "stage", Channel: channel, Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
		}, outcome, msg)
		return errors.New(msg)
	}
	outcome := "ok"
	if res.Outcome == "noop" {
		outcome = "noop"
	}
	persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
		Action: "stage", Channel: res.Channel, Outcome: outcome, ActiveSlot: res.State.ActiveSlot, TargetSlot: res.TargetSlot,
		FromVersion: res.FromVersion, ToVersion: res.TargetVersion, ArtifactSHA256: res.SHA256, SignerID: res.KeyID,
		CheckpointID: res.CheckpointID, Actor: "cli:local", ReasonClass: "none",
	}, outcome, "Core update stage completed")
	if jsonOut {
		return writeCLIJSON(stdout, map[string]any{"ok": true, "result": res})
	}
	_, _ = fmt.Fprintf(stdout, "staged: outcome=%s target_slot=%s version=%s checkpoint=%s\n",
		res.Outcome, res.TargetSlot, res.TargetVersion, res.CheckpointID)
	return nil
}

func execUpdateConfirm(ctx context.Context, stdout, stderr io.Writer, dataDir string, mgr *coreupdate.Manager, allowLoopback bool, opts updateCLIOptions) error {
	preState, preErr := mgr.Status()
	fromVersion, wasPending := "", true
	if preErr == nil {
		fromVersion = preState.ActiveVersion
		wasPending = preState.PendingConfirmation
	}
	healthzURL := strings.TrimSpace(opts.healthzURL)
	if healthzURL == "" {
		st, err := mgr.Confirm(ctx)
		if err != nil {
			rc, msg := classifyUpdateCLIError(err)
			outcome := cliOutcomeForReasonClass(rc)
			persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
				Action: "confirm", Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
			}, outcome, msg)
			return errors.New(msg)
		}
		outcome := "ok"
		if !wasPending {
			outcome = "noop"
		}
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "confirm", Channel: st.Channel, Outcome: outcome, ActiveSlot: st.ActiveSlot, FromVersion: fromVersion, ToVersion: st.ActiveVersion,
			ArtifactSHA256: st.ActiveSHA256, SignerID: st.ActiveKeyID, CheckpointID: st.CheckpointID, Actor: "cli:local", ReasonClass: "none",
		}, outcome, "Core update confirmed manually")
		if opts.jsonOut {
			return writeCLIJSON(stdout, map[string]any{"ok": true, "mode": "manual", "state": st})
		}
		_, _ = fmt.Fprintf(stdout, "confirmed: slot=%s version=%s mode=manual\n", st.ActiveSlot, st.ActiveVersion)
		return nil
	}
	if opts.timeout <= 0 || opts.timeout > maxCLIWatchdogTimeout {
		return errors.New("--timeout must be positive and at most 60s")
	}
	if _, err := coreupdate.ValidateFetchURL(healthzURL, allowLoopback); err != nil {
		rc, msg := classifyUpdateCLIError(err)
		outcome := cliOutcomeForReasonClass(rc)
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "confirm", Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
		}, outcome, msg)
		return errors.New(msg)
	}
	res, err := mgr.ConfirmOrRollback(ctx, healthzURL, opts.timeout)
	if err == nil && res.Confirmed {
		outcome := "ok"
		if res.Outcome == "noop" {
			outcome = "noop"
		}
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "confirm", Channel: res.State.Channel, Outcome: outcome, ActiveSlot: res.State.ActiveSlot, FromVersion: fromVersion, ToVersion: res.State.ActiveVersion,
			ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID, CheckpointID: res.State.CheckpointID, Actor: "cli:local", ReasonClass: "none",
		}, outcome, "Core update confirmed by watchdog")
		if opts.jsonOut {
			return writeCLIJSON(stdout, map[string]any{"ok": true, "mode": "watchdog", "result": res})
		}
		_, _ = fmt.Fprintf(stdout, "confirmed: slot=%s version=%s mode=watchdog attempts=%d\n", res.State.ActiveSlot, res.State.ActiveVersion, res.Attempts)
		return nil
	}
	if res.RolledBack {
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "auto_rollback", Channel: res.State.Channel, Outcome: "rolled_back", ActiveSlot: res.State.ActiveSlot, FromVersion: fromVersion, ToVersion: res.State.ActiveVersion,
			ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID, CheckpointID: res.State.CheckpointID, Actor: "cli:local", ReasonClass: "health_check_failed",
		}, "rolled_back", "Health check failed; update rolled back")
		if opts.jsonOut {
			_ = writeCLIJSON(stdout, map[string]any{"ok": false, "mode": "watchdog", "rolled_back": true, "outcome": res.Outcome, "reason_class": "health_check_failed", "state": res.State})
		}
		return errors.New("health check failed; update rolled back")
	}
	if res.Outcome == "rollback_failed" {
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "confirm", Channel: res.State.Channel, Outcome: "failed", ActiveSlot: res.State.ActiveSlot, FromVersion: fromVersion, ToVersion: res.State.ActiveVersion,
			ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID, CheckpointID: res.State.CheckpointID, Actor: "cli:local", ReasonClass: "rollback_failed",
		}, "failed", "Health check failed; automatic rollback failed")
		if opts.jsonOut {
			_ = writeCLIJSON(stdout, map[string]any{"ok": false, "mode": "watchdog", "rolled_back": false, "outcome": res.Outcome, "reason_class": "rollback_failed", "state": res.State})
		}
		return errors.New("health check failed; automatic rollback failed")
	}
	rc, msg := classifyUpdateCLIError(err)
	outcome := cliOutcomeForReasonClass(rc)
	persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
		Action: "confirm", Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
	}, outcome, msg)
	return errors.New(msg)
}

func execUpdateRollback(ctx context.Context, stdout, stderr io.Writer, dataDir string, mgr *coreupdate.Manager, opts updateCLIOptions) error {
	if len(opts.reason) > maxUpdateReasonBytes || cliHasControlOrFormat(opts.reason) ||
		strings.Contains(opts.reason, "://") || strings.Contains(opts.reason, "//") {
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "rollback", Outcome: "rejected", Actor: "cli:local", ReasonClass: "invalid_reason",
		}, "rejected", "Rollback reason rejected")
		return errors.New("invalid rollback reason")
	}
	fromVersion := ""
	if preState, preErr := mgr.Status(); preErr == nil {
		fromVersion = preState.ActiveVersion
	}
	res, err := mgr.Rollback(ctx, strings.TrimSpace(opts.reason))
	if err != nil {
		rc, msg := classifyUpdateCLIError(err)
		outcome := cliOutcomeForReasonClass(rc)
		persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
			Action: "rollback", Outcome: outcome, Actor: "cli:local", ReasonClass: rc,
		}, outcome, msg)
		return errors.New(msg)
	}
	persistUpdateEventIfDBExists(ctx, stderr, dataDir, store.CoreUpdateEvent{
		Action: "rollback", Channel: res.State.Channel, Outcome: "rolled_back", ActiveSlot: res.RestoredSlot, FromVersion: fromVersion, ToVersion: res.RestoredVersion,
		ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID, CheckpointID: res.State.CheckpointID, Actor: "cli:local", ReasonClass: "manual_rollback",
	}, "rolled_back", "Core update rolled back to previous slot")
	if opts.jsonOut {
		return writeCLIJSON(stdout, map[string]any{"ok": true, "result": res})
	}
	_, _ = fmt.Fprintf(stdout, "rolled_back: slot=%s version=%s\n", res.RestoredSlot, res.RestoredVersion)
	return nil
}
