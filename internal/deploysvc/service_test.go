package deploysvc_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/deploy"
)

type httpModuleCaller struct {
	modName string
	baseURL string
	token   string
	client  *http.Client
	status  atomic.Value
	circuit atomic.Value
	failURL atomic.Value
}

func newHTTPModuleCaller(baseURL, token string) *httpModuleCaller {
	h := &httpModuleCaller{
		modName: deploysvc.ModuleName,
		baseURL: baseURL,
		token:   token,
		client:  &http.Client{Timeout: 5 * time.Second},
	}
	h.status.Store("healthy")
	h.circuit.Store("closed")
	h.failURL.Store("")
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
	if fp := h.failURL.Load().(string); fp != "" && fp == path {
		return errors.New("injected module RPC failure")
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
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
	return json.NewDecoder(resp.Body).Decode(out)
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
	view, err := a.og.CreateCheckpoint(ctx, "deploysvc", opsguard.CreateCheckpointInput{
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

type fakeTargetApplier struct {
	mu         sync.Mutex
	available  bool
	applied    []deploysvc.TargetApplyRequest
	failStages map[string]error
	onApply    func(deploysvc.TargetApplyRequest)
}

func newFakeTargetApplier() *fakeTargetApplier {
	return &fakeTargetApplier{
		available:  true,
		failStages: map[string]error{},
	}
}

func (f *fakeTargetApplier) TargetsAvailable(_ context.Context, _ []string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.available
}

func (f *fakeTargetApplier) ApplyRelease(_ context.Context, req deploysvc.TargetApplyRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, req)
	if f.onApply != nil {
		f.onApply(req)
	}
	key := req.Stage
	if req.IsRollback {
		key = "rollback"
	}
	if err := f.failStages[key]; err != nil {
		return err
	}
	return nil
}

func (f *fakeTargetApplier) snapshot() []deploysvc.TargetApplyRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]deploysvc.TargetApplyRequest, len(f.applied))
	copy(out, f.applied)
	return out
}

type countingSubkeys struct {
	inner deploysvc.SubkeyDeriver
	calls atomic.Int64
	err   error
	short bool
}

func (c *countingSubkeys) DeriveSubkey(purpose string) ([]byte, error) {
	c.calls.Add(1)
	if c.err != nil {
		return nil, c.err
	}
	if c.short {
		return []byte("too-short"), nil
	}
	return c.inner.DeriveSubkey(purpose)
}

