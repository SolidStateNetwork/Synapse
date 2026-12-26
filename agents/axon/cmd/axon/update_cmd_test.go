package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

type identitySnapshot struct {
	hashes map[string]string
	modes  map[string]os.FileMode
}

func seedMTLSConfigDir(t *testing.T, dir string) identitySnapshot {
	t.Helper()
	files := map[string]string{
		"ca.crt":      "synthetic-ca-cert-pem",
		"client.crt":  "synthetic-client-cert-pem",
		"client.key":  "synthetic-client-key-pem",
		"node.crt":    "synthetic-node-cert-pem",
		"node.key":    "synthetic-node-key-pem",
		"config.json": `{"node_id":"node-test-1","core_http":"https://198.51.100.1","core_gateway":"198.51.100.1:8443"}`,
	}
	snap := identitySnapshot{hashes: map[string]string{}, modes: map[string]os.FileMode{}}
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
		sum := sha256.Sum256([]byte(content))
		snap.hashes[name] = hex.EncodeToString(sum[:])
		snap.modes[name] = 0o600
	}
	return snap
}

func assertMTLSIdentityPreserved(t *testing.T, dir string, snap identitySnapshot) {
	t.Helper()
	for name, wantHash := range snap.hashes {
		p := filepath.Join(dir, name)
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Mode().Perm() != snap.modes[name] {
			t.Fatalf("%s perm=%#o want %#o", name, info.Mode().Perm(), snap.modes[name])
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != wantHash {
			t.Fatalf("%s mutated: got %s want %s", name, got, wantHash)
		}
	}
}

func writeFakeAxonScript(t *testing.T, dir, name, ver string) ([]byte, string) {
	t.Helper()
	content := []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo \"axon %s (test)\"; exit 0; fi\nexit 0\n", ver))
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, content, 0o755); err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	sum := sha256.Sum256(content)
	return content, hex.EncodeToString(sum[:])
}

func decodeJSONMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return m
}

func TestUpdateStatusReadOnlyAndDispatch(t *testing.T) {
	rootDir := filepath.Join(t.TempDir(), "absent-updater-root")
	var outBuf, errBuf bytes.Buffer
	code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", rootDir}, &outBuf, &errBuf, updateHooks{})
	if code != 0 {
		t.Fatalf("status exit=%d stderr=%s", code, errBuf.String())
	}
	if _, err := os.Stat(rootDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status created rootDir: err=%v", err)
	}
	res := decodeJSONMap(t, outBuf.String())
	if res["ok"] != true || res["initialized"] != false {
		t.Fatalf("unexpected uninitialized status: %v", res)
	}

	// Verify dispatchCLI routes "update" cleanly
	if code := dispatchCLI([]string{"axon", "update", "status", "--root-dir", rootDir}); code != 0 {
		t.Fatalf("dispatchCLI update status exit=%d", code)
	}

	// Unknown subcommand & positional args rejected
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"bogus"}, &outBuf, &errBuf, updateHooks{}); code != 1 {
		t.Fatalf("bogus subcmd exit=%d want 1", code)
	}
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"status", "extra"}, &outBuf, &errBuf, updateHooks{}); code != 1 {
		t.Fatalf("extra arg exit=%d want 1", code)
	}
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{}, &outBuf, &errBuf, updateHooks{}); code != 1 {
		t.Fatalf("missing subcmd exit=%d want 1", code)
	}
}

