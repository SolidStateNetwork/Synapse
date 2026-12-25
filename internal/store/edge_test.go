package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func sampleEdgeAdapter(id, kind string) EdgeAdapterTargetRecord {
	return EdgeAdapterTargetRecord{
		ID: id, Name: "Adapter " + id, Kind: kind, AuthScheme: "bearer",
		Enabled: true, LastSummaryJSON: `{"version":"1.0"}`,
		CreatedAt: "2026-12-25T08:00:00Z", UpdatedAt: "2026-12-25T08:00:00Z",
	}
}

func sampleEdgeRoute(id, projectID, domain, pathPrefix string) EdgeRouteRecord {
	return EdgeRouteRecord{
		ID: id, ProjectID: projectID, Domain: domain, PathPrefix: pathPrefix,
		UpstreamService: "app-web", UpstreamPort: 8080, TLSMode: "auto_tls",
		AutonomyTier: "TIER_2_WORKSPACE_JAIL", ApprovalID: "apr-1", CheckpointID: "chk-1",
		PlanSHA256: strings.Repeat("a", 64), CurrentStatus: "applied",
		StatusReason: "route committed", Source: "native",
		CreatedAt: "2026-12-25T08:00:00Z", UpdatedAt: "2026-12-25T08:00:00Z",
	}
}

func sampleEdgeDNS(id, projectID, zone, name, recType, value string) EdgeDNSRecord {
	return EdgeDNSRecord{
		ID: id, ProjectID: projectID, Zone: zone, Name: name, RecordType: recType,
		Value: value, TTLSeconds: 300, AutonomyTier: "TIER_2_WORKSPACE_JAIL",
		ApprovalID: "apr-dns-1", CheckpointID: "chk-dns-1", PlanSHA256: strings.Repeat("b", 64),
		CurrentStatus: "applied", StatusReason: "dns committed",
		CreatedAt: "2026-12-25T08:00:00Z", UpdatedAt: "2026-12-25T08:00:00Z",
	}
}

func sampleEdgeCert(id, projectID, domain, monitorID string) EdgeCertificateRecord {
	return EdgeCertificateRecord{
		ID: id, ProjectID: projectID, Domain: domain, MonitorID: monitorID,
		NotAfter: "2027-03-01T00:00:00Z", AutoRenew: true, State: "healthy", DaysLeft: 65,
		LastRenewedAt: "2026-12-01T00:00:00Z", LastEvaluatedAt: "2026-12-25T08:00:00Z",
		Source: "manual", CreatedAt: "2026-12-25T08:00:00Z", UpdatedAt: "2026-12-25T08:00:00Z",
	}
}

