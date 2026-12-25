package edgesvc

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRoutesLifecycleTiersCheckpointsAndFailures(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Offline module blocks mutations.
	env.caller.setOffline(true)
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-1", ProjectID: "proj-1", Domain: "app.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "auto_tls", Actor: "admin",
	}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline route upsert = %v, want ErrModuleUnavailable", err)
	}
	env.caller.setOffline(false)

	// Invalid route (protected port 22) returns ErrValidationFailed without echoing value.
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-bad", ProjectID: "proj-1", Domain: "bad.example.test",
		UpstreamService: "ssh", UpstreamPort: 22, TLSMode: "auto_tls", Actor: "admin",
	}); !errors.Is(err, ErrValidationFailed) || strings.Contains(err.Error(), "bad.example.test") {
		t.Fatalf("protected port err = %v", err)
	}

	// Offline applier saves declarative state as disabled.
	env.applier.available = false
	dis, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-1", ProjectID: "proj-1", Domain: "app.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "internal_only", Actor: "admin",
	})
	if err != nil || dis.CurrentStatus != "disabled" || dis.StatusReason != "edge_applier_unavailable" {
		t.Fatalf("disabled upsert = %+v %v", dis, err)
	}

	// Online applier requires approval for TIER_3_SUPERVISED (auto_tls or delete).
	env.applier.available = true
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-t3", ProjectID: "proj-1", Domain: "t3.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "auto_tls", Actor: "admin",
	}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("TIER_3 without approval = %v, want ErrApprovalRequired", err)
	}
	if env.checkpoints.calls != 0 {
		t.Fatalf("expected 0 checkpoint calls before approval gate, got %d", env.checkpoints.calls)
	}

	// Checkpoint failure fails closed.
	env.checkpoints.err = errors.New("checkpoint boom")
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-t3", ProjectID: "proj-1", Domain: "t3.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "auto_tls", ApprovalID: "apr-1", Actor: "admin",
	}); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("checkpoint err = %v, want ErrCheckpointUnavailable", err)
	}
	env.checkpoints.err = nil

	// Applier error persists failed status and returns ErrApplierFailed.
	env.applier.applyRouteErr = errors.New("traefik down")
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-fail", ProjectID: "proj-1", Domain: "fail.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "auto_tls", ApprovalID: "apr-2", Actor: "admin",
	}); !errors.Is(err, ErrApplierFailed) {
		t.Fatalf("applier err = %v, want ErrApplierFailed", err)
	}
	failedRec, err := env.svc.GetRoute(ctx, "rt-fail")
	if err != nil || failedRec.CurrentStatus != "failed" {
		t.Fatalf("expected persisted failed route, got %+v %v", failedRec, err)
	}
	env.applier.applyRouteErr = nil

	// Successful apply with approval + checkpoint.
	appRec, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-1", ProjectID: "proj-1", Domain: "app.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "auto_tls", ApprovalID: "apr-3", Actor: "admin",
	})
	if err != nil || appRec.CurrentStatus != "applied" || appRec.CheckpointID != "chk-edge-001" {
		t.Fatalf("applied route = %+v %v", appRec, err)
	}
	list, err := env.svc.ListRoutes(ctx, "proj-1", 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListRoutes = %+v %v", list, err)
	}

	// Deleting applied route while applier offline fails closed.
	env.applier.available = false
	if err := env.svc.DeleteRoute(ctx, "rt-1", "apr-del", "admin"); !errors.Is(err, ErrApplierUnavailable) {
		t.Fatalf("delete applied offline = %v, want ErrApplierUnavailable", err)
	}
	env.applier.available = true

	// Delete without approval fails closed.
	if err := env.svc.DeleteRoute(ctx, "rt-1", "", "admin"); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("delete without approval = %v, want ErrApprovalRequired", err)
	}

	// Delete applier failure preserves DB row.
	env.applier.rmRouteErr = errors.New("remove failed")
	if err := env.svc.DeleteRoute(ctx, "rt-1", "apr-del", "admin"); !errors.Is(err, ErrApplierFailed) {
		t.Fatalf("delete applier err = %v, want ErrApplierFailed", err)
	}
	if _, err := env.svc.GetRoute(ctx, "rt-1"); err != nil {
		t.Fatalf("route missing after failed delete: %v", err)
	}
	env.applier.rmRouteErr = nil

	// Successful delete.
	if err := env.svc.DeleteRoute(ctx, "rt-1", "apr-del", "admin"); err != nil {
		t.Fatalf("DeleteRoute: %v", err)
	}
	if _, err := env.svc.GetRoute(ctx, "rt-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	if err := env.svc.DeleteRoute(ctx, "rt-missing", "apr-del", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing delete = %v, want ErrNotFound", err)
	}

	var evCount int
	if err := env.store.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicEdgeRouteUpdated).Scan(&evCount); err != nil || evCount < 3 {
		t.Fatalf("expected >=3 route outbox events, got %d (%v)", evCount, err)
	}
	rep, err := env.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit verify failed: %+v %v", rep, err)
	}
}

