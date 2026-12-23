package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
)

func resetDeployTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		ListenAddrEnvVar, EnabledModulesEnvVar,
		DeployFakeRuntimeURLEnvVar, DeployLocalManifestDirEnvVar,
	} {
		t.Setenv(k, "")
	}
}

func validDeployApplyReq() deploysvc.TargetApplyRequest {
	return deploysvc.TargetApplyRequest{
		PipelineID:     "web-prod",
		ProjectID:      "proj-1",
		Environment:    "prod",
		ReleaseID:      "rel-001",
		Stage:          "canary_deploy",
		ArtifactRef:    "oci://registry.example/web:v1.0.0",
		ArtifactSHA256: strings.Repeat("a", 64),
		TargetNodes:    []string{"node-1", "node-2"},
		IsRollback:     false,
	}
}

func TestClosedByDefaultDeployApplierAndFailClosedEnv(t *testing.T) {
	resetDeployTestEnv(t)
	ctx := context.Background()

	applier := newDeployTargetApplier(t.TempDir())
	if applier.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("default deploy applier must report targets unavailable")
	}
	if err := applier.ApplyRelease(ctx, validDeployApplyReq()); !errors.Is(err, deploysvc.ErrTargetsUnavailable) {
		t.Fatalf("default ApplyRelease = %v, want ErrTargetsUnavailable", err)
	}

	// Malformed fake runtime URL must fail closed without falling back to local manifests.
	t.Setenv(DeployFakeRuntimeURLEnvVar, "http://10.0.0.5:8080")
	t.Setenv(DeployLocalManifestDirEnvVar, "1")
	if got := newDeployTargetApplier(t.TempDir()); got.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("malformed fake runtime URL must fail closed to closedDeployApplier")
	}

	// Invalid local manifest directory must fail closed.
	t.Setenv(DeployFakeRuntimeURLEnvVar, "")
	t.Setenv(DeployLocalManifestDirEnvVar, "relative/dir")
	if got := newDeployTargetApplier(t.TempDir()); got.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("invalid local manifest dir must fail closed to closedDeployApplier")
	}
}

func TestHTTPFakeDeployApplier(t *testing.T) {
	ctx := context.Background()
	var mode string
	var lastQuery string
	var lastApply map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/targets-available":
			lastQuery = r.URL.RawQuery
			switch mode {
			case "alt":
				_, _ = w.Write([]byte(`{"targets_available":true}`))
			case "false":
				_, _ = w.Write([]byte(`{"available":false}`))
			case "redirect":
				http.Redirect(w, r, "/other", http.StatusFound)
			case "huge":
				_, _ = w.Write([]byte(strings.Repeat("x", deployMaxRespBytes+32)))
			case "bad":
				w.WriteHeader(http.StatusInternalServerError)
			case "badjson":
				_, _ = w.Write([]byte(`{not-json`))
			default:
				_, _ = w.Write([]byte(`{"available":true}`))
			}
		case "/apply":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &lastApply)
			if mode == "bad" {
				http.Error(w, "raw runtime secret", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	resetDeployTestEnv(t)
	t.Setenv(DeployFakeRuntimeURLEnvVar, srv.URL)
	applier := newDeployTargetApplier(t.TempDir())

	if !applier.TargetsAvailable(ctx, []string{"node-1", "node-2"}) || !strings.Contains(lastQuery, "nodes=node-1%2Cnode-2") {
		t.Fatalf("TargetsAvailable failed; query=%q", lastQuery)
	}
	mode = "alt"
	if !applier.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("expected targets_available:true to succeed")
	}
	for _, m := range []string{"false", "redirect", "huge", "bad", "badjson"} {
		mode = m
		if applier.TargetsAvailable(ctx, []string{"node-1"}) {
			t.Fatalf("expected TargetsAvailable false for mode=%s", m)
		}
	}
	if applier.TargetsAvailable(ctx, nil) || applier.TargetsAvailable(ctx, []string{"../escape"}) {
		t.Fatal("expected invalid nodes to return false")
	}

	mode = ""
	req := validDeployApplyReq()
	req.IsRollback = true
	if err := applier.ApplyRelease(ctx, req); err != nil {
		t.Fatalf("ApplyRelease failed: %v", err)
	}
	for _, key := range []string{"pipeline_id", "project_id", "environment", "release_id", "stage", "artifact_ref", "artifact_sha256", "target_nodes", "is_rollback"} {
		if _, ok := lastApply[key]; !ok {
			t.Fatalf("missing /apply JSON field %q in %v", key, lastApply)
		}
	}
	if lastApply["is_rollback"] != true {
		t.Fatalf("expected is_rollback=true, got %v", lastApply["is_rollback"])
	}

	// Sanitized error on non-2xx and validation on malformed request.
	mode = "bad"
	if err := applier.ApplyRelease(ctx, req); err == nil || strings.Contains(err.Error(), "raw runtime secret") {
		t.Fatalf("expected sanitized apply error, got %v", err)
	}
	badReq := req
	badReq.ArtifactSHA256 = "not-hex"
	if err := applier.ApplyRelease(ctx, badReq); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("invalid sha256 ApplyRelease = %v, want ErrInvalidInput", err)
	}
	if _, _, err := (&httpFakeDeployApplier{baseURL: "http://127.0.0.1:1", client: http.DefaultClient}).doJSON(ctx, "BAD\nMETHOD", "/", nil); err == nil {
		t.Fatal("expected doJSON error for invalid method")
	}
}

