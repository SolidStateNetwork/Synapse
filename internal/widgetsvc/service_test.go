package widgetsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNewRequiresStoreAndAudit(t *testing.T) {
	e := newEnv(t)
	if _, err := New(Config{Audit: e.aud}); err == nil {
		t.Fatal("expected error without store")
	}
	if _, err := New(Config{Store: e.st}); err == nil {
		t.Fatal("expected error without audit")
	}
	svc, err := New(Config{Store: e.st, Audit: e.aud})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if svc.tick != 5*time.Second || svc.coalesce != 5*time.Second || svc.now().IsZero() {
		t.Fatalf("defaults not applied: tick=%v coalesce=%v", svc.tick, svc.coalesce)
	}
	if svc.ModuleAvailable(context.Background()) {
		t.Fatal("nil runtime must be unavailable")
	}
}

func TestModuleAvailable(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cases := []struct {
		status, circuit string
		err             error
		want            bool
	}{
		{"healthy", "closed", nil, true},
		{"degraded", "half_open", nil, true},
		{"healthy", "open", nil, false},
		{"stopped", "closed", nil, false},
		{"crashed", "closed", nil, false},
		{"healthy", "closed", errors.New("not registered"), false},
	}
	for _, tc := range cases {
		e.rt.setModule(tc.status, tc.circuit, tc.err)
		if got := e.svc.ModuleAvailable(ctx); got != tc.want {
			t.Fatalf("%s/%s/%v: got %v want %v", tc.status, tc.circuit, tc.err, got, tc.want)
		}
	}
}

func TestCRUDLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	in := checkedTile("grafana")
	in.Roles = []string{"operator"}
	created := mustCreate(t, e, in)
	if created.CreatedAt != baseTime.Format(time.RFC3339) || created.StatusCheck.URL != in.URL || created.Status.State != "unknown" {
		t.Fatalf("unexpected created item: %+v", created)
	}
	if _, err := e.svc.Create(ctx, "tester", in); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate: got %v", err)
	}

	e.clk.advance(time.Minute)
	title := "Grafana Prod"
	newURL := "https://grafana2.example.com/"
	updated, err := e.svc.Update(ctx, "tester", "grafana", ItemPatch{Title: &title, URL: &newURL})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Title != title || updated.URL != newURL || updated.StatusCheck.URL != newURL ||
		updated.Category != "ops" || !slices.Equal(updated.Roles, []string{"operator"}) {
		t.Fatalf("merge failed: %+v", updated)
	}
	if updated.CreatedAt != created.CreatedAt || updated.UpdatedAt == created.UpdatedAt {
		t.Fatalf("timestamps wrong: %+v", updated)
	}

	// An explicit, different check URL is preserved when only the tile URL changes.
	sc := StatusCheckInput{Kind: "api", URL: "https://api.example.com/healthz", TimeoutMS: 5000}
	if _, err := e.svc.Update(ctx, "tester", "grafana", ItemPatch{StatusCheck: &sc}); err != nil {
		t.Fatalf("update check: %v", err)
	}
	thirdURL := "https://grafana3.example.com/"
	icon, cat, order, mode, hint := "chart", "monitoring", 5, "same_tab", "vpn"
	roles := []string{}
	updated, err = e.svc.Update(ctx, "tester", "grafana", ItemPatch{
		URL: &thirdURL, Icon: &icon, Category: &cat, SortOrder: &order, OpenMode: &mode, AuthHint: &hint, Roles: &roles,
	})
	if err != nil {
		t.Fatalf("update all: %v", err)
	}
	if updated.StatusCheck.URL != sc.URL || updated.StatusCheck.Kind != "api" || updated.StatusCheck.TimeoutMS != 5000 ||
		updated.Icon != icon || updated.Category != cat || updated.SortOrder != order || updated.OpenMode != mode ||
		updated.AuthHint != hint || len(updated.Roles) != 0 || updated.Roles == nil {
		t.Fatalf("update all failed: %+v", updated)
	}

	bad := "ftp://example.com/"
	if _, err := e.svc.Update(ctx, "tester", "grafana", ItemPatch{URL: &bad}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid patch: got %v", err)
	}
	if _, err := e.svc.Update(ctx, "tester", "missing", ItemPatch{Title: &title}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: got %v", err)
	}
	if err := e.svc.Delete(ctx, "tester", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: got %v", err)
	}
	if err := e.svc.Delete(ctx, "tester", "grafana"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	items, err := e.svc.List(ctx, RoleAdmin)
	if err != nil || len(items) != 0 {
		t.Fatalf("list after delete: %v %v", items, err)
	}
}

