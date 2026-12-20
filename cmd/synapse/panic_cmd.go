package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	panicmod "github.com/SolidStateNetwork/Synapse/modules/panic"
)

const (
	PanicTOTPCodeEnvVar         = "SYNAPSE_PANIC_TOTP_CODE"
	PanicBreakGlassKeyB64EnvVar = "SYNAPSE_PANIC_BREAKGLASS_KEY_B64"
	PanicActorEnvVar            = "SYNAPSE_PANIC_ACTOR"
	offlinePanicStateFormat     = "synapse-panic-offline-state-v1"
	panicCLISource              = "breakglass_cli"
	panicCLIMode                = "no-core-local"
	maxPanicKeyFileBytes        = 4096
	maxPanicTOTPStdinBytes      = 256
	panicCLIUsage               = "usage: synapse panic <status|lockdown|release|drill> [flags]"
)

type offlinePanicState struct {
	Format           string                        `json:"format"`
	NodeID           string                        `json:"node_id"`
	CurrentLevel     string                        `json:"current_level"`
	LockdownActive   bool                          `json:"lockdown_active"`
	FirewallProfile  string                        `json:"firewall_profile"`
	ProtectedPorts   []int                         `json:"protected_ports"`
	ShieldPorts      []int                         `json:"shield_ports"`
	SSHPort          int                           `json:"ssh_port"`
	WireGuardPort    int                           `json:"wireguard_port"`
	CoreTunnelPort   int                           `json:"core_tunnel_port"`
	LastAcceptedStep int64                         `json:"last_accepted_step"`
	Reason           string                        `json:"reason"`
	UpdatedBy        string                        `json:"updated_by"`
	UpdatedAt        string                        `json:"updated_at"`
	ActionCount      int                           `json:"action_count"`
	FinalChainHash   string                        `json:"final_chain_hash"`
	StateSHA256      string                        `json:"state_sha256"`
	Actions          []panicmod.OfflineActionEntry `json:"actions"`
}

type panicCommonFlags struct{ node, dataDir, bundle, keyFile, stateFile string }

func runPanicSubcommand(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return errors.New(panicCLIUsage)
	}
	switch sub := strings.TrimSpace(args[0]); sub {
	case "status":
		return runPanicStatusCmd(args[1:], stdout, stderr)
	case "lockdown", "release":
		return runPanicTransitionCmd(args[1:], stdin, stdout, stderr, sub)
	case "drill":
		return runPanicDrillCmd(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown panic subcommand %q (%s)", sub, panicCLIUsage)
	}
}

func registerPanicCommonFlags(fs *flag.FlagSet, includeKeyFile bool) *panicCommonFlags {
	f := &panicCommonFlags{}
	fs.StringVar(&f.node, "node", "", "Target node ID (defaults to 'global' in --data-dir mode)")
	fs.StringVar(&f.dataDir, "data-dir", "", "Local Synapse data directory")
	fs.StringVar(&f.bundle, "bundle", "", "Isolated path to sealed <node>.breakglass.json bundle")
	if includeKeyFile {
		fs.StringVar(&f.keyFile, "key-file", "", "Path to 0600 key file (raw 32B or Base64)")
	}
	fs.StringVar(&f.stateFile, "state-file", "", "Path to offline tamper-evident JSON state file")
	return f
}

func (f *panicCommonFlags) validateMode(fs *flag.FlagSet) (bool, string, error) {
	if fs.NArg() > 0 {
		return false, "", fmt.Errorf("unexpected positional arguments (%s)", panicCLIUsage)
	}
	hasBundle, hasDataDir := strings.TrimSpace(f.bundle) != "", strings.TrimSpace(f.dataDir) != ""
	if hasBundle && hasDataDir {
		return false, "", errors.New("cannot combine --bundle and --data-dir")
	}
	if strings.TrimSpace(f.node) == "" {
		return hasBundle, "", nil
	}
	norm, err := panicsvc.NormalizeNodeID(strings.TrimSpace(f.node))
	if err != nil {
		return false, "", errors.New("invalid --node identifier")
	}
	return hasBundle, norm, nil
}

func runPanicStatusCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse panic status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := registerPanicCommonFlags(fs, false)
	if err := fs.Parse(args); err != nil {
		return err
	}
	isolated, nodeID, err := common.validateMode(fs)
	if err != nil {
		return err
	}
	bundlePath, dataDir, stateNode, err := resolvePanicBundleAndDir(isolated, nodeID, common)
	if err != nil {
		return err
	}
	bundle, bundleFound, err := readSealedBundleFile(bundlePath, nodeID, isolated)
	if err != nil {
		return err
	}
	if bundleFound {
		stateNode = bundle.NodeID
	}
	state, stateFound, err := loadOfflinePanicState(resolvePanicStatePath(common.stateFile, isolated, bundlePath, dataDir, stateNode), stateNode)
	if err != nil {
		return err
	}
	if !stateFound {
		state = defaultOfflineState(stateNode)
	}
	return writePanicCLIJSON(stdout, map[string]any{
		"ok": true, "mode": panicCLIMode, "node_id": state.NodeID, "current_level": state.CurrentLevel,
		"lockdown_active": state.LockdownActive, "protected_ports": nonNilInts(state.ProtectedPorts),
		"shield_ports": nonNilInts(state.ShieldPorts), "bundle_present": bundleFound,
		"bundle_expires_at": bundle.ExpiresAt, "action_chain_valid": true,
		"action_count": state.ActionCount, "final_chain_hash": state.FinalChainHash,
	})
}

