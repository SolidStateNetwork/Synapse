package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	panicmod "github.com/SolidStateNetwork/Synapse/modules/panic"
)

func readRegularFileNoSymlink(path string, maxBytes int64, requirePrivatePerm bool) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, panicsvc.ErrPathViolation
	}
	if requirePrivatePerm && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("key file permissions must be 0600 or stricter")
	}
	if info.Size() > maxBytes {
		return nil, panicsvc.ErrBundleTooLarge
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxBytes {
		return nil, panicsvc.ErrPathViolation
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		clear(raw)
		return nil, panicsvc.ErrBundleTooLarge
	}
	return raw, nil
}

func readSealedBundleFile(path, expectedNode string, required bool) (panicmod.SealedBreakGlassBundle, bool, error) {
	raw, err := readRegularFileNoSymlink(path, panicsvc.MaxBreakGlassBundleBytes, false)
	if errors.Is(err, os.ErrNotExist) && !required {
		return panicmod.SealedBreakGlassBundle{}, false, nil
	}
	if err != nil {
		return panicmod.SealedBreakGlassBundle{}, false, err
	}
	var bundle panicmod.SealedBreakGlassBundle
	if err := decodeStrictPanicCLIJSON(raw, &bundle); err != nil {
		return panicmod.SealedBreakGlassBundle{}, true, errors.New("invalid break-glass bundle JSON")
	}
	if bundle.Format != panicmod.BreakGlassBundleFormat {
		return panicmod.SealedBreakGlassBundle{}, true, errors.New("unsupported break-glass bundle format")
	}
	if expectedNode != "" && bundle.NodeID != expectedNode {
		return panicmod.SealedBreakGlassBundle{}, true, errors.New("bundle node_id does not match --node")
	}
	return bundle, true, nil
}

func loadOfflinePanicState(path, expectedNode string) (offlinePanicState, bool, error) {
	raw, err := readRegularFileNoSymlink(path, panicsvc.MaxBreakGlassBundleBytes, false)
	if errors.Is(err, os.ErrNotExist) {
		return offlinePanicState{}, false, nil
	}
	if err != nil {
		return offlinePanicState{}, false, err
	}
	var st offlinePanicState
	if err := decodeStrictPanicCLIJSON(raw, &st); err != nil {
		return offlinePanicState{}, true, errors.New("corrupt offline panic state JSON")
	}
	if st.Format != offlinePanicStateFormat || len(st.Actions) == 0 || st.ActionCount != len(st.Actions) {
		return offlinePanicState{}, true, errors.New("invalid offline panic state metadata")
	}
	if expectedNode != "" && st.NodeID != expectedNode {
		return offlinePanicState{}, true, errors.New("offline panic state node_id mismatch")
	}
	chainHash, ok := panicmod.VerifyOfflineActionChain(st.Actions)
	if !ok || subtle.ConstantTimeCompare([]byte(st.FinalChainHash), []byte(chainHash)) != 1 {
		return offlinePanicState{}, true, errors.New("offline panic action chain integrity check failed")
	}
	if subtle.ConstantTimeCompare([]byte(st.StateSHA256), []byte(computeOfflineStateHash(st))) != 1 {
		return offlinePanicState{}, true, errors.New("offline panic state digest integrity check failed")
	}
	return st, true, nil
}

func writeOfflinePanicStateAtomic(path string, st offlinePanicState) error {
	dir := filepath.Dir(path)
	if info, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return mkErr
		}
		_ = os.Chmod(dir, 0o700)
	} else if err != nil {
		return err
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return panicsvc.ErrPathViolation
	}
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return panicsvc.ErrPathViolation
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".panic-offline-state-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := syncAndCloseTempFile(tmp, raw); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return os.Chmod(path, 0o600)
}

func syncAndCloseTempFile(tmp *os.File, raw []byte) error {
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	return tmp.Close()
}

func defaultOfflineState(nodeID string) offlinePanicState {
	if nodeID == "" {
		nodeID = panicsvc.DefaultNodeID
	}
	return offlinePanicState{
		Format:          offlinePanicStateFormat,
		NodeID:          nodeID,
		CurrentLevel:    panicmod.LevelDEFCON5,
		FirewallProfile: panicmod.FirewallProfileWebStandard,
		ProtectedPorts:  []int{panicmod.DefaultSSHPort, panicmod.DefaultCoreTunnelPort, panicmod.DefaultWireGuardPort},
		ShieldPorts:     []int{},
		SSHPort:         panicmod.DefaultSSHPort,
		WireGuardPort:   panicmod.DefaultWireGuardPort,
		CoreTunnelPort:  panicmod.DefaultCoreTunnelPort,
		Actions:         []panicmod.OfflineActionEntry{},
	}
}

func computeOfflineStateHash(st offlinePanicState) string {
	protJSON, _ := json.Marshal(nonNilInts(st.ProtectedPorts))
	shieldJSON, _ := json.Marshal(nonNilInts(st.ShieldPorts))
	canon := strings.Join([]string{
		st.Format, st.NodeID, st.CurrentLevel, strconv.FormatBool(st.LockdownActive), st.FirewallProfile,
		string(protJSON), string(shieldJSON), strconv.Itoa(st.SSHPort), strconv.Itoa(st.WireGuardPort),
		strconv.Itoa(st.CoreTunnelPort), strconv.FormatInt(st.LastAcceptedStep, 10), st.Reason,
		st.UpdatedBy, st.UpdatedAt, strconv.Itoa(st.ActionCount), st.FinalChainHash,
	}, "|")
	sum := sha256.Sum256([]byte(canon))
	return hex.EncodeToString(sum[:])
}

func decodeStrictPanicCLIJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON data")
	}
	return nil
}

func nonNilInts(in []int) []int {
	if in == nil {
		return []int{}
	}
	return in
}

func writePanicCLIJSON(stdout io.Writer, payload any) error {
	enc, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", string(enc))
	return err
}
