package healthsvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type fakeAudit struct {
	fail    bool
	actions []string
}

func (a *fakeAudit) Append(_ context.Context, in audit.EntryInput) (*audit.Entry, error) {
	if a.fail {
		return nil, errors.New("audit failed")
	}
	a.actions = append(a.actions, in.Action)
	return &audit.Entry{}, nil
}

type fakeCaller struct {
	state  string
	err    error
	calls  int
	budget time.Duration
	batch  []int
	result func(ProbeTarget) ProbeResult
}

func (f *fakeCaller) GetModule(context.Context, string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Status: "healthy", CircuitState: f.state}, nil
}
func (f *fakeCaller) CallJSONWithTimeout(_ context.Context, _, _, _ string, req, dst any, budget time.Duration) error {
	f.calls++
	f.budget = budget
	r := req.(ProbeRequest)
	f.batch = append(f.batch, len(r.Targets))
	out := dst.(*ProbeResponse)
	out.OK = true
	for _, target := range r.Targets {
		out.Results = append(out.Results, f.result(target))
	}
	return f.err
}

type failingOutbox struct {
	inner *events.Outbox
	fail  bool
}

func (f *failingOutbox) PublishTx(ctx context.Context, tx *sql.Tx, in events.PublishInput) (*events.Event, bool, error) {
	if f.fail {
		return nil, false, errors.New("outbox failed")
	}
	return f.inner.PublishTx(ctx, tx, in)
}
func fixture(t *testing.T) (*Service, *store.Store, *fakeCaller, *fakeAudit, *time.Time, *failingOutbox) {
	t.Helper()
	st, err := store.OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	a := &fakeAudit{}
	caller := &fakeCaller{result: func(target ProbeTarget) ProbeResult {
		return ProbeResult{ID: target.ID, State: "up", CheckedAt: now.Format(time.RFC3339)}
	}}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	out := &failingOutbox{inner: ob}
	svc, err := New(Config{Store: st, Audit: a, Outbox: out, ModuleCaller: caller, Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, caller, a, &now, out
}
func input(id string) MonitorInput {
	return MonitorInput{ID: id, Name: "Service", Kind: "tcp", Target: "127.0.0.1:80", Enabled: true}
}
func TestValidationCRUD(t *testing.T) {
	s, st, _, a, now, _ := fixture(t)
	ctx := t.Context()
	m, err := s.Create(ctx, "admin", input("monitor-a"))
	if err != nil || m.TimeoutMS != 3000 || m.FailureThreshold != 3 || len(m.CertWarnDays) != 4 {
		t.Fatalf("defaults %+v %v", m, err)
	}
	if _, err := s.Create(ctx, "admin", input("monitor-a")); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	bad := []MonitorInput{input("X"), input("a"), input(strings.Repeat("a", 49))}
	for _, target := range []string{"http://user:pass@example.com", "http://169.254.169.254", "http://example.com/?token=abc", "http://example.com/#secret"} {
		v := input("http-test")
		v.Kind = "http"
		v.Target = target
		bad = append(bad, v)
	}
	for _, target := range []string{"169.254.169.254:80", "[fe80::1%eth0]:80", "x:0", "x:65536", "x", "bad host:80"} {
		v := input("tcp-test")
		v.Target = target
		bad = append(bad, v)
	}
	for i, v := range bad {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if _, err := s.Create(ctx, "admin", v); !errors.Is(err, ErrInvalidInput) {
				t.Fatal(err)
			}
		})
	}
	*now = now.Add(time.Second)
	m.Name = "Renamed"
	if _, err := s.Update(ctx, "admin", m.ID, MonitorInput{ID: m.ID, Name: m.Name, Kind: m.Kind, Target: m.Target, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != 1 || list[0].State != "unknown" {
		t.Fatalf("list %+v %v", list, err)
	}
	samples, err := s.Samples(ctx, m.ID, 10)
	if err != nil || len(samples) != 0 {
		t.Fatal(samples, err)
	}
	if err := s.Delete(ctx, "admin", m.ID); err != nil {
		t.Fatal(err)
	}
	if len(a.actions) != 3 {
		t.Fatal(a.actions)
	}
	if _, err := s.Get(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "admin", m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	for i := range 200 {
		if err := st.InsertHealthMonitor(ctx, store.HealthMonitorRecord{ID: fmt.Sprintf("m-%03d", i), Name: "Monitor", Kind: "tcp", Target: "127.0.0.1:80", ExpectedStatus: 200, TimeoutMS: 3000, IntervalS: 60, FailureThreshold: 3, RecoveryThreshold: 1, Enabled: true, CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Create(ctx, "admin", input("over-cap")); !errors.Is(err, ErrCapacity) {
		t.Fatal(err)
	}
}
func TestDecodeStrict(t *testing.T) {
	for _, raw := range []string{`{"id":"monitor-a","unknown":true}`, `{} {}`, `null`, `{"id":`} {
		var in MonitorInput
		if err := DecodeInput(strings.NewReader(raw), &in); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s %v", raw, err)
		}
	}
	var in MonitorInput
	if err := DecodeInput(strings.NewReader(`{"id":"monitor-a"}`), &in); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(input("monitor-a"))
	if err := DecodeInput(strings.NewReader(string(raw)), &in); err != nil {
		t.Fatal(err)
	}
}
