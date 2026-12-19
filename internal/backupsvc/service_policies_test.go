package backupsvc

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type spyCaller struct {
	mu      sync.Mutex
	mod     store.ModuleStateRecord
	modErr  error
	callErr error
	fn      func(ctx context.Context, method, path string, in, out any, budget time.Duration) error
	calls   []string
}

func (c *spyCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.modErr != nil {
		return store.ModuleStateRecord{}, c.modErr
	}
	m := c.mod
	if m.Name == "" {
		m.Name = name
	}
	return m, nil
}

func (c *spyCaller) CallJSONWithTimeout(ctx context.Context, _ string, method, path string, in, out any, budget time.Duration) error {
	c.mu.Lock()
	c.calls = append(c.calls, method+" "+path)
	fn := c.fn
	callErr := c.callErr
	c.mu.Unlock()
	if callErr != nil {
		return callErr
	}
	if fn != nil {
		return fn(ctx, method, path, in, out, budget)
	}
	return nil
}

type spySecrets struct {
	mu         sync.Mutex
	data       map[string][]byte
	gets       atomic.Int32
	sets       atomic.Int32
	deletes    atomic.Int32
	lists      atomic.Int32
	getErr     error
	setErr     error
	deleteErr  error
	deriveHits atomic.Int32
	deriveErr  error
}

func newSpySecrets() *spySecrets {
	return &spySecrets{data: map[string][]byte{}}
}

func (s *spySecrets) k(scope, key string) string { return scope + "\x00" + key }

func (s *spySecrets) Set(_ context.Context, _, scope, key string, plaintext []byte) error {
	s.sets.Add(1)
	if s.setErr != nil {
		return s.setErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[s.k(scope, key)] = bytes.Clone(plaintext)
	return nil
}

func (s *spySecrets) Get(_ context.Context, _, scope, key string) ([]byte, error) {
	s.gets.Add(1)
	if s.getErr != nil {
		return nil, s.getErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.data[s.k(scope, key)]
	if !ok {
		return nil, store.ErrNotFound
	}
	return bytes.Clone(b), nil
}

func (s *spySecrets) Delete(_ context.Context, scope, key string) error {
	s.deletes.Add(1)
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[s.k(scope, key)]; !ok {
		return store.ErrNotFound
	}
	delete(s.data, s.k(scope, key))
	return nil
}

func (s *spySecrets) ListKeys(_ context.Context, scope string) ([]string, error) {
	s.lists.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := scope + "\x00"
	out := []string{}
	for k := range s.data {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out, nil
}

func (s *spySecrets) DeriveSubkey(_ string) ([]byte, error) {
	s.deriveHits.Add(1)
	if s.deriveErr != nil {
		return nil, s.deriveErr
	}
	return bytes.Repeat([]byte{0x42}, AES256KeyBytes), nil
}

func newTestFixture(t *testing.T, caller ModuleCaller, sec *spySecrets, allowInsecure bool) (*Service, *store.Store, *audit.Logger, *events.Outbox) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	ob, err := events.New(st, events.Config{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		Store:                st,
		Audit:                aud,
		Outbox:               ob,
		ModuleCaller:         caller,
		Secrets:              sec,
		Subkeys:              sec,
		Clock:                func() time.Time { return now },
		TickInterval:         25 * time.Millisecond,
		AllowInsecurePBSHTTP: allowInsecure,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, aud, ob
}

func TestNewAndTypedNilFailIsolationPrecedence(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, _ := audit.New(st)
	ob, _ := events.New(st, events.Config{})

	if _, err := New(Config{Audit: aud, Outbox: ob}); err == nil {
		t.Fatal("expected error for missing store")
	}
	if _, err := New(Config{Store: st, Audit: aud, Outbox: ob, MaxRawArchiveBytes: MaxRawArchiveInputBytes + 1}); err == nil {
		t.Fatal("expected error for MaxRawArchiveBytes > limit")
	}
	if _, err := New(Config{Store: st, Audit: aud, Outbox: ob, MaxRawArchiveBytes: -1}); err == nil {
		t.Fatal("expected error for negative MaxRawArchiveBytes")
	}

	var typedNilCaller *spyCaller
	var typedNilSecrets *spySecrets
	svcNil, err := New(Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: typedNilCaller,
		Secrets:      typedNilSecrets,
		Subkeys:      typedNilSecrets,
	})
	if err != nil {
		t.Fatalf("New with typed nils failed: %v", err)
	}
	if svcNil.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false for typed-nil caller")
	}

	// Z5: module unavailability must happen BEFORE Vault reads, key derivation, or snapshots.
	sec := newSpySecrets()
	circuitOpen := &spyCaller{mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "open"}}
	svc, _, _, _ := newTestFixture(t, circuitOpen, sec, false)
	if svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false when circuit is open")
	}
	if _, err := svc.RunBackup(ctx, "admin", "pol-a"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("RunBackup = %v, want ErrModuleUnavailable", err)
	}
	if _, err := svc.VerifyPBS(ctx, "admin", "pol-pbs"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("VerifyPBS = %v, want ErrModuleUnavailable", err)
	}
	if _, err := svc.RunRestoreDrill(ctx, "admin", "run-a"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("RunRestoreDrill = %v, want ErrModuleUnavailable", err)
	}
	if _, err := svc.EvaluateAndRunDue(ctx); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("EvaluateAndRunDue = %v, want ErrModuleUnavailable", err)
	}
	if sec.gets.Load() != 0 || sec.deriveHits.Load() != 0 || sec.lists.Load() != 0 {
		t.Fatalf("Vault/subkeys touched while module unavailable: gets=%d derive=%d lists=%d",
			sec.gets.Load(), sec.deriveHits.Load(), sec.lists.Load())
	}
}

