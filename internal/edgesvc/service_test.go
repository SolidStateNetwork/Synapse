package edgesvc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/edge"
)

type fakeModuleCaller struct {
	mu      sync.Mutex
	server  *httptest.Server
	status  string
	circuit string
	getErr  error
	callErr error
	calls   []string
	client  *http.Client
}

func newRealEdgeCaller(t *testing.T, eng *edge.Engine) *fakeModuleCaller {
	t.Helper()
	srv := httptest.NewServer(eng.Handler())
	t.Cleanup(srv.Close)
	return &fakeModuleCaller{
		server:  srv,
		status:  "healthy",
		circuit: "closed",
		client:  srv.Client(),
	}
}

func (f *fakeModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return store.ModuleStateRecord{}, f.getErr
	}
	return store.ModuleStateRecord{
		Name: name, Status: f.status, CircuitState: f.circuit,
	}, nil
}

func (f *fakeModuleCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, req, resp any, timeout time.Duration) error {
	f.mu.Lock()
	f.calls = append(f.calls, method+" "+path)
	errOverride := f.callErr
	srv := f.server
	cli := f.client
	f.mu.Unlock()
	if errOverride != nil {
		return errOverride
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if req != nil {
		raw, err := json.Marshal(req)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	hreq, err := http.NewRequestWithContext(cctx, method, srv.URL+path, body)
	if err != nil {
		return err
	}
	if req != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	hresp, err := cli.Do(hreq)
	if err != nil {
		return err
	}
	defer func() { _ = hresp.Body.Close() }()
	if hresp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(hresp.Body, 512))
		return errors.New("edge module status " + hresp.Status + ": " + string(raw))
	}
	if resp == nil {
		return nil
	}
	return json.NewDecoder(hresp.Body).Decode(resp)
}

func (f *fakeModuleCaller) setOffline(offline bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if offline {
		f.status = "stopped"
	} else {
		f.status = "healthy"
	}
}

type fakeCheckpoints struct {
	mu    sync.Mutex
	err   error
	retID string
	calls int
}

func (c *fakeCheckpoints) CreatePreFlightCheckpoint(_ context.Context, _, _, _, _ string, _ []string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return "", c.err
	}
	return c.retID, nil
}

type fakeApplier struct {
	mu            sync.Mutex
	available     bool
	applyRouteErr error
	rmRouteErr    error
	applyDNSErr   error
	rmDNSErr      error
	appliedRoutes []string
	removedRoutes []string
	appliedDNS    []string
	removedDNS    []string
}

func (a *fakeApplier) ApplierAvailable(_ context.Context, _ string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.available
}

func (a *fakeApplier) ApplyRoute(_ context.Context, _ string, r NormalizedRoute) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.applyRouteErr != nil {
		return a.applyRouteErr
	}
	a.appliedRoutes = append(a.appliedRoutes, r.RouteID)
	return nil
}

func (a *fakeApplier) RemoveRoute(_ context.Context, _ string, r NormalizedRoute) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.rmRouteErr != nil {
		return a.rmRouteErr
	}
	a.removedRoutes = append(a.removedRoutes, r.RouteID)
	return nil
}

func (a *fakeApplier) ApplyDNSRecord(_ context.Context, r NormalizedDNSRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.applyDNSErr != nil {
		return a.applyDNSErr
	}
	a.appliedDNS = append(a.appliedDNS, r.RecordID)
	return nil
}

func (a *fakeApplier) RemoveDNSRecord(_ context.Context, r NormalizedDNSRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.rmDNSErr != nil {
		return a.rmDNSErr
	}
	a.removedDNS = append(a.removedDNS, r.RecordID)
	return nil
}

