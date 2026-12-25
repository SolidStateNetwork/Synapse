package mcpbridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type fakeDeploy struct {
	err          error
	modAvail     bool
	targetsAvail bool
	verifyErr    error
	pipeProjID   string
	pipelines    []store.DeployPipelineRecord
	lastRollout  deploysvc.ExecuteRolloutInput
	key          []byte
}

func (f *fakeDeploy) ListPipelines(context.Context, string, string, int) ([]store.DeployPipelineRecord, error) {
	return f.pipelines, f.err
}
func (f *fakeDeploy) GetPipeline(_ context.Context, id string) (store.DeployPipelineRecord, error) {
	pid := f.pipeProjID
	if pid == "" {
		pid = "demo-proj"
	}
	return store.DeployPipelineRecord{ID: id, ProjectID: pid}, f.err
}
func (f *fakeDeploy) ExecuteRollout(_ context.Context, in deploysvc.ExecuteRolloutInput) (store.CommitDeployOutcomeResult, error) {
	f.lastRollout = in
	return store.CommitDeployOutcomeResult{}, f.err
}
func (f *fakeDeploy) SignTopologyBundle(_ context.Context, projectID string, b deploysvc.TopologyBundle) (deploysvc.TopologyBundle, error) {
	if f.err != nil {
		return deploysvc.TopologyBundle{}, f.err
	}
	b.ProjectID = projectID
	if b.SchemaVersion == "" {
		b.SchemaVersion = deploysvc.DefaultTopologySchema
	}
	raw, _ := json.Marshal(b)
	mac := hmac.New(sha256.New, f.key)
	_, _ = mac.Write(raw)
	b.BundleSignature = hex.EncodeToString(mac.Sum(nil))
	b.SignerFingerprint = "sha256:testfp"
	return b, nil
}
func (f *fakeDeploy) VerifyTopologyDrift(context.Context, string, deploysvc.VerifyTopologyDriftInput) (deploysvc.VerifyTopologyDriftResponse, error) {
	if f.verifyErr != nil {
		return deploysvc.VerifyTopologyDriftResponse{}, f.verifyErr
	}
	return deploysvc.VerifyTopologyDriftResponse{OK: true, SignatureValid: true}, nil
}
func (f *fakeDeploy) ModuleAvailable(context.Context) bool            { return f.modAvail }
func (f *fakeDeploy) TargetsAvailable(context.Context, []string) bool { return f.targetsAvail }

type fakeStage6 struct {
	err          error
	lexErr       error
	listNodeErr  error
	pbProjID     string
	lastBP       stage6svc.BlueprintDeployInput
	lastUndeploy string
	lastPB       stage6svc.PlaybookInput
	lastRunPB    string
	lastCart     stage6svc.CustomCartridgeInput
	lastAssign   stage6svc.ProjectNodeInput
	unassigned   string
	docsUpdated  int
	cartsCreated int
}

