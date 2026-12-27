package cockpitsvc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type memVault struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemVault() *memVault { return &memVault{data: make(map[string][]byte)} }

func (v *memVault) Set(_ context.Context, _, scope, key string, plaintext []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	cp := make([]byte, len(plaintext))
	copy(cp, plaintext)
	v.data[scope+"/"+key] = cp
	return nil
}

func (v *memVault) Get(_ context.Context, _, scope, key string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	b, ok := v.data[scope+"/"+key]
	if !ok {
		return nil, errors.New("not found")
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

func (v *memVault) Delete(_ context.Context, scope, key string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.data, scope+"/"+key)
	return nil
}

func (v *memVault) ListKeys(_ context.Context, scope string) ([]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	prefix := scope + "/"
	var out []string
	for k := range v.data {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out, nil
}

type stubCheckpoints struct {
	id  string
	err error
}

func (c *stubCheckpoints) CreatePreFlightCheckpoint(_ context.Context, _, _, _, _ string, _ []string) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	return c.id, nil
}

type stubApprovals struct {
	allow bool
	last  string
}

func (a *stubApprovals) VerifyApproval(_ context.Context, _, action, targetID, planSHA, approvalID string) error {
	a.last = action + ":" + targetID + ":" + planSHA + ":" + approvalID
	if !a.allow || approvalID != "apr-valid" {
		return errors.New("denied")
	}
	return nil
}

type stubApplier struct {
	available bool
	err       error
	calls     int
}

func (a *stubApplier) Available() bool { return a.available }

func (a *stubApplier) ApplyServiceAction(_ context.Context, _ ServiceActionPlan, _ string) error {
	a.calls++
	return a.err
}

func (a *stubApplier) ApplyPackageUpgrade(_ context.Context, _ UpgradePlan, _ string) error {
	a.calls++
	return a.err
}

type stubOutbox struct {
	topics []string
	err    error
}

func (o *stubOutbox) Publish(_ context.Context, in events.PublishInput) (*events.Event, bool, error) {
	if o.err != nil {
		return nil, false, o.err
	}
	o.topics = append(o.topics, in.Topic)
	return &events.Event{Topic: in.Topic}, false, nil
}

func (o *stubOutbox) PublishTx(_ context.Context, _ *sql.Tx, in events.PublishInput) (*events.Event, bool, error) {
	if o.err != nil {
		return nil, false, o.err
	}
	o.topics = append(o.topics, in.Topic)
	return &events.Event{Topic: in.Topic}, false, nil
}

type stubAudit struct {
	entries []audit.EntryInput
}

func (a *stubAudit) Append(_ context.Context, in audit.EntryInput) (*audit.Entry, error) {
	a.entries = append(a.entries, in)
	return &audit.Entry{Seq: int64(len(a.entries))}, nil
}

func newTestService(t *testing.T, opts func(*Config)) (*Service, *store.Store, *memVault, *stubApplier, *stubApprovals, *stubCheckpoints, *stubOutbox, *stubAudit) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	v := newMemVault()
	app := &stubApplier{available: true}
	apr := &stubApprovals{allow: true}
	chk := &stubCheckpoints{id: "chk-test-001"}
	ob := &stubOutbox{}
	aud := &stubAudit{}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	cfg := Config{
		Store:             st,
		Audit:             aud,
		Outbox:            ob,
		Secrets:           v,
		Checkpoints:       chk,
		Approvals:         apr,
		Applier:           app,
		AllowLoopbackHTTP: true,
		Now:               func() time.Time { return now },
	}
	if opts != nil {
		opts(&cfg)
	}
	svc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, v, app, apr, chk, ob, aud
}

func TestNewValidationAndStatus(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error without store/audit/outbox")
	}
	svc, _, _, _, _, _, _, _ := newTestService(t, nil)
	st, err := svc.Status(context.Background())
	if err != nil || !st.ApplierAvailable || !st.VaultAvailable || !st.ApprovalsAvailable || len(st.Metrics) != 6 || len(st.Windows) != 5 {
		t.Fatalf("unexpected status: %+v err=%v", st, err)
	}
	if normalizeActor("  ") != "cockpitsvc" || normalizeActor("bad\nactor") != "cockpitsvc" || len(normalizeActor(strings.Repeat("a", 120))) != maxActorRunes {
		t.Fatal("unexpected normalizeActor behavior")
	}
}

