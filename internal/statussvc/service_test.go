package statussvc

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestNewRequiresDependencies(t *testing.T) {
	env := newEnv(t)
	if _, err := New(Config{Audit: env.audit}); err == nil {
		t.Fatal("expected error without store")
	}
	if _, err := New(Config{Store: env.st}); err == nil {
		t.Fatal("expected error without audit")
	}
	var nilLogger *audit.Logger
	if _, err := New(Config{Store: env.st, Audit: nilLogger}); err == nil {
		t.Fatal("expected error with typed-nil audit")
	}
	var nilRuntime *fakeRuntime
	svc, err := New(Config{Store: env.st, Audit: env.audit, Runtime: nilRuntime})
	if err != nil {
		t.Fatal(err)
	}
	if svc.runtime != nil || svc.events != nil {
		t.Fatal("typed-nil runtime or nil events must normalize to nil")
	}
	if svc.ModuleAvailable(context.Background()) {
		t.Fatal("nil runtime must be unavailable")
	}
	if id := svc.newID("spg"); !regexp.MustCompile(`^spg_[0-9a-f]{12}$`).MatchString(id) {
		t.Fatalf("default id format: %q", id)
	}
	if formatTS(time.Time{}) != "" || formatTS(svc.now()) == "" {
		t.Fatal("formatTS must render only non-zero times")
	}
}

func TestPageCRUD(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	pages, err := env.svc.ListPages(ctx)
	if err != nil || pages == nil || len(pages) != 0 {
		t.Fatalf("empty list: %v %v (no seed data expected)", pages, err)
	}
	p := env.mustPage(t, "public", "  Public status  ")
	if p.Title != "Public status" || p.Slug != "public" || p.ID == "" || p.CreatedAt == "" {
		t.Fatalf("created page: %+v", p)
	}
	_, err = env.svc.CreatePage(ctx, testActor, PageInput{Slug: "public", Title: "Again"})
	wantErr(t, err, ErrExists)
	env.mustPage(t, "internal", "Internal")

	pages, err = env.svc.ListPages(ctx)
	if err != nil || len(pages) != 2 || pages[0].Slug != "internal" || pages[1].Slug != "public" {
		t.Fatalf("list: %+v %v", pages, err)
	}
	up, err := env.svc.UpdatePage(ctx, testActor, "public", PagePatch{Title: strPtr("Renamed")})
	if err != nil || up.Title != "Renamed" || up.Slug != "public" || up.UpdatedAt == p.UpdatedAt {
		t.Fatalf("update: %+v %v", up, err)
	}
	same, err := env.svc.UpdatePage(ctx, testActor, "public", PagePatch{})
	if err != nil || same.Title != "Renamed" {
		t.Fatalf("noop update: %+v %v", same, err)
	}
	_, err = env.svc.UpdatePage(ctx, testActor, "missing", PagePatch{Title: strPtr("X")})
	wantErr(t, err, ErrNotFound)
	_, err = env.svc.GetPage(ctx, "missing", RoleAdmin)
	wantErr(t, err, ErrNotFound)
	wantErr(t, env.svc.DeletePage(ctx, testActor, "missing"), ErrNotFound)
	if err := env.svc.DeletePage(ctx, testActor, "internal"); err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.GetPage(ctx, "internal", RoleAdmin)
	wantErr(t, err, ErrNotFound)
}

func TestDeletePageCascades(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "doomed", "Doomed")
	env.mustComponent(t, "doomed", ComponentInput{Name: "API"})
	if _, err := env.svc.CreateIncident(ctx, testActor, "doomed", IncidentInput{Title: "Down", Severity: "major"}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeletePage(ctx, testActor, "doomed"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"status_components", "status_public_incidents"} {
		var n int
		if err := env.st.ReaderDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s rows after cascade: %d %v", table, n, err)
		}
	}
	env.mustPage(t, "doomed", "Reborn")
	d, err := env.svc.GetPage(ctx, "doomed", RoleAdmin)
	if err != nil || len(d.Components) != 0 || len(d.Incidents) != 0 || d.Components == nil || d.Incidents == nil {
		t.Fatalf("recreated page detail: %+v %v", d, err)
	}
}