func TestPolicyValidationHTTPSByDefaultAndWriteOnlySecrets(t *testing.T) {
	ctx := context.Background()
	sec := newSpySecrets()
	caller := &spyCaller{mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}}
	svc, _, _, _ := newTestFixture(t, caller, sec, false)

	badURLs := []string{
		"http://pbs.example.invalid:8007",
		"https://user:pass@pbs.example.invalid:8007",
		"https://pbs.example.invalid:8007?foo=bar",
		"https://pbs.example.invalid:8007#frag",
		"https://169.254.169.254:8007",
		"https://0.0.0.0:8007",
		"ftp://pbs.example.invalid:8007",
	}
	for _, bad := range badURLs {
		if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
			ID: "pbs-bad", Name: "Bad", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
			PBSDatastore: "ds1", PBSBaseURL: bad, PBSAuthID: "synapse@pbs!mon", PBSAuthSecret: "sec-12345678",
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for PBS URL %q, got %v", bad, err)
		}
	}

	// Valid HTTPS policy with path stripped in PolicyView.
	created, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "pbs-prod", Name: "PBS Prod", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
		PBSDatastore: "main-ds", PBSBaseURL: "https://pbs.example.invalid:8007/subpath/",
		PBSAuthID: "synapse@pbs!mon", PBSAuthSecret: "pbs-super-secret-value-1",
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}
	if !created.PBSConfigured || created.PBSHost != "https://pbs.example.invalid:8007" {
		t.Fatalf("unexpected PolicyView: %+v", created)
	}

	// Update omitting PBSAuthSecret must preserve existing secret.
	updated, err := svc.UpdatePolicy(ctx, "admin", "pbs-prod", PolicyInput{
		Name: "PBS Prod Updated", Kind: KindPBSMonitor, Enabled: true, IntervalS: 7200,
		PBSDatastore: "main-ds", PBSNode: "pve1",
	})
	if err != nil {
		t.Fatalf("UpdatePolicy preserve: %v", err)
	}
	if !updated.PBSConfigured || updated.PBSHost != "https://pbs.example.invalid:8007" || updated.IntervalS != 7200 {
		t.Fatalf("expected preserved PBS creds on update, got %+v", updated)
	}

	// ID mismatch on UpdatePolicy must fail.
	if _, err := svc.UpdatePolicy(ctx, "admin", "pbs-prod", PolicyInput{
		ID: "other-id", Name: "X", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "main-ds",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on ID mutation, got %v", err)
	}

	// ClearPBSCredentials removes Vault entry.
	cleared, err := svc.UpdatePolicy(ctx, "admin", "pbs-prod", PolicyInput{
		Name: "PBS Prod Cleared", Kind: KindPBSMonitor, Enabled: false, IntervalS: 7200,
		PBSDatastore: "main-ds", ClearPBSCredentials: true,
	})
	if err != nil {
		t.Fatalf("UpdatePolicy clear: %v", err)
	}
	if cleared.PBSConfigured || cleared.PBSHost != "" {
		t.Fatalf("expected cleared PBS creds, got %+v", cleared)
	}

	// Re-add then delete policy removes Vault entry cleanly.
	if _, err := svc.UpdatePolicy(ctx, "admin", "pbs-prod", PolicyInput{
		Name: "PBS Prod Readded", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
		PBSDatastore: "main-ds", PBSBaseURL: "https://pbs.example.invalid:8007",
		PBSAuthID: "synapse@pbs!mon", PBSAuthSecret: "pbs-super-secret-value-2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeletePolicy(ctx, "admin", "pbs-prod"); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	if keys, _ := sec.ListKeys(ctx, ScopeBackup); len(keys) != 0 {
		t.Fatalf("expected Vault PBS credentials deleted on DeletePolicy, got %v", keys)
	}

	// AllowInsecurePBSHTTP permits http://127.0.0.1 loopback for tests.
	svcInsec, _, _, _ := newTestFixture(t, caller, newSpySecrets(), true)
	polLoop, err := svcInsec.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "pbs-loop", Name: "PBS Loop", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
		PBSDatastore: "loop", PBSBaseURL: "http://127.0.0.1:18007",
		PBSAuthID: "synapse@pbs!mon", PBSAuthSecret: "loop-secret-1234",
	})
	if err != nil || !polLoop.PBSConfigured || polLoop.PBSHost != "http://127.0.0.1:18007" {
		t.Fatalf("expected loopback HTTP allowed when AllowInsecurePBSHTTP=true, got %+v (%v)", polLoop, err)
	}

	// DecodeJSON strictness.
	var dst PolicyInput
	if err := DecodeJSON(strings.NewReader(`{"id":"a","unknown":1}`), &dst); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on unknown field, got %v", err)
	}
	if err := DecodeJSON(strings.NewReader(`null`), &dst); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on null, got %v", err)
	}
	if err := DecodeJSON(strings.NewReader(`{"id":"a"}{"id":"b"}`), &dst); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on trailing JSON, got %v", err)
	}
}