func TestDNSRecordsLifecycleTiersCheckpointsAndFailures(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Offline module fails closed.
	env.caller.setOffline(true)
	if _, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-1", ProjectID: "proj-1", Zone: "example.test", Name: "app",
		RecordType: "A", Value: "192.0.2.10", TTLSeconds: 300, Actor: "admin",
	}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline dns upsert = %v, want ErrModuleUnavailable", err)
	}
	env.caller.setOffline(false)

	// Invalid TXT with proxied=true rejected without echoing value.
	secretLike := "txt-secret-" + "998877"
	if _, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-bad", ProjectID: "proj-1", Zone: "example.test", Name: "v",
		RecordType: "TXT", Value: secretLike, Proxied: true, Actor: "admin",
	}); !errors.Is(err, ErrValidationFailed) || strings.Contains(err.Error(), secretLike) {
		t.Fatalf("invalid dns err = %v", err)
	}

	// Disabled mode when applier offline.
	env.applier.available = false
	dis, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-1", ProjectID: "proj-1", Zone: "example.test", Name: "app",
		RecordType: "A", Value: "192.0.2.10", TTLSeconds: 300, ApprovalID: "apr-1", Actor: "admin",
	})
	if err != nil || dis.CurrentStatus != "disabled" {
		t.Fatalf("disabled dns = %+v %v", dis, err)
	}

	// Online applier failure records failed.
	env.applier.available = true
	env.applier.applyDNSErr = errors.New("dns provider timeout")
	if _, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-fail", ProjectID: "proj-1", Zone: "example.test", Name: "f",
		RecordType: "A", Value: "192.0.2.11", TTLSeconds: 300, ApprovalID: "apr-2", Actor: "admin",
	}); !errors.Is(err, ErrApplierFailed) {
		t.Fatalf("dns applier err = %v, want ErrApplierFailed", err)
	}
	env.applier.applyDNSErr = nil

	// Online apply succeeds.
	app, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-1", ProjectID: "proj-1", Zone: "example.test", Name: "app",
		RecordType: "A", Value: "198.51.100.10", TTLSeconds: 300, Proxied: true, ApprovalID: "apr-3", Actor: "admin",
	})
	if err != nil || app.CurrentStatus != "applied" || !app.Proxied {
		t.Fatalf("applied dns = %+v %v", app, err)
	}
	list, err := env.svc.ListDNSRecords(ctx, "proj-1", "example.test", 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListDNSRecords = %+v %v", list, err)
	}

	// Delete applied DNS offline fails closed.
	env.applier.available = false
	if err := env.svc.DeleteDNSRecord(ctx, "dns-1", "apr-del", "admin"); !errors.Is(err, ErrApplierUnavailable) {
		t.Fatalf("delete dns offline = %v, want ErrApplierUnavailable", err)
	}
	env.applier.available = true

	// Delete removes record and emits event.
	if err := env.svc.DeleteDNSRecord(ctx, "dns-1", "apr-del", "admin"); err != nil {
		t.Fatalf("DeleteDNSRecord: %v", err)
	}
	if _, err := env.svc.GetDNSRecord(ctx, "dns-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after dns delete, got %v", err)
	}

	var evCount int
	if err := env.store.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicEdgeDNSChanged).Scan(&evCount); err != nil || evCount < 3 {
		t.Fatalf("expected >=3 dns outbox events, got %d (%v)", evCount, err)
	}
}