func TestLocalManifestDeployApplierAndSymlinkJail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission and symlink jail test")
	}
	ctx := context.Background()
	dataDir := t.TempDir()

	// Rejected paths: empty, control chars, relative, "..", "/", bare /tmp, system prefixes.
	for _, bad := range []string{
		"", "   ", "/tmp\n/bad", "relative/path", "/tmp/../etc/synapse",
		"/", "/tmp", "/var", "/var/tmp", "/var/lib", "/opt", "/home",
		"/etc", "/etc/synapse-deploy", "/usr/local/deploy", "/proc/self",
		"/bin/foo", "/dev/shm/deploy", "/sys/fs", "/var/log/deploy",
	} {
		if _, err := resolveDeployLocalManifestDir(dataDir, bad); !errors.Is(err, errDeployPathBlocked) {
			t.Fatalf("resolveDeployLocalManifestDir(%q) = %v, want errDeployPathBlocked", bad, err)
		}
	}
	if _, err := resolveDeployLocalManifestDir("", "1"); !errors.Is(err, errDeployPathBlocked) {
		t.Fatal("empty dataDir with '1' must fail closed")
	}

	// "1" resolves to 0700 <DataDir>/deploy-targets.
	resetDeployTestEnv(t)
	t.Setenv(DeployLocalManifestDirEnvVar, "1")
	applier := newDeployTargetApplier(dataDir)
	rootDir := filepath.Join(dataDir, "deploy-targets")
	if info, err := os.Lstat(rootDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 %s, info=%v err=%v", rootDir, info, err)
	}
	if !applier.TargetsAvailable(ctx, []string{"node-1", "node-2"}) {
		t.Fatal("expected TargetsAvailable true for local manifest applier")
	}
	if applier.TargetsAvailable(ctx, nil) || applier.TargetsAvailable(ctx, []string{"bad/node"}) {
		t.Fatal("expected TargetsAvailable false for invalid nodes")
	}

	req := validDeployApplyReq()
	if err := applier.ApplyRelease(ctx, req); err != nil {
		t.Fatalf("ApplyRelease local manifest: %v", err)
	}
	for _, node := range req.TargetNodes {
		mPath := filepath.Join(rootDir, node, req.PipelineID+".release.json")
		info, err := os.Lstat(mPath)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 manifest at %s, info=%v err=%v", mPath, info, err)
		}
		raw, err := os.ReadFile(mPath)
		if err != nil {
			t.Fatal(err)
		}
		var m localReleaseManifest
		if err := json.Unmarshal(raw, &m); err != nil || m.ReleaseID != req.ReleaseID || m.NodeID != node || m.ArtifactSHA256 != req.ArtifactSHA256 {
			t.Fatalf("unexpected manifest content in %s: %s (err=%v)", mPath, string(raw), err)
		}
	}

	// Overwrite with rollback manifest succeeds atomically and preserves 0600.
	req.ReleaseID = "rel-000"
	req.IsRollback = true
	if err := applier.ApplyRelease(ctx, req); err != nil {
		t.Fatalf("ApplyRelease rollback overwrite: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(rootDir, "node-1", req.PipelineID+".release.json"))
	if !strings.Contains(string(raw), `"is_rollback": true`) {
		t.Fatalf("expected rollback flag in overwritten manifest: %s", string(raw))
	}

	// Explicit absolute path outside system dirs works.
	explicitDir := filepath.Join(t.TempDir(), "custom-targets")
	resolved, err := resolveDeployLocalManifestDir(dataDir, explicitDir)
	if err != nil || resolved != explicitDir {
		t.Fatalf("explicit resolve = %q, %v (want %q)", resolved, err, explicitDir)
	}

	// Symlink ancestor, symlink rootDir, symlink nodeDir, and symlink manifest are rejected.
	realTarget := t.TempDir()
	symAncestor := filepath.Join(t.TempDir(), "sym-parent")
	if err := os.Symlink(realTarget, symAncestor); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveDeployLocalManifestDir(dataDir, filepath.Join(symAncestor, "child")); !errors.Is(err, errDeployPathBlocked) {
		t.Fatalf("symlink ancestor must fail, got %v", err)
	}
	symRoot := filepath.Join(t.TempDir(), "sym-root")
	if err := os.Symlink(realTarget, symRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveDeployLocalManifestDir(dataDir, symRoot); !errors.Is(err, errDeployPathBlocked) {
		t.Fatalf("symlink rootDir must fail, got %v", err)
	}
	symNode := filepath.Join(rootDir, "sym-node")
	if err := os.Symlink(t.TempDir(), symNode); err != nil {
		t.Fatal(err)
	}
	if applier.TargetsAvailable(ctx, []string{"sym-node"}) {
		t.Fatal("symlink nodeDir must fail TargetsAvailable")
	}
	symNodeReq := req
	symNodeReq.TargetNodes = []string{"sym-node"}
	if err := applier.ApplyRelease(ctx, symNodeReq); !errors.Is(err, errDeployPathBlocked) {
		t.Fatalf("symlink nodeDir ApplyRelease = %v, want errDeployPathBlocked", err)
	}
	symManifest := filepath.Join(rootDir, "node-1", "sym-pipe.release.json")
	if err := os.Symlink("/etc/hosts", symManifest); err != nil {
		t.Fatal(err)
	}
	symPipeReq := req
	symPipeReq.PipelineID = "sym-pipe"
	symPipeReq.TargetNodes = []string{"node-1"}
	if err := applier.ApplyRelease(ctx, symPipeReq); !errors.Is(err, errDeployPathBlocked) {
		t.Fatalf("symlink manifest ApplyRelease = %v, want errDeployPathBlocked", err)
	}

	// Validation rejections on ApplyRelease.
	for _, mutate := range []func(*deploysvc.TargetApplyRequest){
		func(r *deploysvc.TargetApplyRequest) { r.PipelineID = "../bad" },
		func(r *deploysvc.TargetApplyRequest) { r.TargetNodes = nil },
		func(r *deploysvc.TargetApplyRequest) { r.TargetNodes = []string{"bad node"} },
		func(r *deploysvc.TargetApplyRequest) { r.Environment = "" },
		func(r *deploysvc.TargetApplyRequest) { r.ArtifactSHA256 = "xyz" },
	} {
		r := validDeployApplyReq()
		mutate(&r)
		if err := applier.ApplyRelease(ctx, r); !errors.Is(err, deploysvc.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for invalid apply request, got %v", err)
		}
	}
	// Nested non-existent parent dir, whitespace/control slug, and missing manifest write dir.
	if validDeployRuntimeSlug(" node-1") || validDeployRuntimeSlug("node\n1") {
		t.Fatal("expected whitespace/control slugs rejected")
	}
	if err := checkDeployAncestorsNoSymlink(filepath.Join(dataDir, "a", "b", "c")); err != nil {
		t.Fatalf("nested non-existent ancestor walk failed: %v", err)
	}
	if err := writeDeployManifestAtomic(filepath.Join(dataDir, "no-such-dir"), filepath.Join(dataDir, "no-such-dir", "p.release.json"), []byte("{}")); !errors.Is(err, errDeployRuntimeOp) {
		t.Fatalf("missing nodeDir writeDeployManifestAtomic = %v, want errDeployRuntimeOp", err)
	}
}
