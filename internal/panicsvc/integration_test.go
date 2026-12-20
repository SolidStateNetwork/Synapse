package panicsvc_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 integration test code generator.
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	panicmod "github.com/SolidStateNetwork/Synapse/modules/panic"
)

type httpModuleCaller struct {
	modName string
	baseURL string
	token   string
	client  *http.Client
}

func (h *httpModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: name, Status: "healthy", CircuitState: "closed"}, nil
}

func (h *httpModuleCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error {
	if name != h.modName {
		return fmt.Errorf("unexpected module %q", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(callCtx, method, h.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, h.token)
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type opsguardFirewallAdapter struct {
	og *opsguard.Service
}

func (a *opsguardFirewallAdapter) ApplyLockdown(ctx context.Context, actor, projectID, nodeID, profile string, _ []int, sshPort int) (string, error) {
	view, err := a.og.ApplyFirewallAction(ctx, actor, opsguard.FirewallActionInput{
		ProjectID: projectID,
		NodeID:    nodeID,
		Action:    "set_profile",
		Profile:   profile,
		SSHPort:   &sshPort,
	})
	if err != nil {
		return "", err
	}
	return view.CheckpointID, nil
}

func (a *opsguardFirewallAdapter) ReleaseLockdown(ctx context.Context, actor, _, _, checkpointID string, _ int) error {
	if checkpointID == "" {
		return nil
	}
	_, _, err := a.og.RollbackCheckpoint(ctx, actor, checkpointID)
	return err
}

func genTOTP(t *testing.T, secretBase32 string, at time.Time) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretBase32)
	if err != nil {
		t.Fatal(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.UTC().Unix()/panicmod.TOTPStepSeconds))
	mac := hmac.New(sha1.New, raw) //nolint:gosec // RFC 6238 HMAC-SHA1.
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f) << 24) | (uint32(sum[off+1]) << 16) | (uint32(sum[off+2]) << 8) | uint32(sum[off+3])
	return fmt.Sprintf("%06d", code%1_000_000)
}