func TestUpdateTwoStepStageApplyConfirmAndMTLSPreservation(t *testing.T) {
	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "updater")
	cfgDir := filepath.Join(tmp, "etc-axon")
	_ = os.MkdirAll(cfgDir, 0o700)
	snap := seedMTLSConfigDir(t, cfgDir)

	v1Bytes, _ := writeFakeAxonScript(t, tmp, "axon-v1", "v2.5.1")
	v1Path := filepath.Join(tmp, "axon-v1")
	v2Bytes, v2SHA := writeFakeAxonScript(t, tmp, "axon-v2", "v3.0.0")
	_ = v1Bytes

	pair := newTestMinisignPair(t)
	sigTxt := pair.sign(t, "ED", v2Bytes, "version:v3.0.0")
	sigFile := filepath.Join(tmp, "axon-v2.minisig")
	if err := os.WriteFile(sigFile, []byte(sigTxt), 0o600); err != nil {
		t.Fatalf("write sig: %v", err)
	}
	pubFile := filepath.Join(tmp, "release.pub")
	if err := os.WriteFile(pubFile, []byte(pair.pubTxt), 0o600); err != nil {
		t.Fatalf("write pub: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(v2Bytes)
	}))
	defer srv.Close()

	restarted := 0
	hooks := updateHooks{
		Validator: updater.BinaryValidatorFunc(func(_ context.Context, _, expected string) error {
			if expected != "v3.0.0" {
				return fmt.Errorf("unexpected version %q", expected)
			}
			return nil
		}),
		Restart: updater.RestartTriggerFunc(func(_ context.Context, slot, ver string) error {
			restarted++
			return nil
		}),
		Probe: updater.TunnelProbeFunc(func(_ context.Context) error { return nil }),
	}

	// 1. Stage
	var outBuf, errBuf bytes.Buffer
	code := runUpdateWithIO(context.Background(), []string{
		"stage",
		"--root-dir", rootDir,
		"--config-dir", cfgDir,
		"--bootstrap-from", v1Path,
		"--bootstrap-version", "v2.5.1",
		"--url", srv.URL + "/axon",
		"--sha256", v2SHA,
		"--target-version", "v3.0.0",
		"--sig-file", sigFile,
		"--pubkey-file", pubFile,
		"--allow-loopback-http",
	}, &outBuf, &errBuf, hooks)
	if code != 0 {
		t.Fatalf("stage exit=%d stderr=%s", code, errBuf.String())
	}
	stageRes := decodeJSONMap(t, outBuf.String())
	if stageRes["staged"] != true || stageRes["target_slot"] != updater.SlotB {
		t.Fatalf("unexpected stage result: %v", stageRes)
	}
	cpID, _ := stageRes["checkpoint_id"].(string)
	if !strings.HasPrefix(cpID, "chk-axon-") {
		t.Fatalf("bad checkpoint_id %q", cpID)
	}
	cpInfo, err := os.Stat(filepath.Join(rootDir, "checkpoints", cpID+".json"))
	if err != nil || cpInfo.Mode().Perm() != 0o600 {
		t.Fatalf("checkpoint perm/err: info=%v err=%v", cpInfo, err)
	}
	planInfo, err := os.Stat(filepath.Join(rootDir, stagedPlanFileName))
	if err != nil || planInfo.Mode().Perm() != 0o600 {
		t.Fatalf("staged-plan perm/err: info=%v err=%v", planInfo, err)
	}
	curSlot, _, err := updater.ReadCurrentPointer(rootDir)
	if err != nil || curSlot != updater.SlotA {
		t.Fatalf("stage must not switch current slot: slot=%s err=%v", curSlot, err)
	}
	assertMTLSIdentityPreserved(t, cfgDir, snap)

	// 2. Apply promoted staged plan
	outBuf.Reset()
	errBuf.Reset()
	code = runUpdateWithIO(context.Background(), []string{
		"apply",
		"--root-dir", rootDir,
		"--config-dir", cfgDir,
		"--pubkey-file", pubFile,
		"--sig-file", sigFile,
	}, &outBuf, &errBuf, hooks)
	if code != 0 {
		t.Fatalf("apply exit=%d stderr=%s", code, errBuf.String())
	}
	applyRes := decodeJSONMap(t, outBuf.String())
	if applyRes["active_slot"] != updater.SlotB || applyRes["pending_confirmation"] != true || restarted != 1 {
		t.Fatalf("unexpected apply result=%v restarted=%d", applyRes, restarted)
	}
	if _, err := os.Stat(filepath.Join(rootDir, stagedPlanFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged-plan.json should be removed after apply: err=%v", err)
	}
	assertMTLSIdentityPreserved(t, cfgDir, snap)

	// 3. Status while pending confirmation
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", rootDir}, &outBuf, &errBuf, hooks); code != 0 {
		t.Fatalf("status pending exit=%d stderr=%s", code, errBuf.String())
	}
	if decodeJSONMap(t, outBuf.String())["pending_confirmation"] != true {
		t.Fatalf("expected pending_confirmation=true: %s", outBuf.String())
	}

	// 4. Confirm
	outBuf.Reset()
	errBuf.Reset()
	code = runUpdateWithIO(context.Background(), []string{
		"confirm",
		"--root-dir", rootDir,
		"--config-dir", cfgDir,
		"--timeout", "5s",
	}, &outBuf, &errBuf, hooks)
	if code != 0 {
		t.Fatalf("confirm exit=%d stderr=%s", code, errBuf.String())
	}
	confirmRes := decodeJSONMap(t, outBuf.String())
	if confirmRes["confirmed"] != true || confirmRes["can_proceed_fleet_rollout"] != true {
		t.Fatalf("unexpected confirm result: %v", confirmRes)
	}
	assertMTLSIdentityPreserved(t, cfgDir, snap)

	// 5. Idempotent no-op stage on matching active SHA-256
	outBuf.Reset()
	errBuf.Reset()
	code = runUpdateWithIO(context.Background(), []string{
		"stage",
		"--root-dir", rootDir,
		"--url", srv.URL + "/axon",
		"--sha256", v2SHA,
		"--target-version", "v3.0.0",
		"--sig-file", sigFile,
		"--pubkey-file", pubFile,
		"--allow-loopback-http",
	}, &outBuf, &errBuf, hooks)
	if code != 0 || decodeJSONMap(t, outBuf.String())["no_op"] != true {
		t.Fatalf("expected no_op=true: code=%d out=%s err=%s", code, outBuf.String(), errBuf.String())
	}
}