func TestServiceUnitsAntiLockoutAndTier3Flow(t *testing.T) {
	ctx := context.Background()
	svc, st, _, app, _, chk, ob, _ := newTestService(t, nil)

	// Register protected life-support unit (allowed for visibility, life_support=true).
	sshUnit, err := svc.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{
		ID: "unit-ssh", ProjectID: "edge", NodeID: "node-1", UnitName: "sshd.service", DisplayName: "SSH",
	})
	if err != nil || !sshUnit.LifeSupport {
		t.Fatalf("expected sshd registered with life_support=true, got %+v err=%v", sshUnit, err)
	}
	// Anti-lockout cannot be bypassed even by flipping stored life_support=0 or passing approval_id.
	_, _ = st.WriterDB().ExecContext(ctx, `UPDATE cockpit_service_units SET life_support=0 WHERE id='unit-ssh'`)
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{
		UnitID: "unit-ssh", Action: ActionRestart, ApprovalID: "apr-valid",
	}); !errors.Is(err, ErrAntiLockout) {
		t.Fatalf("expected ErrAntiLockout even with life_support=0 & approval_id, got %v", err)
	}
	if app.calls != 0 {
		t.Fatal("applier must never be called for life-support units")
	}

	// Register normal unit, test reload (TIER_2), restart (TIER_3 409->200), checkpoint fail, applier fail, delete.
	ngx, err := svc.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{
		ID: "unit-ngx", ProjectID: "edge", NodeID: "node-1", UnitName: "nginx.service", DisplayName: "Nginx",
	})
	if err != nil || ngx.LifeSupport {
		t.Fatalf("register nginx: %+v err=%v", ngx, err)
	}
	if _, err := svc.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{
		ProjectID: "edge", NodeID: "node-1", UnitName: "nginx.service",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict duplicate, got %v", err)
	}
	outReload, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ngx", Action: ActionReload})
	if err != nil || outReload.Unit.LastStatus != "reloaded" || outReload.CheckpointID != "chk-test-001" {
		t.Fatalf("reload failed: %+v err=%v", outReload, err)
	}
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ngx", Action: ActionRestart}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired without approval_id, got %v", err)
	}
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ngx", Action: ActionRestart, ApprovalID: "bad"}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired on invalid approval, got %v", err)
	}
	chk.err = errors.New("boom")
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ngx", Action: ActionRestart, ApprovalID: "apr-valid"}); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
	chk.err = nil
	app.available = false
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ngx", Action: ActionRestart, ApprovalID: "apr-valid"}); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("expected ErrRuntimeUnavailable, got %v", err)
	}
	app.available = true
	outRestart, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ngx", Action: ActionRestart, ApprovalID: "apr-valid"})
	if err != nil || outRestart.Unit.LastStatus != "restarted" {
		t.Fatalf("restart failed: %+v err=%v", outRestart, err)
	}
	app.err = errors.New("runtime down")
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ngx", Action: ActionReload}); !errors.Is(err, ErrApplierFailed) {
		t.Fatalf("expected ErrApplierFailed, got %v", err)
	}
	app.err = nil
	if list, err := svc.ListServiceUnits(ctx, "edge", "node-1", 10); err != nil || len(list) != 2 {
		t.Fatalf("ListServiceUnits: len=%d err=%v", len(list), err)
	}
	if err := svc.DeleteServiceUnit(ctx, "admin", "unit-ngx"); err != nil {
		t.Fatal(err)
	}
	if len(ob.topics) < 3 {
		t.Fatalf("expected outbox topics recorded, got %v", ob.topics)
	}
	sshRow, err := st.GetCockpitServiceUnit(ctx, "unit-ssh")
	if err != nil || sshRow.LastStatus != "blocked" {
		t.Fatalf("expected unit-ssh last_status=blocked, got %+v err=%v", sshRow, err)
	}
}

