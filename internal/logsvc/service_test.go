package logsvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type stubModuleCaller struct {
	state store.ModuleStateRecord
	err   error
	call  func(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error
}

func (m *stubModuleCaller) GetModule(context.Context, string) (store.ModuleStateRecord, error) {
	return m.state, m.err
}

func (m *stubModuleCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error {
	if m.call == nil {
		return errors.New("unexpected CallJSONWithTimeout")
	}
	return m.call(ctx, name, method, path, in, out, budget)
}

type valueModuleCaller struct{}

func (valueModuleCaller) GetModule(context.Context, string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}, nil
}

func (valueModuleCaller) CallJSONWithTimeout(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
	switch {
	case strings.HasSuffix(path, "/v1/query"):
		resp := out.(*wireQueryResponse)
		resp.OK = true
		resp.Entries = nil
	case strings.HasSuffix(path, "/v1/detect-burst"):
		resp := out.(*wireDetectBurstResponse)
		resp.OK = true
		resp.BurstDetected = false
		resp.Threshold = 5
		resp.WindowSeconds = 300
	}
	return nil
}

type brokenSecretStore struct {
	keys    []string
	listErr error
	getErr  error
}

func (b *brokenSecretStore) ListKeys(context.Context, string) ([]string, error) {
	if b.listErr != nil {
		return nil, b.listErr
	}
	if b.keys != nil {
		return b.keys, nil
	}
	return []string{"API_KEY"}, nil
}

func (b *brokenSecretStore) Get(context.Context, string, string, string) ([]byte, error) {
	return nil, b.getErr
}

type failingOutbox struct{}

func (failingOutbox) Publish(context.Context, events.PublishInput) (*events.Event, bool, error) {
	return nil, false, errors.New("outbox publish failed")
}

type failingAudit struct{}

func (failingAudit) Append(context.Context, audit.EntryInput) (*audit.Entry, error) {
	return nil, errors.New("audit append failed")
}

func newOfflineTestService(t *testing.T, caller ModuleCaller, secrets SecretStore) (*Service, *store.Store, *audit.Logger, *events.Outbox) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("init audit: %v", err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatalf("init outbox: %v", err)
	}
	fixedNow := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	svc, err := New(Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: caller,
		Secrets:      secrets,
		Clock:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("logsvc.New: %v", err)
	}
	return svc, st, aud, ob
}

