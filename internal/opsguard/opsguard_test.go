package opsguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

type opsguardTestEnv struct {
	svc     *Service
	store   *store.Store
	audit   *audit.Logger
	outbox  *events.Outbox
	vault   *vault.Vault
	dataDir string
	now     time.Time
}

func newOpsguardTestEnv(t *testing.T) *opsguardTestEnv {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv(vault.MasterKeyEnvVar, "")

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	env := &opsguardTestEnv{
		store:   st,
		audit:   aud,
		outbox:  ob,
		vault:   v,
		dataDir: dataDir,
		now:     time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC),
	}
	svc, err := New(Config{
		Store:   st,
		Audit:   aud,
		Outbox:  ob,
		Secrets: v,
		DataDir: dataDir,
		Clock: func() time.Time {
			env.now = env.now.Add(time.Second)
			return env.now
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.svc = svc
	return env
}

func intPtr(v int) *int    { return &v }
func boolPtr(v bool) *bool { return &v }

func TestNewValidationAndTypedNilSafety(t *testing.T) {
	env := newOpsguardTestEnv(t)
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error for missing dependencies")
	}
	var nilAudit *audit.Logger
	if _, err := New(Config{Store: env.store, Audit: nilAudit, Outbox: env.outbox}); err == nil {
		t.Fatal("expected error for typed-nil audit")
	}
	var nilVault *vault.Vault
	svc, err := New(Config{Store: env.store, Audit: env.audit, Outbox: env.outbox, Secrets: nilVault})
	if err != nil {
		t.Fatalf("typed-nil Secrets must be accepted safely: %v", err)
	}
	if _, err := svc.GetFirewall(context.Background(), "", ""); err != nil {
		t.Fatalf("GetFirewall with nil secrets failed: %v", err)
	}
}

func TestIDValidatorsAndSecretScrubbing(t *testing.T) {
	for _, valid := range []string{"ab", "prod-1", "edge-eu-west-2", "a" + strings.Repeat("b", 63)} {
		if err := ValidateSlugID(valid); err != nil {
			t.Fatalf("ValidateSlugID(%q) unexpected err: %v", valid, err)
		}
	}
	for _, bad := range []string{"", "a", "-bad", "Upper", "under_score", "a..b", " bad", "bad\n", string([]byte{0xff}), "a" + strings.Repeat("b", 64)} {
		if err := ValidateSlugID(bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ValidateSlugID(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}
	for _, valid := range []string{"chk-1", "chk-1700000000-abcd1234", "chk-baseline-demo"} {
		if err := ValidateCheckpointID(valid); err != nil {
			t.Fatalf("ValidateCheckpointID(%q) unexpected err: %v", valid, err)
		}
	}
	for _, bad := range []string{"", "chk-", "chk-..", "chk-BAD", "fw-123", "chk-" + strings.Repeat("a", 95), "chk-1\n"} {
		if err := ValidateCheckpointID(bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ValidateCheckpointID(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}

	env := newOpsguardTestEnv(t)
	ctx := context.Background()
	vaultSecret := "VaultTopSecretValue9988"
	if err := env.vault.Set(ctx, PurposeProjectSecrets, "proj-scrub", "DB_KEY", []byte(vaultSecret)); err != nil {
		t.Fatal(err)
	}
	pemHeader := "-----BEGIN " + "RSA PRIVATE" + " KEY-----"
	rawSummary := fmt.Sprintf(
		"vault=%s pem=%s bearer=Bearer SuperSecretJWT1234 gh=%s sk=%s aws=%s url=https://admin:UrlPass99@example.invalid password=InlinePassWord99\ttab",
		vaultSecret,
		pemHeader,
		"gh"+"p_DoNotLeakToken12345678",
		"s"+"k-proj-DoNotLeakOpenAI123456",
		"AKIA"+"IOSFODNN7EXAMPLE",
	)
	cp, err := env.svc.CreateCheckpoint(ctx, "user:admin", CreateCheckpointInput{
		ProjectID: "proj-scrub",
		NodeID:    "node-1",
		Title:     "Manual backup " + vaultSecret,
		Summary:   rawSummary,
		Files:     []string{"/etc/app/config.yaml"},
		Services:  []CheckpointServiceItem{{ServiceID: "svc-web", Name: "web", Port: 443, Healthy: true}},
	})
	if err != nil {
		t.Fatalf("CreateCheckpoint: %v", err)
	}
	for _, forbidden := range []string{vaultSecret, pemHeader, "SuperSecretJWT1234", "DoNotLeakToken12345678", "DoNotLeakOpenAI123456", "IOSFODNN7EXAMPLE", "UrlPass99", "InlinePassWord99"} {
		if strings.Contains(cp.Title, forbidden) || strings.Contains(cp.Summary, forbidden) {
			t.Fatalf("secret %q leaked into checkpoint view: title=%q summary=%q", forbidden, cp.Title, cp.Summary)
		}
	}
}

func TestFirewallAntiLockoutGuardMatrix(t *testing.T) {
	env := newOpsguardTestEnv(t)
	ctx := context.Background()

	// Cannot disable anti_lockout_active.
	if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-fw", NodeID: "node-1", Action: "set_profile",
		Profile: ProfileCustom, AntiLockoutActive: boolPtr(false),
	}); !errors.Is(err, ErrSelfLockout) {
		t.Fatalf("disabling anti_lockout_active = %v, want ErrSelfLockout", err)
	}

	// Cannot shield ssh_port (22).
	if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-fw", NodeID: "node-1", Action: "shield_port", Port: intPtr(22),
	}); !errors.Is(err, ErrSelfLockout) {
		t.Fatalf("shielding ssh_port = %v, want ErrSelfLockout", err)
	}

	// Block rules targeting loopback, unspecified, wildcard, covering supernets, or ssh_port must fail.
	lockoutTargets := []struct {
		cidr string
		port int
	}{
		{"0.0.0.0/0", 0},
		{"::/0", 0},
		{"0.0.0.0", 0},
		{"::", 0},
		{"127.0.0.1", 0},
		{"127.0.0.0/8", 0},
		{"126.0.0.0/7", 0},
		{"127.0.0.53/32", 443},
		{"::1", 0},
		{"::1/128", 0},
		{"::/64", 0},
		{"::ffff:127.0.0.1", 0},
		{"::ffff:127.0.0.0/104", 0},
		{"203.0.113.10", 22},
		{"2001:db8::1", 22},
	}
	for _, tc := range lockoutTargets {
		t.Run("block_"+tc.cidr+"_"+fmt.Sprint(tc.port), func(t *testing.T) {
			_, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
				ProjectID: "proj-fw", NodeID: "node-1", Action: "add_ip_rule",
				IPOrCIDR: tc.cidr, RuleAction: "block", Protocol: "tcp", Port: intPtr(tc.port),
			})
			if !errors.Is(err, ErrSelfLockout) {
				t.Fatalf("block %s port %d = %v, want ErrSelfLockout", tc.cidr, tc.port, err)
			}
		})
	}

	// Malformed IP/CIDR values rejected with ErrInvalidInput.
	for _, bad := range []string{"", "not-an-ip", "999.0.0.1", "fe80::1%eth0", "203.0.113.1/99", "203.0.113.1\n"} {
		_, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
			ProjectID: "proj-fw", NodeID: "node-1", Action: "add_ip_rule",
			IPOrCIDR: bad, RuleAction: "allow", Protocol: "tcp", Port: intPtr(443),
		})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid ip_or_cidr %q = %v, want ErrInvalidInput", bad, err)
		}
	}

	// Add a valid block rule on port 2222, then reject switching ssh_port to 2222.
	if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-fw", NodeID: "node-1", Action: "add_ip_rule",
		IPOrCIDR: "198.51.100.42/24", RuleAction: "block", Protocol: "tcp", Port: intPtr(2222), Note: "block alt",
	}); err != nil {
		t.Fatalf("add valid block rule on 2222: %v", err)
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-fw", NodeID: "node-1", Action: "set_profile",
		Profile: ProfileCustom, SSHPort: intPtr(2222),
	}); !errors.Is(err, ErrSelfLockout) {
		t.Fatalf("changing ssh_port to blocked port 2222 = %v, want ErrSelfLockout", err)
	}

	// No pre-flight checkpoint created by failed Anti-Lockout attempts; only the 1 valid mutation succeeded.
	_, cps, err := env.svc.ListCheckpoints(ctx, "proj-fw", "node-1", 50)
	if err != nil || len(cps) != 1 {
		t.Fatalf("expected exactly 1 checkpoint after 1 valid mutation, got %d (%v)", len(cps), err)
	}
}

