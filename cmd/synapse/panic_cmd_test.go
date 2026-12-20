package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 test code generator.
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	panicmod "github.com/SolidStateNetwork/Synapse/modules/panic"
)

func testGenTOTP(t *testing.T, secretBase32 string, step int64) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretBase32)
	if err != nil {
		t.Fatal(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, raw) //nolint:gosec // RFC 6238 HMAC-SHA1.
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f) << 24) | (uint32(sum[off+1]) << 16) | (uint32(sum[off+2]) << 8) | uint32(sum[off+3])
	return fmt.Sprintf("%06d", code%1_000_000)
}

func waitForTOTPBucket(t *testing.T) int64 {
	t.Helper()
	now := time.Now().UTC()
	if rem := panicmod.TOTPStepSeconds - (now.Unix() % panicmod.TOTPStepSeconds); rem < 5 {
		time.Sleep(time.Duration(rem+1) * time.Second)
		now = time.Now().UTC()
	}
	return now.Unix() / panicmod.TOTPStepSeconds
}

func newDistinctTOTPSecret(t *testing.T, baseStep int64) string {
	t.Helper()
	for i := 0; i < 10; i++ {
		seed := make([]byte, 20)
		if _, err := rand.Read(seed); err != nil {
			t.Fatal(err)
		}
		sec := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(seed)
		c0 := testGenTOTP(t, sec, baseStep-1)
		c1 := testGenTOTP(t, sec, baseStep)
		c2 := testGenTOTP(t, sec, baseStep+1)
		if c0 != c1 && c1 != c2 && c0 != c2 {
			return sec
		}
	}
	t.Fatal("failed to generate TOTP secret with distinct consecutive codes")
	return ""
}