func TestEdgeAdapterTargetsCRUDAndProbe(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Empty list must return non-nil slice.
	empty, err := st.ListEdgeAdapterTargets(ctx, "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("ListEdgeAdapterTargets empty = %#v, %v; want non-nil []", empty, err)
	}

	adp := sampleEdgeAdapter("adp-1", "traefik")
	if err := st.CreateEdgeAdapterTarget(ctx, adp); err != nil {
		t.Fatalf("CreateEdgeAdapterTarget: %v", err)
	}
	if err := st.CreateEdgeAdapterTarget(ctx, adp); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateEdgeAdapterTarget = %v, want ErrConflict", err)
	}

	got, err := st.GetEdgeAdapterTarget(ctx, "adp-1")
	if err != nil {
		t.Fatalf("GetEdgeAdapterTarget: %v", err)
	}
	if got.TenantID != "default" || got.NodeID != "local-node" || !got.Enabled || got.LastReachable {
		t.Fatalf("unexpected adapter defaults: %+v", got)
	}
	if _, err := st.GetEdgeAdapterTarget(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing GetEdgeAdapterTarget = %v, want ErrNotFound", err)
	}

	if err := st.UpdateEdgeAdapterProbeResult(ctx, "adp-1", true, "", `{"routers":4}`, "2026-12-25T08:05:00Z"); err != nil {
		t.Fatalf("UpdateEdgeAdapterProbeResult: %v", err)
	}
	if err := st.UpdateEdgeAdapterProbeResult(ctx, "missing", false, "timeout", "", "2026-12-25T08:05:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing probe update = %v, want ErrNotFound", err)
	}

	// Config update must preserve probe result fields and created_at.
	upd := got
	upd.Name = "Traefik Primary"
	upd.AuthScheme = "basic"
	upd.Enabled = false
	upd.UpdatedAt = "2026-12-25T08:06:00Z"
	if err := st.UpdateEdgeAdapterTarget(ctx, upd); err != nil {
		t.Fatalf("UpdateEdgeAdapterTarget: %v", err)
	}
	got, err = st.GetEdgeAdapterTarget(ctx, "adp-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Traefik Primary" || got.AuthScheme != "basic" || got.Enabled || !got.LastReachable || got.LastSummaryJSON != `{"routers":4}` {
		t.Fatalf("unexpected updated adapter: %+v", got)
	}
	if err := st.UpdateEdgeAdapterTarget(ctx, sampleEdgeAdapter("missing", "traefik")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing UpdateEdgeAdapterTarget = %v, want ErrNotFound", err)
	}

	if err := st.CreateEdgeAdapterTarget(ctx, sampleEdgeAdapter("adp-2", "netbird")); err != nil {
		t.Fatal(err)
	}
	filtered, err := st.ListEdgeAdapterTargets(ctx, "netbird", 999)
	if err != nil || len(filtered) != 1 || filtered[0].ID != "adp-2" {
		t.Fatalf("filtered ListEdgeAdapterTargets = %+v, %v", filtered, err)
	}
	limited, err := st.ListEdgeAdapterTargets(ctx, "", 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limited ListEdgeAdapterTargets = %+v, %v", limited, err)
	}

	if err := st.DeleteEdgeAdapterTarget(ctx, "adp-2"); err != nil {
		t.Fatalf("DeleteEdgeAdapterTarget: %v", err)
	}
	if err := st.DeleteEdgeAdapterTarget(ctx, "adp-2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteEdgeAdapterTarget = %v, want ErrNotFound", err)
	}

	// Capacity cap enforcement (50 total).
	for i := 0; i < MaxEdgeAdapterTargets-1; i++ {
		if err := st.CreateEdgeAdapterTarget(ctx, sampleEdgeAdapter(fmt.Sprintf("cap-%02d", i), "adguard")); err != nil {
			t.Fatalf("cap insert %d: %v", i, err)
		}
	}
	if err := st.CreateEdgeAdapterTarget(ctx, sampleEdgeAdapter("cap-overflow", "adguard")); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("overflow adapter = %v, want ErrCapacityExceeded", err)
	}
}

