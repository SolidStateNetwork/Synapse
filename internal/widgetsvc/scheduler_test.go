package widgetsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// stateScript makes the fake module answer every target with the state currently stored in states.
func stateScript(e *testEnv, states map[string]string) func(int, []probeTarget) (any, error) {
	return func(_ int, targets []probeTarget) (any, error) {
		resp := probeResponse{OK: true}
		for _, tg := range targets {
			resp.Results = append(resp.Results, probeResult{
				ID: tg.ID, State: states[tg.ID], HTTPStatus: 503, LatencyMS: 40,
				ErrorClass: "status_mismatch", CheckedAt: e.clk.now().Format(time.RFC3339),
			})
		}
		return resp, nil
	}
}

func TestRunDueModuleUnavailable(t *testing.T) {
	e := newEnv(t)
	mustCreate(t, e, checkedTile("grafana"))
	e.rt.setModule("stopped", "closed", nil)
	n, err := e.svc.RunDue(context.Background())
	if n != 0 || !errors.Is(err, ErrModuleUnavailable) || e.rt.callCount() != 0 {
		t.Fatalf("n=%d err=%v calls=%d", n, err, e.rt.callCount())
	}
	if _, ok := pingOf(t, e, "grafana"); ok {
		t.Fatal("cache must not be touched")
	}
	svc, err := New(Config{Store: e.st, Audit: e.aud})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RunDue(context.Background()); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("nil runtime: %v", err)
	}
}

func TestRunDueRespectsInterval(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("grafana"))
	mustCreate(t, e, ItemInput{ID: "plain", Title: "Plain", URL: "https://example.com/"})
	run := func(want int) {
		t.Helper()
		n, err := e.svc.RunDue(ctx)
		if err != nil || n != want {
			t.Fatalf("want %d probed, got %d err=%v", want, n, err)
		}
	}
	run(1)
	calls := e.rt.getCalls()
	if len(calls) != 1 || calls[0].name != ModuleName || calls[0].method != "POST" || calls[0].path != "/v1/probe" {
		t.Fatalf("call: %+v", calls)
	}
	tg := calls[0].targets[0]
	if tg.ID != "grafana" || tg.Kind != "http" || tg.URL != "https://grafana.example.com/" || tg.ExpectedStatus != 200 || tg.TimeoutMS != 3000 {
		t.Fatalf("target: %+v", tg)
	}
	e.clk.advance(59 * time.Second)
	run(0)
	if e.rt.callCount() != 1 {
		t.Fatal("no call expected when nothing is due")
	}
	e.clk.advance(time.Second)
	run(1)
	if err := e.st.UpsertWidgetPing(ctx, store.WidgetPingRecord{ItemID: "grafana", State: "online", CheckedAt: "garbage"}); err != nil {
		t.Fatal(err)
	}
	run(1)
}

func TestRunDueBatching(t *testing.T) {
	e := newEnv(t)
	tiles := manyTiles(120, true)
	tiles[7].StatusCheck.TimeoutMS = 9000
	tiles[60].StatusCheck.TimeoutMS = 1000
	mustImport(t, e, tiles)
	n, err := e.svc.RunDue(context.Background())
	if err != nil || n != 120 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	calls := e.rt.getCalls()
	if len(calls) != 3 {
		t.Fatalf("expected 3 calls, got %d", len(calls))
	}
	wantSizes := []int{50, 50, 20}
	wantBudgets := []time.Duration{11 * time.Second, 5 * time.Second, 5 * time.Second}
	seen := map[string]bool{}
	for i, c := range calls {
		if len(c.targets) != wantSizes[i] || len(c.targets) > MaxProbeBatch || c.budget != wantBudgets[i] {
			t.Fatalf("call %d: size=%d budget=%v", i, len(c.targets), c.budget)
		}
		for _, tg := range c.targets {
			seen[tg.ID] = true
		}
	}
	pings, err := e.st.ListWidgetPings(context.Background())
	if err != nil || len(seen) != 120 || len(pings) != 120 {
		t.Fatalf("seen=%d pings=%d err=%v", len(seen), len(pings), err)
	}
}

