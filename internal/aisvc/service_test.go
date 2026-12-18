package aisvc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type fakeSecrets struct {
	data map[string]map[string][]byte
	meta map[string]map[string]string
	err  error
}

func newFakeSecrets() *fakeSecrets {
	return &fakeSecrets{
		data: make(map[string]map[string][]byte),
		meta: make(map[string]map[string]string),
	}
}

func (f *fakeSecrets) Set(_ context.Context, purpose, scope, key string, plaintext []byte) error {
	if f.err != nil {
		return f.err
	}
	if f.data[scope] == nil {
		f.data[scope] = make(map[string][]byte)
		f.meta[scope] = make(map[string]string)
	}
	cp := make([]byte, len(plaintext))
	copy(cp, plaintext)
	f.data[scope][key] = cp
	f.meta[scope][key] = purpose
	return nil
}

func (f *fakeSecrets) Get(_ context.Context, purpose, scope, key string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	sc, ok := f.data[scope]
	if !ok {
		return nil, store.ErrNotFound
	}
	val, ok := sc[key]
	if !ok {
		return nil, store.ErrNotFound
	}
	if f.meta[scope][key] != purpose {
		return nil, errors.New("purpose mismatch")
	}
	cp := make([]byte, len(val))
	copy(cp, val)
	return cp, nil
}

func (f *fakeSecrets) Delete(_ context.Context, scope, key string) error {
	if f.err != nil {
		return f.err
	}
	sc, ok := f.data[scope]
	if !ok {
		return store.ErrNotFound
	}
	if _, ok := sc[key]; !ok {
		return store.ErrNotFound
	}
	delete(sc, key)
	delete(f.meta[scope], key)
	return nil
}

func (f *fakeSecrets) ListKeys(_ context.Context, scope string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	sc := f.data[scope]
	out := make([]string, 0, len(sc))
	for k := range sc {
		out = append(out, k)
	}
	return out, nil
}

type fakeCaller struct {
	status    store.ModuleStateRecord
	statusErr error
	callErr   error
	lastPath  string
	lastReq   any
	calls     int
	handler   func(method, path string, in, out any) error
}

func (f *fakeCaller) GetModule(_ context.Context, _ string) (store.ModuleStateRecord, error) {
	if f.statusErr != nil {
		return store.ModuleStateRecord{}, f.statusErr
	}
	return f.status, nil
}

func (f *fakeCaller) CallJSONWithTimeout(_ context.Context, _, method, path string, in, out any, _ time.Duration) error {
	f.calls++
	f.lastPath = path
	f.lastReq = in
	if f.callErr != nil {
		return f.callErr
	}
	if f.handler != nil {
		return f.handler(method, path, in, out)
	}
	return nil
}

type testFixture struct {
	store   *store.Store
	audit   *audit.Logger
	outbox  *events.Outbox
	secrets *fakeSecrets
	caller  *fakeCaller
	now     time.Time
	svc     *Service
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("OpenDataDir: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("audit.New: %v", err)
	}
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	fx := &testFixture{
		store:   st,
		audit:   aud,
		secrets: newFakeSecrets(),
		caller: &fakeCaller{
			status: store.ModuleStateRecord{Name: ModuleName, Status: "healthy", CircuitState: "closed"},
		},
		now: now,
	}
	ob, err := events.New(st, events.Config{Now: func() time.Time { return fx.now }})
	if err != nil {
		t.Fatalf("events.New: %v", err)
	}
	fx.outbox = ob
	svc, err := New(Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: fx.caller,
		Secrets:      fx.secrets,
		Clock:        func() time.Time { return fx.now },
	})
	if err != nil {
		t.Fatalf("aisvc.New: %v", err)
	}
	fx.svc = svc
	return fx
}

func TestNewValidationAndTypedNilGuards(t *testing.T) {
	fx := newTestFixture(t)
	var nilAudit *audit.Logger
	var nilOutbox *events.Outbox
	var nilCaller *fakeCaller
	var nilSecrets *fakeSecrets

	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "nil store", cfg: Config{Audit: fx.audit, Outbox: fx.outbox}},
		{name: "nil audit", cfg: Config{Store: fx.store, Outbox: fx.outbox}},
		{name: "typed nil audit", cfg: Config{Store: fx.store, Audit: nilAudit, Outbox: fx.outbox}},
		{name: "nil outbox", cfg: Config{Store: fx.store, Audit: fx.audit}},
		{name: "typed nil outbox", cfg: Config{Store: fx.store, Audit: fx.audit, Outbox: nilOutbox}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.cfg); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	offlineSvc, err := New(Config{
		Store:        fx.store,
		Audit:        fx.audit,
		Outbox:       fx.outbox,
		ModuleCaller: nilCaller,
		Secrets:      nilSecrets,
	})
	if err != nil {
		t.Fatalf("offline New failed: %v", err)
	}
	if offlineSvc.ModuleAvailable(context.Background()) {
		t.Fatal("expected ModuleAvailable=false for typed-nil caller")
	}
	if _, err := offlineSvc.ListProviders(context.Background()); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("ListProviders without secrets = %v, want ErrSecretsUnavailable", err)
	}
	if list, err := offlineSvc.ListConversations(context.Background(), "", 10); err != nil || len(list) != 0 {
		t.Fatalf("offline ListConversations = %+v (%v)", list, err)
	}
}