func TestCreateCapacity(t *testing.T) {
	e := newEnv(t)
	mustImport(t, e, manyTiles(MaxItems, false))
	_, err := e.svc.Create(context.Background(), "tester", checkedTile("one-too-many"))
	if !errors.Is(err, ErrCapacity) {
		t.Fatalf("expected ErrCapacity, got %v", err)
	}
	_, err = e.svc.Import(context.Background(), "tester", []ItemInput{checkedTile("extra-tile")})
	if !errors.Is(err, ErrCapacity) {
		t.Fatalf("import beyond capacity: got %v", err)
	}
	// Re-importing existing IDs is an upsert and stays within capacity.
	mustImport(t, e, manyTiles(3, true))
	items, err := e.svc.List(context.Background(), RoleAdmin)
	if err != nil || len(items) != MaxItems {
		t.Fatalf("list: %d %v", len(items), err)
	}
}

func TestImportValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Import(ctx, "tester", nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := e.svc.Import(ctx, "tester", manyTiles(MaxItems+1, false)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("oversized: %v", err)
	}
	dups := []ItemInput{checkedTile("dup-a"), checkedTile("dup-a")}
	if _, err := e.svc.Import(ctx, "tester", dups); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("duplicates: %v", err)
	}
	broken := manyTiles(5, true)
	broken[3].URL = "http://169.254.169.254/"
	_, err := e.svc.Import(ctx, "tester", broken)
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "item 3") || strings.Contains(err.Error(), "169.254") {
		t.Fatalf("invalid item: %v", err)
	}
	items, err := e.svc.List(ctx, RoleAdmin)
	if err != nil || len(items) != 0 {
		t.Fatalf("import was not atomic: %d %v", len(items), err)
	}
}