func (f *fakeStage6) GetPlaybook(_ context.Context, id string) (stage6svc.PlaybookView, error) {
	pid := f.pbProjID
	if pid == "" {
		pid = "demo-proj"
	}
	return stage6svc.PlaybookView{ID: id, ProjectID: pid}, f.err
}
func (f *fakeStage6) ListBlueprintCatalog() []stage6svc.BlueprintCatalogEntry {
	return []stage6svc.BlueprintCatalogEntry{{ID: "health-beacon-4060"}}
}
func (f *fakeStage6) ListBlueprintDeployments(context.Context, string, string, int) ([]stage6svc.BlueprintDeploymentView, error) {
	return []stage6svc.BlueprintDeploymentView{}, f.err
}
func (f *fakeStage6) DeployBlueprint(_ context.Context, _ string, in stage6svc.BlueprintDeployInput) (stage6svc.BlueprintDeploymentView, error) {
	f.lastBP = in
	return stage6svc.BlueprintDeploymentView{BlueprintID: in.BlueprintID}, f.err
}
func (f *fakeStage6) UndeployBlueprint(_ context.Context, _, _, _, bpID, apr string) (stage6svc.BlueprintDeploymentView, error) {
	f.lastUndeploy = bpID + ":" + apr
	return stage6svc.BlueprintDeploymentView{BlueprintID: bpID}, f.err
}
func (f *fakeStage6) ListPlaybooks(context.Context, string, int) ([]stage6svc.PlaybookView, error) {
	return []stage6svc.PlaybookView{}, f.err
}
func (f *fakeStage6) SavePlaybook(_ context.Context, _ string, in stage6svc.PlaybookInput) (stage6svc.PlaybookView, error) {
	f.lastPB = in
	return stage6svc.PlaybookView{ID: in.ID}, f.err
}
func (f *fakeStage6) DeletePlaybook(context.Context, string, string) error { return f.err }
func (f *fakeStage6) RunPlaybook(_ context.Context, _, pbID, _ string) (stage6svc.PlaybookRunView, error) {
	f.lastRunPB = pbID
	return stage6svc.PlaybookRunView{PlaybookID: pbID, Status: "succeeded"}, f.err
}
func (f *fakeStage6) ListCartridges(context.Context, string) ([]stage6svc.CartridgeInfo, error) {
	return []stage6svc.CartridgeInfo{{ID: "docker-first", Active: true}}, f.err
}
func (f *fakeStage6) CreateCustomCartridge(_ context.Context, _ string, in stage6svc.CustomCartridgeInput) (stage6svc.CartridgeInfo, error) {
	f.lastCart = in
	f.cartsCreated++
	return stage6svc.CartridgeInfo{ID: in.ID}, f.err
}
func (f *fakeStage6) DeleteCustomCartridge(context.Context, string, string) error { return f.err }
func (f *fakeStage6) GetLexiconDocs(context.Context, string) ([]stage6svc.LexiconDocView, error) {
	return []stage6svc.LexiconDocView{{Name: "Architecture.md"}}, f.err
}
func (f *fakeStage6) UpdateLexiconDoc(context.Context, string, string, string, stage6svc.LexiconUpdateInput) (stage6svc.LexiconDocView, error) {
	if f.lexErr != nil {
		return stage6svc.LexiconDocView{}, f.lexErr
	}
	f.docsUpdated++
	return stage6svc.LexiconDocView{Exists: true}, f.err
}
func (f *fakeStage6) ListProjectNodes(context.Context, string, int) ([]stage6svc.ProjectNodeView, error) {
	if f.listNodeErr != nil {
		return nil, f.listNodeErr
	}
	return []stage6svc.ProjectNodeView{{NodeID: "node-1"}}, f.err
}
func (f *fakeStage6) AssignProjectNode(_ context.Context, _ string, in stage6svc.ProjectNodeInput) (stage6svc.ProjectNodeView, error) {
	f.lastAssign = in
	return stage6svc.ProjectNodeView{NodeID: in.NodeID}, f.err
}
func (f *fakeStage6) UnassignProjectNode(_ context.Context, _, _, nodeID string) error {
	f.unassigned = nodeID
	return f.err
}

type fakeNodes struct{}

func (fakeNodes) SnapshotNodes() []hub.NodeSummary { return []hub.NodeSummary{{NodeID: "node-1"}} }

type fakeTokens struct {
	err    error
	notice string
}

func (f *fakeTokens) Issue(_ context.Context, _ string, in projects.IssueTokenRequest) (projects.IssuedJoinToken, error) {
	if f.err != nil {
		return projects.IssuedJoinToken{}, f.err
	}
	return projects.IssuedJoinToken{
		Token:            "syn_join_test_value",
		ProjectID:        in.ProjectID,
		Tier:             "TIER_2_WORKSPACE_JAIL",
		ExpiresAt:        "2027-01-01T00:00:00Z",
		EnrollmentNotice: f.notice,
	}, nil
}