func TestConversationsCRUDValidationAndCascade(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	if _, err := fx.svc.CreateConversation(ctx, "", ConversationInput{Title: "Hello"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor = %v, want ErrInvalidInput", err)
	}
	if _, err := fx.svc.CreateConversation(ctx, "user:admin", ConversationInput{ID: "BAD_ID", Title: "Hello"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad id = %v, want ErrInvalidInput", err)
	}
	if _, err := fx.svc.GetConversation(ctx, "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetConversation bad id = %v, want ErrInvalidInput", err)
	}
	if _, err := fx.svc.ListMessages(ctx, "BAD_ID", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListMessages bad id = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.DeleteConversation(ctx, "user:admin", "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteConversation bad id = %v, want ErrInvalidInput", err)
	}

	const secretVal = "vlt-conv-title-secret-9988"
	conv, err := fx.svc.CreateConversation(ctx, "user:admin", ConversationInput{
		ID:        "ops-triage",
		ProjectID: "proj-alpha",
		Title:     "Investigate Bearer " + secretVal,
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if strings.Contains(conv.Title, secretVal) || !strings.Contains(conv.Title, RedactedPlaceholder) {
		t.Fatalf("conversation title was not scrubbed: %q", conv.Title)
	}
	got, err := fx.svc.GetConversation(ctx, "ops-triage")
	if err != nil || got.ID != "ops-triage" {
		t.Fatalf("GetConversation = %+v (%v)", got, err)
	}
	list, err := fx.svc.ListConversations(ctx, "proj-alpha", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListConversations = %+v (%v)", list, err)
	}
	msgs, err := fx.svc.ListMessages(ctx, "ops-triage", 10)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("ListMessages = %+v (%v)", msgs, err)
	}
	// Auto-generated ID, blank title fallback, and long title truncation.
	autoConv, err := fx.svc.CreateConversation(ctx, "user:admin", ConversationInput{
		Title: "   ",
	})
	if err != nil || !strings.HasPrefix(autoConv.ID, "conv-") || autoConv.Title != "New Conversation" {
		t.Fatalf("autoConv = %+v (%v)", autoConv, err)
	}
	if truncated := sanitizeTitle(strings.Repeat("x", maxTitleRunes+40), nil); len([]rune(truncated)) != maxTitleRunes {
		t.Fatalf("sanitizeTitle len = %d, want %d", len([]rune(truncated)), maxTitleRunes)
	}
	if err := fx.svc.DeleteConversation(ctx, "", "ops-triage"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteConversation bad actor = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.DeleteConversation(ctx, "user:admin", "ops-triage"); err != nil {
		t.Fatalf("DeleteConversation: %v", err)
	}
	if _, err := fx.svc.GetConversation(ctx, "ops-triage"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestDecodeJSONAndScrubMessageText(t *testing.T) {
	var dst struct {
		Name string `json:"name"`
	}
	if err := DecodeJSON(strings.NewReader(`{"name":"ok"}`), &dst); err != nil || dst.Name != "ok" {
		t.Fatalf("valid DecodeJSON failed: %+v (%v)", dst, err)
	}
	for _, raw := range []string{
		`null`,
		`{"name":"ok","extra":1}`,
		`{"name":"ok"}{"name":"two"}`,
		strings.Repeat("a", maxJSONBodyBytes+1),
	} {
		if err := DecodeJSON(strings.NewReader(raw), &dst); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("DecodeJSON(%d bytes) = %v, want ErrInvalidInput", len(raw), err)
		}
	}

	pemHeader := "-----B" + "EGIN EC PRIVATE K" + "EY-----"
	pemFooter := "-----E" + "ND EC PRIVATE K" + "EY-----"
	known := []string{"my-very-long-vault-secret", "my-very-long", "abc"}
	input := "check my-very-long-vault-secret abc Bearer tok123456 syn_mcp_1234567890 sk-1234567890abcdef password=topsecret " +
		pemHeader + "\nabc\n" + pemFooter
	clean, n := scrubMessageText(input, known)
	if n < 5 {
		t.Fatalf("expected >= 5 redactions, got %d (%q)", n, clean)
	}
	for _, leaked := range []string{"my-very-long-vault-secret", "tok123456", "syn_mcp_1234567890", "sk-1234567890abcdef", "topsecret", pemHeader} {
		if strings.Contains(clean, leaked) {
			t.Fatalf("scrubMessageText leaked %q: %q", leaked, clean)
		}
	}
	if !strings.Contains(clean, " abc ") {
		t.Fatalf("short value (< 6 chars) should remain intact: %q", clean)
	}
	if method := http.MethodPost; method != "POST" {
		t.Fatal("unreachable")
	}
}

func TestErrorPathsAndClosedDB(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	// scrubMessageText single-quoted, double-quoted, and benign boolean kv literals.
	cleanKV, nKV := scrubMessageText(`password="alpha" api_key='beta' secret=true token=false`, nil)
	if nKV != 2 || !strings.Contains(cleanKV, `password="`+RedactedPlaceholder+`"`) || !strings.Contains(cleanKV, `api_key='`+RedactedPlaceholder+`'`) || !strings.Contains(cleanKV, "secret=true") {
		t.Fatalf("unexpected cleanKV=%q count=%d", cleanKV, nKV)
	}

	// Non-project-secret vault entries are skipped by resolveRedactSecrets.
	_ = fx.store.PutVaultEntry(ctx, store.VaultRecord{
		Scope: "project:skip", SecretKey: "OTHER", Purpose: PurposeProjectSecrets,
		Nonce: []byte("123456789012"), Ciphertext: []byte("ct"),
	})
	_ = fx.secrets.Set(ctx, PurposeProjectSecrets, "project:skip", "OTHER", []byte("skip-me-secret-123"))
	// Corrupt provider JSON triggers unmarshal error in loadAllProvidersLocked.
	_ = fx.secrets.Set(ctx, PurposeAIProviders, ScopeAI, "corrupt-prov", []byte("{not-json"))
	if _, err := fx.svc.ListProviders(ctx); err == nil {
		t.Fatal("expected JSON error for corrupt provider entry")
	}
	if _, _, _, err := fx.svc.loadOrderedActiveTargets(ctx); err == nil {
		t.Fatal("expected error for corrupt provider in loadOrderedActiveTargets")
	}
	_ = fx.secrets.Delete(ctx, ScopeAI, "corrupt-prov")

	// Missing secrets store in loadOrderedActiveTargets.
	noSec, _ := New(Config{Store: fx.store, Audit: fx.audit, Outbox: fx.outbox})
	if _, _, _, err := noSec.loadOrderedActiveTargets(ctx); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable, got %v", err)
	}
	// Disabled-only provider returns ErrNoProvidersConfigured.
	if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "disabled-only", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1",
		Model: "m1", Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := fx.svc.loadOrderedActiveTargets(ctx); !errors.Is(err, ErrNoProvidersConfigured) {
		t.Fatalf("expected ErrNoProvidersConfigured for disabled-only, got %v", err)
	}

	// SecretStore failure during resolveRedactSecrets.
	fx.secrets.err = errors.New("vault read error")
	if _, err := fx.svc.resolveRedactSecrets(ctx, nil); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable on ListKeys error, got %v", err)
	}
	if _, err := fx.svc.ListProviders(ctx); err == nil {
		t.Fatal("expected error on ListProviders with secret store error")
	}
	if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "p-err", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1",
	}); err == nil {
		t.Fatal("expected error on SetProvider with secret store error")
	}
	fx.secrets.err = nil

	// Non-nil primitive value hits isNilInterface default branch.
	if isNilInterface("hello") {
		t.Fatal("string should not be nil interface")
	}

	// Closed DB errors across services.
	_ = fx.store.Close()
	if _, err := fx.svc.CreateConversation(ctx, "user:admin", ConversationInput{ID: "closed-c", Title: "x"}); err == nil {
		t.Fatal("expected error on closed CreateConversation")
	}
	if err := fx.svc.DeleteConversation(ctx, "user:admin", "closed-c"); err == nil {
		t.Fatal("expected error on closed DeleteConversation")
	}
	if _, err := fx.svc.SetBudget(ctx, "user:admin", BudgetInput{Scope: ScopeGlobal, Enabled: true}); err == nil {
		t.Fatal("expected error on closed SetBudget")
	}
	if err := fx.svc.CheckBudget(ctx, ScopeChat); err == nil {
		t.Fatal("expected error on closed CheckBudget")
	}
	if _, err := fx.svc.CreateMCPKey(ctx, "user:admin", "x", []string{"read"}, ""); err == nil {
		t.Fatal("expected error on closed CreateMCPKey")
	}
	if _, err := fx.svc.VerifyMCPKey(ctx, MCPKeyPrefix+strings.Repeat("a", 64)); err == nil {
		t.Fatal("expected error on closed VerifyMCPKey")
	}
	if _, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{Message: "hi"}); err == nil {
		t.Fatal("expected error on closed CompleteChat")
	}
}