func TestTransitionsAndEvents(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("flappy"))
	mustCreate(t, e, checkedTile("steady"))
	states := map[string]string{}
	e.rt.setRespond(stateScript(e, states))
	step := func(flappy, steady string) {
		t.Helper()
		states["flappy"], states["steady"] = flappy, steady
		if _, err := e.svc.RunDue(ctx); err != nil {
			t.Fatalf("run due: %v", err)
		}
		e.clk.advance(time.Minute)
	}
	step("offline", "online")  // unknown->offline event; unknown->online no event
	step("offline", "online")  // no change
	step("online", "degraded") // offline->online event; online->degraded no event
	step("online", "online")
	step("offline", "degraded") // online->offline event; degraded no event

	rows := eventRows(t, e)
	var topics []string
	for _, r := range rows {
		topics = append(topics, r.topic)
		if strings.Contains(r.payload, "url") || strings.Contains(r.payload, "://") {
			t.Fatalf("payload leaks url: %s", r.payload)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(r.payload), &payload); err != nil {
			t.Fatal(err)
		}
		keys := make([]string, 0, len(payload))
		for k := range payload {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !slices.Equal(keys, []string{"category", "checked_at", "id", "previous", "state", "title"}) || payload["id"] != "flappy" {
			t.Fatalf("payload keys %v", keys)
		}
	}
	want := []string{TopicTargetOffline, TopicTargetOnline, TopicTargetOffline}
	if !slices.Equal(topics, want) {
		t.Fatalf("topics %v", topics)
	}
	if rows[0].key != fmt.Sprintf("widgets:flappy:offline:%d", baseTime.Unix()) {
		t.Fatalf("idempotency key %s", rows[0].key)
	}
	if !strings.Contains(rows[1].payload, `"previous":"offline"`) || !strings.Contains(rows[2].payload, `"previous":"online"`) {
		t.Fatalf("previous states: %s / %s", rows[1].payload, rows[2].payload)
	}

	p, _ := pingOf(t, e, "steady")
	if p.State != "degraded" || p.LastChangeAt != baseTime.Add(4*time.Minute).Format(time.RFC3339) || p.ErrorClass != "status_mismatch" {
		t.Fatalf("steady ping: %+v", p)
	}
	p, _ = pingOf(t, e, "flappy")
	if p.CheckedAt != baseTime.Add(4*time.Minute).Format(time.RFC3339) || p.HTTPStatus != 503 || p.LatencyMS != 40 {
		t.Fatalf("flappy ping: %+v", p)
	}
}

func TestLastChangeKeptWhenStateUnchanged(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("grafana"))
	for range 3 {
		if _, err := e.svc.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
		e.clk.advance(time.Minute)
	}
	p, _ := pingOf(t, e, "grafana")
	if p.LastChangeAt != baseTime.Format(time.RFC3339) || p.CheckedAt != baseTime.Add(2*time.Minute).Format(time.RFC3339) {
		t.Fatalf("ping: %+v", p)
	}
}

func TestDuplicateEventIsIdempotent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("grafana"))
	e.rt.setRespond(stateScript(e, map[string]string{"grafana": "offline"}))
	for range 2 {
		if _, err := e.svc.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
		// Drop the cache so the same checked_at transition is published again.
		if _, err := e.st.WriterDB().ExecContext(ctx, `DELETE FROM widgets_ping_cache`); err != nil {
			t.Fatal(err)
		}
	}
	if rows := eventRows(t, e); len(rows) != 1 {
		t.Fatalf("expected 1 event row, got %d", len(rows))
	}
}

func TestProbeResultFiltering(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("alpha"))
	mustCreate(t, e, checkedTile("bravo"))
	e.rt.setRespond(func(int, []probeTarget) (any, error) {
		return probeResponse{OK: true, Results: []probeResult{
			{ID: "ghost", State: "offline", CheckedAt: baseTime.Format(time.RFC3339)},
			{ID: "alpha", State: "weird", CheckedAt: baseTime.Format(time.RFC3339)},
			{ID: "bravo", State: "online", CheckedAt: "not-a-time"},
		}}, nil
	})
	e.clk.advance(90 * time.Second)
	if _, err := e.svc.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := pingOf(t, e, "alpha"); ok {
		t.Fatal("invalid state must be ignored")
	}
	if _, ok := pingOf(t, e, "ghost"); ok {
		t.Fatal("unknown id must be ignored")
	}
	p, ok := pingOf(t, e, "bravo")
	if !ok || p.CheckedAt != baseTime.Add(90*time.Second).Format(time.RFC3339) {
		t.Fatalf("fallback checked_at: %+v", p)
	}
}

func TestCallErrorsLeaveCacheUntouched(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("grafana"))
	if _, err := e.svc.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	before, _ := pingOf(t, e, "grafana")
	cases := []struct {
		err         error
		unavailable bool
	}{
		{fmt.Errorf("call: %w", modules.ErrModuleNotRunning), true},
		{fmt.Errorf("call: %w", modules.ErrCircuitOpen), true},
		{errors.New("decode failure"), false},
	}
	for _, tc := range cases {
		e.clk.advance(2 * time.Minute)
		e.rt.setRespond(func(int, []probeTarget) (any, error) { return nil, tc.err })
		n, err := e.svc.RunDue(ctx)
		if n != 0 || err == nil || errors.Is(err, ErrModuleUnavailable) != tc.unavailable {
			t.Fatalf("%v: n=%d err=%v", tc.err, n, err)
		}
		if after, _ := pingOf(t, e, "grafana"); after != before {
			t.Fatalf("cache changed: %+v", after)
		}
	}
	e.rt.setRespond(func(int, []probeTarget) (any, error) { return probeResponse{OK: false}, nil })
	if _, err := e.svc.RunDue(ctx); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("ok=false: %v", err)
	}
}