func TestEdgeRoutesTransactionalCRUDAndRollback(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	empty, err := st.ListEdgeRoutes(ctx, "", -1)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("ListEdgeRoutes empty = %#v, %v; want non-nil []", empty, err)
	}

	sentinelErr := errors.New("publish failed")
	r1 := sampleEdgeRoute("rt-1", "proj-1", "app.example.test", "")
	r1.Source = ""
	if _, err := st.CommitEdgeRouteTx(ctx, r1, func(tx *sql.Tx) error {
		return sentinelErr
	}); !errors.Is(err, sentinelErr) {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if _, err := st.GetEdgeRoute(ctx, "rt-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("route persisted despite rollback: %v", err)
	}

	// Commit new route with defaulted path_prefix, tenant_id, node_id, source.
	committed, err := st.CommitEdgeRouteTx(ctx, r1, func(tx *sql.Tx) error {
		var cnt int
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM edge_routes WHERE id='rt-1'`).Scan(&cnt)
	})
	if err != nil {
		t.Fatalf("CommitEdgeRouteTx: %v", err)
	}
	if committed.PathPrefix != "/" || committed.TenantID != "default" || committed.NodeID != "local-node" || committed.Source != "native" {
		t.Fatalf("unexpected route defaults: %+v", committed)
	}

	// Upsert preserves created_at.
	r1Upd := committed
	r1Upd.UpstreamPort = 9090
	r1Upd.StripPrefix = true
	r1Upd.CreatedAt = "2099-01-01T00:00:00Z"
	r1Upd.UpdatedAt = "2026-12-25T08:10:00Z"
	gotUpd, err := st.CommitEdgeRouteTx(ctx, r1Upd, nil)
	if err != nil {
		t.Fatalf("upsert CommitEdgeRouteTx: %v", err)
	}
	if gotUpd.CreatedAt != r1.CreatedAt || gotUpd.UpstreamPort != 9090 || !gotUpd.StripPrefix {
		t.Fatalf("unexpected upserted route: %+v", gotUpd)
	}

	// UNIQUE(domain, path_prefix) conflict maps to ErrConflict.
	dup := sampleEdgeRoute("rt-dup", "proj-1", "app.example.test", "/")
	if _, err := st.CommitEdgeRouteTx(ctx, dup, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate domain+path = %v, want ErrConflict", err)
	}

	// Filter & limit clamping.
	if _, err := st.CommitEdgeRouteTx(ctx, sampleEdgeRoute("rt-2", "proj-2", "api.example.test", "/v1"), nil); err != nil {
		t.Fatal(err)
	}
	proj1, err := st.ListEdgeRoutes(ctx, "proj-1", 999)
	if err != nil || len(proj1) != 1 || proj1[0].ID != "rt-1" {
		t.Fatalf("ListEdgeRoutes proj-1 = %+v, %v", proj1, err)
	}

	// Delete rollback keeps record.
	if _, err := st.DeleteEdgeRouteTx(ctx, "rt-2", func(tx *sql.Tx) error { return sentinelErr }); !errors.Is(err, sentinelErr) {
		t.Fatalf("delete rollback = %v, want sentinelErr", err)
	}
	if _, err := st.GetEdgeRoute(ctx, "rt-2"); err != nil {
		t.Fatalf("route missing after delete rollback: %v", err)
	}
	deleted, err := st.DeleteEdgeRouteTx(ctx, "rt-2", nil)
	if err != nil || deleted.ID != "rt-2" {
		t.Fatalf("DeleteEdgeRouteTx = %+v, %v", deleted, err)
	}
	if _, err := st.DeleteEdgeRouteTx(ctx, "rt-2", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteEdgeRouteTx = %v, want ErrNotFound", err)
	}

	// Capacity cap enforcement (200 total).
	for i := 0; i < MaxEdgeRoutes-1; i++ {
		rt := sampleEdgeRoute(fmt.Sprintf("rcap-%03d", i), "proj-cap", fmt.Sprintf("s%03d.example.test", i), "/")
		if _, err := st.CommitEdgeRouteTx(ctx, rt, nil); err != nil {
			t.Fatalf("route cap %d: %v", i, err)
		}
	}
	if _, err := st.CommitEdgeRouteTx(ctx, sampleEdgeRoute("rcap-over", "proj-cap", "over.example.test", "/"), nil); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("route overflow = %v, want ErrCapacityExceeded", err)
	}
}

func TestEdgeDNSRecordsTransactionalCRUDAndRollback(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	empty, err := st.ListEdgeDNSRecords(ctx, "", "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("ListEdgeDNSRecords empty = %#v, %v; want non-nil []", empty, err)
	}

	sentinelErr := errors.New("dns publish failed")
	d1 := sampleEdgeDNS("dns-1", "proj-1", "example.test", "app", "A", "192.0.2.10")
	if _, err := st.CommitEdgeDNSRecordTx(ctx, d1, func(tx *sql.Tx) error { return sentinelErr }); !errors.Is(err, sentinelErr) {
		t.Fatalf("dns rollback = %v, want sentinelErr", err)
	}
	if _, err := st.GetEdgeDNSRecord(ctx, "dns-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dns row persisted despite rollback: %v", err)
	}

	committed, err := st.CommitEdgeDNSRecordTx(ctx, d1, nil)
	if err != nil || committed.TenantID != "default" {
		t.Fatalf("CommitEdgeDNSRecordTx = %+v, %v", committed, err)
	}
	d1Upd := committed
	d1Upd.Value = "198.51.100.20"
	d1Upd.Proxied = true
	d1Upd.CreatedAt = "2099-01-01T00:00:00Z"
	d1Upd.UpdatedAt = "2026-12-25T08:11:00Z"
	gotUpd, err := st.CommitEdgeDNSRecordTx(ctx, d1Upd, nil)
	if err != nil || gotUpd.CreatedAt != d1.CreatedAt || !gotUpd.Proxied || gotUpd.Value != "198.51.100.20" {
		t.Fatalf("dns upsert = %+v, %v", gotUpd, err)
	}

	if _, err := st.CommitEdgeDNSRecordTx(ctx, sampleEdgeDNS("dns-2", "proj-2", "other.test", "txt", "TXT", "v=test"), nil); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListEdgeDNSRecords(ctx, "proj-1", "example.test", 999)
	if err != nil || len(list) != 1 || list[0].ID != "dns-1" {
		t.Fatalf("filtered ListEdgeDNSRecords = %+v, %v", list, err)
	}

	if _, err := st.DeleteEdgeDNSRecordTx(ctx, "dns-2", func(tx *sql.Tx) error { return sentinelErr }); !errors.Is(err, sentinelErr) {
		t.Fatalf("dns delete rollback = %v", err)
	}
	if _, err := st.GetEdgeDNSRecord(ctx, "dns-2"); err != nil {
		t.Fatalf("dns-2 missing after rollback: %v", err)
	}
	if _, err := st.DeleteEdgeDNSRecordTx(ctx, "dns-2", nil); err != nil {
		t.Fatalf("DeleteEdgeDNSRecordTx: %v", err)
	}
	if _, err := st.DeleteEdgeDNSRecordTx(ctx, "dns-2", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteEdgeDNSRecordTx = %v, want ErrNotFound", err)
	}

	for i := 0; i < MaxEdgeDNSRecords-1; i++ {
		rec := sampleEdgeDNS(fmt.Sprintf("dcap-%03d", i), "proj-cap", "example.test", fmt.Sprintf("h%03d", i), "A", "203.0.113.1")
		if _, err := st.CommitEdgeDNSRecordTx(ctx, rec, nil); err != nil {
			t.Fatalf("dns cap %d: %v", i, err)
		}
	}
	if _, err := st.CommitEdgeDNSRecordTx(ctx, sampleEdgeDNS("dcap-over", "proj-cap", "example.test", "over", "A", "203.0.113.2"), nil); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("dns overflow = %v, want ErrCapacityExceeded", err)
	}
}

func TestEdgeCertificatesCRUDMonitorEvalAndRenewal(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	empty, err := st.ListEdgeCertificates(ctx, "", "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("ListEdgeCertificates empty = %#v, %v; want non-nil []", empty, err)
	}
	if _, err := st.GetEdgeCertificateByMonitorID(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty monitor lookup = %v, want ErrNotFound", err)
	}

	c1 := sampleEdgeCert("cert-1", "proj-1", "app.example.test", "mon-1")
	c1.Source = ""
	saved, err := st.UpsertEdgeCertificate(ctx, c1)
	if err != nil || saved.Source != "manual" || saved.TenantID != "default" {
		t.Fatalf("UpsertEdgeCertificate = %+v, %v", saved, err)
	}

	// Update with empty last_renewed_at and changed created_at preserves both.
	c1Upd := saved
	c1Upd.LastRenewedAt = ""
	c1Upd.CreatedAt = "2099-01-01T00:00:00Z"
	c1Upd.DaysLeft = 10
	c1Upd.State = "renewal_due"
	c1Upd.RenewRecommended = true
	c1Upd.UpdatedAt = "2026-12-25T08:12:00Z"
	saved2, err := st.UpsertEdgeCertificate(ctx, c1Upd)
	if err != nil {
		t.Fatal(err)
	}
	if saved2.CreatedAt != c1.CreatedAt || saved2.LastRenewedAt != c1.LastRenewedAt || !saved2.RenewRecommended {
		t.Fatalf("upsert did not preserve timestamps: %+v", saved2)
	}

	byMon, err := st.GetEdgeCertificateByMonitorID(ctx, "mon-1")
	if err != nil || byMon.ID != "cert-1" {
		t.Fatalf("GetEdgeCertificateByMonitorID = %+v, %v", byMon, err)
	}
	if _, err := st.GetEdgeCertificateByMonitorID(ctx, "mon-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing monitor = %v, want ErrNotFound", err)
	}

	// Batch evaluation rollback when one ID is missing.
	err = st.UpdateEdgeCertificateEvaluationsTx(ctx, []EdgeCertificateRecord{
		{ID: "cert-1", State: "critical", DaysLeft: 3, RenewRecommended: true, LastEvaluatedAt: "2026-12-25T08:15:00Z", UpdatedAt: "2026-12-25T08:15:00Z"},
		{ID: "cert-missing", State: "expired", DaysLeft: -1, RenewRecommended: true, LastEvaluatedAt: "2026-12-25T08:15:00Z", UpdatedAt: "2026-12-25T08:15:00Z"},
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("batch eval missing = %v, want ErrNotFound", err)
	}
	afterRollback, err := st.GetEdgeCertificate(ctx, "cert-1")
	if err != nil || afterRollback.State != "renewal_due" {
		t.Fatalf("batch eval did not rollback: %+v, %v", afterRollback, err)
	}

	if err := st.UpdateEdgeCertificateEvaluationsTx(ctx, []EdgeCertificateRecord{
		{ID: "cert-1", State: "critical", DaysLeft: 3, RenewRecommended: true, LastEvaluatedAt: "2026-12-25T08:16:00Z", UpdatedAt: "2026-12-25T08:16:00Z"},
	}); err != nil {
		t.Fatalf("UpdateEdgeCertificateEvaluationsTx: %v", err)
	}
	filtered, err := st.ListEdgeCertificates(ctx, "proj-1", "critical", 999)
	if err != nil || len(filtered) != 1 || filtered[0].DaysLeft != 3 {
		t.Fatalf("ListEdgeCertificates = %+v, %v", filtered, err)
	}

	// Renewal tx rollback and commit.
	sentinelErr := errors.New("renew event failed")
	renew := EdgeCertificateRecord{
		ID: "cert-1", NotAfter: "2027-06-01T00:00:00Z", State: "healthy", DaysLeft: 158,
		RenewRecommended: false, LastRenewedAt: "2026-12-25T08:20:00Z", LastEvaluatedAt: "2026-12-25T08:20:00Z", UpdatedAt: "2026-12-25T08:20:00Z",
	}
	if _, err := st.CommitEdgeCertificateRenewalTx(ctx, renew, func(tx *sql.Tx) error { return sentinelErr }); !errors.Is(err, sentinelErr) {
		t.Fatalf("renew rollback = %v, want sentinelErr", err)
	}
	if got, err := st.GetEdgeCertificate(ctx, "cert-1"); err != nil || got.State != "critical" {
		t.Fatalf("renew persisted despite rollback: %+v, %v", got, err)
	}
	renewed, err := st.CommitEdgeCertificateRenewalTx(ctx, renew, nil)
	if err != nil || renewed.State != "healthy" || renewed.NotAfter != renew.NotAfter || renewed.RenewRecommended {
		t.Fatalf("CommitEdgeCertificateRenewalTx = %+v, %v", renewed, err)
	}
	if _, err := st.CommitEdgeCertificateRenewalTx(ctx, sampleEdgeCert("missing", "", "m.example.test", ""), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing renew = %v, want ErrNotFound", err)
	}

	if err := st.DeleteEdgeCertificate(ctx, "cert-1"); err != nil {
		t.Fatalf("DeleteEdgeCertificate: %v", err)
	}
	if err := st.DeleteEdgeCertificate(ctx, "cert-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteEdgeCertificate = %v, want ErrNotFound", err)
	}

	for i := 0; i < MaxEdgeCertificates; i++ {
		if _, err := st.UpsertEdgeCertificate(ctx, sampleEdgeCert(fmt.Sprintf("ccap-%03d", i), "proj-cap", fmt.Sprintf("c%03d.example.test", i), "")); err != nil {
			t.Fatalf("cert cap %d: %v", i, err)
		}
	}
	if _, err := st.UpsertEdgeCertificate(ctx, sampleEdgeCert("ccap-over", "proj-cap", "over.example.test", "")); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("cert overflow = %v, want ErrCapacityExceeded", err)
	}
}
