package widgetsvc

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
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var baseTime = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type fakeCall struct {
	name, method, path string
	targets            []probeTarget
	budget             time.Duration
}

// fakeRuntime is a scripted ModuleRuntime that records probe calls.
type fakeRuntime struct {
	mu      sync.Mutex
	mod     store.ModuleStateRecord
	modErr  error
	calls   []fakeCall
	respond func(n int, targets []probeTarget) (any, error)
}

func newFakeRuntime(clk *testClock) *fakeRuntime {
	rt := &fakeRuntime{mod: store.ModuleStateRecord{Name: ModuleName, Status: "healthy", CircuitState: "closed"}}
	rt.respond = func(_ int, targets []probeTarget) (any, error) {
		return okResponse(targets, stateOnline, clk.now()), nil
	}
	return rt
}

func okResponse(targets []probeTarget, state string, at time.Time) probeResponse {
	resp := probeResponse{OK: true}
	for _, tg := range targets {
		resp.Results = append(resp.Results, probeResult{
			ID: tg.ID, State: state, HTTPStatus: 200, LatencyMS: 12, CheckedAt: at.Format(time.RFC3339),
		})
	}
	return resp
}

func (f *fakeRuntime) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != ModuleName {
		return store.ModuleStateRecord{}, errors.New("unexpected module")
	}
	return f.mod, f.modErr
}

func (f *fakeRuntime) CallJSONWithTimeout(_ context.Context, name, method, path string, reqBody, dst any, timeout time.Duration) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	var req probeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return err
	}
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{name: name, method: method, path: path, targets: req.Targets, budget: timeout})
	n := len(f.calls)
	respond := f.respond
	f.mu.Unlock()
	resp, err := respond(n, req.Targets)
	if err != nil {
		return err
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, dst)
}

func (f *fakeRuntime) setModule(status, circuit string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mod.Status, f.mod.CircuitState, f.modErr = status, circuit, err
}

func (f *fakeRuntime) setRespond(fn func(n int, targets []probeTarget) (any, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.respond = fn
}

func (f *fakeRuntime) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeRuntime) getCalls() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCall(nil), f.calls...)
}

type testEnv struct {
	svc *Service
	st  *store.Store
	aud *audit.Logger
	rt  *fakeRuntime
	clk *testClock
}

type envOption func(*Config)

func newEnv(t *testing.T, opts ...envOption) *testEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	clk := &testClock{t: baseTime}
	rt := newFakeRuntime(clk)
	cfg := Config{Store: st, Audit: aud, Events: ob, Runtime: rt, Now: clk.now}
	for _, o := range opts {
		o(&cfg)
	}
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	t.Cleanup(svc.Stop)
	return &testEnv{svc: svc, st: st, aud: aud, rt: rt, clk: clk}
}

func checkedTile(id string) ItemInput {
	return ItemInput{
		ID: id, Title: "Tile " + id, URL: "https://" + id + ".example.com/", Category: "ops",
		StatusCheck: &StatusCheckInput{Kind: "http"},
	}
}

func mustCreate(t *testing.T, e *testEnv, in ItemInput) Item {
	t.Helper()
	it, err := e.svc.Create(context.Background(), "tester", in)
	if err != nil {
		t.Fatalf("create %s: %v", in.ID, err)
	}
	return it
}

func mustImport(t *testing.T, e *testEnv, items []ItemInput) {
	t.Helper()
	n, err := e.svc.Import(context.Background(), "tester", items)
	if err != nil || n != len(items) {
		t.Fatalf("import: n=%d err=%v", n, err)
	}
}

func manyTiles(n int, withCheck bool) []ItemInput {
	out := make([]ItemInput, 0, n)
	for i := range n {
		in := ItemInput{ID: fmt.Sprintf("tile-%03d", i), Title: fmt.Sprintf("Tile %03d", i), URL: "http://192.0.2.10/"}
		if withCheck {
			in.StatusCheck = &StatusCheckInput{Kind: "http"}
		}
		out = append(out, in)
	}
	return out
}

func pingOf(t *testing.T, e *testEnv, id string) (store.WidgetPingRecord, bool) {
	t.Helper()
	pings, err := e.st.ListWidgetPings(context.Background())
	if err != nil {
		t.Fatalf("list pings: %v", err)
	}
	p, ok := pings[id]
	return p, ok
}

type eventRow struct {
	topic, key, payload string
}

func eventRows(t *testing.T, e *testEnv) []eventRow {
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
		if err := rows.Scan(&r.topic, &r.key, &r.payload); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		out = append(out, r)
	}
	return out
}

type failingAudit struct{}

func (failingAudit) Append(context.Context, audit.EntryInput) (*audit.Entry, error) {
	return nil, errors.New("audit down")
}

type failingPublisher struct{}

func (failingPublisher) Publish(context.Context, events.PublishInput) (*events.Event, bool, error) {
	return nil, false, errors.New("outbox down")
}