func TestListVisibility(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for id, roles := range map[string][]string{
		"all-roles": nil, "admin-only": {"admin"}, "operator-only": {"operator"}, "both-roles": {"operator", "admin"},
	} {
		in := checkedTile(id)
		in.Roles = roles
		mustCreate(t, e, in)
	}
	ids := func(items []Item) []string {
		out := []string{}
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	admin, err := e.svc.List(ctx, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(admin); !slices.Equal(got, []string{"admin-only", "all-roles", "both-roles", "operator-only"}) {
		t.Fatalf("admin order/visibility: %v", got)
	}
	for _, it := range admin {
		if it.StatusCheck.URL == "" {
			t.Fatalf("admin must see check url: %+v", it)
		}
	}
	op, err := e.svc.List(ctx, RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(op); !slices.Equal(got, []string{"all-roles", "both-roles", "operator-only"}) {
		t.Fatalf("operator visibility: %v", got)
	}
	for _, it := range op {
		if it.StatusCheck.URL != "" || it.Roles == nil {
			t.Fatalf("operator item leaks check url or nil roles: %+v", it)
		}
	}
	other, err := e.svc.List(ctx, "viewer")
	if err != nil || other == nil || len(other) != 0 {
		t.Fatalf("other role: %v %v", other, err)
	}
}

func TestListStatusNotes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, ItemInput{ID: "plain", Title: "Plain", URL: "https://example.com/"})
	mustCreate(t, e, checkedTile("checked"))
	mustCreate(t, e, checkedTile("never"))
	if _, err := e.svc.RunDue(ctx); err != nil {
		t.Fatalf("run due: %v", err)
	}
	if _, err := e.st.WriterDB().ExecContext(ctx, `DELETE FROM widgets_ping_cache WHERE item_id = 'never'`); err != nil {
		t.Fatalf("delete ping: %v", err)
	}
	byID := func(items []Item) map[string]Item {
		m := map[string]Item{}
		for _, it := range items {
			m[it.ID] = it
		}
		return m
	}
	items, err := e.svc.List(ctx, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	m := byID(items)
	if m["plain"].Status.State != "unknown" || m["plain"].Status.Note != "no_check" {
		t.Fatalf("plain: %+v", m["plain"].Status)
	}
	if st := m["checked"].Status; st.State != "online" || st.HTTPStatus != 200 || st.Note != "" || st.CheckedAt == "" {
		t.Fatalf("checked: %+v", st)
	}
	if st := m["never"].Status; st.State != "unknown" || st.Note != "" {
		t.Fatalf("never: %+v", st)
	}

	e.rt.setModule("stopped", "closed", nil)
	items, err = e.svc.List(ctx, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	m = byID(items)
	st := m["checked"].Status
	if st.State != "unknown" || st.Note != "module_unavailable" || st.LastKnownState != "online" ||
		st.HTTPStatus != 200 || st.LatencyMS != 12 || st.CheckedAt == "" {
		t.Fatalf("unavailable: %+v", st)
	}
	if st := m["never"].Status; st.Note != "module_unavailable" || st.LastKnownState != "" {
		t.Fatalf("never unavailable: %+v", st)
	}
	if st := m["plain"].Status; st.Note != "no_check" {
		t.Fatalf("plain unavailable: %+v", st)
	}
}

func TestAuditTrailHasNoURLs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("grafana"))
	title := "Renamed"
	if _, err := e.svc.Update(ctx, "tester", "grafana", ItemPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	mustImport(t, e, manyTiles(2, true))
	if err := e.svc.Delete(ctx, "tester", "grafana"); err != nil {
		t.Fatal(err)
	}
	report, err := e.aud.Verify(ctx)
	if err != nil || !report.Valid {
		t.Fatalf("audit chain invalid: %+v %v", report, err)
	}
	rows, err := e.st.ReaderDB().QueryContext(ctx, `SELECT action, target, summary, details_json FROM audit_logs ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var action, target, summary, details string
		if err := rows.Scan(&action, &target, &summary, &details); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action+"@"+target)
		joined := target + summary + details
		if strings.Contains(joined, "://") || strings.Contains(joined, "example.com") || strings.Contains(joined, "192.0.2") {
			t.Fatalf("audit row leaks URL: %s", joined)
		}
		if action == "widgets.imported" && !strings.Contains(details, `"count":2`) {
			t.Fatalf("import details: %s", details)
		}
		if action == "widgets.created" && !strings.Contains(details, `"check_kind":"http"`) {
			t.Fatalf("create details: %s", details)
		}
	}
	want := []string{"widgets.created@widget:grafana", "widgets.updated@widget:grafana", "widgets.imported@widgets", "widgets.deleted@widget:grafana"}
	if !slices.Equal(actions, want) {
		t.Fatalf("actions %v", actions)
	}
}

func TestAuditFailureIsReturned(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("existing"))
	svc, err := New(Config{Store: e.st, Audit: failingAudit{}, Now: e.clk.now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, "tester", checkedTile("fresh")); err == nil || !strings.Contains(err.Error(), "audit") {
		t.Fatalf("create: %v", err)
	}
	title := "X"
	if _, err := svc.Update(ctx, "tester", "existing", ItemPatch{Title: &title}); err == nil {
		t.Fatal("update: expected audit error")
	}
	if _, err := svc.Import(ctx, "tester", manyTiles(1, false)); err == nil {
		t.Fatal("import: expected audit error")
	}
	if err := svc.Delete(ctx, "tester", "existing"); err == nil {
		t.Fatal("delete: expected audit error")
	}
}

func TestStoreErrorsAreWrapped(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("grafana"))
	_ = e.st.Close()
	if _, err := e.svc.List(ctx, RoleAdmin); err == nil {
		t.Fatal("list: expected error")
	}
	if _, err := e.svc.Create(ctx, "tester", checkedTile("other")); err == nil || errors.Is(err, ErrExists) {
		t.Fatalf("create: %v", err)
	}
	if _, err := e.svc.Import(ctx, "tester", manyTiles(1, false)); err == nil {
		t.Fatal("import: expected error")
	}
	if _, err := e.svc.RunDue(ctx); err == nil || errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("run due: %v", err)
	}
	if _, err := e.svc.Refresh(ctx, RoleAdmin); err == nil {
		t.Fatal("refresh: expected error")
	}
}