func TestRouteAndDNSExtraErrorPaths(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if !isConflictErr(ErrConflict) || isConflictErr(ErrNotFound) {
		t.Fatal("unexpected isConflictErr behavior")
	}
	if got := shaPrefix("abc"); got != "abc" {
		t.Fatalf("shaPrefix short = %q", got)
	}
	if err := validationErr(nil); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("validationErr(nil) = %v", err)
	}
	if _, err := env.svc.GetRoute(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetRoute bad id = %v", err)
	}
	if _, err := env.svc.GetDNSRecord(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetDNSRecord bad id = %v", err)
	}
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{Actor: "bad\nactor"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpsertRoute bad actor = %v", err)
	}
	if _, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{Actor: "bad\nactor"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpsertDNSRecord bad actor = %v", err)
	}
	if err := env.svc.DeleteRoute(ctx, "bad id", "", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteRoute bad id = %v", err)
	}
	if err := env.svc.DeleteRoute(ctx, "rt-1", "", "bad\nactor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteRoute bad actor = %v", err)
	}
	env.caller.setOffline(true)
	if err := env.svc.DeleteRoute(ctx, "rt-1", "", "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("DeleteRoute offline = %v", err)
	}
	if err := env.svc.DeleteDNSRecord(ctx, "dns-1", "", "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("DeleteDNSRecord offline = %v", err)
	}
	env.caller.setOffline(false)

	if err := env.svc.DeleteDNSRecord(ctx, "bad id", "", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteDNSRecord bad id = %v", err)
	}
	if err := env.svc.DeleteDNSRecord(ctx, "dns-1", "", "bad\nactor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteDNSRecord bad actor = %v", err)
	}
	if err := env.svc.DeleteDNSRecord(ctx, "dns-missing", "", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteDNSRecord missing = %v", err)
	}

	// Checkpoint failure on DNS upsert and delete + applier failure on DNS delete.
	env.checkpoints.err = errors.New("chk err")
	if _, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-chk", ProjectID: "proj-1", Zone: "example.test", Name: "c",
		RecordType: "A", Value: "192.0.2.5", TTLSeconds: 300, ApprovalID: "apr-1", Actor: "admin",
	}); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("DNS upsert chk err = %v", err)
	}
	env.checkpoints.err = nil

	if _, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-u", ProjectID: "proj-1", Zone: "example.test", Name: "u",
		RecordType: "A", Value: "192.0.2.5", TTLSeconds: 300, ApprovalID: "apr-1", Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	// Update existing DNS record (exercises previous_record path).
	if _, err := env.svc.UpsertDNSRecord(ctx, DNSRecordUpsertInput{
		RecordID: "dns-u", ProjectID: "proj-1", Zone: "example.test", Name: "u",
		RecordType: "A", Value: "192.0.2.6", TTLSeconds: 600, ApprovalID: "apr-2", Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeleteDNSRecord(ctx, "dns-u", "", "admin"); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("DNS delete no approval = %v", err)
	}
	env.checkpoints.err = errors.New("chk err")
	if err := env.svc.DeleteDNSRecord(ctx, "dns-u", "apr-del", "admin"); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("DNS delete chk err = %v", err)
	}
	env.checkpoints.err = nil
	env.applier.rmDNSErr = errors.New("rm fail")
	if err := env.svc.DeleteDNSRecord(ctx, "dns-u", "apr-del", "admin"); !errors.Is(err, ErrApplierFailed) {
		t.Fatalf("DNS delete rm err = %v", err)
	}
	env.applier.rmDNSErr = nil
	// Route delete checkpoint error.
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-chk", ProjectID: "proj-1", Domain: "chk.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "internal_only", Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	env.checkpoints.err = errors.New("chk err")
	if err := env.svc.DeleteRoute(ctx, "rt-chk", "apr-del", "admin"); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("route delete chk err = %v", err)
	}
}

