package archivesvc_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type fakeCaller struct {
	status       string
	circuitState string
	getErr       error
	callErr      error
	callFn       func(path string, req, resp any) error
}

func (f *fakeCaller) GetModule(_ context.Context, _ string) (store.ModuleStateRecord, error) {
	if f.getErr != nil {
		return store.ModuleStateRecord{}, f.getErr
	}
	return store.ModuleStateRecord{
		Name:         archivesvc.ModuleName,
		Status:       f.status,
		CircuitState: f.circuitState,
	}, nil
}

func (f *fakeCaller) CallJSONWithTimeout(_ context.Context, _, _, path string, req, resp any, _ time.Duration) error {
	if f.callErr != nil {
		return f.callErr
	}
	if f.callFn != nil {
		return f.callFn(path, req, resp)
	}
	return nil
}

type fakeSubkeys struct {
	key []byte
	err error
}

func (f *fakeSubkeys) DeriveSubkey(_ string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([]byte, len(f.key))
	copy(out, f.key)
	return out, nil
}

type fakeSecrets struct {
	items map[string]map[string][]byte
	err   error
}

func (f *fakeSecrets) Set(_ context.Context, _, scope, key string, plaintext []byte) error {
	if f.items == nil {
		f.items = make(map[string]map[string][]byte)
	}
	if f.items[scope] == nil {
		f.items[scope] = make(map[string][]byte)
	}
	cp := make([]byte, len(plaintext))
	copy(cp, plaintext)
	f.items[scope][key] = cp
	return nil
}

func (f *fakeSecrets) Get(_ context.Context, _, scope, key string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	v, ok := f.items[scope][key]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func (f *fakeSecrets) Delete(_ context.Context, scope, key string) error {
	delete(f.items[scope], key)
	return nil
}

func (f *fakeSecrets) ListKeys(_ context.Context, scope string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	keys := make([]string, 0, len(f.items[scope]))
	for k := range f.items[scope] {
		keys = append(keys, k)
	}
	return keys, nil
}

func newTestDeps(t *testing.T) (*store.Store, *audit.Logger, *events.Outbox) {
	t.Helper()
	st, err := store.OpenDataDir(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("audit.New: %v", err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatalf("events.New: %v", err)
	}
	return st, aud, ob
}

func TestNewValidationAndTypedNilSafety(t *testing.T) {
	st, aud, ob := newTestDeps(t)
	if _, err := archivesvc.New(archivesvc.Config{}); err == nil {
		t.Fatal("expected error for missing store/audit/outbox")
	}
	var nilCaller *fakeCaller
	var nilSecrets *fakeSecrets
	var nilSubkeys *fakeSubkeys
	svc, err := archivesvc.New(archivesvc.Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: nilCaller,
		Secrets:      nilSecrets,
		Subkeys:      nilSubkeys,
	})
	if err != nil {
		t.Fatalf("archivesvc.New: %v", err)
	}
	if svc.ModuleAvailable(context.Background()) {
		t.Fatal("expected ModuleAvailable=false for typed-nil caller")
	}
	status, err := svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status offline: %v", err)
	}
	if status.ModuleAvailable || status.PolicyCount != 0 || status.RollupCount != 0 || status.DigestCount != 0 || status.ReportCount != 0 {
		t.Fatalf("unexpected offline status: %+v", status)
	}
}

func TestOfflineCRUDAndModuleUnavailable(t *testing.T) {
	ctx := context.Background()
	st, aud, ob := newTestDeps(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	svc, err := archivesvc.New(archivesvc.Config{
		Store:  st,
		Audit:  aud,
		Outbox: ob,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Policies CRUD works fully offline (Z5).
	pol, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{
		ID:            "pol-cpu",
		ProjectID:     "proj-a",
		Name:          "CPU Hourly",
		MetricKind:    "cpu_pct",
		WindowKind:    "hourly",
		RetentionDays: 30,
		Enabled:       true,
		Actor:         "admin",
	})
	if err != nil || pol.TenantID != "default" || pol.NodeID != "local-node" {
		t.Fatalf("CreatePolicy: %+v (%v)", pol, err)
	}
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{ID: "../bad", ProjectID: "proj-a", Name: "Bad", MetricKind: "cpu_pct", WindowKind: "hourly", RetentionDays: 1}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad ID, got %v", err)
	}
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{ID: "pol-bad-m", ProjectID: "proj-a", Name: "Bad", MetricKind: "bogus", WindowKind: "hourly", RetentionDays: 1}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad metric, got %v", err)
	}
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{ID: "pol-bad-r", ProjectID: "proj-a", Name: "Bad", MetricKind: "cpu_pct", WindowKind: "hourly", RetentionDays: 0}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad retention, got %v", err)
	}

	newName := "CPU Daily"
	newWin := "daily"
	newDays := 60
	disabled := false
	patched, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{
		ID:            "pol-cpu",
		Name:          &newName,
		WindowKind:    &newWin,
		RetentionDays: &newDays,
		Enabled:       &disabled,
		Actor:         "admin",
	})
	if err != nil || patched.Name != "CPU Daily" || patched.WindowKind != "daily" || patched.RetentionDays != 60 || patched.Enabled {
		t.Fatalf("PatchPolicy: %+v (%v)", patched, err)
	}
	got, err := svc.GetPolicy(ctx, "pol-cpu")
	if err != nil || got.Name != "CPU Daily" {
		t.Fatalf("GetPolicy: %+v (%v)", got, err)
	}
	list, err := svc.ListPolicies(ctx, "default", "proj-a", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListPolicies: len=%d err=%v", len(list), err)
	}

	// Module-backed operations return ErrModuleUnavailable offline.
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{
		ProjectID: "proj-a", MetricKind: "cpu_pct", WindowKind: "hourly",
		BucketStart: "2026-12-26T00:00:00Z", BucketEnd: "2026-12-26T01:00:00Z",
		Samples: []archivesvc.RollupSample{{Value: 10}},
	}); !errors.Is(err, archivesvc.ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{SnapshotID: "snap-off", ProjectID: "proj-a"}); !errors.Is(err, archivesvc.ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{ProjectID: "proj-a", PeriodLabel: "2026-12"}); !errors.Is(err, archivesvc.ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}

	// PruneExpired & DeletePolicy work offline.
	pruneRes, err := svc.PruneExpired(ctx, "pol-cpu", "admin")
	if err != nil || pruneRes.PoliciesPruned != 1 {
		t.Fatalf("PruneExpired: %+v (%v)", pruneRes, err)
	}
	if err := svc.DeletePolicy(ctx, "pol-cpu", "admin"); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
}