func TestFirewallProfilesPreflightAndDeclarativeRollback(t *testing.T) {
	env := newOpsguardTestEnv(t)
	ctx := context.Background()

	// Initial defaults.
	initState, err := env.svc.GetFirewall(ctx, "proj-rb", "node-a")
	if err != nil || initState.Policy.Profile != ProfileWebStandard || initState.Policy.SSHPort != 22 || !initState.Policy.AntiLockoutActive {
		t.Fatalf("unexpected default firewall state: %+v (%v)", initState, err)
	}

	// 1. Set synapse_stealth with custom ssh_port=8080 (must exclude 8080 from shielded_ports).
	s1, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "set_profile",
		Profile: ProfileSynapseStealth, SSHPort: intPtr(8080), RollbackGuardS: intPtr(30),
	})
	if err != nil || s1.CheckpointID == "" || s1.Policy.Profile != ProfileSynapseStealth {
		t.Fatalf("set_profile stealth = %+v (%v)", s1, err)
	}
	for _, p := range s1.Policy.ShieldedPorts {
		if p == 8080 {
			t.Fatalf("ssh_port 8080 must be excluded from shielded_ports: %v", s1.Policy.ShieldedPorts)
		}
	}

	// 2. Add canonicalized CIDR rule (198.51.100.77/24 -> 198.51.100.0/24).
	s2, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "add_ip_rule",
		IPOrCIDR: "198.51.100.77/24", RuleAction: "allow", Protocol: "tcp", Port: intPtr(443), Note: "office net",
	})
	if err != nil || len(s2.IPRules) != 1 || s2.IPRules[0].IPOrCIDR != "198.51.100.0/24" || s2.Summary.AllowRulesCount != 1 {
		t.Fatalf("add_ip_rule canonicalization = %+v (%v)", s2, err)
	}

	// 3. Shield port 9090, then add block rule, then unshield port 9090.
	s3, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "shield_port", Port: intPtr(9090),
	})
	if err != nil || s3.Policy.Profile != ProfileCustom {
		t.Fatalf("shield_port 9090 = %+v (%v)", s3, err)
	}
	s4, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "add_ip_rule",
		IPOrCIDR: "203.0.113.5", RuleAction: "block", Protocol: "udp", Port: intPtr(5353),
	})
	if err != nil || s4.Summary.BlockRulesCount != 1 || s4.Summary.IPRulesCount != 2 {
		t.Fatalf("add block rule = %+v (%v)", s4, err)
	}
	s5, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "unshield_port", Port: intPtr(9090),
	})
	if err != nil {
		t.Fatalf("unshield_port 9090: %v", err)
	}
	for _, p := range s5.Policy.ShieldedPorts {
		if p == 9090 {
			t.Fatalf("expected 9090 unshielded: %v", s5.Policy.ShieldedPorts)
		}
	}

	// 4. Rollback to s3.CheckpointID (state right BEFORE shielding 9090) -> restores s2's policy + 1 allow rule!
	restoredCP, fwRestored, err := env.svc.RollbackCheckpoint(ctx, "user:admin", s3.CheckpointID)
	if err != nil || !fwRestored || restoredCP.RestoreStatus != "restored" || restoredCP.RestoredAt == "" {
		t.Fatalf("RollbackCheckpoint(%s) = (%+v, %t, %v)", s3.CheckpointID, restoredCP, fwRestored, err)
	}
	afterRB, err := env.svc.GetFirewall(ctx, "proj-rb", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if afterRB.Policy.Profile != ProfileSynapseStealth || afterRB.Policy.SSHPort != 8080 ||
		len(afterRB.IPRules) != 1 || afterRB.IPRules[0].IPOrCIDR != "198.51.100.0/24" || afterRB.Summary.BlockRulesCount != 0 {
		t.Fatalf("rolled back state mismatch: %+v", afterRB)
	}

	// 5. Remove IP rule & verify ErrNotFound on second removal.
	rid := afterRB.IPRules[0].ID
	if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "remove_ip_rule", RuleID: rid,
	}); err != nil {
		t.Fatalf("remove_ip_rule: %v", err)
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "remove_ip_rule", RuleID: rid,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove_ip_rule = %v, want ErrNotFound", err)
	}

	// 6. Switch to web_standard (80 and 443 must NOT be shielded).
	ws, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-rb", NodeID: "node-a", Action: "set_profile", Profile: ProfileWebStandard,
	})
	if err != nil || ws.Policy.Profile != ProfileWebStandard {
		t.Fatalf("set_profile web_standard = %+v (%v)", ws, err)
	}
	for _, p := range ws.Policy.ShieldedPorts {
		if p == 80 || p == 443 {
			t.Fatalf("web_standard must leave port %d unshielded: %v", p, ws.Policy.ShieldedPorts)
		}
	}

	// 7. Manual checkpoint rollback has firewall_restored=false.
	manual, err := env.svc.CreateCheckpoint(ctx, "user:admin", CreateCheckpointInput{
		ProjectID: "proj-rb", NodeID: "node-a", Title: "Manual marker",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, fwRestoredManual, err := env.svc.RollbackCheckpoint(ctx, "user:admin", manual.ID)
	if err != nil || fwRestoredManual {
		t.Fatalf("manual rollback = (%t, %v), want (false, nil)", fwRestoredManual, err)
	}

	// 8. Verify audit chain integrity and durable outbox topics.
	rep, err := env.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: %+v (%v)", rep, err)
	}
	rows, err := env.store.ReaderDB().QueryContext(ctx, `SELECT topic, count(*) FROM events GROUP BY topic`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	topics := map[string]int{}
	for rows.Next() {
		var topic string
		var cnt int
		if err := rows.Scan(&topic, &cnt); err != nil {
			t.Fatal(err)
		}
		topics[topic] = cnt
	}
	if topics[TopicCheckpointCreated] == 0 || topics[TopicCheckpointRolledBack] == 0 || topics[TopicFirewallUpdated] == 0 {
		t.Fatalf("missing expected outbox topics: %+v", topics)
	}
}

func TestRollbackRejectsTamperedLockoutSnapshotAndCapacity(t *testing.T) {
	env := newOpsguardTestEnv(t)
	ctx := context.Background()

	// Insert checkpoint with tampered anti_lockout_active=false snapshot.
	badSnap, _ := json.Marshal(FirewallPolicySnapshot{
		Policy: FirewallPolicyView{
			ProjectID: "proj-t", NodeID: "node-1", Profile: ProfileCustom,
			SSHPort: 22, AntiLockoutActive: false, RollbackGuardS: 15, ShieldedPorts: []int{},
		},
	})
	if err := env.store.InsertCheckpoint(ctx, store.CheckpointRecord{
		ID: "chk-tampered-1", ProjectID: "proj-t", NodeID: "node-1", Title: "Tampered",
		Actor: "legacy", Kind: KindFirewallPreflight, FilesJSON: "[]", ServicesJSON: "[]",
		PolicySnapshotJSON: string(badSnap), CreatedAt: "2026-12-20T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.svc.RollbackCheckpoint(ctx, "user:admin", "chk-tampered-1"); !errors.Is(err, ErrSelfLockout) {
		t.Fatalf("tampered anti_lockout rollback = %v, want ErrSelfLockout", err)
	}

	// Corrupt JSON snapshot -> ErrInvalidInput.
	if err := env.store.InsertCheckpoint(ctx, store.CheckpointRecord{
		ID: "chk-corrupt-1", ProjectID: "proj-t", NodeID: "node-1", Title: "Corrupt",
		Actor: "legacy", Kind: KindFirewallPreflight, FilesJSON: "[]", ServicesJSON: "[]",
		PolicySnapshotJSON: "{not-json", CreatedAt: "2026-12-20T00:00:01Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.svc.RollbackCheckpoint(ctx, "user:admin", "chk-corrupt-1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("corrupt snapshot rollback = %v, want ErrInvalidInput", err)
	}

	// Rule capacity limit (200) -> 201st returns ErrCapacity.
	for i := 0; i < store.MaxFirewallIPRulesPerNode; i++ {
		if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
			ProjectID: "proj-cap", NodeID: "node-1", Action: "add_ip_rule",
			IPOrCIDR: fmt.Sprintf("192.0.2.%d", (i%250)+1), RuleAction: "allow", Protocol: "tcp", Port: intPtr(1000 + i),
		}); err != nil {
			t.Fatalf("rule #%d failed: %v", i, err)
		}
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "user:admin", FirewallActionInput{
		ProjectID: "proj-cap", NodeID: "node-1", Action: "add_ip_rule",
		IPOrCIDR: "198.51.100.1", RuleAction: "allow", Protocol: "tcp", Port: intPtr(2000),
	}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("201st rule = %v, want ErrCapacity", err)
	}
}

func TestCheckpointAndFirewallInputValidationEdges(t *testing.T) {
	env := newOpsguardTestEnv(t)
	ctx := context.Background()

	if _, err := env.svc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: ""}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for empty title")
	}
	if _, err := env.svc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "ok", Kind: "legacy_import"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for forbidden kind on create")
	}
	if _, err := env.svc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "ok", Services: []CheckpointServiceItem{{Name: "svc", Port: 0}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for invalid service port")
	}
	if _, err := env.svc.GetCheckpoint(ctx, "bad-id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for bad checkpoint ID")
	}
	if _, _, err := env.svc.ListCheckpoints(ctx, "proj-1", "", 201); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for limit > 200")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "unknown_action"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for unknown firewall action")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "set_profile", Profile: "invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for invalid profile")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "set_profile", Profile: ProfileCustom, RollbackGuardS: intPtr(2)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for rollback_guard_s < 5")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "add_ip_rule", IPOrCIDR: "192.0.2.1", RuleAction: "allow", Protocol: "icmp"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for invalid protocol")
	}
}