func TestRouteAndDNSGoldfishRegressions(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Pre-validate approval_id and node_id bounds/controls before applier calls.
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-v", ProjectID: "proj-1", Domain: "v.example.test",
		UpstreamService: "web", UpstreamPort: 8080, ApprovalID: strings.Repeat("a", 129), Actor: "admin",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("oversized approval_id = %v", err)
	}
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-v", ProjectID: "proj-1", Domain: "v.example.test",
		UpstreamService: "web", UpstreamPort: 8080, NodeID: strings.Repeat("n", 65), Actor: "admin",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("oversized node_id = %v", err)
	}

	// plan.Noop == true short-circuits without extra checkpoint/apply/event churn.
	in := RouteUpsertInput{
		RouteID: "rt-noop", ProjectID: "proj-1", Domain: "noop.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "internal_only", Actor: "admin",
	}
	if _, err := env.svc.UpsertRoute(ctx, in); err != nil {
		t.Fatal(err)
	}
	chkBefore := env.checkpoints.calls
	appBefore := len(env.applier.appliedRoutes)
	var evBefore int
	_ = env.store.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicEdgeRouteUpdated).Scan(&evBefore)

	if _, err := env.svc.UpsertRoute(ctx, in); err != nil {
		t.Fatal(err)
	}
	var evAfter int
	_ = env.store.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicEdgeRouteUpdated).Scan(&evAfter)
	if env.checkpoints.calls != chkBefore || len(env.applier.appliedRoutes) != appBefore || evAfter != evBefore {
		t.Fatalf("noop caused churn: chk %d->%d app %d->%d ev %d->%d", chkBefore, env.checkpoints.calls, appBefore, len(env.applier.appliedRoutes), evBefore, evAfter)
	}

	// DNS plan.Noop short-circuit.
	din := DNSRecordUpsertInput{
		RecordID: "dns-noop", ProjectID: "proj-1", Zone: "example.test", Name: "noop",
		RecordType: "A", Value: "192.0.2.50", TTLSeconds: 300, ApprovalID: "apr-1", Actor: "admin",
	}
	if _, err := env.svc.UpsertDNSRecord(ctx, din); err != nil {
		t.Fatal(err)
	}
	dChkBefore := env.checkpoints.calls
	dAppBefore := len(env.applier.appliedDNS)
	if _, err := env.svc.UpsertDNSRecord(ctx, din); err != nil {
		t.Fatal(err)
	}
	if env.checkpoints.calls != dChkBefore || len(env.applier.appliedDNS) != dAppBefore {
		t.Fatal("dns noop caused churn")
	}

	// Post-apply DB UNIQUE(domain, path_prefix) conflict triggers compensating RemoveRoute + audit.
	rmBefore := len(env.applier.removedRoutes)
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-dup-dom", ProjectID: "proj-1", Domain: "noop.example.test",
		UpstreamService: "web", UpstreamPort: 8080, TLSMode: "internal_only", Actor: "admin",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup domain commit = %v, want ErrConflict", err)
	}
	if len(env.applier.removedRoutes) != rmBefore+1 || env.applier.removedRoutes[len(env.applier.removedRoutes)-1] != "rt-dup-dom" {
		t.Fatalf("expected compensating RemoveRoute, got %v", env.applier.removedRoutes)
	}

	// Secret-scrubbed, truncated delete applier error emits error audit entry.
	secret := "del-secret-" + "55667788"
	if err := env.vault.Set(ctx, VaultPurposeProjectSecrets, "proj-1", "DEL_TOK", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	env.applier.rmRouteErr = errors.New("fail " + secret + " " + strings.Repeat("z", 300))
	err := env.svc.DeleteRoute(ctx, "rt-noop", "apr-del", "admin")
	env.applier.rmRouteErr = nil
	if !errors.Is(err, ErrApplierFailed) || strings.Contains(err.Error(), secret) || len(err.Error()) > 270 {
		t.Fatalf("delete error not scrubbed/truncated: %v", err)
	}
}

func TestRouteNodeChangeConflictAndDeleteApprovalValidation(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-pinned", ProjectID: "proj-1", NodeID: "node-1",
		Domain: "pinned.example.test", UpstreamService: "web", UpstreamPort: 8080,
		TLSMode: "internal_only", Actor: "admin",
	}); err != nil {
		t.Fatalf("seed pinned route: %v", err)
	}
	if _, err := env.svc.UpsertRoute(ctx, RouteUpsertInput{
		RouteID: "rt-pinned", ProjectID: "proj-1", NodeID: "node-2",
		Domain: "pinned.example.test", UpstreamService: "web", UpstreamPort: 8080,
		TLSMode: "internal_only", ApprovalID: "apr-move", Actor: "admin",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("node_id change on applied route = %v, want ErrConflict", err)
	}

	if err := env.svc.DeleteRoute(ctx, "rt-pinned", "bad\napr", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteRoute control char approvalID = %v, want ErrInvalidInput", err)
	}
	if err := env.svc.DeleteRoute(ctx, "rt-pinned", strings.Repeat("a", 129), "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteRoute long approvalID = %v, want ErrInvalidInput", err)
	}
	if err := env.svc.DeleteDNSRecord(ctx, "dns-1", "bad\napr", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteDNSRecord control char approvalID = %v, want ErrInvalidInput", err)
	}
	if err := env.svc.DeleteDNSRecord(ctx, "dns-1", strings.Repeat("a", 129), "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteDNSRecord long approvalID = %v, want ErrInvalidInput", err)
	}
}