func TestSchedulerStartStopCleanShutdown(t *testing.T) {
	ctx := context.Background()
	var scheduleCalls atomic.Int32
	caller := &spyCaller{
		mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
		fn: func(_ context.Context, _, path string, _, out any, _ time.Duration) error {
			if path == "/v1/schedule-due" {
				scheduleCalls.Add(1)
				*(out.(*ScheduleDueResponse)) = ScheduleDueResponse{
					OK: true, DueRuns: []DueRun{}, DueDrills: []DueDrill{}, PruneRunIDs: []string{},
				}
			}
			return nil
		},
	}
	svc, _, _, _ := newTestFixture(t, caller, newSpySecrets(), false)
	if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "sched-pol", Name: "Scheduled", Kind: KindCoreArchive,
		Enabled: true, IntervalS: 3600, RetainCount: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for scheduleCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	svc.Stop()
	svc.Stop()
	if scheduleCalls.Load() == 0 {
		t.Fatal("expected scheduler tick to call /v1/schedule-due")
	}
}

func TestListsRollbackValidationAndScrubEdgeCases(t *testing.T) {
	ctx := context.Background()
	sec := newSpySecrets()
	caller := &spyCaller{mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}}
	svc, _, _, _ := newTestFixture(t, caller, sec, false)

	// Invalid IDs on read-only queries.
	if _, err := svc.GetPolicy(ctx, "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetPolicy bad id = %v", err)
	}
	if _, err := svc.GetRun(ctx, "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetRun bad id = %v", err)
	}
	if _, err := svc.ListRuns(ctx, "BAD_ID", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListRuns bad id = %v", err)
	}
	if _, err := svc.ListVerifyResults(ctx, "BAD_ID", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListVerifyResults bad id = %v", err)
	}
	if _, err := svc.ListRestoreDrills(ctx, "BAD_ID", "", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListRestoreDrills bad policy = %v", err)
	}
	if _, err := svc.ListRestoreDrills(ctx, "", "BAD_ID", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListRestoreDrills bad run = %v", err)
	}
	if list, err := svc.ListPolicies(ctx); err != nil || len(list) != 0 {
		t.Fatalf("ListPolicies empty = %+v (%v)", list, err)
	}
	if runs, err := svc.ListRuns(ctx, "", 10); err != nil || len(runs) != 0 {
		t.Fatalf("ListRuns empty = %+v (%v)", runs, err)
	}
	if vrs, err := svc.ListVerifyResults(ctx, "", 10); err != nil || len(vrs) != 0 {
		t.Fatalf("ListVerifyResults empty = %+v (%v)", vrs, err)
	}
	if drs, err := svc.ListRestoreDrills(ctx, "", "", 10); err != nil || len(drs) != 0 {
		t.Fatalf("ListRestoreDrills empty = %+v (%v)", drs, err)
	}

	// Policy validation rejections.
	badInputs := []PolicyInput{
		{ID: "p1", Name: "", Kind: KindCoreArchive, IntervalS: 3600},
		{ID: "p1", Name: "N", Kind: "other", IntervalS: 3600},
		{ID: "p1", Name: "N", Kind: KindCoreArchive, IntervalS: 10},
		{ID: "p1", Name: "N", Kind: KindCoreArchive, IntervalS: 3600, DrillIntervalS: 100},
		{ID: "p1", Name: "N", Kind: KindCoreArchive, IntervalS: 3600, RetainCount: 20000},
		{ID: "p1", Name: "N", Kind: KindCoreArchive, IntervalS: 3600, PBSStaleHours: -1},
		{ID: "p1", Name: "N", Kind: KindCoreArchive, IntervalS: 3600, PBSTimeoutMS: 10},
		{ID: "p1", Name: "N", Kind: KindCoreArchive, IntervalS: 3600, PBSDatastore: "ds1"},
		{ID: "p1", Name: "N", Kind: KindPBSMonitor, IntervalS: 3600, DrillIntervalS: 3600, PBSDatastore: "ds1"},
		{ID: "p1", Name: "N", Kind: KindPBSMonitor, IntervalS: 3600, PBSDatastore: "bad..ds"},
		{ID: "p1", Name: "N", Kind: KindPBSMonitor, IntervalS: 3600, PBSDatastore: "ds1", PBSNode: "bad/node"},
		{ID: "p1", Name: "N", Kind: KindPBSMonitor, IntervalS: 3600, PBSDatastore: "ds1", PBSBaseURL: "https://pbs.example.invalid", PBSAuthID: "bad:id", PBSAuthSecret: "sec"},
	}
	for _, bi := range badInputs {
		if _, err := svc.CreatePolicy(ctx, "admin", bi); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %+v, got %v", bi, err)
		}
	}
	if _, err := svc.CreatePolicy(ctx, "bad\nactor", PolicyInput{ID: "p1", Name: "N", Kind: KindCoreArchive, IntervalS: 3600}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for control-char actor, got %v", err)
	}

	// Rollback policy row when Vault Set fails.
	sec.setErr = errors.New("vault write failed")
	if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "pbs-rollback", Name: "Rollback", Kind: KindPBSMonitor, IntervalS: 3600,
		PBSDatastore: "ds1", PBSBaseURL: "https://pbs.example.invalid", PBSAuthID: "user@pbs!tok", PBSAuthSecret: "secret-1234",
	}); err == nil {
		t.Fatal("expected error when Vault Set fails")
	}
	if _, err := svc.GetPolicy(ctx, "pbs-rollback"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected rolled-back policy absent, got %v", err)
	}
	sec.setErr = nil

	// ListPolicies returns configured PBS view + scrubText branches.
	if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "pbs-list", Name: "List", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
		PBSDatastore: "ds1", PBSBaseURL: "https://pbs.example.invalid:8007", PBSAuthID: "user@pbs!tok", PBSAuthSecret: "secret-9876",
	}); err != nil {
		t.Fatal(err)
	}
	if list, err := svc.ListPolicies(ctx); err != nil || len(list) != 1 || !list[0].PBSConfigured {
		t.Fatalf("unexpected ListPolicies: %+v (%v)", list, err)
	}
	if _, err := svc.UpdatePolicy(ctx, "admin", "pbs-list", PolicyInput{
		Name: "Converted", Kind: KindCoreArchive, Enabled: true, IntervalS: 3600,
	}); err != nil {
		t.Fatal(err)
	}
	if keys, _ := sec.ListKeys(ctx, ScopeBackup); len(keys) != 0 {
		t.Fatalf("expected PBS creds deleted on conversion to core_archive, got %v", keys)
	}

	raw := `password="quotedVal" token='singleVal' api_key=false secret=` + RedactedPlaceholder + ` Bearer ` + RedactedPlaceholder
	scrubbed := scrubText(raw, []string{"short", "long-known-secret", "long-known-secret"})
	if strings.Contains(scrubbed, "quotedVal") || strings.Contains(scrubbed, "singleVal") || !strings.Contains(scrubbed, "api_key=false") {
		t.Fatalf("unexpected scrubText output: %q", scrubbed)
	}
	if err := DecodeJSON(strings.NewReader(""), &PolicyInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty JSON, got %v", err)
	}
	if sanitizeRunErrorClass("weird") != "seal_failed" || sanitizePBSErrorClass("weird") != "upstream_error" || sanitizeDrillErrorClass("weird") != "corrupt_archive" {
		t.Fatal("unexpected default error class sanitization")
	}
}