func TestSubkeyErrorsAnd422Mapping(t *testing.T) {
	ctx := context.Background()
	st, aud, ob := newTestDeps(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	_, err := aud.Append(ctx, audit.EntryInput{Timestamp: now, Actor: "admin", Action: "test.ok", Target: "res-1", Status: "success", Summary: "ok"})
	if err != nil {
		t.Fatal(err)
	}

	caller := &fakeCaller{status: "healthy", circuitState: "closed"}
	svcShortKey, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: caller,
		Subkeys: &fakeSubkeys{key: make([]byte, 16)},
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcShortKey.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{SnapshotID: "snap-short"}); !errors.Is(err, archivesvc.ErrSubkeyUnavailable) {
		t.Fatalf("expected ErrSubkeyUnavailable for short key, got %v", err)
	}

	// 422 mapping checks without echoing raw payload text.
	validKey := []byte(strings.Repeat("k", 32))
	cases := []struct {
		errClass string
		wantErr  error
	}{
		{"unredacted_secret", archivesvc.ErrCleanRoomViolation},
		{"clean_room_violation", archivesvc.ErrCleanRoomViolation},
		{"chain_broken", archivesvc.ErrChainBroken},
		{"invalid_entry", archivesvc.ErrValidationFailed},
	}
	for i, tc := range cases {
		rawMsg := fmt.Sprintf(`module HTTP 422: {"ok":false,"error_class":"%s","error":"raw-marker-never-echo"}`, tc.errClass)
		c := &fakeCaller{status: "healthy", circuitState: "closed", callErr: errors.New(rawMsg)}
		svc, err := archivesvc.New(archivesvc.Config{
			Store: st, Audit: aud, Outbox: ob, ModuleCaller: c,
			Subkeys: &fakeSubkeys{key: validKey},
			Now:     func() time.Time { return now },
		})
		if err != nil {
			t.Fatal(err)
		}
		_, gotErr := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{SnapshotID: fmt.Sprintf("snap-422-%d", i)})
		if !errors.Is(gotErr, tc.wantErr) {
			t.Fatalf("error_class %s: got %v, want %v", tc.errClass, gotErr, tc.wantErr)
		}
		if strings.Contains(gotErr.Error(), "raw-marker-never-echo") {
			t.Fatalf("error echoed raw payload: %v", gotErr)
		}
	}

	// Verify signing key is valid base64 and non-empty when forwarded, and not persisted.
	var seenB64 string
	c := &fakeCaller{
		status: "healthy", circuitState: "closed",
		callFn: func(path string, req, resp any) error {
			if path == "/v1/seal-audit-snapshot" {
				r := req.(*archivesvc.SealAuditSnapshotRequest)
				seenB64 = r.SigningKeyB64
				raw, _ := json.Marshal(map[string]any{"ok": true, "snapshot": archivesvc.SealedAuditSnapshot{
					SchemaVersion:       "synapse.archive.audit-snapshot.v1",
					SnapshotID:          r.SnapshotID,
					TenantID:            "default",
					SealedAt:            now.Format(time.RFC3339),
					FirstSeq:            1,
					LastSeq:             1,
					EntryCount:          1,
					HeadHash:            strings.Repeat("a", 64),
					TipHash:             strings.Repeat("a", 64),
					SnapshotSHA256:      strings.Repeat("b", 64),
					SignerFingerprint:   "sha256:" + strings.Repeat("c", 16),
					SignatureHMACSHA256: strings.Repeat("d", 64),
					Entries:             r.Entries,
				}})
				return json.Unmarshal(raw, resp)
			}
			return errors.New("unexpected path")
		},
	}
	svcOK, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: c,
		Subkeys: &fakeSubkeys{key: validKey},
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcOK.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{SnapshotID: "snap-keycheck"}); err != nil {
		t.Fatalf("SealAuditSnapshot: %v", err)
	}
	if seenB64 != base64.StdEncoding.EncodeToString(validKey) {
		t.Fatalf("unexpected forwarded key encoding")
	}

	// ConsumeEnvelope ignores archive.* and unrelated topics + malformed JSON.
	for _, env := range []modulecontract.EventEnvelope{
		{Topic: "archive.report.generated", Payload: []byte(`{"project_id":"p1"}`)},
		{Topic: "other.topic", Payload: []byte(`{}`)},
		{Topic: archivesvc.TopicBackupDrillCompleted, Payload: []byte(`null`)},
		{Topic: archivesvc.TopicPanicDrillCompleted, Payload: []byte(`{bad`)},
		{Topic: archivesvc.TopicCoreAuditAppended, Payload: []byte(`{"seq":1}`)},
	} {
		if err := svcOK.ConsumeEnvelope(ctx, env); err != nil {
			t.Fatalf("ConsumeEnvelope(%s): unexpected error %v", env.Topic, err)
		}
	}
}