func TestStage6BlueprintsPlaybooksAndTopology(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s6 := &fakeStage6{}
	dep := &fakeDeploy{key: []byte("01234567890123456789012345678901")}
	stk := &fakeStacks{list: []store.StackDefinitionRecord{{ID: "stk-1", Name: "Web"}}}
	ed := &fakeEdge{routes: []store.EdgeRouteRecord{{ID: "rt-1", UpstreamService: "Web", PathPrefix: "api"}}}
	b := New(Config{Stage6: s6, Deploy: dep, Stacks: stk, Edge: ed})

	// Blueprints.
	if _, err := b.Invoke(ctx, req("core_manage_blueprint", map[string]any{"action": "list"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("core_manage_blueprint", map[string]any{"action": "deploy", "blueprint_id": "health-beacon-4060", "port": 4060, "approval_id": "apr-bp"})); err != nil || s6.lastBP.ApprovalID != "apr-bp" {
		t.Fatalf("deploy blueprint failed: %v %+v", err, s6.lastBP)
	}
	if _, err := b.Invoke(ctx, req("core_manage_blueprint", map[string]any{"action": "undeploy", "blueprint_id": "health-beacon-4060", "approval_id": "apr-bp2"})); err != nil || s6.lastUndeploy != "health-beacon-4060:apr-bp2" {
		t.Fatalf("undeploy blueprint failed: %v %q", err, s6.lastUndeploy)
	}
	for _, bad := range []map[string]any{{"action": "bogus"}, {"action": "deploy"}, {"action": "deploy", "blueprint_id": "x", "port": "bad"}, {"action": "undeploy"}} {
		if _, err := b.Invoke(ctx, req("core_manage_blueprint", bad)); err == nil {
			t.Fatalf("expected error for blueprint %v", bad)
		}
	}

	// Playbooks + custom cartridges.
	for _, args := range []map[string]any{
		{"action": "list"},
		{"action": "upsert", "id": "pb-1", "name": "Daily", "steps": []map[string]any{{"id": "s1", "action": "noop_gate"}}},
		{"action": "run_dag", "id": "pb-1"},
		{"action": "delete", "id": "pb-1"},
		{"action": "create_custom_cartridge", "cartridge_id": "custom-one", "content": "# Custom"},
		{"action": "delete_custom_cartridge", "cartridge_id": "custom-one"},
	} {
		if _, err := b.Invoke(ctx, req("core_manage_playbooks", args)); err != nil {
			t.Fatalf("playbooks %v failed: %v", args["action"], err)
		}
	}
	for _, bad := range []map[string]any{
		{"action": "bogus"}, {"action": "upsert"}, {"action": "upsert", "id": "pb-1", "name": "X", "steps": "bad"},
		{"action": "delete"}, {"action": "run_dag"}, {"action": "create_custom_cartridge"}, {"action": "delete_custom_cartridge"},
	} {
		if _, err := b.Invoke(ctx, req("core_manage_playbooks", bad)); err == nil {
			t.Fatalf("expected error for playbooks %v", bad)
		}
	}

	// Topology export + verified import + unsigned side-payload rejection + tamper/fingerprint rejection.
	expOut, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "export"}))
	if err != nil {
		t.Fatal(err)
	}
	bundle := expOut.(map[string]any)["bundle"].(deploysvc.TopologyBundle)
	impOut, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "import", "bundle": bundle}))
	if err != nil || impOut.(map[string]any)["bundle_signature_verified"] != true {
		t.Fatalf("offline import failed: %+v err=%v", impOut, err)
	}
	if _, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{
		"action": "import", "bundle": bundle, "lexicon_docs": map[string]string{"Architecture.md": "# Unsigned"},
	})); !errors.Is(err, errUnsignedSidePayload) {
		t.Fatalf("expected errUnsignedSidePayload for lexicon_docs, got %v", err)
	}
	if _, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{
		"action": "import", "bundle": bundle, "custom_cartridges": []map[string]any{{"id": "c-1", "content": "# Unsigned"}},
	})); !errors.Is(err, errUnsignedSidePayload) {
		t.Fatalf("expected errUnsignedSidePayload for custom_cartridges, got %v", err)
	}

	tampered := bundle
	tampered.BundleSignature = strings.Repeat("0", 64)
	if _, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "import", "bundle": tampered})); !errors.Is(err, errInvalidSignature) {
		t.Fatalf("expected errInvalidSignature on tampered bundle, got %v", err)
	}
	emptySig := bundle
	emptySig.BundleSignature = ""
	if _, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "import", "bundle": emptySig})); !errors.Is(err, errInvalidSignature) {
		t.Fatalf("expected errInvalidSignature on empty sig, got %v", err)
	}
	emptyFP := bundle
	emptyFP.SignerFingerprint = ""
	if _, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "import", "bundle": emptyFP})); !errors.Is(err, errInvalidSignature) {
		t.Fatalf("expected errInvalidSignature on empty fingerprint, got %v", err)
	}

	// Online VerifyTopologyDrift path (returns drift, fails closed on verifyErr).
	dep.modAvail = true
	if out, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "import", "bundle": bundle})); err != nil || out.(map[string]any)["drift"] == nil {
		t.Fatalf("online import failed: out=%+v err=%v", out, err)
	}
	dep.verifyErr = deploysvc.ErrTopologySignatureInvalid
	if _, err := b.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "import", "bundle": bundle})); !errors.Is(err, errInvalidSignature) {
		t.Fatalf("expected errInvalidSignature on online verify failure, got %v", err)
	}
}

func TestCanaryClusterNodesAndJoinTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dep := &fakeDeploy{}
	s6 := &fakeStage6{}
	tok := &fakeTokens{notice: "Enroll via https://gw.example.invalid with SYNAPSE_JOIN_TOKEN"}
	b := New(Config{Deploy: dep, Stage6: s6, Nodes: fakeNodes{}, Tokens: tok})

	// Reject raw shell command on core_cluster_canary_exec.
	if _, err := b.Invoke(ctx, req("core_cluster_canary_exec", map[string]any{"action": "canary_rollout", "command": "uname -a"})); !errors.Is(err, errRawShellRejected) {
		t.Fatalf("expected errRawShellRejected, got %v", err)
	}
	if _, err := b.Invoke(ctx, req("core_cluster_canary_exec", map[string]any{"action": "verify_fleet_health"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("core_cluster_canary_exec", map[string]any{
		"action": "canary_rollout", "pipeline_id": "pipe-1", "artifact_ref": "ghcr.io/example/app:1",
		"artifact_sha256": strings.Repeat("a", 64), "allow_same_digest": true, "approval_id": "apr-roll",
	})); err != nil || dep.lastRollout.ApprovalID != "apr-roll" {
		t.Fatalf("canary_rollout failed: %v %+v", err, dep.lastRollout)
	}
	for _, bad := range []map[string]any{{"action": "bogus"}, {"action": "canary_rollout"}} {
		if _, err := b.Invoke(ctx, req("core_cluster_canary_exec", bad)); err == nil {
			t.Fatalf("expected error for canary %v", bad)
		}
	}

	// Cluster nodes + join token notice hardened to https:// + SYNAPSE_JOIN_TOKEN.
	if _, err := b.Invoke(ctx, req("core_manage_cluster_nodes", map[string]any{"action": "list"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("core_manage_cluster_nodes", map[string]any{"action": "assign_node", "node_id": "node-2", "autonomy_tier": "TIER_3_SUPERVISED"})); err != nil || s6.lastAssign.NodeID != "node-2" {
		t.Fatalf("assign_node failed: %v %+v", err, s6.lastAssign)
	}
	if _, err := b.Invoke(ctx, req("core_manage_cluster_nodes", map[string]any{"action": "unassign_node", "node_id": "node-2"})); err != nil || s6.unassigned != "node-2" {
		t.Fatalf("unassign_node failed: %v %q", err, s6.unassigned)
	}
	tokOut, err := b.Invoke(ctx, req("core_manage_cluster_nodes", map[string]any{"action": "create_join_token", "ttl_minutes": 15}))
	if err != nil {
		t.Fatal(err)
	}
	notice := tokOut.(map[string]any)["enrollment_notice"].(string)
	if notice != httpsEnrollNotice {
		t.Fatalf("expected hardened https enrollment notice %q, got %q", httpsEnrollNotice, notice)
	}

	// Direct synapse_create_join_token + error sanitization + case-insensitive http:// rejection.
	if _, err := b.Invoke(ctx, req("synapse_create_join_token", map[string]any{"tier": "TIER_2_WORKSPACE_JAIL", "ttl_minutes": 10})); err != nil {
		t.Fatal(err)
	}
	tok.notice = "Enroll via HTTP://insecure.example.invalid"
	if _, err := b.Invoke(ctx, req("synapse_create_join_token", map[string]any{})); !errors.Is(err, errJoinTokenFailed) {
		t.Fatalf("expected errJoinTokenFailed on HTTP:// notice, got %v", err)
	}
	tok.notice = ""
	tok.err = errors.New("gateway http://internal.example.invalid:8082 refused secret_tok")
	_, err = b.Invoke(ctx, req("synapse_create_join_token", map[string]any{}))
	if !errors.Is(err, errJoinTokenFailed) || strings.Contains(err.Error(), "internal.example.invalid") {
		t.Fatalf("expected static sanitized join token error, got %v", err)
	}
	tok.err = projects.ErrInvalidTokenTTL
	if _, err := b.Invoke(ctx, req("synapse_create_join_token", map[string]any{"ttl_minutes": 99999})); !errors.Is(err, errInvalidArgs) {
		t.Fatalf("expected errInvalidArgs on invalid TTL, got %v", err)
	}
	if _, err := b.Invoke(ctx, req("synapse_create_join_token", map[string]any{"ttl_minutes": "bad"})); !errors.Is(err, errInvalidArgs) {
		t.Fatalf("expected errInvalidArgs on non-int TTL, got %v", err)
	}
	for _, bad := range []map[string]any{{"action": "bogus"}, {"action": "assign_node"}, {"action": "unassign_node"}} {
		if _, err := b.Invoke(ctx, req("core_manage_cluster_nodes", bad)); err == nil {
			t.Fatalf("expected error for cluster_nodes %v", bad)
		}
	}

	// Nil-service fail-closed checks for Stage 6 tools.
	bare := New(Config{})
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"core_manage_firewall", map[string]any{"action": "inspect"}},
		{"node_firewall_control", map[string]any{"action": "inspect"}},
		{"core_deploy_git_stack", map[string]any{"name": "x"}},
		{"core_delete_git_stack", map[string]any{"stack_id": "x"}},
		{"core_manage_domain_tls", map[string]any{"action": "list"}},
		{"core_intrusion_scan", map[string]any{"action": "scan"}},
		{"core_manage_blueprint", map[string]any{"action": "list"}},
		{"core_manage_playbooks", map[string]any{"action": "list"}},
		{"core_manage_topology_bundle", map[string]any{"action": "export"}},
		{"core_cluster_canary_exec", map[string]any{"action": "verify_fleet_health"}},
		{"core_cluster_canary_exec", map[string]any{"action": "canary_rollout"}},
		{"core_manage_cluster_nodes", map[string]any{"action": "list"}},
		{"core_manage_cluster_nodes", map[string]any{"action": "assign_node", "node_id": "n"}},
		{"core_manage_cluster_nodes", map[string]any{"action": "unassign_node", "node_id": "n"}},
		{"synapse_create_join_token", map[string]any{}},
	} {
		if _, err := bare.Invoke(ctx, req(tc.tool, tc.args)); !errors.Is(err, errServiceUnavailable) {
			t.Fatalf("bare %s %v: got %v, want errServiceUnavailable", tc.tool, tc.args, err)
		}
	}
}

func TestWireHelpersAndTopologyBogusAction(t *testing.T) {
	t.Parallel()
	if n, ok := argIntPtr(map[string]any{"n": json.Number("42")}, "n"); !ok || n == nil || *n != 42 {
		t.Fatalf("expected json.Number 42, got %v %v", n, ok)
	}
	if n, ok := argIntPtr(map[string]any{"n": int64(7)}, "n"); !ok || n == nil || *n != 7 {
		t.Fatalf("expected int64 7, got %v %v", n, ok)
	}
	if _, ok := argIntPtr(map[string]any{"n": json.Number("nope")}, "n"); ok {
		t.Fatal("expected invalid json.Number rejected")
	}
	if _, ok := argIntPtr(nil, "n"); !ok {
		t.Fatal("expected nil map argIntPtr ok=true")
	}
	if p, ok := argBoolPtrStrict(nil, "b"); !ok || p != nil {
		t.Fatal("expected nil argBoolPtrStrict ok=true on nil map")
	}
	if p, ok := argBoolPtrStrict(map[string]any{"b": "yes"}, "b"); ok || p != nil {
		t.Fatal("expected argBoolPtrStrict rejection on non-bool")
	}
	if argString(nil, "s") != "" || argString(map[string]any{"s": 123}, "s") != "" {
		t.Fatal("expected empty argString on nil/non-string")
	}
	if _, ok := argRawString(nil, "s"); ok {
		t.Fatal("expected argRawString ok=false on nil map")
	}
	if decodeArgValue(nil, &struct{}{}) == nil {
		t.Fatal("expected decodeArgValue error on nil")
	}
	if sanitizeDomainErr(nil, errBackupFailed) != nil {
		t.Fatal("expected nil sanitizeDomainErr on nil")
	}
	if !errors.Is(sanitizeDomainErr(store.ErrNotFound, errStackFailed), errNotFound) {
		t.Fatal("expected errNotFound mapping")
	}
	if len(slugify(strings.Repeat("ab", 40))) > 48 {
		t.Fatal("expected slugify truncated to 48 chars")
	}
	b := New(Config{Deploy: &fakeDeploy{}})
	if _, err := b.Invoke(context.Background(), req("core_manage_topology_bundle", map[string]any{"action": "bogus"})); err == nil {
		t.Fatal("expected error on bogus topology action")
	}
}