func writeTestBreakGlassBundle(t *testing.T, bundlePath, nodeID, secretBase32 string, rawKey []byte, lastStep int64, issuedAt, expiresAt time.Time) panicmod.SealedBreakGlassBundle {
	t.Helper()
	bundle, err := panicmod.SealBreakGlassBundle(panicmod.SealBreakGlassBundleRequest{
		NodeID:           nodeID,
		KeyID:            "bgk-" + nodeID,
		IssuedAt:         issuedAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt:        expiresAt.UTC().Format(time.RFC3339Nano),
		KeyBase64:        base64.StdEncoding.EncodeToString(rawKey),
		TOTPSecretBase32: secretBase32,
		SSHPort:          22,
		WireGuardPort:    51820,
		CoreTunnelPort:   8443,
		LastAcceptedStep: lastStep,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(bundlePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundlePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestPanicCLIIsolatedBundleLifecycleAndTamperGuard(t *testing.T) {
	t.Setenv(PanicTOTPCodeEnvVar, "")
	t.Setenv(PanicBreakGlassKeyB64EnvVar, "")
	t.Setenv(PanicActorEnvVar, "")
	t.Setenv(vault.MasterKeyEnvVar, "")

	nodeDir := t.TempDir()
	nodeID := "edge-node-01"
	bundlePath := filepath.Join(nodeDir, nodeID+".breakglass.json")
	keyPath := filepath.Join(nodeDir, nodeID+".key")
	statePath := filepath.Join(nodeDir, nodeID+".offline-state.json")

	rawKey := make([]byte, panicsvc.AES256KeyBytes)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(rawKey)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	step := waitForTOTPBucket(t)
	secret := newDistinctTOTPSecret(t, step)
	now := time.Now().UTC()
	writeTestBreakGlassBundle(t, bundlePath, nodeID, secret, rawKey, step-1, now.Add(-time.Hour), now.Add(24*time.Hour))

	// 1. Initial status (no state file yet) via top-level run() dispatch.
	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"panic", "status", "--bundle", bundlePath, "--state-file", statePath}, &out, &errBuf); err != nil {
		t.Fatalf("status failed: %v (stderr=%s)", err, errBuf.String())
	}
	var stResp map[string]any
	if err := json.Unmarshal(out.Bytes(), &stResp); err != nil {
		t.Fatalf("status JSON invalid: %v (%s)", err, out.String())
	}
	if stResp["mode"] != "no-core-local" || stResp["current_level"] != panicmod.LevelDEFCON5 || stResp["bundle_present"] != true || stResp["action_chain_valid"] != true {
		t.Fatalf("unexpected initial status: %+v", stResp)
	}

	// 2. Lockdown via SYNAPSE_PANIC_TOTP_CODE env var at step B.
	codeLock := testGenTOTP(t, secret, step)
	t.Setenv(PanicTOTPCodeEnvVar, codeLock)
	out.Reset()
	errBuf.Reset()
	if err := runPanicSubcommand(context.Background(), []string{
		"lockdown", "--target", "DEFCON_1", "--reason", "core outage drill",
		"--bundle", bundlePath, "--key-file", keyPath, "--state-file", statePath,
	}, nil, &out, &errBuf); err != nil {
		t.Fatalf("lockdown failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"lockdown_active":true`) || !strings.Contains(out.String(), `"mode":"no-core-local"`) {
		t.Fatalf("unexpected lockdown output: %s", out.String())
	}
	var lockJSON struct {
		ProtectedPorts []int `json:"protected_ports"`
		ShieldPorts    []int `json:"shield_ports"`
	}
	_ = json.Unmarshal(out.Bytes(), &lockJSON)
	if !slices.Contains(lockJSON.ProtectedPorts, 22) || !slices.Contains(lockJSON.ProtectedPorts, 51820) ||
		slices.Contains(lockJSON.ShieldPorts, 22) || slices.Contains(lockJSON.ShieldPorts, 51820) {
		t.Fatalf("protected port invariant violated: %+v", lockJSON)
	}
	if info, err := os.Lstat(statePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 offline state file, info=%v err=%v", info, err)
	}

	// 3. Replay same T1 code -> non-zero error.
	out.Reset()
	errBuf.Reset()
	if err := runPanicSubcommand(context.Background(), []string{
		"release", "--reason", "replay attempt",
		"--bundle", bundlePath, "--key-file", keyPath, "--state-file", statePath,
	}, nil, &out, &errBuf); err == nil {
		t.Fatal("expected replay error when reusing step B code")
	}

	// 4. Release via --totp-stdin at step B+1 using SYNAPSE_PANIC_BREAKGLASS_KEY_B64 env var.
	t.Setenv(PanicTOTPCodeEnvVar, "")
	t.Setenv(PanicBreakGlassKeyB64EnvVar, base64.StdEncoding.EncodeToString(rawKey))
	codeRel := testGenTOTP(t, secret, step+1)
	out.Reset()
	errBuf.Reset()
	if err := runPanicSubcommand(context.Background(), []string{
		"release", "--reason", "drill recovery",
		"--bundle", bundlePath, "--state-file", statePath, "--totp-stdin",
	}, strings.NewReader(codeRel+"\n"), &out, &errBuf); err != nil {
		t.Fatalf("release via stdin failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"current_level":"DEFCON_5"`) || !strings.Contains(out.String(), `"lockdown_active":false`) || !strings.Contains(out.String(), `"action_chain_valid":true`) {
		t.Fatalf("unexpected release output: %s", out.String())
	}

	// 5. Offline drill with raw 32-byte key file.
	rawKeyPath := filepath.Join(nodeDir, "raw.key")
	if err := os.WriteFile(rawKeyPath, rawKey, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if err := runPanicSubcommand(context.Background(), []string{
		"drill", "--bundle", bundlePath, "--key-file", rawKeyPath, "--state-file", statePath,
	}, nil, &out, &errBuf); err != nil {
		t.Fatalf("drill failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"verified":true`) || !strings.Contains(out.String(), `"action_chain_valid":true`) {
		t.Fatalf("unexpected drill output: %s", out.String())
	}

	// Verify no secrets leaked into offline state file.
	stateBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, sec := range []string{secret, base64.StdEncoding.EncodeToString(rawKey), codeLock, codeRel} {
		if strings.Contains(string(stateBytes), sec) {
			t.Fatalf("offline-state.json leaked sensitive value %q", sec)
		}
	}

	// 6. Tamper 1 byte in offline-state.json -> status & drill fail closed.
	tampered := append([]byte(nil), stateBytes...)
	idx := bytes.Index(tampered, []byte("drill recovery"))
	if idx < 0 {
		t.Fatal("could not locate tamper byte in offline-state.json")
	}
	tampered[idx] = 'D'
	if err := os.WriteFile(statePath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if err := runPanicSubcommand(context.Background(), []string{"status", "--bundle", bundlePath, "--state-file", statePath}, nil, &out, &errBuf); err == nil {
		t.Fatal("expected status to fail closed after 1-byte tamper")
	}
	if err := runPanicSubcommand(context.Background(), []string{"drill", "--bundle", bundlePath, "--key-file", rawKeyPath, "--state-file", statePath}, nil, &out, &errBuf); err == nil {
		t.Fatal("expected drill to fail closed after 1-byte state tamper")
	}
}

func TestPanicCLIDataDirModeAndNegativeGuards(t *testing.T) {
	t.Setenv(PanicTOTPCodeEnvVar, "")
	t.Setenv(PanicBreakGlassKeyB64EnvVar, "")
	t.Setenv(PanicActorEnvVar, "")
	t.Setenv(vault.MasterKeyEnvVar, "")

	// Local --data-dir mode without synapse.db (must fail if .synapse-master.key is missing, never auto-creating it).
	emptyDir := t.TempDir()
	var out, errBuf bytes.Buffer
	if err := runPanicSubcommand(context.Background(), []string{"drill", "--node", "edge-a", "--data-dir", emptyDir}, nil, &out, &errBuf); err == nil {
		t.Fatal("expected failure when local data-dir lacks master key and bundle")
	}
	if _, err := os.Lstat(filepath.Join(emptyDir, vault.MasterKeyFilename)); !os.IsNotExist(err) {
		t.Fatal("panic CLI must never auto-create .synapse-master.key")
	}

	// Stage valid local --data-dir with master key + derived bundle (still zero synapse.db).
	dataDir := t.TempDir()
	masterSecret := "local-no-core-test-master-key-0123456789abcdef"
	if err := os.WriteFile(filepath.Join(dataDir, vault.MasterKeyFilename), []byte(masterSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(masterSecret, nil)
	if err != nil {
		t.Fatal(err)
	}
	nodeID := "edge-local"
	derivedKey, err := v.DeriveSubkey(panicsvc.PurposeBreakGlassKeyPrefix + nodeID)
	if err != nil {
		t.Fatal(err)
	}
	step := waitForTOTPBucket(t)
	secret := newDistinctTOTPSecret(t, step)
	now := time.Now().UTC()
	bundlePath := filepath.Join(dataDir, "panic", nodeID+".breakglass.json")
	writeTestBreakGlassBundle(t, bundlePath, nodeID, secret, derivedKey, step-1, now.Add(-time.Hour), now.Add(24*time.Hour))

	out.Reset()
	errBuf.Reset()
	if err := runPanicSubcommand(context.Background(), []string{"drill", "--node", nodeID, "--data-dir", dataDir}, nil, &out, &errBuf); err != nil {
		t.Fatalf("local data-dir drill failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"verified":true`) {
		t.Fatalf("expected verified:true, got %s", out.String())
	}

	// Also verify SYNAPSE_MASTER_KEY env path for data-dir mode.
	t.Setenv(vault.MasterKeyEnvVar, masterSecret)
	out.Reset()
	if err := runPanicSubcommand(context.Background(), []string{"status", "--node", nodeID, "--data-dir", dataDir}, nil, &out, &errBuf); err != nil {
		t.Fatalf("local data-dir status failed: %v", err)
	}
	if !strings.Contains(out.String(), `"bundle_present":true`) {
		t.Fatalf("expected bundle_present:true, got %s", out.String())
	}
	t.Setenv(vault.MasterKeyEnvVar, "")

	// Negative CLI cases.
	keyFile := filepath.Join(t.TempDir(), "k.key")
	_ = os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(derivedKey)), 0o600)
	insecureKey := filepath.Join(t.TempDir(), "insecure.key")
	_ = os.WriteFile(insecureKey, []byte(base64.StdEncoding.EncodeToString(derivedKey)), 0o644)
	symPath := filepath.Join(t.TempDir(), "sym.json")
	_ = os.Symlink(bundlePath, symPath)
	symKey := filepath.Join(t.TempDir(), "sym.key")
	_ = os.Symlink(keyFile, symKey)

	cases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{"missing subcommand", []string{}, nil},
		{"unknown subcommand", []string{"boom"}, nil},
		{"positional arg", []string{"status", "extra"}, nil},
		{"bundle and data-dir conflict", []string{"status", "--bundle", bundlePath, "--data-dir", dataDir}, nil},
		{"totp flag rejected", []string{"lockdown", "--target", "DEFCON_1", "--reason", "r", "--totp", "123456"}, nil},
		{"key flag rejected", []string{"drill", "--key", "secret"}, nil},
		{"bad lockdown target", []string{"lockdown", "--target", "DEFCON_5", "--reason", "r", "--bundle", bundlePath, "--key-file", keyFile}, nil},
		{"missing reason", []string{"lockdown", "--target", "DEFCON_1", "--bundle", bundlePath, "--key-file", keyFile}, nil},
		{"missing release reason", []string{"release", "--bundle", bundlePath, "--key-file", keyFile}, nil},
		{"node mismatch", []string{"status", "--node", "other-node", "--bundle", bundlePath}, nil},
		{"symlink bundle rejected", []string{"status", "--bundle", symPath}, nil},
		{"symlink key rejected", []string{"drill", "--bundle", bundlePath, "--key-file", symKey}, nil},
		{"ai actor rejected", []string{"lockdown", "--target", "DEFCON_1", "--reason", "r", "--bundle", bundlePath, "--key-file", keyFile}, map[string]string{PanicActorEnvVar: "ai:agent", PanicTOTPCodeEnvVar: "123456"}},
		{"missing totp rejected", []string{"lockdown", "--target", "DEFCON_1", "--reason", "r", "--bundle", bundlePath, "--key-file", keyFile}, nil},
		{"invalid key env rejected", []string{"drill", "--bundle", bundlePath}, map[string]string{PanicBreakGlassKeyB64EnvVar: "not-base64!"}},
		{"status bad flag", []string{"status", "--bogus"}, nil},
		{"drill bad flag", []string{"drill", "--bogus"}, nil},
		{"invalid node slug", []string{"status", "--node", "../bad"}, nil},
		{"transition missing bundle with totp", []string{"lockdown", "--target", "DEFCON_1", "--reason", "r", "--bundle", filepath.Join(t.TempDir(), "missing.json"), "--key-file", keyFile}, map[string]string{PanicTOTPCodeEnvVar: "123456"}},
		{"transition wrong key", []string{"lockdown", "--target", "DEFCON_1", "--reason", "r", "--bundle", bundlePath}, map[string]string{PanicTOTPCodeEnvVar: "123456", PanicBreakGlassKeyB64EnvVar: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(PanicTOTPCodeEnvVar, "")
			t.Setenv(PanicBreakGlassKeyB64EnvVar, "")
			t.Setenv(PanicActorEnvVar, "")
			for k, val := range tc.env {
				t.Setenv(k, val)
			}
			var o, e bytes.Buffer
			if err := runPanicSubcommand(context.Background(), tc.args, strings.NewReader(""), &o, &e); err == nil {
				t.Fatalf("case %q unexpectedly succeeded: %s", tc.name, o.String())
			}
		})
	}
	if runtime.GOOS != "windows" {
		var o, e bytes.Buffer
		if err := runPanicSubcommand(context.Background(), []string{"drill", "--bundle", bundlePath, "--key-file", insecureKey}, nil, &o, &e); err == nil {
			t.Fatal("expected insecure 0644 key-file to be rejected on non-Windows")
		}
	}

	// Expired bundle rejected by drill.
	expBundle := filepath.Join(t.TempDir(), "expired.breakglass.json")
	writeTestBreakGlassBundle(t, expBundle, nodeID, secret, derivedKey, 0, now.Add(-2*time.Hour), now.Add(-time.Hour))
	var o, e bytes.Buffer
	if err := runPanicSubcommand(context.Background(), []string{"drill", "--bundle", expBundle, "--key-file", keyFile}, nil, &o, &e); err == nil {
		t.Fatal("expected expired bundle drill to fail")
	}

	// Default state-file paths, SYNAPSE_DATA_DIR fallback, and strict file/state error branches.
	t.Setenv("SYNAPSE_DATA_DIR", dataDir)
	o.Reset()
	if err := runPanicSubcommand(context.Background(), []string{"status"}, nil, &o, &e); err != nil || !strings.Contains(o.String(), `"node_id":"global"`) {
		t.Fatalf("status with default SYNAPSE_DATA_DIR/node = %v %s", err, o.String())
	}
	if err := runPanicSubcommand(context.Background(), []string{"status", "--bundle", bundlePath}, nil, &o, &e); err != nil {
		t.Fatalf("isolated status with default state path failed: %v", err)
	}
	symDataDir := filepath.Join(t.TempDir(), "sym-data")
	_ = os.Symlink(dataDir, symDataDir)
	if err := runPanicSubcommand(context.Background(), []string{"status", "--data-dir", symDataDir}, nil, &o, &e); err == nil {
		t.Fatal("expected symlink --data-dir rejection")
	}
	if _, err := readPanicTOTPCode(true, nil); err == nil {
		t.Fatal("expected nil stdin error")
	}
	if _, err := readPanicTOTPCode(true, strings.NewReader("   ")); err == nil {
		t.Fatal("expected empty stdin error")
	}
	if _, err := readPanicTOTPCode(true, strings.NewReader(strings.Repeat("1", maxPanicTOTPStdinBytes+10))); err == nil {
		t.Fatal("expected oversized stdin error")
	}
	t.Setenv(PanicActorEnvVar, "bad\nactor")
	if _, err := resolvePanicCLIActor(); err == nil {
		t.Fatal("expected control-char actor error")
	}
	t.Setenv(PanicActorEnvVar, "ops:alice")
	if act, err := resolvePanicCLIActor(); err != nil || act != "ops:alice" {
		t.Fatalf("expected valid custom actor, got %q (%v)", act, err)
	}
	t.Setenv(PanicActorEnvVar, "")

	badKeyFile := filepath.Join(t.TempDir(), "bad.key")
	_ = os.WriteFile(badKeyFile, []byte("not-base64!"), 0o600)
	if _, err := resolveBreakGlassKey(true, "", nodeID, badKeyFile); err == nil {
		t.Fatal("expected bad key-file error")
	}
	if _, err := resolveBreakGlassKey(true, "", nodeID, ""); err == nil {
		t.Fatal("expected missing key source error in isolated mode")
	}
	shortDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(shortDir, vault.MasterKeyFilename), []byte("short"), 0o600)
	if _, err := resolveBreakGlassKey(false, shortDir, nodeID, ""); err == nil {
		t.Fatal("expected short master key error")
	}
	bigFile := filepath.Join(t.TempDir(), "big.json")
	_ = os.WriteFile(bigFile, bytes.Repeat([]byte("a"), maxPanicKeyFileBytes+10), 0o600)
	if _, err := readRegularFileNoSymlink(bigFile, maxPanicKeyFileBytes, false); err == nil {
		t.Fatal("expected oversized file rejection")
	}
	badJSON := filepath.Join(t.TempDir(), "bad.json")
	_ = os.WriteFile(badJSON, []byte(`{"format":"x"} trailing`), 0o600)
	if _, _, err := readSealedBundleFile(badJSON, "", true); err == nil {
		t.Fatal("expected trailing JSON bundle rejection")
	}
	wrongFmt := filepath.Join(t.TempDir(), "fmt.json")
	_ = os.WriteFile(wrongFmt, []byte(`{"format":"wrong","node_id":"a"}`), 0o600)
	if _, _, err := readSealedBundleFile(wrongFmt, "", true); err == nil {
		t.Fatal("expected wrong format bundle rejection")
	}
	badState := filepath.Join(t.TempDir(), "bad-state.json")
	_ = os.WriteFile(badState, []byte(`{"format":"wrong"}`), 0o600)
	if _, _, err := loadOfflinePanicState(badState, nodeID); err == nil {
		t.Fatal("expected invalid offline state metadata rejection")
	}
	_ = os.WriteFile(badState, []byte(`{bad`), 0o600)
	if _, _, err := loadOfflinePanicState(badState, nodeID); err == nil {
		t.Fatal("expected corrupt offline state JSON rejection")
	}
	// Missing parent dir created 0700 + node mismatch + symlink target rejected.
	newState := defaultOfflineState("")
	newState.Actions = panicmod.AppendOfflineAction(nil, panicmod.OfflineActionEntry{
		Timestamp: now.Format(time.RFC3339Nano), NodeID: newState.NodeID, Actor: "cli", Source: panicCLISource,
		Action: "lockdown", TargetLevel: panicmod.LevelDEFCON1, Allowed: true,
	})
	newState.ActionCount = len(newState.Actions)
	newState.FinalChainHash, _ = panicmod.VerifyOfflineActionChain(newState.Actions)
	newState.StateSHA256 = computeOfflineStateHash(newState)
	nestedPath := filepath.Join(t.TempDir(), "nested", "state.json")
	if err := writeOfflinePanicStateAtomic(nestedPath, newState); err != nil {
		t.Fatalf("writeOfflinePanicStateAtomic nested failed: %v", err)
	}
	if _, _, err := loadOfflinePanicState(nestedPath, "other-node"); err == nil {
		t.Fatal("expected node_id mismatch error")
	}
	newState.FinalChainHash = strings.Repeat("0", 64)
	_ = os.WriteFile(badState, func() []byte { b, _ := json.Marshal(newState); return b }(), 0o600)
	if _, _, err := loadOfflinePanicState(badState, newState.NodeID); err == nil {
		t.Fatal("expected broken action chain hash error")
	}
	if err := writeOfflinePanicStateAtomic(filepath.Join(symDataDir, "state.json"), newState); err == nil {
		t.Fatal("expected symlink parent dir rejection")
	}
	symState := filepath.Join(t.TempDir(), "sym-state.json")
	_ = os.Symlink(nestedPath, symState)
	if err := writeOfflinePanicStateAtomic(symState, newState); err == nil {
		t.Fatal("expected symlink target file rejection")
	}
	if len(nonNilInts(nil)) != 0 {
		t.Fatal("expected nonNilInts(nil) to return empty slice")
	}
	if err := runPanicSubcommand(context.Background(), []string{"drill", "--bundle", filepath.Join(t.TempDir(), "missing.json"), "--key-file", keyFile}, nil, &o, &e); err == nil {
		t.Fatal("expected missing bundle error on drill")
	}
	if err := runPanicSubcommand(context.Background(), []string{"lockdown", "--target", "DEFCON_1", "--reason", "r", "--bundle", filepath.Join(t.TempDir(), "missing.json"), "--key-file", keyFile}, nil, &o, &e); err == nil {
		t.Fatal("expected missing bundle error on lockdown")
	}
}
