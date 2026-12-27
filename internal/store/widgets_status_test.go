package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := OpenDataDir(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func sampleWidget(id string, now time.Time) WidgetItemRecord {
	return WidgetItemRecord{
		ID: id, Title: "Tile " + id, URL: "https://" + id + ".example.com/", Icon: "server", Category: "ops",
		SortOrder: 1, OpenMode: "new_tab", AuthHint: "none", CheckKind: "http",
		CheckURL: "https://" + id + ".example.com/healthz", CheckExpectedStatus: 200, CheckTimeoutMS: 3000,
		CheckIntervalS: 60, Roles: nil, CreatedAt: now, UpdatedAt: now,
	}
}

func TestWidgetItemsCRUDImportCapacityAndPingCascade(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	if err := st.InsertWidgetItem(ctx, sampleWidget("alpha", now), 2); err != nil {
		t.Fatalf("insert alpha: %v", err)
	}
	if err := st.InsertWidgetItem(ctx, sampleWidget("alpha", now), 2); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if err := st.InsertWidgetItem(ctx, sampleWidget("beta", now), 2); err != nil {
		t.Fatalf("insert beta: %v", err)
	}
	if err := st.InsertWidgetItem(ctx, sampleWidget("gamma", now), 2); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}

	got, err := st.GetWidgetItem(ctx, "alpha")
	if err != nil || got.Title != "Tile alpha" || got.Roles == nil || len(got.Roles) != 0 || got.TenantID != "default" {
		t.Fatalf("unexpected GetWidgetItem: %+v (%v)", got, err)
	}
	if _, err := st.GetWidgetItem(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	got.Title = "Alpha Renamed"
	got.Roles = []string{"operator"}
	got.UpdatedAt = now.Add(time.Minute)
	if err := st.UpdateWidgetItem(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	reread, _ := st.GetWidgetItem(ctx, "alpha")
	if reread.Title != "Alpha Renamed" || len(reread.Roles) != 1 || !reread.CreatedAt.Equal(now) {
		t.Fatalf("update not persisted: %+v", reread)
	}
	if err := st.UpdateWidgetItem(ctx, sampleWidget("missing", now)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on update, got %v", err)
	}

	// Atomic import: an import exceeding capacity rolls back completely.
	if err := st.ImportWidgetItems(ctx, []WidgetItemRecord{sampleWidget("gamma", now), sampleWidget("delta", now)}, 3); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded on import, got %v", err)
	}
	list, _ := st.ListWidgetItems(ctx)
	if len(list) != 2 {
		t.Fatalf("expected rollback to keep 2 items, got %d", len(list))
	}
	upd := sampleWidget("beta", now)
	upd.Title = "Beta Imported"
	if err := st.ImportWidgetItems(ctx, []WidgetItemRecord{upd, sampleWidget("gamma", now)}, 3); err != nil {
		t.Fatalf("import: %v", err)
	}
	list, _ = st.ListWidgetItems(ctx)
	if len(list) != 3 {
		t.Fatalf("expected 3 items after import, got %d", len(list))
	}
	if b, _ := st.GetWidgetItem(ctx, "beta"); b.Title != "Beta Imported" {
		t.Fatalf("import upsert not applied: %+v", b)
	}

	ping := WidgetPingRecord{ItemID: "alpha", State: "online", HTTPStatus: 200, LatencyMS: 12, CheckedAt: now.Format(time.RFC3339), LastChangeAt: now.Format(time.RFC3339)}
	if err := st.UpsertWidgetPing(ctx, ping); err != nil {
		t.Fatalf("upsert ping: %v", err)
	}
	ping.State = "offline"
	ping.ErrorClass = "connect"
	if err := st.UpsertWidgetPing(ctx, ping); err != nil {
		t.Fatalf("upsert ping 2: %v", err)
	}
	pings, err := st.ListWidgetPings(ctx)
	if err != nil || pings["alpha"].State != "offline" || pings["alpha"].ErrorClass != "connect" {
		t.Fatalf("unexpected pings: %+v (%v)", pings, err)
	}
	if err := st.UpsertWidgetPing(ctx, WidgetPingRecord{ItemID: "nope", State: "online"}); err == nil {
		t.Fatal("expected foreign key violation for unknown item")
	}

	if err := st.DeleteWidgetItem(ctx, "alpha"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := st.DeleteWidgetItem(ctx, "alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second delete, got %v", err)
	}
	pings, _ = st.ListWidgetPings(ctx)
	if _, ok := pings["alpha"]; ok {
		t.Fatal("expected ping cache row to cascade on delete")
	}
}

func TestStatusPagesComponentsIncidentsAndCascade(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	page := StatusPageRecord{ID: "pg_1", Slug: "public", Title: "Public", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertStatusPage(ctx, page); err != nil {
		t.Fatalf("insert page: %v", err)
	}
	dup := page
	dup.ID = "pg_2"
	if err := st.InsertStatusPage(ctx, dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected slug conflict, got %v", err)
	}
	if err := st.UpdateStatusPageTitle(ctx, "pg_1", "Public Services", now); err != nil {
		t.Fatalf("rename page: %v", err)
	}
	if err := st.UpdateStatusPageTitle(ctx, "missing", "x", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	comps := []StatusComponentRecord{
		{ID: "c_b", PageID: "pg_1", Name: "Beta", SortOrder: 2, SourceKind: "manual", ManualState: "operational", ObservedState: "unknown", CreatedAt: now, UpdatedAt: now},
		{ID: "c_a", PageID: "pg_1", Name: "Alpha", SortOrder: 1, SourceKind: "health", SourceRef: "chk-1", ManualState: "unknown", ObservedState: "unknown", CreatedAt: now, UpdatedAt: now},
	}
	for _, c := range comps {
		if err := st.InsertStatusComponent(ctx, c); err != nil {
			t.Fatalf("insert component: %v", err)
		}
	}
	if err := st.InsertStatusComponent(ctx, comps[0]); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected component conflict, got %v", err)
	}
	if err := st.InsertStatusComponent(ctx, StatusComponentRecord{ID: "c_x", PageID: "nope", Name: "x", SourceKind: "manual", CreatedAt: now, UpdatedAt: now}); err == nil {
		t.Fatal("expected FK violation for unknown page")
	}

	got, err := st.GetStatusPageBySlug(ctx, "public")
	if err != nil || got.Title != "Public Services" || got.ComponentCount != 2 {
		t.Fatalf("unexpected page: %+v (%v)", got, err)
	}
	if _, err := st.GetStatusPageBySlug(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	pages, err := st.ListStatusPages(ctx)
	if err != nil || len(pages) != 1 {
		t.Fatalf("unexpected pages: %+v (%v)", pages, err)
	}

	list, err := st.ListStatusComponents(ctx, "pg_1")
	if err != nil || len(list) != 2 || list[0].ID != "c_a" {
		t.Fatalf("unexpected component order: %+v (%v)", list, err)
	}
	if err := st.SetHealthComponentObservedState(ctx, "c_a", "major_outage", now.Format(time.RFC3339)); err != nil {
		t.Fatalf("set observed: %v", err)
	}
	if err := st.SetHealthComponentObservedState(ctx, "c_b", "major_outage", now.Format(time.RFC3339)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("manual component must not accept observed state, got %v", err)
	}
	ca, _ := st.GetStatusComponent(ctx, "pg_1", "c_a")
	if ca.ObservedState != "major_outage" || ca.SourceRef != "chk-1" {
		t.Fatalf("unexpected component: %+v", ca)
	}
	ca.Name = "Alpha Renamed"
	ca.UpdatedAt = now.Add(time.Minute)
	if err := st.UpdateStatusComponent(ctx, ca); err != nil {
		t.Fatalf("update component: %v", err)
	}
	ca.PageID = "other"
	if err := st.UpdateStatusComponent(ctx, ca); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected page-scoped ErrNotFound, got %v", err)
	}
	if _, err := st.GetStatusComponent(ctx, "pg_1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := st.DeleteStatusComponent(ctx, "pg_1", "c_b"); err != nil {
		t.Fatalf("delete component: %v", err)
	}
	if err := st.DeleteStatusComponent(ctx, "pg_1", "c_b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	inc := StatusIncidentRecord{ID: "i_1", PageID: "pg_1", Title: "Degraded API", Body: "Investigating", Severity: "minor", State: "open", StartedAt: now.Format(time.RFC3339)}
	if err := st.InsertStatusIncident(ctx, inc); err != nil {
		t.Fatalf("insert incident: %v", err)
	}
	if err := st.InsertStatusIncident(ctx, inc); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected incident conflict, got %v", err)
	}
	inc2 := inc
	inc2.ID = "i_2"
	inc2.StartedAt = now.Add(time.Hour).Format(time.RFC3339)
	_ = st.InsertStatusIncident(ctx, inc2)
	inc.State, inc.ResolvedAt = "resolved", now.Add(30*time.Minute).Format(time.RFC3339)
	if err := st.UpdateStatusIncident(ctx, inc); err != nil {
		t.Fatalf("resolve incident: %v", err)
	}
	if err := st.UpdateStatusIncident(ctx, StatusIncidentRecord{ID: "zz", PageID: "pg_1", Severity: "minor", State: "open"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	gi, err := st.GetStatusIncident(ctx, "pg_1", "i_1")
	if err != nil || gi.State != "resolved" {
		t.Fatalf("unexpected incident: %+v (%v)", gi, err)
	}
	if _, err := st.GetStatusIncident(ctx, "pg_1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	incs, err := st.ListStatusIncidents(ctx, "pg_1")
	if err != nil || len(incs) != 2 || incs[0].ID != "i_2" {
		t.Fatalf("unexpected incident order: %+v (%v)", incs, err)
	}

	if err := st.DeleteStatusPage(ctx, "pg_1"); err != nil {
		t.Fatalf("delete page: %v", err)
	}
	if err := st.DeleteStatusPage(ctx, "pg_1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if left, _ := st.ListStatusComponents(ctx, "pg_1"); len(left) != 0 {
		t.Fatalf("expected cascade delete of components, got %d", len(left))
	}
	if left, _ := st.ListStatusIncidents(ctx, "pg_1"); len(left) != 0 {
		t.Fatalf("expected cascade delete of incidents, got %d", len(left))
	}
}

func TestMigration0004AppliesOnExistingP2cDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDBFilename)

	// Simulate a P2c database with only migrations 0001-0003 applied.
	all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var p2c []Migration
	for _, m := range all {
		if m.Version <= 3 {
			p2c = append(p2c, m)
		}
	}
	if len(p2c) != 3 || len(all) != LatestSchemaVersion || all[3].Name == "" || !strings.Contains(all[3].SQL, "widgets_items") {
		t.Fatalf("unexpected embedded migrations: %d total, %d p2c", len(all), len(p2c))
	}
	raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyMigrations(ctx, raw, p2c); err != nil {
		t.Fatalf("apply 0001-0003: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO projects (id, name, description, source, created_at, updated_at)
		VALUES ('legacy-one', 'Legacy', '', 'legacy', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`); err != nil {
		t.Fatalf("seed P2c row: %v", err)
	}
	_ = raw.Close()

	st, err := OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("open existing P2c DB: %v", err)
	}
	defer st.Close()
	applied, err := st.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[3].Version != 4 || applied[4].Version != 5 || applied[5].Version != 6 || applied[6].Version != 7 || applied[7].Version != 8 || applied[8].Version != 9 || applied[9].Version != 10 || applied[10].Version != 11 || applied[11].Version != 12 || applied[12].Version != 13 || applied[13].Version != 14 || applied[14].Version != 15 || applied[15].Version != 16 || applied[16].Version != 17 || applied[17].Version != 18 || applied[18].Version != 19 || applied[19].Version != 20 {
		t.Fatalf("expected 0004..0020 applied on existing DB, got %+v (%v)", applied, err)
	}
	var projects int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM projects`).Scan(&projects); err != nil || projects != 1 {
		t.Fatalf("expected existing P2c data preserved, got %d (%v)", projects, err)
	}
	if err := st.InsertWidgetItem(ctx, sampleWidget("after-upgrade", time.Now().UTC()), 0); err != nil {
		t.Fatalf("widgets_items usable after upgrade: %v", err)
	}
}

func TestWidgetsAndStatusStoreMethodsFailCleanlyOnClosedDatabase(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	w := sampleWidget("closed", now)
	page := StatusPageRecord{ID: "pg", Slug: "closed", Title: "Closed", CreatedAt: now, UpdatedAt: now}
	comp := StatusComponentRecord{ID: "c", PageID: "pg", Name: "C", SourceKind: "manual", CreatedAt: now, UpdatedAt: now}
	inc := StatusIncidentRecord{ID: "i", PageID: "pg", Title: "I", Severity: "minor", State: "open"}

	errs := map[string]error{
		"InsertWidgetItem":                st.InsertWidgetItem(ctx, w, 0),
		"InsertWidgetItemCapped":          st.InsertWidgetItem(ctx, w, 5),
		"ImportWidgetItems":               st.ImportWidgetItems(ctx, []WidgetItemRecord{w}, 5),
		"UpdateWidgetItem":                st.UpdateWidgetItem(ctx, w),
		"DeleteWidgetItem":                st.DeleteWidgetItem(ctx, "closed"),
		"UpsertWidgetPing":                st.UpsertWidgetPing(ctx, WidgetPingRecord{ItemID: "closed", State: "online"}),
		"InsertStatusPage":                st.InsertStatusPage(ctx, page),
		"UpdateStatusPageTitle":           st.UpdateStatusPageTitle(ctx, "pg", "x", now),
		"DeleteStatusPage":                st.DeleteStatusPage(ctx, "pg"),
		"InsertStatusComponent":           st.InsertStatusComponent(ctx, comp),
		"UpdateStatusComponent":           st.UpdateStatusComponent(ctx, comp),
		"DeleteStatusComponent":           st.DeleteStatusComponent(ctx, "pg", "c"),
		"SetHealthComponentObservedState": st.SetHealthComponentObservedState(ctx, "c", "operational", ""),
		"InsertStatusIncident":            st.InsertStatusIncident(ctx, inc),
		"UpdateStatusIncident":            st.UpdateStatusIncident(ctx, inc),
	}
	_, errs["GetWidgetItem"] = st.GetWidgetItem(ctx, "closed")
	_, errs["ListWidgetItems"] = st.ListWidgetItems(ctx)
	_, errs["ListWidgetPings"] = st.ListWidgetPings(ctx)
	_, errs["GetStatusPageBySlug"] = st.GetStatusPageBySlug(ctx, "closed")
	_, errs["ListStatusPages"] = st.ListStatusPages(ctx)
	_, errs["GetStatusComponent"] = st.GetStatusComponent(ctx, "pg", "c")
	_, errs["ListStatusComponents"] = st.ListStatusComponents(ctx, "pg")
	_, errs["GetStatusIncident"] = st.GetStatusIncident(ctx, "pg", "i")
	_, errs["ListStatusIncidents"] = st.ListStatusIncidents(ctx, "pg")
	for name, gotErr := range errs {
		if gotErr == nil || errors.Is(gotErr, ErrNotFound) {
			t.Fatalf("%s on closed DB expected a database error, got %v", name, gotErr)
		}
	}
}

func TestWidgetImportCapacityCountIgnoresUpdatedRowsAndRolesDefault(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Now().UTC()
	// Re-importing the same IDs updates in place and never trips the ceiling.
	batch := []WidgetItemRecord{sampleWidget("one", now), sampleWidget("two", now)}
	for i := 0; i < 2; i++ {
		if err := st.ImportWidgetItems(ctx, batch, 2); err != nil {
			t.Fatalf("import round %d: %v", i, err)
		}
	}
	// Legacy rows with an empty roles_json still decode to a non-nil empty slice.
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE widgets_items SET roles_json = '' WHERE id = 'one'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE widgets_items SET roles_json = 'null' WHERE id = 'two'`); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListWidgetItems(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("list: %+v (%v)", items, err)
	}
	for _, it := range items {
		if it.Roles == nil || len(it.Roles) != 0 {
			t.Fatalf("expected empty non-nil roles for %s, got %#v", it.ID, it.Roles)
		}
	}
	// Tenant defaults to "default" and explicit tenants are preserved.
	tenantRec := sampleWidget("tenant", now)
	tenantRec.TenantID = "acme"
	if err := st.InsertWidgetItem(ctx, tenantRec, 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetWidgetItem(ctx, "tenant"); got.TenantID != "acme" {
		t.Fatalf("expected explicit tenant, got %q", got.TenantID)
	}
	tenantPage := StatusPageRecord{ID: "pg_t", TenantID: "acme", Slug: "tenant", Title: "T", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertStatusPage(ctx, tenantPage); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetStatusPageBySlug(ctx, "tenant"); got.TenantID != "acme" {
		t.Fatalf("expected explicit page tenant, got %q", got.TenantID)
	}
}
