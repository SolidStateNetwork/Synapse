package healthsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/modules/health"
)

type engineCaller struct {
	url    string
	client *http.Client
}

func (e engineCaller) GetModule(context.Context, string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}, nil
}
func (e engineCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error {
	if name != "health" || path != "/v1/probe" || budget != 5*time.Second {
		return fmt.Errorf("unexpected call")
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, e.url+path, strings.NewReader(string(raw)))
	if err != nil {
		return err
	}
	req.Header.Set("X-Synapse-Module-Token", "test-token")
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}
func TestRealEnginePersistenceRestartAndLeakFreeEvents(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { st.Close() }()
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	engine := httptest.NewServer(health.New(health.Config{ModuleToken: "test-token", Now: func() time.Time { return now }}).Handler())
	defer engine.Close()
	caller := engineCaller{url: engine.URL, client: engine.Client()}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{Store: st, Audit: &fakeAudit{}, Outbox: ob, ModuleCaller: caller, Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	in := input("real-monitor")
	in.Target = listener.Addr().String()
	in.FailureThreshold = 1
	if _, err := svc.Create(ctx, "admin", in); err != nil {
		t.Fatal(err)
	}
	if err := svc.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	listener.Close()
	now = now.Add(time.Minute)
	if err := svc.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	m, err := svc.Get(ctx, in.ID)
	if err != nil || m.State != "down" {
		t.Fatal(m, err)
	}
	// Restart both Store and service: observations and samples must survive.
	st.Close()
	st, err = store.OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	ob, err = events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	svc, err = New(Config{Store: st, Audit: &fakeAudit{}, Outbox: ob, ModuleCaller: caller, Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	m, err = svc.Get(ctx, in.ID)
	if err != nil || m.State != "down" || m.Availability24H == nil || *m.Availability24H != 0.5 {
		t.Fatal(m, err)
	}
	samples, err := svc.Samples(ctx, in.ID, 500)
	if err != nil || len(samples) != 2 {
		t.Fatal(samples, err)
	}
	var raw, key string
	if err := st.ReaderDB().QueryRow(`SELECT payload_json,idempotency_key FROM events WHERE topic='health.check.down'`).Scan(&raw, &key); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, in.Target) || strings.Contains(raw, "127.0.0.1") || key != fmt.Sprintf("health:real-monitor:down:%d", now.Unix()) {
		t.Fatal(raw, key)
	}
	t.Logf("real engine: up -> down; restart samples=%d availability=%.2f event=%s", len(samples), *m.Availability24H, key)
}
func TestConcurrentRunsDoNotDoubleCount(t *testing.T) {
	s, _, _, _, _, _ := fixture(t)
	if _, err := s.Create(t.Context(), "admin", input("monitor-a")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.RunDue(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	samples, err := s.Samples(t.Context(), "monitor-a", 500)
	if err != nil || len(samples) != 1 {
		t.Fatal(samples, err)
	}
}
func TestDisabledAndPartialResultsPreserveObservations(t *testing.T) {
	s, st, c, _, now, _ := fixture(t)
	in := input("monitor-a")
	if _, err := s.Create(t.Context(), "admin", in); err != nil {
		t.Fatal(err)
	}
	if err := s.RunDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	in.Enabled = false
	if _, err := s.Update(t.Context(), "admin", in.ID, in); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	if err := s.RunDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	m, err := s.Get(t.Context(), in.ID)
	if err != nil || m.State != "unknown" || m.Observation.State != "up" || c.calls != 1 {
		t.Fatal(m, c.calls, err)
	}
	// Store CAS also rejects stale configuration from a different service instance.
	rec, _ := st.GetHealthMonitor(t.Context(), in.ID)
	obs, _ := st.GetHealthObservation(t.Context(), in.ID)
	err = st.CommitHealthResult(t.Context(), store.HealthResultMutation{Monitor: rec, Previous: obs, Observation: obs}, nil)
	if err != store.ErrConflict {
		t.Fatal(err)
	}
}