func TestUpdateDirectApplyAutoRollbackManualRollbackAndCorruptState(t *testing.T) {
	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "updater")
	cfgDir := filepath.Join(tmp, "etc-axon")
	_ = os.MkdirAll(cfgDir, 0o700)
	snap := seedMTLSConfigDir(t, cfgDir)

	_, _ = writeFakeAxonScript(t, tmp, "axon-v1", "v2.5.1")
	v1Path := filepath.Join(tmp, "axon-v1")
	v2Bytes, v2SHA := writeFakeAxonScript(t, tmp, "axon-v2", "v3.0.0")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(v2Bytes)
	}))
	defer srv.Close()

	// Failed BinaryValidator leaves slot-a active
	var outBuf, errBuf bytes.Buffer
	badValHooks := updateHooks{
		Validator: updater.BinaryValidatorFunc(func(_ context.Context, _, _ string) error {
			return errors.New("self-test boom")
		}),
	}
	code := runUpdateWithIO(context.Background(), []string{
		"apply",
		"--root-dir", rootDir,
		"--bootstrap-from", v1Path,
		"--bootstrap-version", "v2.5.1",
		"--url", srv.URL + "/axon",
		"--sha256", v2SHA,
		"--target-version", "v3.0.0",
		"--allow-loopback-http",
	}, &outBuf, &errBuf, badValHooks)
	if code != 1 {
		t.Fatalf("failed validator apply exit=%d want 1", code)
	}
	if slot, _, _ := updater.ReadCurrentPointer(rootDir); slot != updater.SlotA {
		t.Fatalf("expected slot-a preserved after validator failure, got %s", slot)
	}

	// Failed RestartTrigger triggers immediate rollback to slot-a
	outBuf.Reset()
	errBuf.Reset()
	badRestartHooks := updateHooks{
		Validator: updater.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return nil }),
		Restart:   updater.RestartTriggerFunc(func(_ context.Context, _, _ string) error { return errors.New("systemd failed") }),
	}
	code = runUpdateWithIO(context.Background(), []string{
		"apply",
		"--root-dir", rootDir,
		"--url", srv.URL + "/axon",
		"--sha256", v2SHA,
		"--target-version", "v3.0.0",
		"--allow-loopback-http",
	}, &outBuf, &errBuf, badRestartHooks)
	if code != 1 {
		t.Fatalf("failed restart apply exit=%d want 1", code)
	}
	if slot, _, _ := updater.ReadCurrentPointer(rootDir); slot != updater.SlotA {
		t.Fatalf("expected slot-a restored after restart failure, got %s", slot)
	}

	// Direct apply succeeds, then confirm with ErrProbeFatal auto-rolls back and exits 1
	okHooks := updateHooks{
		Validator: updater.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return nil }),
		Restart:   updater.RestartTriggerFunc(func(_ context.Context, _, _ string) error { return nil }),
		Probe:     updater.TunnelProbeFunc(func(_ context.Context) error { return fmt.Errorf("%w: tls dead", updater.ErrProbeFatal) }),
	}
	outBuf.Reset()
	errBuf.Reset()
	code = runUpdateWithIO(context.Background(), []string{
		"apply",
		"--root-dir", rootDir,
		"--config-dir", cfgDir,
		"--url", srv.URL + "/axon",
		"--sha256", v2SHA,
		"--target-version", "v3.0.0",
		"--allow-loopback-http",
	}, &outBuf, &errBuf, okHooks)
	if code != 0 {
		t.Fatalf("direct apply exit=%d stderr=%s", code, errBuf.String())
	}

	outBuf.Reset()
	errBuf.Reset()
	code = runUpdateWithIO(context.Background(), []string{
		"confirm",
		"--root-dir", rootDir,
		"--config-dir", cfgDir,
		"--timeout", "2s",
	}, &outBuf, &errBuf, okHooks)
	if code != 1 {
		t.Fatalf("confirm auto-rollback exit=%d want 1", code)
	}
	rbRes := decodeJSONMap(t, errBuf.String())
	if rbRes["rolled_back"] != true || rbRes["active_slot"] != updater.SlotA || rbRes["can_proceed_fleet_rollout"] != false {
		t.Fatalf("unexpected rollback envelope: %s", errBuf.String())
	}
	assertMTLSIdentityPreserved(t, cfgDir, snap)

	// Apply again, then manual rollback
	outBuf.Reset()
	errBuf.Reset()
	code = runUpdateWithIO(context.Background(), []string{
		"apply",
		"--root-dir", rootDir,
		"--url", srv.URL + "/axon",
		"--sha256", v2SHA,
		"--target-version", "v3.0.0",
		"--allow-loopback-http",
	}, &outBuf, &errBuf, okHooks)
	if code != 0 {
		t.Fatalf("re-apply exit=%d stderr=%s", code, errBuf.String())
	}
	outBuf.Reset()
	errBuf.Reset()
	code = runUpdateWithIO(context.Background(), []string{
		"rollback",
		"--root-dir", rootDir,
		"--config-dir", cfgDir,
		"--reason", "operator test",
	}, &outBuf, &errBuf, okHooks)
	if code != 0 {
		t.Fatalf("manual rollback exit=%d stderr=%s", code, errBuf.String())
	}
	manRes := decodeJSONMap(t, outBuf.String())
	if manRes["restored_slot"] != updater.SlotA || manRes["reason"] != "operator test" {
		t.Fatalf("unexpected manual rollback result: %v", manRes)
	}
	assertMTLSIdentityPreserved(t, cfgDir, snap)

	// Corrupt active slot digest causes status exit 1
	slotABin, _ := updater.SlotBinaryPath(rootDir, updater.SlotA)
	_ = os.WriteFile(slotABin, []byte("corrupted"), 0o755)
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("corrupt status exit=%d want 1", code)
	}
}

func TestDiagnosticsTunnelProbeFailureModes(t *testing.T) {
	probe := diagnosticsTunnelProbe(filepath.Join(t.TempDir(), "missing-config"))
	err := probe.Probe(context.Background())
	if !errors.Is(err, updater.ErrProbeFatal) {
		t.Fatalf("missing config probe err=%v want ErrProbeFatal", err)
	}
}