type testHarness struct {
	store      *store.Store
	vault      *vault.Vault
	subkeys    *countingSubkeys
	audit      *audit.Logger
	outbox     *events.Outbox
	opsguard   *opsguard.Service
	checkpoint *opsguardCheckpointAdapter
	applier    *fakeTargetApplier
	caller     *httpModuleCaller
	svc        *deploysvc.Service
	now        *atomic.Int64
	modSrv     *httptest.Server
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	const modToken = "mod-deploy-test-token-123456"

	now := &atomic.Int64{}
	now.Store(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC).Unix())
	clock := func() time.Time { return time.Unix(now.Load(), 0).UTC() }

	eng, err := deploy.New(deploy.Config{
		Version:     deploy.ModuleVersion,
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

	v, err := vault.New("integration-deploy-master-key-2026!", st)
	if err != nil {
		t.Fatal(err)
	}
	sk := &countingSubkeys{inner: v}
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
	ap := newFakeTargetApplier()
	caller := newHTTPModuleCaller(srv.URL, modToken)

	svc, err := deploysvc.New(deploysvc.Config{
		Store:        st,
		Audit:        aud,
		Outbox:       out,
		ModuleCaller: caller,
		Secrets:      v,
		Subkeys:      sk,
		Checkpoints:  cp,
		Applier:      ap,
		Clock:        clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testHarness{
		store: st, vault: v, subkeys: sk, audit: aud, outbox: out,
		opsguard: og, checkpoint: cp, applier: ap, caller: caller, svc: svc, now: now, modSrv: srv,
	}
}

func (h *testHarness) outboxTopics(t *testing.T) []string {
	t.Helper()
	rows, err := h.store.ReaderDB().QueryContext(context.Background(), `SELECT topic FROM events ORDER BY id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var topics []string
	for rows.Next() {
		var topic string
		if err := rows.Scan(&topic); err != nil {
			t.Fatal(err)
		}
		topics = append(topics, topic)
	}
	return topics
}

func (h *testHarness) assertNoLeaksInDB(t *testing.T, needles ...string) {
	t.Helper()
	ctx := context.Background()
	tables := []string{
		"deploy_pipelines", "deploy_releases", "deploy_canary_checks", "deploy_rollbacks",
		"events", "audit_logs", "checkpoints",
	}
	for _, tbl := range tables {
		rows, err := h.store.ReaderDB().QueryContext(ctx, `SELECT * FROM `+tbl)
		if err != nil {
			t.Fatalf("scan %s: %v", tbl, err)
		}
		cols, _ := rows.Columns()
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
			for _, v := range vals {
				var s string
				switch x := v.(type) {
				case string:
					s = x
				case []byte:
					s = string(x)
				default:
					continue
				}
				for _, needle := range needles {
					if needle != "" && strings.Contains(s, needle) {
						_ = rows.Close()
						t.Fatalf("secret/key leak detected in table %s: contained forbidden value", tbl)
					}
				}
			}
		}
		_ = rows.Close()
	}
}

func TestNewAndOfflinePipelineCRUD(t *testing.T) {
	ctx := context.Background()
	if _, err := deploysvc.New(deploysvc.Config{}); err == nil {
		t.Fatal("expected error when Store/Audit/Outbox are nil")
	}

	h := newTestHarness(t)
	// Stop module to verify reads/CRUD work offline per Z5.
	h.caller.status.Store("stopped")
	if h.svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false when module stopped")
	}
	if !h.svc.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("expected TargetsAvailable=true")
	}
	if h.svc.TargetsAvailable(ctx, []string{"BAD NODE"}) {
		t.Fatal("expected TargetsAvailable=false on invalid slug")
	}

	autoRB := true
	created, err := h.svc.CreatePipeline(ctx, "user:admin", deploysvc.CreatePipelineInput{
		ID:           "pipe-web",
		ProjectID:    "proj-1",
		Name:         "Web App",
		Environment:  "staging",
		Strategy:     "canary",
		TargetNodes:  []string{"node-1", "node-2"},
		CanaryNodes:  []string{"node-1"},
		CanaryCount:  1,
		CanaryProbe:  deploysvc.CanaryProbeSpec{URL: "http://127.0.0.1:8080/healthz", Method: "GET", ExpectedStatus: 200},
		AutoRollback: &autoRB,
	})
	if err != nil {
		t.Fatalf("CreatePipeline: %v", err)
	}
	if created.ID != "pipe-web" || !created.AutoRollback || created.CurrentStatus != "idle" {
		t.Fatalf("unexpected created pipeline: %+v", created)
	}

	list, err := h.svc.ListPipelines(ctx, "proj-1", "staging", 50)
	if err != nil || len(list) != 1 || list[0].ID != "pipe-web" {
		t.Fatalf("ListPipelines = %+v err=%v", list, err)
	}
	got, err := h.svc.GetPipeline(ctx, "pipe-web")
	if err != nil || got.Name != "Web App" {
		t.Fatalf("GetPipeline = %+v err=%v", got, err)
	}

	newName := "Web App v2"
	newEnv := "prod"
	reqTopo := true
	updated, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-web", deploysvc.UpdatePipelineInput{
		Name:                  &newName,
		Environment:           &newEnv,
		RequireTopologyVerify: &reqTopo,
	})
	if err != nil || updated.Name != newName || updated.Environment != "prod" || !updated.RequireTopologyVerify {
		t.Fatalf("UpdatePipeline = %+v err=%v", updated, err)
	}

	// Empty lists return non-nil slices offline.
	if rels, err := h.svc.ListReleases(ctx, "pipe-web", 10); err != nil || rels == nil || len(rels) != 0 {
		t.Fatalf("ListReleases = %#v err=%v", rels, err)
	}
	if chks, err := h.svc.ListCanaryChecks(ctx, "pipe-web", 10); err != nil || chks == nil || len(chks) != 0 {
		t.Fatalf("ListCanaryChecks = %#v err=%v", chks, err)
	}
	if rbs, err := h.svc.ListRollbacks(ctx, "pipe-web", 10); err != nil || rbs == nil || len(rbs) != 0 {
		t.Fatalf("ListRollbacks = %#v err=%v", rbs, err)
	}

	// Deploying pipeline blocks UpdatePipeline and DeletePipeline with ErrConflict.
	if err := h.store.UpdateDeployPipelineStatus(ctx, "pipe-web", "deploying", "canary_running", "2026-12-22T12:01:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-web", deploysvc.UpdatePipelineInput{Name: &newName}); !errors.Is(err, deploysvc.ErrConflict) {
		t.Fatalf("UpdatePipeline while deploying = %v, want ErrConflict", err)
	}
	if err := h.svc.DeletePipeline(ctx, "user:admin", "pipe-web"); !errors.Is(err, deploysvc.ErrConflict) {
		t.Fatalf("DeletePipeline while deploying = %v, want ErrConflict", err)
	}

	if err := h.store.UpdateDeployPipelineStatus(ctx, "pipe-web", "idle", "", "2026-12-22T12:02:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.DeletePipeline(ctx, "user:admin", "pipe-web"); err != nil {
		t.Fatalf("DeletePipeline: %v", err)
	}
	if _, err := h.svc.GetPipeline(ctx, "pipe-web"); !errors.Is(err, deploysvc.ErrNotFound) {
		t.Fatalf("GetPipeline after delete = %v, want ErrNotFound", err)
	}
}

func TestDecodeJSONStrict(t *testing.T) {
	var dst struct {
		ID string `json:"id"`
	}
	for _, raw := range []string{"", "null", `{"id":"a","extra":1}`, `{"id":"a"} {}`} {
		if err := deploysvc.DecodeJSON(strings.NewReader(raw), &dst); !errors.Is(err, deploysvc.ErrInvalidInput) {
			t.Fatalf("DecodeJSON(%q) = %v, want ErrInvalidInput", raw, err)
		}
	}
	if err := deploysvc.DecodeJSON(strings.NewReader(`{"id":"ok"}`), &dst); err != nil || dst.ID != "ok" {
		t.Fatalf("DecodeJSON valid = %q err=%v", dst.ID, err)
	}
}