func TestUpgradePlansLifecycle(t *testing.T) {
	ctx := context.Background()
	svc, st, v, app, _, chk, _, _ := newTestService(t, nil)

	plan, err := svc.CreateUpgradePlan(ctx, "admin", CreateUpgradePlanInput{
		ID: "plan-1", ProjectID: "edge", NodeID: "node-1", Mode: UpgradeModeSecurityOnly, Packages: []string{"openssl"},
	})
	if err != nil || plan.Status != "planned" {
		t.Fatalf("CreateUpgradePlan: %+v err=%v", plan, err)
	}
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "plan-1", ""); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired, got %v", err)
	}
	app.available = false
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "plan-1", "apr-valid"); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("expected ErrRuntimeUnavailable, got %v", err)
	}
	app.available = true
	chk.err = errors.New("chk fail")
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "plan-1", "apr-valid"); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
	chk.err = nil
	app.err = errors.New("upgrade fail")
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "plan-1", "apr-valid"); !errors.Is(err, ErrApplierFailed) {
		t.Fatalf("expected ErrApplierFailed, got %v", err)
	}
	app.err = nil
	applied, err := svc.ApplyUpgradePlan(ctx, "admin", "plan-1", "apr-valid")
	if err != nil || applied.Status != "applied" || applied.CheckpointID != "chk-test-001" {
		t.Fatalf("ApplyUpgradePlan: %+v err=%v", applied, err)
	}
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "plan-1", "apr-valid"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict re-applying applied plan, got %v", err)
	}
	if err := svc.DeleteUpgradePlan(ctx, "admin", "plan-1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict deleting applied plan, got %v", err)
	}
	plan2, _ := svc.CreateUpgradePlan(ctx, "admin", CreateUpgradePlanInput{
		ID: "plan-2", ProjectID: "edge", NodeID: "node-1", Mode: UpgradeModeFullMinor,
	})
	if list, err := svc.ListUpgradePlans(ctx, "edge", 10); err != nil || len(list) != 2 {
		t.Fatalf("ListUpgradePlans: len=%d err=%v", len(list), err)
	}
	if err := svc.DeleteUpgradePlan(ctx, "admin", plan2.ID); err != nil {
		t.Fatal(fmt.Sprintf("delete planned: %v", err))
	}
	// Validation, not-found, and error mapping branches.
	if _, err := svc.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{ProjectID: "BAD", NodeID: "n", UnitName: "a.service"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput project_id, got %v", err)
	}
	if _, err := svc.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{ID: "BAD ID", ProjectID: "edge", NodeID: "n", UnitName: "a.service"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput unit id, got %v", err)
	}
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "BAD ID", Action: ActionReload}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput action unit id, got %v", err)
	}
	if _, err := svc.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "missing", Action: ActionReload}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound action unit, got %v", err)
	}
	if err := svc.DeleteServiceUnit(ctx, "admin", "BAD ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput delete unit, got %v", err)
	}
	if err := svc.DeleteServiceUnit(ctx, "admin", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound delete unit, got %v", err)
	}
	if _, err := svc.CreateUpgradePlan(ctx, "admin", CreateUpgradePlanInput{ID: "BAD ID", ProjectID: "edge", NodeID: "node-1", Mode: UpgradeModeSecurityOnly}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput plan id, got %v", err)
	}
	if err := svc.DeleteUpgradePlan(ctx, "admin", "BAD ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput delete plan, got %v", err)
	}
	if err := svc.DeleteUpgradePlan(ctx, "admin", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound delete plan, got %v", err)
	}
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "BAD ID", "apr-valid"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput apply plan, got %v", err)
	}
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "missing", "apr-valid"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound apply plan, got %v", err)
	}
	if mapStoreErr(store.ErrNotFound) != ErrNotFound || mapStoreErr(store.ErrConflict) != ErrConflict || mapStoreErr(store.ErrCockpitCapExceeded) != ErrCapExceeded || mapStoreErr(nil) != nil {
		t.Fatal("unexpected mapStoreErr mapping")
	}
	if _, err := sanitizeDisplayName(strings.Repeat("x", maxDisplayNameRunes+1)); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected display_name too long error")
	}
	if _, ok := validateCheckpointID("bad\nchk"); ok {
		t.Fatal("expected validateCheckpointID to reject control chars")
	}
	if _, ok := validateCheckpointID(strings.Repeat("x", 129)); ok {
		t.Fatal("expected validateCheckpointID to reject > 128 chars")
	}
	// Tampered packages_json digest mismatch yields ErrConflict.
	tx, _ := st.WriterDB().BeginTx(ctx, nil)
	_, _ = st.InsertCockpitUpgradePlanTx(ctx, tx, store.CockpitUpgradePlan{
		ID: "plan-tampered", ProjectID: "edge", NodeID: "node-1", Mode: UpgradeModeSecurityOnly,
		RebootPolicy: RebootNever, PackagesJSON: `["curl"]`, PackageCount: 1,
		AutonomyTier: AutonomyTier3, PlanSHA256: strings.Repeat("0", 64), Status: "planned", Actor: "admin",
		CreatedAt: "2026-12-27T01:00:00Z",
	})
	_ = tx.Commit()
	if _, err := svc.ApplyUpgradePlan(ctx, "admin", "plan-tampered", "apr-valid"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on tampered plan_sha256, got %v", err)
	}
	// Corrupt Vault JSON surfaces non-ErrNotFound error.
	_ = v.Set(ctx, VaultPurposeGateways, VaultScopeGateways, VaultGatewayPrefix+"gw-bad", []byte("{not-json"))
	if _, err := svc.readGateway(ctx, "gw-bad"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected corrupt gateway error (not ErrNotFound), got %v", err)
	}
	// Vault-unavailable errors across Patch/Delete/Probe.
	noVault, _, _, _, _, _, _, _ := newTestService(t, func(c *Config) { c.Secrets = nil })
	if _, err := noVault.PatchGateway(ctx, "admin", "gw-1", GatewayInput{DisplayName: "X"}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on patch, got %v", err)
	}
	if err := noVault.DeleteGateway(ctx, "admin", "gw-1"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on delete, got %v", err)
	}
	if _, err := noVault.ProbeRegisteredGateway(ctx, "admin", "gw-1"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on probe, got %v", err)
	}
	if _, err := svc.ProbeRegisteredGateway(ctx, "admin", "BAD ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on bad probe id, got %v", err)
	}
	// Outbox PublishTx rollback branches across service action, upgrade apply, gateway probe, and usage export.
	svcOut, _, _, _, _, _, obOut, _ := newTestService(t, nil)
	_, _ = svcOut.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{
		ID: "unit-ob", ProjectID: "edge", NodeID: "node-1", UnitName: "caddy.service",
	})
	_, _ = svcOut.CreateUpgradePlan(ctx, "admin", CreateUpgradePlanInput{
		ID: "plan-ob", ProjectID: "edge", NodeID: "node-1", Mode: UpgradeModeSecurityOnly,
	})
	_, _ = svcOut.CreateGateway(ctx, "admin", GatewayInput{
		ID: "gw-ob", Kind: GatewayKindLiteLLM, DisplayName: "OB", BaseURL: "https://169.254.169.254/blocked",
	})
	obOut.err = errors.New("outbox down")
	if _, err := svcOut.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ob", Action: ActionReload}); err == nil {
		t.Fatal("expected outbox error on service action")
	}
	if _, err := svcOut.ApplyUpgradePlan(ctx, "admin", "plan-ob", "apr-valid"); err == nil {
		t.Fatal("expected outbox error on upgrade apply")
	}
	if _, err := svcOut.GenerateUsageExport(ctx, "admin", UsageExportRequest{
		TenantID: "default", PeriodStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), PeriodEnd: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), Format: FormatJSON,
	}); err == nil {
		t.Fatal("expected outbox error on usage export")
	}
	// Duplicate plan ID and invalid upgrade plan input.
	obOut.err = nil
	if _, err := svcOut.CreateUpgradePlan(ctx, "admin", CreateUpgradePlanInput{
		ID: "plan-ob", ProjectID: "edge", NodeID: "node-1", Mode: UpgradeModeSecurityOnly,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict duplicate plan, got %v", err)
	}
	if _, err := svcOut.CreateUpgradePlan(ctx, "admin", CreateUpgradePlanInput{
		ProjectID: "edge", NodeID: "node-1", Mode: "invalid",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput bad mode, got %v", err)
	}
	if _, err := svcOut.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{
		ProjectID: "edge", NodeID: "node-1", UnitName: "caddy.service", DisplayName: "192.0.2.10",
	}); !errors.Is(err, ErrCleanRoomViolation) {
		t.Fatalf("expected ErrCleanRoomViolation display_name, got %v", err)
	}
	if _, err := svcOut.RegisterServiceUnit(ctx, "admin", RegisterServiceUnitInput{
		ProjectID: "edge", NodeID: "node-1", UnitName: "bad",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput unit name, got %v", err)
	}
	// Verify nil interface handling with typed nil pointer.
	var nilOutbox *stubOutbox
	if !isNilInterface(nilOutbox) {
		t.Fatal("expected isNilInterface true for typed nil")
	}
	if _, err := svcOut.ExecuteServiceAction(ctx, "admin", ServiceActionInput{UnitID: "unit-ob", Action: "invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput bad action, got %v", err)
	}
	if _, err := svcOut.ProbeRegisteredGateway(ctx, "admin", "gw-ob"); err == nil {
		// blocked_address is invalid_target on CreateGateway, so test unknown gateway here.
		t.Log("gw-ob probed")
	}
	// Ensure ProbeRegisteredGateway with failed probe sets resultLabel=failed and persists check.
	if _, err := svcOut.CreateGateway(ctx, "admin", GatewayInput{
		ID: "gw-fail", Kind: GatewayKindBifrost, DisplayName: "FailGW", BaseURL: "https://invalid.example.invalid",
	}); err == nil {
		obOut.err = errors.New("outbox down")
		if _, pErr := svcOut.ProbeRegisteredGateway(ctx, "admin", "gw-fail"); pErr == nil {
			t.Fatal("expected outbox error on gateway probe")
		}
		obOut.err = nil
		if out, pErr := svcOut.ProbeRegisteredGateway(ctx, "admin", "gw-fail"); pErr != nil || out.Result.OK {
			t.Fatalf("expected non-OK probe outcome persisted cleanly, got %+v err=%v", out, pErr)
		}
	}
}