func TestNewTypedNilGuardOfflineCRUDAndAuditChain(t *testing.T) {
	ctx := context.Background()
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error when required dependencies are missing")
	}

	var typedNilCaller *stubModuleCaller
	var typedNilSecrets *brokenSecretStore
	svc, st, aud, ob := newOfflineTestService(t, typedNilCaller, typedNilSecrets)

	// Default Clock == nil + value-receiver ModuleCaller (non-pointer reflect kind) + nil Entries slice normalization
	valSvc, err := New(Config{Store: st, Audit: aud, Outbox: ob, ModuleCaller: valueModuleCaller{}})
	if err != nil {
		t.Fatalf("New with valueModuleCaller: %v", err)
	}
	if qRes, err := valSvc.Query(ctx, QueryInput{Source: SourceDocker, Target: "core"}); err != nil || qRes.Entries == nil {
		t.Fatalf("valueModuleCaller Query = %+v (%v)", qRes, err)
	}
	if bRes, err := valSvc.DetectBurst(ctx, "", DetectBurstInput{Source: SourceDocker, Target: "core"}); err != nil || bRes.BurstDetected {
		t.Fatalf("valueModuleCaller DetectBurst no-burst = %+v (%v)", bRes, err)
	}

	if svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false for typed-nil ModuleCaller")
	}
	if _, err := svc.Query(ctx, QueryInput{Source: SourceDocker, Target: "-bad"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Query invalid target = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.Query(ctx, QueryInput{Source: SourceDocker, Target: "synapse-core"}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("Query with typed-nil ModuleCaller = %v, want ErrModuleUnavailable", err)
	}
	if _, err := svc.DetectBurst(ctx, "bad\x00actor", DetectBurstInput{Source: SourceDocker, Target: "core"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DetectBurst invalid actor = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.DetectBurst(ctx, "user:admin", DetectBurstInput{Source: SourceDocker, Target: "-bad"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DetectBurst invalid target = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.DetectBurst(ctx, "user:admin", DetectBurstInput{Source: SourceDocker, Target: "synapse-core"}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("DetectBurst with typed-nil ModuleCaller = %v, want ErrModuleUnavailable", err)
	}

	// Validation error branches on CRUD methods
	if _, err := svc.CreateSavedQuery(ctx, "", SavedQueryInput{ID: "ab", Name: "N", Source: SourceDocker, Target: "c"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on CreateSavedQuery")
	}
	if _, err := svc.UpdateSavedQuery(ctx, "user:admin", "BAD", SavedQueryInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on UpdateSavedQuery invalid ID")
	}
	if _, err := svc.UpdateSavedQuery(ctx, "", "valid-id", SavedQueryInput{Name: "N", Source: SourceDocker, Target: "c"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on UpdateSavedQuery invalid actor")
	}
	if _, err := svc.UpdateSavedQuery(ctx, "user:admin", "missing-id", SavedQueryInput{Name: "N", Source: SourceDocker, Target: "c"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("expected ErrNotFound on UpdateSavedQuery missing")
	}
	if _, err := svc.GetSavedQuery(ctx, "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on GetSavedQuery")
	}
	if err := svc.DeleteSavedQuery(ctx, "", "valid-id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on DeleteSavedQuery actor")
	}
	if err := svc.DeleteSavedQuery(ctx, "user:admin", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on DeleteSavedQuery ID")
	}
	if err := svc.DeleteSavedQuery(ctx, "user:admin", "missing-id"); !errors.Is(err, ErrNotFound) {
		t.Fatal("expected ErrNotFound on DeleteSavedQuery missing")
	}
	if _, err := svc.CreateBookmark(ctx, "", BookmarkInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on CreateBookmark")
	}
	if _, err := svc.GetBookmark(ctx, "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on GetBookmark")
	}
	if err := svc.DeleteBookmark(ctx, "", "valid-id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on DeleteBookmark actor")
	}
	if err := svc.DeleteBookmark(ctx, "user:admin", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput on DeleteBookmark ID")
	}
	if err := svc.DeleteBookmark(ctx, "user:admin", "missing-id"); !errors.Is(err, ErrNotFound) {
		t.Fatal("expected ErrNotFound on DeleteBookmark missing")
	}

	// Offline SavedQuery CRUD + audit actions
	createdQ, err := svc.CreateSavedQuery(ctx, "user:admin", SavedQueryInput{
		ID: "core-errors", Name: "Core Journal Errors", Source: SourceJournald,
		Target: "synapse.service", Level: LevelError, Contains: "panic", LimitLines: 150,
	})
	if err != nil || createdQ.ID != "core-errors" || createdQ.LimitLines != 150 {
		t.Fatalf("CreateSavedQuery = %+v (%v)", createdQ, err)
	}
	if _, err := svc.CreateSavedQuery(ctx, "user:admin", SavedQueryInput{
		ID: "core-errors", Name: "Dup", Source: SourceJournald, Target: "synapse.service",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateSavedQuery = %v, want ErrConflict", err)
	}
	if _, err := svc.UpdateSavedQuery(ctx, "user:admin", "core-errors", SavedQueryInput{
		ID: "mismatched-id", Name: "Updated", Source: SourceJournald, Target: "synapse.service",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ID-mismatch UpdateSavedQuery = %v, want ErrInvalidInput", err)
	}

	updatedQ, err := svc.UpdateSavedQuery(ctx, "user:admin", "core-errors", SavedQueryInput{
		Name: "Core Journal Warnings", Source: SourceJournald, Target: "synapse.service",
		Level: LevelWarn, Contains: "timeout", LimitLines: 200,
	})
	if err != nil || updatedQ.Name != "Core Journal Warnings" || updatedQ.Level != LevelWarn || updatedQ.CreatedAt != createdQ.CreatedAt {
		t.Fatalf("UpdateSavedQuery = %+v (%v)", updatedQ, err)
	}
	queries, err := svc.ListSavedQueries(ctx)
	if err != nil || len(queries) != 1 || queries[0].ID != "core-errors" {
		t.Fatalf("ListSavedQueries = %+v (%v)", queries, err)
	}
	if gotQ, err := svc.GetSavedQuery(ctx, "core-errors"); err != nil || gotQ.LimitLines != 200 {
		t.Fatalf("GetSavedQuery = %+v (%v)", gotQ, err)
	}
	if err := svc.DeleteSavedQuery(ctx, "user:admin", "core-errors"); err != nil {
		t.Fatalf("DeleteSavedQuery: %v", err)
	}

	// Offline Bookmark CRUD + audit actions
	bm, err := svc.CreateBookmark(ctx, "user:admin", BookmarkInput{
		ID: "incident-anchor", Name: "Incident Start", Source: SourceWorkspace,
		Target: "demo/app.log", AnchorTS: "2026-12-18T11:55:00Z", Note: "Spike started",
	})
	if err != nil || bm.ID != "incident-anchor" {
		t.Fatalf("CreateBookmark = %+v (%v)", bm, err)
	}
	if _, err := svc.CreateBookmark(ctx, "user:admin", BookmarkInput{
		ID: "incident-anchor", Name: "Dup", Source: SourceWorkspace, Target: "demo/app.log", AnchorTS: "2026-12-18T11:55:00Z",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateBookmark = %v, want ErrConflict", err)
	}
	bookmarks, err := svc.ListBookmarks(ctx)
	if err != nil || len(bookmarks) != 1 || bookmarks[0].ID != "incident-anchor" {
		t.Fatalf("ListBookmarks = %+v (%v)", bookmarks, err)
	}
	if gotBM, err := svc.GetBookmark(ctx, "incident-anchor"); err != nil || gotBM.Note != "Spike started" {
		t.Fatalf("GetBookmark = %+v (%v)", gotBM, err)
	}
	if err := svc.DeleteBookmark(ctx, "user:admin", "incident-anchor"); err != nil {
		t.Fatalf("DeleteBookmark: %v", err)
	}

	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid || rep.TotalEntries != 5 {
		t.Fatalf("audit Verify = %+v (%v)", rep, err)
	}
}

func TestModuleAvailabilityVaultFailClosedAndBurstErrorBranches(t *testing.T) {
	ctx := context.Background()

	states := []struct {
		name  string
		state store.ModuleStateRecord
		err   error
		want  bool
	}{
		{name: "healthy closed", state: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}, want: true},
		{name: "degraded half_open", state: store.ModuleStateRecord{Status: "degraded", CircuitState: "half_open"}, want: true},
		{name: "healthy but circuit open", state: store.ModuleStateRecord{Status: "healthy", CircuitState: "open"}, want: false},
		{name: "stopped", state: store.ModuleStateRecord{Status: "stopped", CircuitState: "closed"}, want: false},
		{name: "lookup error", err: errors.New("not registered"), want: false},
	}
	for _, tc := range states {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, _ := newOfflineTestService(t, &stubModuleCaller{state: tc.state, err: tc.err}, nil)
			if got := svc.ModuleAvailable(ctx); got != tc.want {
				t.Fatalf("ModuleAvailable() = %v, want %v", got, tc.want)
			}
		})
	}

	neverCall := &stubModuleCaller{
		state: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
		call: func(context.Context, string, string, string, any, any, time.Duration) error {
			t.Fatal("module IPC must NOT be called when Vault secret decryption fails")
			return nil
		},
	}

	t.Run("nil-secret-store-with-stored-project-secrets", func(t *testing.T) {
		svc, st, _, _ := newOfflineTestService(t, neverCall, nil)
		_ = st.PutVaultEntry(ctx, store.VaultRecord{
			Scope: "project:demo", SecretKey: "DB_PASS", Purpose: PurposeProjectSecrets,
			Nonce: []byte("123456789012"), Ciphertext: []byte("corrupt"),
		})
		if _, err := svc.Query(ctx, QueryInput{Source: SourceDocker, Target: "core"}); !errors.Is(err, ErrSecretsUnavailable) {
			t.Fatalf("got %v, want ErrSecretsUnavailable", err)
		}
	})

	t.Run("decrypt-and-list-errors-and-mixed-purpose-skip", func(t *testing.T) {
		svc, st, _, _ := newOfflineTestService(t, neverCall, &brokenSecretStore{getErr: errors.New("AEAD failed")})
		_ = st.PutVaultEntry(ctx, store.VaultRecord{
			Scope: "project:demo", SecretKey: "API_KEY", Purpose: PurposeProjectSecrets,
			Nonce: []byte("123456789012"), Ciphertext: []byte("corrupt"),
		})
		if _, err := svc.Query(ctx, QueryInput{Source: SourceDocker, Target: "core"}); !errors.Is(err, ErrSecretsUnavailable) {
			t.Fatalf("Query decrypt fail = %v, want ErrSecretsUnavailable", err)
		}
		if _, err := svc.DetectBurst(ctx, "user:admin", DetectBurstInput{Source: SourceDocker, Target: "core"}); !errors.Is(err, ErrSecretsUnavailable) {
			t.Fatalf("DetectBurst decrypt fail = %v, want ErrSecretsUnavailable", err)
		}

		svcListErr, st2, _, _ := newOfflineTestService(t, neverCall, &brokenSecretStore{listErr: errors.New("list failed")})
		_ = st2.PutVaultEntry(ctx, store.VaultRecord{
			Scope: "project:demo", SecretKey: "API_KEY", Purpose: PurposeProjectSecrets,
			Nonce: []byte("123456789012"), Ciphertext: []byte("corrupt"),
		})
		if _, err := svcListErr.Query(ctx, QueryInput{Source: SourceDocker, Target: "core"}); !errors.Is(err, ErrSecretsUnavailable) {
			t.Fatalf("Query list fail = %v, want ErrSecretsUnavailable", err)
		}

		// Mixed purpose + concurrent deletion (store.ErrNotFound) are skipped cleanly without error
		svcSkip, st3, _, _ := newOfflineTestService(t, valueModuleCaller{}, &brokenSecretStore{
			keys:   []string{"DELETED_KEY", "OTHER_PURPOSE_KEY", "API_KEY"},
			getErr: store.ErrNotFound,
		})
		_ = st3.PutVaultEntry(ctx, store.VaultRecord{
			Scope: "project:demo", SecretKey: "OTHER_PURPOSE_KEY", Purpose: "auth-totp",
			Nonce: []byte("123456789012"), Ciphertext: []byte("ct"),
		})
		_ = st3.PutVaultEntry(ctx, store.VaultRecord{
			Scope: "project:demo", SecretKey: "API_KEY", Purpose: PurposeProjectSecrets,
			Nonce: []byte("123456789012"), Ciphertext: []byte("ct"),
		})
		if _, err := svcSkip.Query(ctx, QueryInput{Source: SourceDocker, Target: "core"}); err != nil {
			t.Fatalf("expected clean skip on ErrNotFound/other purpose, got %v", err)
		}
	})

	t.Run("burst-prequery-failures-outbox-error-and-audit-error", func(t *testing.T) {
		sourceFailCaller := &stubModuleCaller{
			state: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
			call: func(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
				if strings.HasSuffix(path, "/v1/query") {
					resp := out.(*wireQueryResponse)
					resp.OK = false
					resp.ErrorClass = "not_found"
				}
				return nil
			},
		}
		svcNotFound, _, _, _ := newOfflineTestService(t, sourceFailCaller, nil)
		nfRes, err := svcNotFound.DetectBurst(ctx, "user:admin", DetectBurstInput{Source: SourceWorkspace, Target: "demo/missing.log"})
		if err != nil || nfRes.OK || nfRes.ErrorClass != "not_found" {
			t.Fatalf("DetectBurst prequery not_found = %+v (%v)", nfRes, err)
		}

		burstEventCaller := &stubModuleCaller{
			state: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
			call: func(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
				if strings.HasSuffix(path, "/v1/detect-burst") {
					resp := out.(*wireDetectBurstResponse)
					resp.OK = true
					resp.BurstDetected = true
					resp.ErrorCount = 5
					resp.Threshold = 5
					resp.WindowSeconds = 300
					resp.Event = &BurstEvent{
						Topic: TopicErrorBurstDetected, Source: SourceDocker, Target: "core",
						ErrorCount: 5, WindowSeconds: 300, SampleMessage: "boom",
						DetectedAt: "2026-12-18T12:00:00Z", IdempotencyKey: "logs:burst:docker:abc",
					}
				}
				return nil
			},
		}
		_, st, aud, ob := newOfflineTestService(t, burstEventCaller, nil)

		svcFailOutbox, _ := New(Config{Store: st, Audit: aud, Outbox: failingOutbox{}, ModuleCaller: burstEventCaller})
		if _, err := svcFailOutbox.DetectBurst(ctx, "user:admin", DetectBurstInput{
			Source: SourceDocker, Target: "core",
			Entries: []BurstInputEntry{{TS: "2026-12-18T12:00:00Z", Level: "error", Message: "boom"}},
		}); err == nil {
			t.Fatal("expected outbox publish error")
		}

		svcFailAudit, _ := New(Config{Store: st, Audit: failingAudit{}, Outbox: ob, ModuleCaller: burstEventCaller})
		if _, err := svcFailAudit.DetectBurst(ctx, "user:admin", DetectBurstInput{
			Source: SourceDocker, Target: "core",
			Entries: []BurstInputEntry{{TS: "2026-12-18T12:00:00Z", Level: "error", Message: "boom"}},
		}); err == nil {
			t.Fatal("expected audit append error")
		}
	})
}