func TestSecondBatchFailureReportsPartialCount(t *testing.T) {
	e := newEnv(t)
	mustImport(t, e, manyTiles(60, true))
	e.rt.setRespond(func(n int, targets []probeTarget) (any, error) {
		if n == 2 {
			return nil, errors.New("boom")
		}
		return okResponse(targets, stateOnline, baseTime), nil
	})
	n, err := e.svc.RunDue(context.Background())
	if n != 50 || err == nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
	pings, _ := e.st.ListWidgetPings(context.Background())
	if len(pings) != 50 {
		t.Fatalf("pings=%d", len(pings))
	}
}

func TestPersistAndPublishFailures(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Events = failingPublisher{} })
	ctx := context.Background()
	mustCreate(t, e, checkedTile("grafana"))
	e.rt.setRespond(stateScript(e, map[string]string{"grafana": "offline"}))
	if _, err := e.svc.RunDue(ctx); err == nil || !strings.Contains(err.Error(), "publish") {
		t.Fatalf("publish failure: %v", err)
	}
	e.clk.advance(time.Hour)
	e.rt.setRespond(func(_ int, targets []probeTarget) (any, error) {
		_ = e.st.Close()
		return okResponse(targets, stateOnline, baseTime), nil
	})
	if _, err := e.svc.RunDue(ctx); err == nil {
		t.Fatal("expected upsert failure")
	}
}

func TestNilEventsPublisher(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Events = nil })
	mustCreate(t, e, checkedTile("grafana"))
	e.rt.setRespond(stateScript(e, map[string]string{"grafana": "offline"}))
	if n, err := e.svc.RunDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if rows := eventRows(t, e); len(rows) != 0 {
		t.Fatalf("unexpected events: %d", len(rows))
	}
}

func TestRefreshCoalescing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mustCreate(t, e, checkedTile("shared"))
	adminOnly := checkedTile("secret")
	adminOnly.Roles = []string{"admin"}
	mustCreate(t, e, adminOnly)
	mustCreate(t, e, ItemInput{ID: "plain", Title: "Plain", URL: "https://example.com/"})

	res, err := e.svc.Refresh(ctx, RoleAdmin)
	if err != nil || res.Coalesced || res.Probed != 2 || len(res.Items) != 3 {
		t.Fatalf("first refresh: %+v %v", res, err)
	}
	e.clk.advance(4 * time.Second)
	res, err = e.svc.Refresh(ctx, RoleAdmin)
	if err != nil || !res.Coalesced || res.Probed != 0 || len(res.Items) != 3 || e.rt.callCount() != 1 {
		t.Fatalf("coalesced refresh: %+v %v calls=%d", res, err, e.rt.callCount())
	}
	res, err = e.svc.Refresh(ctx, RoleOperator)
	if err != nil || res.Coalesced || res.Probed != 1 || len(res.Items) != 2 {
		t.Fatalf("operator refresh: %+v %v", res, err)
	}
	if got := e.rt.getCalls()[1].targets; len(got) != 1 || got[0].ID != "shared" {
		t.Fatalf("operator targets: %+v", got)
	}
	e.clk.advance(2 * time.Second)
	res, err = e.svc.Refresh(ctx, RoleAdmin)
	if err != nil || res.Coalesced || res.Probed != 2 {
		t.Fatalf("refresh after window: %+v %v", res, err)
	}

	// A failed refresh is not recorded, so the next call probes again.
	e.clk.advance(10 * time.Second)
	e.rt.setRespond(func(int, []probeTarget) (any, error) { return nil, modules.ErrCircuitOpen })
	if _, err := e.svc.Refresh(ctx, RoleAdmin); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("failed refresh: %v", err)
	}
	e.rt.setRespond(func(_ int, targets []probeTarget) (any, error) {
		return okResponse(targets, stateOnline, e.clk.now()), nil
	})
	if res, err = e.svc.Refresh(ctx, RoleAdmin); err != nil || res.Coalesced || res.Probed != 2 {
		t.Fatalf("retry refresh: %+v %v", res, err)
	}

	e.rt.setModule("crashed", "open", nil)
	if _, err := e.svc.Refresh(ctx, RoleAdmin); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("unavailable refresh: %v", err)
	}
}

func TestRefreshCoalescedListError(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Refresh(ctx, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	_ = e.st.Close()
	if _, err := e.svc.Refresh(ctx, RoleAdmin); err == nil {
		t.Fatal("expected list error on coalesced refresh")
	}
}

func TestStartStop(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.TickInterval = 5 * time.Millisecond })
	e.svc.Stop() // safe without Start
	mustCreate(t, e, checkedTile("grafana"))
	ctx := context.Background()
	e.svc.Start(ctx)
	e.svc.Start(ctx) // idempotent
	deadline := time.Now().Add(5 * time.Second)
	for e.rt.callCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if e.rt.callCount() == 0 {
		t.Fatal("scheduler never probed")
	}
	e.svc.Stop()
	e.svc.Stop()
	after := e.rt.callCount()
	e.clk.advance(time.Hour)
	time.Sleep(30 * time.Millisecond)
	if e.rt.callCount() != after {
		t.Fatal("scheduler kept running after Stop")
	}

	// Cancelling the parent context also stops the loop.
	cctx, cancel := context.WithCancel(ctx)
	e.svc.Start(cctx)
	cancel()
	e.svc.Stop()
}