func TestComponentCRUDAndSourceRefVisibility(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	env.mustPage(t, "other", "Other")
	env.seedWidget(t, "tile-a", "online")
	c := env.mustComponent(t, "main", ComponentInput{Name: "Web", SortOrder: 2, SourceKind: "widget", SourceRef: "tile-a"})
	if c.SourceRef != "tile-a" || c.State != "operational" || c.SourceKind != "widget" {
		t.Fatalf("created component: %+v", c)
	}
	h := env.mustComponent(t, "main", ComponentInput{Name: "Health", SortOrder: 1, SourceKind: "health", SourceRef: "secret-host.invalid"})

	op, err := env.svc.GetPage(ctx, "main", "operator")
	if err != nil || len(op.Components) != 2 || op.Page.ComponentCount != 2 {
		t.Fatalf("operator view: %+v %v", op, err)
	}
	if op.Components[0].ID != h.ID {
		t.Fatalf("sort order not respected: %+v", op.Components)
	}
	for _, comp := range op.Components {
		if comp.SourceRef != "" {
			t.Fatalf("operator must not see source_ref: %+v", comp)
		}
	}
	adm, err := env.svc.GetPage(ctx, "main", RoleAdmin)
	if err != nil || adm.Components[0].SourceRef != "secret-host.invalid" || adm.Components[1].SourceRef != "tile-a" {
		t.Fatalf("admin view: %+v %v", adm, err)
	}

	// Switching kind without a new ref clears the old reference.
	up, err := env.svc.UpdateComponent(ctx, testActor, "main", c.ID, ComponentPatch{
		Name: strPtr("Web 2"), SortOrder: intPtr(9), SourceKind: strPtr("manual"), ManualState: strPtr("degraded"),
	})
	if err != nil || up.SourceKind != "manual" || up.SourceRef != "" || up.State != "degraded" || up.Name != "Web 2" || up.SortOrder != 9 {
		t.Fatalf("update: %+v %v", up, err)
	}
	up, err = env.svc.UpdateComponent(ctx, testActor, "main", c.ID, ComponentPatch{SourceKind: strPtr("widget"), SourceRef: strPtr("tile-a")})
	if err != nil || up.SourceRef != "tile-a" || up.State != "operational" {
		t.Fatalf("update back to widget: %+v %v", up, err)
	}
	up, err = env.svc.UpdateComponent(ctx, testActor, "main", h.ID, ComponentPatch{SourceRef: strPtr("check-2")})
	if err != nil || up.SourceRef != "check-2" || up.SourceKind != "health" {
		t.Fatalf("update health ref: %+v %v", up, err)
	}

	_, err = env.svc.UpdateComponent(ctx, testActor, "other", c.ID, ComponentPatch{})
	wantErr(t, err, ErrNotFound)
	_, err = env.svc.UpdateComponent(ctx, testActor, "missing", c.ID, ComponentPatch{})
	wantErr(t, err, ErrNotFound)
	_, err = env.svc.CreateComponent(ctx, testActor, "missing", ComponentInput{Name: "X"})
	wantErr(t, err, ErrNotFound)
	wantErr(t, env.svc.DeleteComponent(ctx, testActor, "other", c.ID), ErrNotFound)
	wantErr(t, env.svc.DeleteComponent(ctx, testActor, "missing", c.ID), ErrNotFound)
	if err := env.svc.DeleteComponent(ctx, testActor, "main", c.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, env.svc.DeleteComponent(ctx, testActor, "main", c.ID), ErrNotFound)
}