type testEnv struct {
	store       *store.Store
	audit       *audit.Logger
	outbox      *events.Outbox
	vault       *vault.Vault
	caller      *fakeModuleCaller
	checkpoints *fakeCheckpoints
	applier     *fakeApplier
	dataDir     string
	now         time.Time
	svc         *Service
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	vlt, err := vault.New(hex.EncodeToString(key), st)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := edge.New(edge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	caller := newRealEdgeCaller(t, eng)
	chks := &fakeCheckpoints{retID: "chk-edge-001"}
	app := &fakeApplier{available: true}
	now := time.Date(2026, 12, 25, 8, 30, 0, 0, time.UTC)

	svc, err := New(Config{
		Store:                    st,
		Audit:                    aud,
		Outbox:                   ob,
		ModuleCaller:             caller,
		Secrets:                  vlt,
		Checkpoints:              chks,
		Applier:                  app,
		DataDir:                  dir,
		AllowLoopbackAdapterHTTP: true,
		Now:                      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{
		store: st, audit: aud, outbox: ob, vault: vlt, caller: caller,
		checkpoints: chks, applier: app, dataDir: dir, now: now, svc: svc,
	}
}

func assertNoSecretLeakInDB(t *testing.T, st *store.Store, needles ...string) {
	t.Helper()
	ctx := context.Background()
	queries := []string{
		`SELECT id, tenant_id, name, kind, node_id, auth_scheme, last_error_class, last_summary_json FROM edge_adapter_targets`,
		`SELECT id, tenant_id, project_id, domain, path_prefix, upstream_service, status_reason, approval_id, checkpoint_id FROM edge_routes`,
		`SELECT id, tenant_id, project_id, zone, name, record_type, value, status_reason, approval_id, checkpoint_id FROM edge_dns_records`,
		`SELECT id, tenant_id, project_id, domain, monitor_id, not_after, state, source FROM edge_certificates`,
		`SELECT topic, idempotency_key, payload_json FROM events`,
		`SELECT actor, action, target, status, summary, details_json FROM audit_logs`,
	}
	for _, q := range queries {
		rows, err := st.ReaderDB().QueryContext(ctx, q)
		if err != nil {
			t.Fatalf("leak scan %q: %v", q, err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]string, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			rowStr := strings.Join(vals, " | ")
			for _, needle := range needles {
				if needle != "" && strings.Contains(rowStr, needle) {
					_ = rows.Close()
					t.Fatalf("secret needle %q leaked in query %s: %s", needle, q, rowStr)
				}
			}
		}
		_ = rows.Close()
	}
}

func TestNewValidationTypedNilAndStatus(t *testing.T) {
	env := newTestEnv(t)
	var typedNilCaller *fakeModuleCaller
	var typedNilSecrets *vault.Vault
	var typedNilAudit *audit.Logger
	var typedNilOutbox *events.Outbox
	var typedNilCheckpoints *fakeCheckpoints
	var typedNilApplier *fakeApplier

	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error for missing required deps")
	}
	if _, err := New(Config{Store: env.store, Audit: typedNilAudit, Outbox: env.outbox}); err == nil {
		t.Fatal("expected error for typed-nil audit")
	}
	if _, err := New(Config{Store: env.store, Audit: env.audit, Outbox: typedNilOutbox}); err == nil {
		t.Fatal("expected error for typed-nil outbox")
	}

	svc, err := New(Config{
		Store:        env.store,
		Audit:        env.audit,
		Outbox:       env.outbox,
		ModuleCaller: typedNilCaller,
		Secrets:      typedNilSecrets,
		Checkpoints:  typedNilCheckpoints,
		Applier:      typedNilApplier,
	})
	if err != nil {
		t.Fatalf("New with typed-nil optionals: %v", err)
	}
	ctx := context.Background()
	if svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false for typed-nil caller")
	}
	if svc.ApplierAvailable(ctx, "local-node") {
		t.Fatal("expected ApplierAvailable=false for typed-nil applier")
	}
	st, err := svc.Status(ctx, "local-node")
	if err != nil {
		t.Fatalf("Status offline: %v", err)
	}
	if st.ModuleAvailable || st.ApplierAvailable || st.AdapterCount != 0 || st.RouteCount != 0 || st.DNSRecordCount != 0 || st.CertificateCount != 0 {
		t.Fatalf("unexpected offline Status: %+v", st)
	}

	// Scrubbing two-layer project secret + bearer pattern.
	projSecret := "proj-val-" + "9944112233"
	if err := env.vault.Set(ctx, VaultPurposeProjectSecrets, "proj-1", "EDGE_API_PASS", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}
	fakeTok := "tok_" + "abcdef123456"
	scrubbed := env.svc.scrubSecrets(ctx, "proj-1", "err="+projSecret+" Bearer "+fakeTok)
	if strings.Contains(scrubbed, projSecret) || strings.Contains(scrubbed, fakeTok) || !strings.Contains(scrubbed, "[REDACTED_SECRET]") {
		t.Fatalf("unexpected scrubbed output: %q", scrubbed)
	}
	if env.audit != nil {
		rep, err := env.audit.Verify(ctx)
		if err != nil || !rep.Valid {
			t.Fatalf("audit verify failed: %+v %v", rep, err)
		}
	}
}

func TestServiceValidatorsAndErrorPaths(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if _, err := validateSlug("ok-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := validateSlug("bad\x00id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for control in slug")
	}
	if a, err := validateActor(""); err != nil || a != "system" {
		t.Fatalf("empty actor = %q %v", a, err)
	}
	if _, err := validateActor("a\nb"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for control in actor")
	}
	if _, err := validateActor(strings.Repeat("x", 129)); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for oversized actor")
	}
	if _, ok := validateFQDN("bad\ndomain.test"); ok {
		t.Fatal("expected false for control in FQDN")
	}
	if got := truncateRunes("abcdef", 3); got != "abc" {
		t.Fatalf("truncateRunes = %q, want abc", got)
	}
	if got := sanitizeSlug("!!!", 10); got != "item" {
		t.Fatalf("sanitizeSlug = %q, want item", got)
	}
	if got := sanitizeSlug("A VERY LONG NAME FOR SLUG", 8); len(got) > 8 {
		t.Fatalf("sanitizeSlug long = %q", got)
	}
	if isNilInterface(42) {
		t.Fatal("expected false for non-nilable int")
	}
	env.caller.getErr = errors.New("registry down")
	if env.svc.ModuleAvailable(ctx) {
		t.Fatal("expected false when GetModule fails")
	}
	env.caller.getErr = nil
	for _, tc := range []struct {
		status, circuit string
		want            bool
	}{
		{"healthy", "closed", true},
		{"degraded", "closed", true},
		{"running", "closed", false},
		{"stopped", "closed", false},
		{"circuit_open", "closed", false},
		{"healthy", "open", false},
	} {
		env.caller.status, env.caller.circuit = tc.status, tc.circuit
		if got := env.svc.ModuleAvailable(ctx); got != tc.want {
			t.Fatalf("ModuleAvailable(%q, %q) = %v, want %v", tc.status, tc.circuit, got, tc.want)
		}
	}
	env.caller.status, env.caller.circuit = "healthy", "closed"
	env.caller.callErr = errors.New("rpc timeout")
	if err := env.svc.callModule(ctx, "/v1/plan-route", struct{}{}, nil, 0); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("callModule err = %v, want ErrModuleUnavailable", err)
	}
	env.caller.callErr = nil
	noChk, _ := New(Config{Store: env.store, Audit: env.audit, Outbox: env.outbox})
	if _, err := noChk.requireCheckpoint(ctx, "p", "n", "t", "s", nil); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("nil checkpoint = %v, want ErrCheckpointUnavailable", err)
	}
	_ = env.store.Close()
	if _, err := env.svc.Status(ctx, "local-node"); err == nil {
		t.Fatal("expected error from Status on closed store")
	}
}
