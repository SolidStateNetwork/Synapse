package stackssvc_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/stacks"
)

type httpModuleCaller struct {
	modName string
	baseURL string
	token   string
	client  *http.Client
	status  atomic.Value
	circuit atomic.Value
}

func newHTTPModuleCaller(baseURL, token string) *httpModuleCaller {
	h := &httpModuleCaller{
		modName: stackssvc.ModuleName,
		baseURL: baseURL,
		token:   token,
		client:  &http.Client{Timeout: 5 * time.Second},
	}
	h.status.Store("healthy")
	h.circuit.Store("closed")
	return h
}

func (h *httpModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{
		Name:         name,
		Status:       h.status.Load().(string),
		CircuitState: h.circuit.Load().(string),
	}, nil
}

func (h *httpModuleCaller) CallJSONWithTimeout(
	ctx context.Context,
	name, method, path string,
	in, out any,
	budget time.Duration,
) error {
	if name != h.modName {
		return fmt.Errorf("unexpected module %q", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var body io.Reader
	if in != nil {
		raw, err := jsonMarshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(callCtx, method, h.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, h.token)
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out == nil {
		return nil
	}
	return jsonDecode(resp.Body, out)
}

type opsguardCheckpointAdapter struct {
	og        *opsguard.Service
	failErr   error
	callCount atomic.Int64
}

func (a *opsguardCheckpointAdapter) CreatePreFlightCheckpoint(
	ctx context.Context,
	projectID, nodeID, title, summary string,
	files []string,
) (string, error) {
	a.callCount.Add(1)
	if a.failErr != nil {
		return "", a.failErr
	}
	view, err := a.og.CreateCheckpoint(ctx, "stackssvc", opsguard.CreateCheckpointInput{
		ProjectID: projectID,
		NodeID:    nodeID,
		Title:     title,
		Kind:      "manual",
		Summary:   summary,
		Files:     files,
	})
	if err != nil {
		return "", err
	}
	return view.ID, nil
}

type fakeRuntimeRunner struct {
	mu              sync.Mutex
	dockerAvailable bool
	containers      map[string][]stackssvc.ContainerStatus
	applyErr        error
	removeErr       error
	inspectErr      error
	applied         []stackssvc.StackApplyRequest
	removed         []string
}

func newFakeRuntime() *fakeRuntimeRunner {
	return &fakeRuntimeRunner{
		dockerAvailable: true,
		containers:      map[string][]stackssvc.ContainerStatus{},
	}
}

func (f *fakeRuntimeRunner) DockerAvailable(_ context.Context, _ string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dockerAvailable
}

func (f *fakeRuntimeRunner) InspectContainers(_ context.Context, _, stackID string) ([]stackssvc.ContainerStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inspectErr != nil {
		return nil, f.inspectErr
	}
	out := make([]stackssvc.ContainerStatus, len(f.containers[stackID]))
	copy(out, f.containers[stackID])
	return out, nil
}

func (f *fakeRuntimeRunner) ApplyStack(_ context.Context, req stackssvc.StackApplyRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.applyErr != nil {
		return f.applyErr
	}
	f.applied = append(f.applied, req)
	return nil
}

func (f *fakeRuntimeRunner) RemoveStack(_ context.Context, _, stackID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeErr != nil {
		return f.removeErr
	}
	f.removed = append(f.removed, stackID)
	return nil
}

type testHarness struct {
	dataDir    string
	store      *store.Store
	vault      *vault.Vault
	audit      *audit.Logger
	outbox     *events.Outbox
	opsguard   *opsguard.Service
	checkpoint *opsguardCheckpointAdapter
	runtime    *fakeRuntimeRunner
	caller     *httpModuleCaller
	svc        *stackssvc.Service
	now        *atomic.Int64
	modSrv     *httptest.Server
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	const modToken = "mod-stacks-test-token-123456"

	now := &atomic.Int64{}
	now.Store(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC).Unix())
	clock := func() time.Time { return time.Unix(now.Load(), 0).UTC() }

	eng, err := stacks.New(stacks.Config{
		Version:     stacks.ModuleVersion,
		ModuleToken: modToken,
		Clock:       clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(eng.Handler())
	t.Cleanup(srv.Close)

	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	v, err := vault.New("integration-stacks-master-key-2026-test!", st)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	out, err := events.New(st, events.Config{Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	og, err := opsguard.New(opsguard.Config{
		Store:   st,
		Audit:   aud,
		Outbox:  out,
		Secrets: v,
		DataDir: dataDir,
		Clock:   clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	cp := &opsguardCheckpointAdapter{og: og}
	rt := newFakeRuntime()
	caller := newHTTPModuleCaller(srv.URL, modToken)

	svc, err := stackssvc.New(stackssvc.Config{
		Store:        st,
		Audit:        aud,
		Outbox:       out,
		ModuleCaller: caller,
		Secrets:      v,
		Checkpoints:  cp,
		Runtime:      rt,
		DataDir:      dataDir,
		Clock:        clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testHarness{
		dataDir:    dataDir,
		store:      st,
		vault:      v,
		audit:      aud,
		outbox:     out,
		opsguard:   og,
		checkpoint: cp,
		runtime:    rt,
		caller:     caller,
		svc:        svc,
		now:        now,
		modSrv:     srv,
	}
}

func (h *testHarness) advance(d time.Duration) {
	h.now.Add(int64(d.Seconds()))
}

func (h *testHarness) assertZeroLeakInDB(t *testing.T, needles ...string) {
	t.Helper()
	ctx := context.Background()
	tables := []string{
		"stacks_definitions", "stacks_revisions", "stacks_deployments",
		"checkpoints", "events", "audit_logs",
	}
	for _, tbl := range tables {
		rows, err := h.store.ReaderDB().QueryContext(ctx, `SELECT * FROM `+tbl)
		if err != nil {
			t.Fatalf("query %s: %v", tbl, err)
		}
		cols, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			for i, v := range vals {
				if v == nil {
					continue
				}
				var s string
				switch x := v.(type) {
				case string:
					s = x
				case []byte:
					s = string(x)
				default:
					s = fmt.Sprint(x)
				}
				for _, needle := range needles {
					if needle != "" && strings.Contains(s, needle) {
						_ = rows.Close()
						t.Fatalf("SECRET/TOKEN LEAK detected in %s.%s for needle %q", tbl, cols[i], needle[:min(6, len(needle))])
					}
				}
			}
		}
		_ = rows.Close()
	}
}

func TestServiceNewDecodeAndOfflineCRUD(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	// Required dependencies validation
	if _, err := stackssvc.New(stackssvc.Config{}); err == nil {
		t.Fatal("expected error for missing required deps")
	}
	var nilCaller *httpModuleCaller
	var nilSecrets *vault.Vault
	var nilCP *opsguardCheckpointAdapter
	var nilRT *fakeRuntimeRunner
	offlineSvc, err := stackssvc.New(stackssvc.Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       h.outbox,
		ModuleCaller: nilCaller,
		Secrets:      nilSecrets,
		Checkpoints:  nilCP,
		Runtime:      nilRT,
		DataDir:      h.dataDir,
	})
	if err != nil {
		t.Fatalf("offline New: %v", err)
	}
	if offlineSvc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false when caller is nil")
	}

	// DecodeJSON strictness
	var target map[string]string
	if err := stackssvc.DecodeJSON(strings.NewReader(`{"a":"b"}`), &target); err != nil || target["a"] != "b" {
		t.Fatalf("DecodeJSON valid failed: %v %+v", err, target)
	}
	for _, bad := range []string{"", "null", `{"a":"b"} {"c":"d"}`, `{"unknown":1}`} {
		var dst struct {
			A string `json:"a"`
		}
		if err := stackssvc.DecodeJSON(strings.NewReader(bad), &dst); !errors.Is(err, stackssvc.ErrInvalidInput) {
			t.Fatalf("DecodeJSON(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}

	// Slug / control char validation
	for _, bad := range []string{"", " leading", "bad\nid", "bad..id", "UPPER"} {
		if _, err := offlineSvc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
			ID: bad, ProjectID: "proj-1", NodeID: "node-1", Name: "Test",
		}); !errors.Is(err, stackssvc.ErrInvalidInput) {
			t.Fatalf("CreateStack bad id %q = %v, want ErrInvalidInput", bad, err)
		}
	}

	// Reject secret-like key or high-confidence secret in NonSecretEnv
	if _, err := offlineSvc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "sec-key", ProjectID: "proj-1", NodeID: "node-1", Name: "Sec",
		NonSecretEnv: map[string]string{"DB_PASSWORD": "plainvalue123"},
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for secret-like NonSecretEnv key, got %v", err)
	}
	if _, err := offlineSvc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "sec-val", ProjectID: "proj-1", NodeID: "node-1", Name: "Sec",
		NonSecretEnv: map[string]string{"APP_NOTE": "ghp_" + "1234567890abcdef1234"},
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for high-confidence secret in NonSecretEnv, got %v", err)
	}

	// Offline CreateStack strips repo URL userinfo
	created, err := offlineSvc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID:           "web-app",
		ProjectID:    "proj-1",
		NodeID:       "node-1",
		Name:         "Web App",
		RepoURL:      "https://user:supersecretpass@github.com/example/web.git?token=abc",
		NonSecretEnv: map[string]string{"APP_ENV": "staging"},
	})
	if err != nil {
		t.Fatalf("offline CreateStack: %v", err)
	}
	if created.RepoURL != "https://github.com/example/web.git" {
		t.Fatalf("repo_url userinfo/query not stripped: %q", created.RepoURL)
	}
	if list, err := offlineSvc.ListStacks(ctx, "proj-1", "node-1", 10); err != nil || len(list) != 1 {
		t.Fatalf("offline ListStacks = %+v err=%v", list, err)
	}
	if got, err := offlineSvc.GetStack(ctx, "web-app"); err != nil || got.Name != "Web App" {
		t.Fatalf("offline GetStack = %+v err=%v", got, err)
	}
	if revs, err := offlineSvc.ListRevisions(ctx, "web-app", 10); err != nil || len(revs) != 0 {
		t.Fatalf("offline ListRevisions = %+v err=%v", revs, err)
	}
	if deps, err := offlineSvc.ListDeployments(ctx, "web-app", 10); err != nil || len(deps) != 0 {
		t.Fatalf("offline ListDeployments = %+v err=%v", deps, err)
	}

	// Offline SetStackSecret fails closed when Secrets store is nil
	if err := offlineSvc.SetStackSecret(ctx, "admin", "web-app", "DB_PASSWORD", []byte("s3cr3t-value")); !errors.Is(err, stackssvc.ErrSecretsUnavailable) {
		t.Fatalf("offline SetStackSecret = %v, want ErrSecretsUnavailable", err)
	}

	// With Vault configured, secret value goes strictly to Vault and only key name to SQLite
	const dbSecret = "VaultOnlySecret-987654321!"
	if err := h.svc.SetStackSecret(ctx, "admin", "web-app", "DB_PASSWORD", []byte(dbSecret)); err != nil {
		t.Fatalf("SetStackSecret: %v", err)
	}
	got, err := h.svc.GetStack(ctx, "web-app")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.SecretKeys) != 1 || got.SecretKeys[0] != "DB_PASSWORD" {
		t.Fatalf("unexpected secret_keys: %+v", got.SecretKeys)
	}
	h.assertZeroLeakInDB(t, dbSecret, "supersecretpass")

	// UpdateStack & DeleteStackSecret & DeleteStack
	newName := "Web App Renamed"
	updated, err := h.svc.UpdateStack(ctx, "admin", "web-app", stackssvc.UpdateStackInput{
		Name:         &newName,
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	})
	if err != nil || updated.Name != newName || updated.NonSecretEnv["APP_ENV"] != "prod" {
		t.Fatalf("UpdateStack = %+v err=%v", updated, err)
	}
	if err := h.svc.DeleteStackSecret(ctx, "admin", "web-app", "DB_PASSWORD"); err != nil {
		t.Fatalf("DeleteStackSecret: %v", err)
	}
	got, err = h.svc.GetStack(ctx, "web-app")
	if err != nil || len(got.SecretKeys) != 0 {
		t.Fatalf("expected empty secret_keys after delete, got %+v err=%v", got.SecretKeys, err)
	}
	if err := h.svc.DeleteStack(ctx, "admin", "web-app"); err != nil {
		t.Fatalf("DeleteStack: %v", err)
	}
	if _, err := h.svc.GetStack(ctx, "web-app"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("GetStack after delete = %v, want ErrNotFound", err)
	}
}