func TestStateResolution(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	pingCases := map[string]string{"online": "operational", "degraded": "degraded", "offline": "major_outage", "unknown": "unknown", "": "unknown"}
	ids := map[string]string{}
	i := 0
	for ping, want := range pingCases {
		i++
		tile := "tile-" + string(rune('a'+i))
		env.seedWidget(t, tile, ping)
		c := env.mustComponent(t, "main", ComponentInput{Name: "W " + tile, SourceKind: "widget", SourceRef: tile})
		ids[c.ID] = want
	}
	missing := env.mustComponent(t, "main", ComponentInput{Name: "Ghost", SourceKind: "widget", SourceRef: "no-such-tile"})
	ids[missing.ID] = "unknown"
	manual := env.mustComponent(t, "main", ComponentInput{Name: "Manual", ManualState: "partial_outage"})
	ids[manual.ID] = "partial_outage"
	health := env.mustComponent(t, "main", ComponentInput{Name: "Health", SourceKind: "health"})
	ids[health.ID] = "unknown"

	d, err := env.svc.GetPage(ctx, "main", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range d.Components {
		if c.State != ids[c.ID] {
			t.Errorf("component %s (%s): state %q, want %q", c.ID, c.SourceKind, c.State, ids[c.ID])
		}
		if c.SourceKind == "widget" && c.ObservedState != c.State {
			t.Errorf("widget observed_state %q != state %q", c.ObservedState, c.State)
		}
	}
	if err := env.st.SetHealthComponentObservedState(ctx, health.ID, "degraded", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := env.st.SetHealthComponentObservedState(ctx, health.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	d, _ = env.svc.GetPage(ctx, "main", RoleAdmin)
	for _, c := range d.Components {
		if c.ID == health.ID && (c.State != "unknown" || c.ObservedState != "unknown") {
			t.Fatalf("empty observed state must resolve to unknown: %+v", c)
		}
	}
	bogus := store.StatusComponentRecord{SourceKind: "manual", ManualState: "bogus"}
	if resolveState(bogus, nil) != "unknown" {
		t.Fatal("invalid manual state must resolve to unknown")
	}
}

func TestIncidentLifecycle(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	env.mustPage(t, "other", "Other")
	inc, err := env.svc.CreateIncident(ctx, testActor, "main", IncidentInput{Title: " Outage ", Body: " Investigating ", Severity: "major"})
	if err != nil || inc.State != "open" || inc.StartedAt == "" || inc.ResolvedAt != "" || inc.Title != "Outage" || inc.Body != "Investigating" {
		t.Fatalf("create: %+v %v", inc, err)
	}
	res, err := env.svc.UpdateIncident(ctx, testActor, "main", inc.ID, IncidentPatch{State: strPtr("resolved"), Body: strPtr("Fixed"), Severity: strPtr("minor"), Title: strPtr("Outage over")})
	if err != nil || res.State != "resolved" || res.ResolvedAt == "" || res.ResolvedAt <= res.StartedAt || res.Body != "Fixed" || res.Severity != "minor" {
		t.Fatalf("resolve: %+v %v", res, err)
	}
	again, err := env.svc.UpdateIncident(ctx, testActor, "main", inc.ID, IncidentPatch{State: strPtr("resolved")})
	if err != nil || again.ResolvedAt != res.ResolvedAt {
		t.Fatalf("resolving twice must keep resolved_at: %+v %v", again, err)
	}
	reopen, err := env.svc.UpdateIncident(ctx, testActor, "main", inc.ID, IncidentPatch{State: strPtr("open")})
	if err != nil || reopen.State != "open" || reopen.ResolvedAt != "" || reopen.StartedAt != inc.StartedAt {
		t.Fatalf("reopen: %+v %v", reopen, err)
	}
	d, err := env.svc.GetPage(ctx, "main", "operator")
	if err != nil || len(d.Incidents) != 1 || d.Incidents[0].Title != "Outage over" {
		t.Fatalf("page incidents: %+v %v", d.Incidents, err)
	}
	_, err = env.svc.UpdateIncident(ctx, testActor, "other", inc.ID, IncidentPatch{})
	wantErr(t, err, ErrNotFound)
	_, err = env.svc.UpdateIncident(ctx, testActor, "missing", inc.ID, IncidentPatch{})
	wantErr(t, err, ErrNotFound)
	_, err = env.svc.CreateIncident(ctx, testActor, "missing", IncidentInput{Title: "X", Severity: "minor"})
	wantErr(t, err, ErrNotFound)
}

func TestAuditTrail(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	if _, err := env.svc.UpdatePage(ctx, testActor, "main", PagePatch{Title: strPtr("Main 2")}); err != nil {
		t.Fatal(err)
	}
	c := env.mustComponent(t, "main", ComponentInput{Name: "Health", SourceKind: "health", SourceRef: "secret-host.invalid"})
	if _, err := env.svc.UpdateComponent(ctx, testActor, "main", c.ID, ComponentPatch{Name: strPtr("Health 2")}); err != nil {
		t.Fatal(err)
	}
	inc, err := env.svc.CreateIncident(ctx, testActor, "main", IncidentInput{Title: "Down", Severity: "major"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.UpdateIncident(ctx, testActor, "main", inc.ID, IncidentPatch{State: strPtr("resolved")}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeleteComponent(ctx, testActor, "main", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeletePage(ctx, testActor, "main"); err != nil {
		t.Fatal(err)
	}
	entries, err := env.audit.List(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"status.page.created": "status_page:main", "status.page.updated": "status_page:main", "status.page.deleted": "status_page:main",
		"status.component.created": "status_component:" + c.ID, "status.component.updated": "status_component:" + c.ID,
		"status.component.deleted": "status_component:" + c.ID,
		"status.incident.created":  "status_incident:" + inc.ID, "status.incident.updated": "status_incident:" + inc.ID,
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if target, ok := want[e.Action]; ok {
			seen[e.Action] = true
			if e.Target != target || e.Actor != testActor || e.Status != "ok" {
				t.Errorf("entry %s: %+v", e.Action, e)
			}
		}
		if _, leaked := e.Details["source_ref"]; leaked || regexp.MustCompile(`secret-host`).MatchString(e.DetailsJSON+e.Summary) {
			t.Errorf("audit leaks source_ref: %+v", e)
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("missing audit actions: seen %v", seen)
	}
	rep, err := env.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: %+v %v", rep, err)
	}
}

func TestAuditFailurePropagates(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	env.mustPage(t, "main", "Main")
	c := env.mustComponent(t, "main", ComponentInput{Name: "A"})
	inc, err := env.svc.CreateIncident(ctx, testActor, "main", IncidentInput{Title: "I", Severity: "minor"})
	if err != nil {
		t.Fatal(err)
	}
	bad := env.withService(t, func(c *Config) { c.Audit = failingAudit{} })
	check := func(name string, err error) {
		t.Helper()
		if err == nil || errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: want audit error, got %v", name, err)
		}
	}
	_, err = bad.CreatePage(ctx, testActor, PageInput{Slug: "second", Title: "Second"})
	check("create page", err)
	_, err = bad.UpdatePage(ctx, testActor, "main", PagePatch{Title: strPtr("T")})
	check("update page", err)
	_, err = bad.CreateComponent(ctx, testActor, "main", ComponentInput{Name: "B"})
	check("create component", err)
	_, err = bad.UpdateComponent(ctx, testActor, "main", c.ID, ComponentPatch{})
	check("update component", err)
	check("delete component", bad.DeleteComponent(ctx, testActor, "main", c.ID))
	_, err = bad.CreateIncident(ctx, testActor, "main", IncidentInput{Title: "J", Severity: "minor"})
	check("create incident", err)
	_, err = bad.UpdateIncident(ctx, testActor, "main", inc.ID, IncidentPatch{})
	check("update incident", err)
	check("delete page", bad.DeletePage(ctx, testActor, "main"))
}

func TestStoreFailuresAreWrapped(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	if err := env.st.Close(); err != nil {
		t.Fatal(err)
	}
	isWrapped := func(name string, err error) {
		t.Helper()
		if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrExists) || errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: want wrapped store error, got %v", name, err)
		}
	}
	_, err := env.svc.ListPages(ctx)
	isWrapped("list", err)
	_, err = env.svc.CreatePage(ctx, testActor, PageInput{Slug: "main", Title: "Main"})
	isWrapped("create", err)
	_, err = env.svc.GetPage(ctx, "main", RoleAdmin)
	isWrapped("get", err)
	isWrapped("mapStoreErr", mapStoreErr("op", errors.New("boom")))
	if mapStoreErr("op", nil) != nil {
		t.Fatal("nil must map to nil")
	}
}
