package statussvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const testActor = "operator-1"

// fakeClock advances one second per call so timestamps are deterministic and strictly increasing.
type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur = c.cur.Add(time.Second)
	return c.cur
}

type idGen struct {
	mu sync.Mutex
	n  int
}

func (g *idGen) New(prefix string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("%s_%06d", prefix, g.n)
}

// fakeRuntime scripts module supervisor responses and captures requests.
type fakeRuntime struct {
	mu         sync.Mutex
	module     store.ModuleStateRecord
	moduleErr  error
	callErr    error
	hash       string
	notOK      bool
	nilSlices  bool
	requests   [][]byte
	deliverErr error
	delivered  []modulecontract.EventEnvelope
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{
		module: store.ModuleStateRecord{Name: ModuleName, Status: modules.StatusHealthy, CircuitState: "closed"},
		hash:   "sha256:aaaa",
	}
}

func (f *fakeRuntime) CallJSON(_ context.Context, name, method, path string, reqBody, dst any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != ModuleName || method != "POST" || path != "/v1/snapshot" {
		return errors.New("unexpected call")
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	f.requests = append(f.requests, raw)
	if f.callErr != nil {
		return f.callErr
	}
	var req snapshotRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return err
	}
	snap := Snapshot{Slug: req.Page.Slug, Title: req.Page.Title, Overall: "operational",
		Incidents: req.Incidents, GeneratedAt: req.GeneratedAt, ContentHash: f.hash}
	for _, c := range req.Components {
		snap.Components = append(snap.Components, SnapshotComponent{ID: c.ID, Name: c.Name, State: c.State})
	}
	if f.nilSlices {
		snap.Components, snap.Incidents = nil, nil
	}
	out, err := json.Marshal(snapshotResponse{OK: !f.notOK, Snapshot: snap})
	if err != nil {
		return err
	}
	return json.Unmarshal(out, dst)
}

func (f *fakeRuntime) DeliverEvent(_ context.Context, name string, env modulecontract.EventEnvelope) (modulecontract.EventAckResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != ModuleName {
		return modulecontract.EventAckResponse{}, errors.New("unexpected module")
	}
	f.delivered = append(f.delivered, env)
	if f.deliverErr != nil {
		return modulecontract.EventAckResponse{}, f.deliverErr
	}
	return modulecontract.EventAckResponse{OK: true, Acked: true, EventID: env.EventID}, nil
}

func (f *fakeRuntime) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.moduleErr != nil || name != ModuleName {
		return store.ModuleStateRecord{}, errors.Join(f.moduleErr, errors.New("not found"))
	}
	return f.module, nil
}

func (f *fakeRuntime) lastRequest(t *testing.T) []byte {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		t.Fatal("no snapshot request captured")
	}
	return f.requests[len(f.requests)-1]
}

type failingAudit struct{}

func (failingAudit) Append(context.Context, audit.EntryInput) (*audit.Entry, error) {
	return nil, errors.New("audit down")
}

type failingPublisher struct{}

func (failingPublisher) Publish(context.Context, events.PublishInput) (*events.Event, bool, error) {
	return nil, false, errors.New("outbox down")
}

type testEnv struct {
	st      *store.Store
	audit   *audit.Logger
	outbox  *events.Outbox
	runtime *fakeRuntime
	svc     *Service
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lg, err := audit.New(st)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	rt := newFakeRuntime()
	clock := &fakeClock{cur: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	ids := &idGen{}
	svc, err := New(Config{Store: st, Audit: lg, Events: ob, Runtime: rt, Now: clock.Now, NewID: ids.New})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return &testEnv{st: st, audit: lg, outbox: ob, runtime: rt, svc: svc}
}

// withService rebuilds the service on the same store with a modified config.
func (e *testEnv) withService(t *testing.T, mutate func(*Config)) *Service {
	t.Helper()
	cfg := Config{Store: e.st, Audit: e.audit, Events: e.outbox, Runtime: e.runtime, NewID: (&idGen{n: 500}).New}
	mutate(&cfg)
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return svc
}

func (e *testEnv) mustPage(t *testing.T, slug, title string) Page {
	t.Helper()
	p, err := e.svc.CreatePage(context.Background(), testActor, PageInput{Slug: slug, Title: title})
	if err != nil {
		t.Fatalf("create page %q: %v", slug, err)
	}
	return p
}

func (e *testEnv) mustComponent(t *testing.T, slug string, in ComponentInput) Component {
	t.Helper()
	c, err := e.svc.CreateComponent(context.Background(), testActor, slug, in)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	return c
}

// seedWidget inserts a widget tile and, when state is non-empty, a cached ping for it.
func (e *testEnv) seedWidget(t *testing.T, id, state string) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rec := store.WidgetItemRecord{ID: id, Title: "Tile " + id, URL: "https://" + id + ".example.com",
		OpenMode: "new_tab", AuthHint: "none", CheckKind: "none", Roles: []string{}, CreatedAt: now, UpdatedAt: now}
	if err := e.st.InsertWidgetItem(ctx, rec, 0); err != nil {
		t.Fatalf("insert widget: %v", err)
	}
	if state == "" {
		return
	}
	if err := e.st.UpsertWidgetPing(ctx, store.WidgetPingRecord{ItemID: id, State: state,
		CheckedAt: "2026-01-01T00:00:00Z", LastChangeAt: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatalf("upsert ping: %v", err)
	}
}

type eventRow struct {
	Topic, Key, Payload string
}

func (e *testEnv) eventRows(t *testing.T) []eventRow {
	t.Helper()
	rows, err := e.st.ReaderDB().QueryContext(context.Background(),
		`SELECT topic, idempotency_key, payload_json FROM events ORDER BY id`)
	if err != nil {
		t.Fatalf("query events: %v", err)
	}
	defer rows.Close()
	var out []eventRow
	for rows.Next() {
		var r eventRow
		if err := rows.Scan(&r.Topic, &r.Key, &r.Payload); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

func strPtr(s string) *string { return &s }

func intPtr(i int) *int { return &i }

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("want %v, got %v", target, err)
	}
}