func runPanicTransitionCmd(args []string, stdin io.Reader, stdout, stderr io.Writer, action string) error {
	fs := flag.NewFlagSet("synapse panic "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := registerPanicCommonFlags(fs, true)
	targetFlag := ""
	if action == "lockdown" {
		fs.StringVar(&targetFlag, "target", "", "Target level: DEFCON_1, DEFCON_2, or DEFCON_3")
	}
	reasonFlag := fs.String("reason", "", "Reason recorded in offline action log")
	totpStdin := fs.Bool("totp-stdin", false, "Read TOTP code from stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	isolated, nodeID, err := common.validateMode(fs)
	if err != nil {
		return err
	}
	targetLevel := panicmod.LevelDEFCON5
	if action == "lockdown" {
		targetLevel = strings.TrimSpace(targetFlag)
		if targetLevel != panicmod.LevelDEFCON1 && targetLevel != panicmod.LevelDEFCON2 && targetLevel != panicmod.LevelDEFCON3 {
			return errors.New("lockdown --target must be DEFCON_1, DEFCON_2, or DEFCON_3")
		}
	}
	reason := strings.TrimSpace(*reasonFlag)
	if reason == "" || !utf8.ValidString(reason) || strings.ContainsFunc(reason, unicode.IsControl) {
		return errors.New("--reason is required and must not contain control characters")
	}
	actor, err := resolvePanicCLIActor()
	if err != nil {
		return err
	}
	totpCode, err := readPanicTOTPCode(*totpStdin, stdin)
	if err != nil {
		return err
	}
	codeBuf := []byte(totpCode)
	defer clear(codeBuf)
	bundlePath, dataDir, _, err := resolvePanicBundleAndDir(isolated, nodeID, common)
	if err != nil {
		return err
	}
	bundle, _, err := readSealedBundleFile(bundlePath, nodeID, true)
	if err != nil {
		return err
	}
	rawKey, err := resolveBreakGlassKey(isolated, dataDir, bundle.NodeID, common.keyFile)
	if err != nil {
		return err
	}
	defer clear(rawKey)
	nowUTC := time.Now().UTC()
	payload, err := panicmod.OpenBreakGlassBundle(bundle, base64.StdEncoding.EncodeToString(rawKey), bundle.CiphertextSHA256, nowUTC)
	if err != nil {
		return fmt.Errorf("open break-glass bundle: %w", err)
	}
	statePath := resolvePanicStatePath(common.stateFile, isolated, bundlePath, dataDir, bundle.NodeID)
	state, stateFound, err := loadOfflinePanicState(statePath, bundle.NodeID)
	if err != nil {
		return err
	}
	if !stateFound {
		state = defaultOfflineState(bundle.NodeID)
	}
	evalResp := panicmod.EvaluateTransition(panicmod.EvaluateTransitionRequest{
		NodeID: payload.NodeID, CurrentLevel: state.CurrentLevel, TargetLevel: targetLevel, Reason: reason,
		Actor: actor, Source: panicCLISource, Now: nowUTC.Format(time.RFC3339Nano),
		SecretBase32: payload.TOTPSecretBase32, TOTPCode: string(codeBuf),
		LastAcceptedStep: max(payload.LastAcceptedStep, state.LastAcceptedStep),
		SSHPort:          payload.SSHPort, WireGuardPort: payload.WireGuardPort,
		CoreTunnelPort: payload.CoreTunnelPort, CandidateAppPorts: payload.CandidateAppPorts,
	})
	if !evalResp.Allowed {
		return fmt.Errorf("panic %s denied: %s", action, evalResp.ErrorClass)
	}
	nextActions := panicmod.AppendOfflineAction(state.Actions, panicmod.OfflineActionEntry{
		Timestamp: evalResp.EvaluatedAt, NodeID: payload.NodeID, Actor: actor, Source: panicCLISource,
		Action: action, TargetLevel: evalResp.TargetLevel, Allowed: true,
	})
	finalHash, chainOK := panicmod.VerifyOfflineActionChain(nextActions)
	if !chainOK {
		return errors.New("offline action chain verification failed")
	}
	nextState := offlinePanicState{
		Format: offlinePanicStateFormat, NodeID: payload.NodeID, CurrentLevel: evalResp.TargetLevel,
		LockdownActive: evalResp.LockdownActive, FirewallProfile: evalResp.RecommendedFirewallProfile,
		ProtectedPorts: nonNilInts(evalResp.ProtectedPorts), ShieldPorts: nonNilInts(evalResp.ShieldPorts),
		SSHPort: payload.SSHPort, WireGuardPort: payload.WireGuardPort, CoreTunnelPort: payload.CoreTunnelPort,
		LastAcceptedStep: evalResp.MatchedStep, Reason: reason, UpdatedBy: actor, UpdatedAt: evalResp.EvaluatedAt,
		ActionCount: len(nextActions), FinalChainHash: finalHash, Actions: nextActions,
	}
	nextState.StateSHA256 = computeOfflineStateHash(nextState)
	if err := writeOfflinePanicStateAtomic(statePath, nextState); err != nil {
		return err
	}
	return writePanicCLIJSON(stdout, map[string]any{
		"ok": true, "mode": panicCLIMode, "node_id": nextState.NodeID,
		"previous_level": evalResp.PreviousLevel, "current_level": nextState.CurrentLevel,
		"target_level": evalResp.TargetLevel, "lockdown_active": nextState.LockdownActive,
		"recommended_firewall_profile": nextState.FirewallProfile,
		"protected_ports":              nextState.ProtectedPorts, "shield_ports": nextState.ShieldPorts,
		"loopback_preserved": evalResp.LoopbackPreserved, "action_chain_valid": true,
		"action_count": nextState.ActionCount, "final_chain_hash": nextState.FinalChainHash,
		"evaluated_at": evalResp.EvaluatedAt,
	})
}

func runPanicDrillCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse panic drill", flag.ContinueOnError)
	fs.SetOutput(stderr)
	common := registerPanicCommonFlags(fs, true)
	if err := fs.Parse(args); err != nil {
		return err
	}
	isolated, nodeID, err := common.validateMode(fs)
	if err != nil {
		return err
	}
	actor, err := resolvePanicCLIActor()
	if err != nil {
		return err
	}
	bundlePath, dataDir, _, err := resolvePanicBundleAndDir(isolated, nodeID, common)
	if err != nil {
		return err
	}
	bundle, _, err := readSealedBundleFile(bundlePath, nodeID, true)
	if err != nil {
		return err
	}
	rawKey, err := resolveBreakGlassKey(isolated, dataDir, bundle.NodeID, common.keyFile)
	if err != nil {
		return err
	}
	defer clear(rawKey)
	drillResp := panicmod.VerifyBreakGlassDrill(panicmod.VerifyBreakGlassDrillRequest{
		Bundle: bundle, KeyBase64: base64.StdEncoding.EncodeToString(rawKey),
		ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
		DrillNow:                 time.Now().UTC().Format(time.RFC3339Nano), Actor: actor,
	})
	_, _, stateErr := loadOfflinePanicState(resolvePanicStatePath(common.stateFile, isolated, bundlePath, dataDir, bundle.NodeID), bundle.NodeID)
	actionChainOK := drillResp.ActionChainValid && stateErr == nil
	verified := drillResp.Verified && actionChainOK
	errClass := drillResp.ErrorClass
	if errClass == "" && stateErr != nil {
		errClass = panicmod.DrillErrChainInvalid
	}
	_ = writePanicCLIJSON(stdout, map[string]any{
		"ok": verified, "mode": panicCLIMode, "verified": verified, "node_id": drillResp.NodeID,
		"evaluated_at": drillResp.EvaluatedAt, "decrypt_ok": drillResp.DecryptOK, "ai_blocked": drillResp.AIBlocked,
		"lockdown_verified": drillResp.LockdownVerified, "protected_ports_preserved": drillResp.ProtectedPortsPreserved,
		"replay_blocked": drillResp.ReplayBlocked, "release_verified": drillResp.ReleaseVerified,
		"action_chain_valid": actionChainOK, "protected_ports": nonNilInts(drillResp.ProtectedPorts),
		"action_count": drillResp.ActionCount, "final_chain_hash": drillResp.FinalChainHash, "error_class": errClass,
	})
	if !verified {
		return fmt.Errorf("offline break-glass drill failed: %s", errClass)
	}
	return nil
}

func resolvePanicBundleAndDir(isolated bool, nodeID string, common *panicCommonFlags) (string, string, string, error) {
	if isolated {
		return filepath.Clean(strings.TrimSpace(common.bundle)), "", nodeID, nil
	}
	dir := strings.TrimSpace(common.dataDir)
	if dir == "" {
		var err error
		if dir, err = store.ResolveDataDir(); err != nil {
			return "", "", "", err
		}
	}
	dir = filepath.Clean(dir)
	if info, lErr := os.Lstat(dir); lErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return "", "", "", panicsvc.ErrPathViolation
	} else if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
		return "", "", "", lErr
	}
	if nodeID == "" {
		nodeID = panicsvc.DefaultNodeID
	}
	return filepath.Join(dir, "panic", nodeID+".breakglass.json"), dir, nodeID, nil
}