func TestIntegrationRealPanicEngineVaultOpsguardAndZeroLeaks(t *testing.T) {
	ctx := context.Background()
	const (
		modToken  = "mod-panic-token-integration-12345"
		nodeID    = "edge-alpha"
		projectID = "core-prod"
	)

	var now atomic.Int64
	baseTime := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	now.Store(baseTime.Unix())
	clock := func() time.Time { return time.Unix(now.Load(), 0).UTC() }

	eng, err := panicmod.New(panicmod.Config{
		Version:     panicmod.ModuleVersion,
		ModuleToken: modToken,
		Clock:       clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	modSrv := httptest.NewServer(eng.Handler())
	defer modSrv.Close()

	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v, err := vault.New("integration-panic-master-secret-key-2026!", st)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	og, err := opsguard.New(opsguard.Config{
		Store:   st,
		Audit:   aud,
		Outbox:  ob,
		Secrets: v,
		DataDir: dataDir,
		Clock:   clock,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc, err := panicsvc.New(panicsvc.Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: &httpModuleCaller{modName: panicsvc.ModuleName, baseURL: modSrv.URL, token: modToken, client: modSrv.Client()},
		Secrets:      v,
		Subkeys:      v,
		Firewall:     &opsguardFirewallAdapter{og: og},
		DataDir:      dataDir,
		Clock:        clock,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Track all sensitive secrets/codes that must NEVER appear in SQLite, bundles, outbox, or audit logs.
	forbidden := []string{}

	// 1. Enroll & activate TOTP.
	enr, err := svc.EnrollTOTP(ctx, "user:admin", "human", nodeID, "")
	if err != nil {
		t.Fatalf("EnrollTOTP failed: %v", err)
	}
	forbidden = append(forbidden, enr.SecretBase32)
	codeActivate := genTOTP(t, enr.SecretBase32, clock())
	forbidden = append(forbidden, codeActivate)
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", nodeID, codeActivate); err != nil {
		t.Fatalf("ActivateTOTP failed: %v", err)
	}

	// Verify rotation refuses missing/replayed code.
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", nodeID, ""); !errors.Is(err, panicsvc.ErrTOTPRequired) {
		t.Fatalf("rotate without code = %v, want ErrTOTPRequired", err)
	}

	// 2. Escalate DEFCON_5 -> DEFCON_1 (advance +30s so step advances).
	now.Add(30)
	codeEscalate := genTOTP(t, enr.SecretBase32, clock())
	forbidden = append(forbidden, codeEscalate)
	st1, err := svc.TransitionLevel(ctx, panicsvc.TransitionInput{
		ProjectID:   projectID,
		NodeID:      nodeID,
		TargetLevel: panicsvc.LevelDEFCON1,
		Reason:      "integration lockdown drill",
		Actor:       "user:admin",
		Source:      "human",
		TOTPCode:    codeEscalate,
	})
	if err != nil {
		t.Fatalf("DEFCON_1 escalation failed: %v", err)
	}
	if !st1.LockdownActive || st1.RecommendedFirewallProfile != panicsvc.FirewallProfileSynapseStealth || st1.PreLockdownCheckpointID == "" {
		t.Fatalf("unexpected DEFCON_1 state: %+v", st1)
	}
	if !slices.Contains(st1.ProtectedPorts, 22) || !slices.Contains(st1.ProtectedPorts, 51820) || !slices.Contains(st1.ProtectedPorts, 8443) {
		t.Fatalf("protected ports missing: %+v", st1.ProtectedPorts)
	}
	fwAfterLock, err := og.GetFirewall(ctx, projectID, nodeID)
	if err != nil || fwAfterLock.Policy.Profile != opsguard.ProfileSynapseStealth {
		t.Fatalf("expected opsguard synapse_stealth, got %+v (%v)", fwAfterLock, err)
	}

	// 3. Reject TOTP replay.
	if _, err := svc.TransitionLevel(ctx, panicsvc.TransitionInput{
		ProjectID: projectID, NodeID: nodeID, TargetLevel: panicsvc.LevelDEFCON5,
		Reason: "replay release", Actor: "user:admin", Source: "human", TOTPCode: codeEscalate,
	}); !errors.Is(err, panicsvc.ErrTOTPReplayedCode) {
		t.Fatalf("replay release = %v, want ErrTOTPReplayedCode", err)
	}

	// 4. Advance +30s and release DEFCON_1 -> DEFCON_5 (verifies opsguard checkpoint rollback).
	now.Add(30)
	codeRelease := genTOTP(t, enr.SecretBase32, clock())
	forbidden = append(forbidden, codeRelease)
	st5, err := svc.TransitionLevel(ctx, panicsvc.TransitionInput{
		ProjectID: projectID, NodeID: nodeID, TargetLevel: panicsvc.LevelDEFCON5,
		Reason: "release after drill", Actor: "user:admin", Source: "human", TOTPCode: codeRelease,
	})
	if err != nil || st5.LockdownActive || st5.PreLockdownCheckpointID != "" {
		t.Fatalf("DEFCON_5 release failed: %+v (%v)", st5, err)
	}
	chk, err := og.GetCheckpoint(ctx, st1.PreLockdownCheckpointID)
	if err != nil || chk.RestoreStatus != "restored" {
		t.Fatalf("expected pre-lockdown checkpoint restored, got %+v (%v)", chk, err)
	}
	fwAfterRel, err := og.GetFirewall(ctx, projectID, nodeID)
	if err != nil || fwAfterRel.Policy.Profile != opsguard.ProfileWebStandard {
		t.Fatalf("expected opsguard rolled back to web_standard, got %+v (%v)", fwAfterRel, err)
	}

	// 5. Export break-glass bundle (0600) and run real offline drill.
	bundle, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", nodeID, 24*time.Hour)
	if err != nil || bundle.Format != panicsvc.BreakGlassBundleFormat {
		t.Fatalf("ExportBreakGlassBundle failed: %+v (%v)", bundle, err)
	}
	bundlePath := filepath.Join(dataDir, "panic", nodeID+".breakglass.json")
	info, err := os.Lstat(bundlePath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 bundle file, info=%v err=%v", info, err)
	}

	now.Add(30)
	drillOK, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", nodeID)
	if err != nil || !drillOK.Verified || !drillOK.ActionChainValid || drillOK.ErrorClass != "" {
		t.Fatalf("RunBreakGlassDrill failed: %+v (%v)", drillOK, err)
	}

	// Tamper ciphertext on disk -> checksum_mismatch recorded.
	rawBundle, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	var tampered panicsvc.SealedBreakGlassBundle
	if err := json.Unmarshal(rawBundle, &tampered); err != nil {
		t.Fatal(err)
	}
	ct, _ := base64.StdEncoding.DecodeString(tampered.CiphertextBase64)
	ct[0] ^= 0xFF
	tampered.CiphertextBase64 = base64.StdEncoding.EncodeToString(ct)
	tamperedRaw, _ := json.Marshal(tampered)
	if err := os.WriteFile(bundlePath, tamperedRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	drillBad, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", nodeID)
	if err != nil || drillBad.Verified || drillBad.ErrorClass != panicsvc.ErrClassChecksumMismatch {
		t.Fatalf("expected checksum_mismatch on tampered bundle, got %+v (%v)", drillBad, err)
	}

	// 6. Verify outbox events & both hash chains.
	for topic, want := range map[string]int{
		panicsvc.TopicPanicLevelChanged:      2,
		panicsvc.TopicPanicLockdownTriggered: 1,
		panicsvc.TopicPanicDrillCompleted:    2,
	} {
		var cnt int
		_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, topic).Scan(&cnt)
		if cnt != want {
			t.Fatalf("topic %s count=%d, want %d", topic, cnt, want)
		}
	}
	if ok, cnt, err := st.VerifyPanicActionChain(ctx); err != nil || !ok || cnt < 6 {
		t.Fatalf("panic action chain invalid: ok=%v cnt=%d err=%v", ok, cnt, err)
	}
	if rep, err := aud.Verify(ctx); err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: %+v (%v)", rep, err)
	}

	// 7. Assert ZERO plaintext TOTP seeds, derived break-glass keys, or 6-digit codes leaked anywhere.
	rawKey, err := v.DeriveSubkey(panicsvc.PurposeBreakGlassKeyPrefix + nodeID)
	if err != nil {
		t.Fatal(err)
	}
	forbidden = append(forbidden, base64.StdEncoding.EncodeToString(rawKey), hex.EncodeToString(rawKey))

	tableQueries := map[string]string{
		"panic_states":             `SELECT node_id,current_level,recommended_firewall_profile,shield_ports_json,protected_ports_json,pre_lockdown_checkpoint_id,reason,updated_by FROM panic_states`,
		"panic_totp_verifications": `SELECT node_id,actor,source,purpose,error_class,checked_at FROM panic_totp_verifications`,
		"panic_drills":             `SELECT id,node_id,key_id,actor,final_chain_hash,error_class,checked_at FROM panic_drills`,
		"panic_action_log":         `SELECT node_id,actor,source,action,previous_level,target_level,reason,checkpoint_id,prev_hash,entry_hash FROM panic_action_log`,
		"checkpoints":              `SELECT id,project_id,node_id,title,actor,kind,summary,policy_snapshot_json FROM checkpoints`,
		"firewall_policies":        `SELECT project_id,node_id,profile,shielded_ports_json FROM firewall_policies`,
		"events":                   `SELECT topic,idempotency_key,payload_json FROM events`,
		"audit_logs":               `SELECT actor,action,target,summary,details_json FROM audit_logs`,
	}
	for tbl, q := range tableQueries {
		rows, qErr := st.ReaderDB().QueryContext(ctx, q)
		if qErr != nil {
			t.Fatalf("query %s: %v", tbl, qErr)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]string, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			joined := strings.Join(vals, " ")
			for _, sec := range forbidden {
				if strings.Contains(joined, sec) {
					_ = rows.Close()
					t.Fatalf("table %s leaked sensitive value %q", tbl, sec)
				}
			}
		}
		_ = rows.Close()
	}

	for _, sec := range forbidden {
		if bytes.Contains(rawBundle, []byte(sec)) {
			t.Fatalf(".breakglass.json leaked sensitive value %q", sec)
		}
	}
	if bytes.Contains(rawBundle, rawKey) {
		t.Fatal(".breakglass.json leaked raw derived break-glass key")
	}
}