func resolvePanicStatePath(flagVal string, isolated bool, bundlePath, dataDir, nodeID string) string {
	if trimmed := strings.TrimSpace(flagVal); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	if nodeID == "" {
		nodeID = panicsvc.DefaultNodeID
	}
	if isolated {
		return filepath.Join(filepath.Dir(bundlePath), nodeID+".offline-state.json")
	}
	return filepath.Join(dataDir, "panic", nodeID+".offline-state.json")
}

func resolvePanicCLIActor() (string, error) {
	raw := strings.TrimSpace(os.Getenv(PanicActorEnvVar))
	if raw == "" {
		return "cli:breakglass", nil
	}
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) || len(raw) > 128 {
		return "", errors.New("invalid SYNAPSE_PANIC_ACTOR")
	}
	if panicsvc.IsAIOrMCPActor(raw, panicCLISource) {
		return "", panicsvc.ErrAIActorForbidden
	}
	return raw, nil
}

func readPanicTOTPCode(fromStdin bool, stdin io.Reader) (string, error) {
	if !fromStdin {
		code := strings.TrimSpace(os.Getenv(PanicTOTPCodeEnvVar))
		if code == "" {
			return "", errors.New("missing TOTP code (set SYNAPSE_PANIC_TOTP_CODE or pass --totp-stdin)")
		}
		return code, nil
	}
	if stdin == nil {
		return "", errors.New("stdin unavailable for --totp-stdin")
	}
	buf, err := io.ReadAll(io.LimitReader(stdin, maxPanicTOTPStdinBytes+1))
	if err != nil {
		return "", err
	}
	defer clear(buf)
	if len(buf) > maxPanicTOTPStdinBytes {
		return "", errors.New("TOTP stdin input exceeds limit")
	}
	code := strings.TrimSpace(string(buf))
	if code == "" {
		return "", panicsvc.ErrTOTPRequired
	}
	return code, nil
}

func resolveBreakGlassKey(isolated bool, dataDir, nodeID, keyFile string) ([]byte, error) {
	if trimmed := strings.TrimSpace(keyFile); trimmed != "" {
		raw, err := readRegularFileNoSymlink(trimmed, maxPanicKeyFileBytes, runtime.GOOS != "windows")
		if err != nil {
			return nil, err
		}
		defer clear(raw)
		if len(raw) == panicsvc.AES256KeyBytes {
			out := make([]byte, panicsvc.AES256KeyBytes)
			copy(out, raw)
			return out, nil
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(decoded) != panicsvc.AES256KeyBytes {
			clear(decoded)
			return nil, errors.New("key-file must contain 32 raw bytes or Base64-encoded 32 bytes")
		}
		return decoded, nil
	}
	if rawB64 := strings.TrimSpace(os.Getenv(PanicBreakGlassKeyB64EnvVar)); rawB64 != "" {
		key, err := base64.StdEncoding.Strict().DecodeString(rawB64)
		if err != nil || len(key) != panicsvc.AES256KeyBytes {
			clear(key)
			return nil, errors.New("invalid SYNAPSE_PANIC_BREAKGLASS_KEY_B64")
		}
		return key, nil
	}
	if isolated {
		return nil, errors.New("isolated --bundle mode requires --key-file or SYNAPSE_PANIC_BREAKGLASS_KEY_B64")
	}
	masterSecret := strings.TrimSpace(os.Getenv(vault.MasterKeyEnvVar))
	if masterSecret == "" {
		rawMaster, err := readRegularFileNoSymlink(filepath.Join(dataDir, vault.MasterKeyFilename), maxPanicKeyFileBytes, false)
		if err != nil {
			return nil, errors.New("local Vault master key unavailable")
		}
		defer clear(rawMaster)
		masterSecret = strings.TrimSpace(string(rawMaster))
	}
	v, err := vault.New(masterSecret, nil)
	if err != nil {
		return nil, errors.New("invalid local Vault master key")
	}
	key, err := v.DeriveSubkey(panicsvc.PurposeBreakGlassKeyPrefix + nodeID)
	if err != nil || len(key) != panicsvc.AES256KeyBytes {
		clear(key)
		return nil, errors.New("failed to derive break-glass key")
	}
	return key, nil
}
