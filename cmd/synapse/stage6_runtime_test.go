package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"golang.org/x/crypto/blake2b"
)

type stage6TestKey struct {
	keyID  uint64
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	pubB64 string
	pubTxt string
}

func newStage6TestKey(t *testing.T) stage6TestKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const keyID uint64 = 0x1122334455667788
	wire := make([]byte, minisign.PublicKeyWireSize)
	copy(wire[0:2], minisign.AlgEd)
	binary.LittleEndian.PutUint64(wire[2:10], keyID)
	copy(wire[10:], pub)
	b64 := base64.StdEncoding.EncodeToString(wire)
	return stage6TestKey{
		keyID:  keyID,
		pub:    pub,
		priv:   priv,
		pubB64: b64,
		pubTxt: "untrusted comment: test stage6 public key\n" + b64 + "\n",
	}
}

func (k stage6TestKey) sign(alg string, payload []byte) []byte {
	var msg []byte
	if alg == minisign.AlgED {
		sum := blake2b.Sum512(payload)
		msg = sum[:]
	} else {
		msg = payload
	}
	primary := ed25519.Sign(k.priv, msg)
	wire := make([]byte, minisign.SignatureWireSize)
	copy(wire[0:2], alg)
	binary.LittleEndian.PutUint64(wire[2:10], k.keyID)
	copy(wire[10:], primary)
	tc := "trusted comment: stage6-test"
	gIn := append(append([]byte{}, primary...), []byte(tc)...)
	global := ed25519.Sign(k.priv, gIn)
	return []byte("untrusted comment: stage6 sig\n" + base64.StdEncoding.EncodeToString(wire) + "\ntrusted comment: " + tc + "\n" + base64.StdEncoding.EncodeToString(global) + "\n")
}

func resetStage6TestEnv(t *testing.T) {
	t.Helper()
	t.Setenv(Stage6FakeApplierURLEnvVar, "")
	t.Setenv(Stage6LocalManifestDirEnvVar, "")
	t.Setenv(Stage6MinisignPubEnvVar, "")
}

func TestStage6RuntimeConflictAndValidation(t *testing.T) {
	resetStage6TestEnv(t)
	dir := t.TempDir()

	// Both env vars set -> startup conflict error
	t.Setenv(Stage6FakeApplierURLEnvVar, "http://127.0.0.1:9999")
	t.Setenv(Stage6LocalManifestDirEnvVar, "1")
	if _, err := initStage6Service(domainServicesConfig{dataDir: dir}, nil); !errors.Is(err, errStage6RuntimeConflict) {
		t.Fatalf("conflict expected errStage6RuntimeConflict, got %v", err)
	}

	// Non-loopback / invalid fake URL -> startup error
	t.Setenv(Stage6LocalManifestDirEnvVar, "")
	for _, bad := range []string{"https://example.test", "http://example.test:8080", "http://user:pass@127.0.0.1:8080", "not-a-url"} {
		t.Setenv(Stage6FakeApplierURLEnvVar, bad)
		if _, err := initStage6Service(domainServicesConfig{dataDir: dir}, nil); !errors.Is(err, errStage6InvalidFakeURL) {
			t.Fatalf("bad fake URL %q expected errStage6InvalidFakeURL, got %v", bad, err)
		}
	}

	// Invalid minisign pub -> startup error
	t.Setenv(Stage6FakeApplierURLEnvVar, "")
	t.Setenv(Stage6MinisignPubEnvVar, "not-a-valid-key")
	if _, err := initStage6Service(domainServicesConfig{dataDir: dir}, nil); !errors.Is(err, errStage6InvalidMinisignPb) {
		t.Fatalf("invalid minisign pub expected errStage6InvalidMinisignPb, got %v", err)
	}
}

func TestStage6FakeHTTPAdapterAndApprovalFailClosed(t *testing.T) {
	var approvalCode int = http.StatusOK
	var approvalBody string = `{"approved":true}`
	var bpCode int = http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blueprints/apply", "/blueprints/undeploy", "/updates/apply":
			w.WriteHeader(bpCode)
		case "/approval/verify":
			w.WriteHeader(approvalCode)
			_, _ = w.Write([]byte(approvalBody))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter := &httpFakeStage6Adapter{
		baseURL: srv.URL,
		client:  &http.Client{Timeout: stage6FakeTimeout, Transport: newLoopbackPinnedTransport(nil)},
	}
	ctx := context.Background()
	bp := stage6svc.BlueprintApplySpec{DeploymentID: "bpdep-1", NodeID: "n1", BlueprintID: "bp-1"}
	upd := stage6svc.UpdateApplySpec{PlanID: "upd-1", Stage: "canary", CanaryNodeID: "n1"}

	if err := adapter.ApplyBlueprint(ctx, bp); err != nil {
		t.Fatalf("ApplyBlueprint: %v", err)
	}
	if err := adapter.UndeployBlueprint(ctx, bp); err != nil {
		t.Fatalf("UndeployBlueprint: %v", err)
	}
	if err := adapter.ApplyUpdate(ctx, upd); err != nil {
		t.Fatalf("ApplyUpdate: %v", err)
	}
	if err := adapter.VerifyApproval(ctx, stage6svc.ApprovalCheck{ApprovalID: "apr-1"}); err != nil {
		t.Fatalf("VerifyApproval approved=true: %v", err)
	}

	// Non-200 or approved=false fails closed
	approvalBody = `{"approved":false}`
	if err := adapter.VerifyApproval(ctx, stage6svc.ApprovalCheck{ApprovalID: "apr-1"}); !errors.Is(err, stage6svc.ErrApprovalRequired) {
		t.Fatalf("approved=false got %v, want ErrApprovalRequired", err)
	}
	approvalCode = http.StatusForbidden
	approvalBody = `{"approved":true}`
	if err := adapter.VerifyApproval(ctx, stage6svc.ApprovalCheck{ApprovalID: "apr-1"}); !errors.Is(err, stage6svc.ErrApprovalRequired) {
		t.Fatalf("HTTP 403 got %v, want ErrApprovalRequired", err)
	}
	bpCode = http.StatusInternalServerError
	if err := adapter.ApplyBlueprint(ctx, bp); err == nil {
		t.Fatal("expected error on HTTP 500 ApplyBlueprint")
	}
	if err := adapter.UndeployBlueprint(ctx, bp); err == nil {
		t.Fatal("expected error on HTTP 500 UndeployBlueprint")
	}
	if err := adapter.ApplyUpdate(ctx, upd); err == nil {
		t.Fatal("expected error on HTTP 500 ApplyUpdate")
	}
}

func TestStage6LocalManifestDirAndSymlinkSafety(t *testing.T) {
	dataDir := t.TempDir()
	// Rejected root directories
	for _, bad := range []string{"", "/", "/etc/stage6", "relative/path", dataDir + "/../escape"} {
		if _, err := resolveStage6LocalManifestDir(dataDir, bad); !errors.Is(err, errStage6PathBlocked) {
			t.Fatalf("expected errStage6PathBlocked for %q, got %v", bad, err)
		}
	}
	// Mode "1" creates <dataDir>/stage6-manifests
	root, err := resolveStage6LocalManifestDir(dataDir, "1")
	if err != nil || root != filepath.Join(dataDir, "stage6-manifests") {
		t.Fatalf("resolve mode 1 = %q, %v", root, err)
	}
	// Explicit valid path
	explicitDir := filepath.Join(t.TempDir(), "s6-out")
	if got, err := resolveStage6LocalManifestDir(dataDir, explicitDir); err != nil || got != explicitDir {
		t.Fatalf("resolve explicit = %q, %v", got, err)
	}

	applier := &localManifestStage6Applier{rootDir: root}
	ctx := context.Background()
	bp := stage6svc.BlueprintApplySpec{DeploymentID: "bpdep-1", NodeID: "edge-1", BlueprintID: "health-beacon-4060"}
	if err := applier.ApplyBlueprint(ctx, bp); err != nil {
		t.Fatalf("ApplyBlueprint: %v", err)
	}
	bpPath := filepath.Join(root, "blueprints", "edge-1", "bpdep-1.json")
	if info, err := os.Stat(bpPath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("expected 0600 blueprint manifest at %s, info=%v err=%v", bpPath, info, err)
	}
	if err := applier.UndeployBlueprint(ctx, bp); err != nil {
		t.Fatalf("UndeployBlueprint: %v", err)
	}
	if _, err := os.Stat(bpPath); !os.IsNotExist(err) {
		t.Fatalf("expected blueprint manifest deleted, err=%v", err)
	}
	// Idempotent undeploy when missing
	if err := applier.UndeployBlueprint(ctx, bp); err != nil {
		t.Fatalf("idempotent UndeployBlueprint: %v", err)
	}
	// Invalid segment rejected
	if err := applier.ApplyBlueprint(ctx, stage6svc.BlueprintApplySpec{DeploymentID: "../x", NodeID: "edge-1"}); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for traversal DeploymentID, got %v", err)
	}
	// ApplyUpdate writes canary, target_nodes, and default node manifests
	if err := applier.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "upd-c", Stage: "canary", CanaryNodeID: "n-can", TargetNodes: []string{"n-can", "n-2"}}); err != nil {
		t.Fatalf("ApplyUpdate canary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "updates", "n-can", "upd-c.json")); err != nil {
		t.Fatalf("missing canary update manifest: %v", err)
	}
	if err := applier.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "upd-f", Stage: "fleet", TargetNodes: []string{"n-1", "n-2"}}); err != nil {
		t.Fatalf("ApplyUpdate fleet: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "updates", "n-2", "upd-f.json")); err != nil {
		t.Fatalf("missing fleet update manifest: %v", err)
	}
	if err := applier.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "upd-d", Stage: "fleet"}); err != nil {
		t.Fatalf("ApplyUpdate default: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "updates", stage6svc.DefaultNodeID, "upd-d.json")); err != nil {
		t.Fatalf("missing default update manifest: %v", err)
	}
	// Symlink rejection
	if runtime.GOOS != "windows" {
		linkDir := filepath.Join(t.TempDir(), "link-root")
		if err := os.Symlink(root, linkDir); err == nil {
			if _, err := resolveStage6LocalManifestDir(dataDir, linkDir); !errors.Is(err, errStage6PathBlocked) {
				t.Fatalf("expected symlink root rejected, got %v", err)
			}
		}
	}
}

func TestStage6MinisignVerifier(t *testing.T) {
	tk := newStage6TestKey(t)
	payload := []byte("synapse-release-artifact-bytes")
	sigED := tk.sign(minisign.AlgED, payload)
	sigEd := tk.sign(minisign.AlgEd, payload)

	// Inline single-line base64
	v1, err := loadStage6MinisignVerifier(tk.pubB64)
	if err != nil {
		t.Fatalf("load inline b64: %v", err)
	}
	if alg, err := v1.VerifyDetached(payload, sigED); err != nil || alg != minisign.AlgED {
		t.Fatalf("VerifyDetached ED = %q, %v", alg, err)
	}
	if alg, err := v1.VerifyDetached(payload, sigEd); err != nil || alg != minisign.AlgEd {
		t.Fatalf("VerifyDetached Ed = %q, %v", alg, err)
	}
	if _, err := v1.VerifyDetached([]byte("tampered"), sigED); err == nil {
		t.Fatal("expected error for tampered payload")
	}

	// Inline two-line .pub
	if _, err := loadStage6MinisignVerifier(tk.pubTxt); err != nil {
		t.Fatalf("load two-line pub: %v", err)
	}

	// Regular .pub file
	pubPath := filepath.Join(t.TempDir(), "release.pub")
	if err := os.WriteFile(pubPath, []byte(tk.pubTxt), 0o600); err != nil {
		t.Fatal(err)
	}
	vFile, err := loadStage6MinisignVerifier(pubPath)
	if err != nil {
		t.Fatalf("load pub file: %v", err)
	}
	if _, err := vFile.VerifyDetached(payload, sigED); err != nil {
		t.Fatalf("file verifier VerifyDetached: %v", err)
	}

	// Symlink .pub rejected
	if runtime.GOOS != "windows" {
		symPath := filepath.Join(t.TempDir(), "sym.pub")
		if err := os.Symlink(pubPath, symPath); err == nil {
			if _, err := loadStage6MinisignVerifier(symPath); !errors.Is(err, errStage6InvalidMinisignPb) {
				t.Fatalf("expected symlink pub rejected, got %v", err)
			}
		}
	}

	// Empty / NUL rejected
	for _, bad := range []string{"", "   ", "RW\x00bad"} {
		if _, err := loadStage6MinisignVerifier(bad); !errors.Is(err, errStage6InvalidMinisignPb) {
			t.Fatalf("expected error for %q, got %v", bad, err)
		}
	}
	// Malformed signature bytes
	if _, err := v1.VerifyDetached(payload, []byte("not-a-sig")); err == nil {
		t.Fatal("expected error for malformed signature bytes")
	}
}

func TestStage6RuntimeInitAndLocalDirBranches(t *testing.T) {
	resetStage6TestEnv(t)
	// Invalid manifest dir fails closed at startup
	t.Setenv(Stage6LocalManifestDirEnvVar, "/etc/stage6-bad")
	if _, err := initStage6Service(domainServicesConfig{dataDir: t.TempDir()}, nil); !errors.Is(err, errStage6PathBlocked) {
		t.Fatalf("expected errStage6PathBlocked, got %v", err)
	}
	// Valid local manifest dir with nil store fails inside stage6svc.New (proves localManifest path executes)
	validDir := filepath.Join(t.TempDir(), "s6-ok")
	t.Setenv(Stage6LocalManifestDirEnvVar, validDir)
	if _, err := initStage6Service(domainServicesConfig{dataDir: t.TempDir()}, nil); err == nil {
		t.Fatal("expected stage6svc.New error with nil store")
	}
	// Symlink inside local manifest bucket rejected on Apply/Undeploy/ApplyUpdate
	if runtime.GOOS != "windows" {
		root := filepath.Join(t.TempDir(), "root")
		_ = os.MkdirAll(filepath.Join(root, "blueprints"), 0o700)
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, "blueprints", "symnode")); err == nil {
			applier := &localManifestStage6Applier{rootDir: root}
			ctx := context.Background()
			if err := applier.ApplyBlueprint(ctx, stage6svc.BlueprintApplySpec{DeploymentID: "d1", NodeID: "symnode"}); !errors.Is(err, errStage6PathBlocked) {
				t.Fatalf("ApplyBlueprint symlink node = %v", err)
			}
			if err := applier.UndeployBlueprint(ctx, stage6svc.BlueprintApplySpec{DeploymentID: "d1", NodeID: "symnode"}); !errors.Is(err, errStage6PathBlocked) {
				t.Fatalf("UndeployBlueprint symlink node = %v", err)
			}
		}
	}
	applier := &localManifestStage6Applier{rootDir: t.TempDir()}
	ctx := context.Background()
	if err := applier.UndeployBlueprint(ctx, stage6svc.BlueprintApplySpec{DeploymentID: "../bad", NodeID: "n1"}); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("UndeployBlueprint traversal = %v", err)
	}
	if err := applier.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "../bad"}); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("ApplyUpdate traversal plan = %v", err)
	}
	if err := applier.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "p1", TargetNodes: []string{"../bad"}}); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("ApplyUpdate traversal node = %v", err)
	}
	if err := applier.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "p1", CanaryNodeID: "c1"}); err != nil {
		t.Fatalf("ApplyUpdate canary fallback: %v", err)
	}
	// Resolve mode "1" with empty dataDir rejected
	if _, err := resolveStage6LocalManifestDir("", "1"); !errors.Is(err, errStage6PathBlocked) {
		t.Fatalf("empty dataDir mode 1 = %v", err)
	}
	// Fake adapter: redirect disabled & oversized response & bad pub file
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blueprints/apply":
			http.Redirect(w, r, "/other", http.StatusFound)
		case "/updates/apply":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(make([]byte, stage6MaxRespBytes+16))
		case "/approval/verify":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`not-json`))
		}
	}))
	defer redirSrv.Close()
	t.Setenv(Stage6LocalManifestDirEnvVar, "")
	t.Setenv(Stage6FakeApplierURLEnvVar, redirSrv.URL)
	t.Setenv(Stage6MinisignPubEnvVar, newStage6TestKey(t).pubB64)
	if _, err := initStage6Service(domainServicesConfig{dataDir: t.TempDir()}, nil); err == nil {
		t.Fatal("expected stage6svc.New error with nil store on valid fake+pub")
	}
	noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") }
	badAdapter := &httpFakeStage6Adapter{
		baseURL: redirSrv.URL,
		client:  &http.Client{Timeout: stage6FakeTimeout, CheckRedirect: noRedirect, Transport: newLoopbackPinnedTransport(nil)},
	}
	if err := badAdapter.ApplyBlueprint(ctx, stage6svc.BlueprintApplySpec{DeploymentID: "d1", NodeID: "n1"}); err == nil {
		t.Fatal("expected redirect error")
	}
	if err := badAdapter.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "p1"}); err == nil {
		t.Fatal("expected oversize response error")
	}
	if err := badAdapter.VerifyApproval(ctx, stage6svc.ApprovalCheck{ApprovalID: "a1"}); !errors.Is(err, stage6svc.ErrApprovalRequired) {
		t.Fatalf("malformed approval json = %v, want ErrApprovalRequired", err)
	}
	// Corrupted regular .pub file rejected
	badPub := filepath.Join(t.TempDir(), "corrupt.pub")
	_ = os.WriteFile(badPub, []byte("not-a-minisign-key"), 0o600)
	if _, err := loadStage6MinisignVerifier(badPub); !errors.Is(err, errStage6InvalidMinisignPb) {
		t.Fatalf("corrupt pub file = %v", err)
	}
	// UndeployBlueprint rejects symlink manifest file; ApplyUpdate rejects symlink node dir
	if runtime.GOOS != "windows" {
		root := filepath.Join(t.TempDir(), "sroot")
		leaf := filepath.Join(root, "blueprints", "n1")
		_ = os.MkdirAll(leaf, 0o700)
		target := filepath.Join(t.TempDir(), "victim")
		_ = os.WriteFile(target, []byte("keep"), 0o600)
		_ = os.Symlink(target, filepath.Join(leaf, "d1.json"))
		a := &localManifestStage6Applier{rootDir: root}
		if err := a.UndeployBlueprint(ctx, stage6svc.BlueprintApplySpec{DeploymentID: "d1", NodeID: "n1"}); !errors.Is(err, errStage6PathBlocked) {
			t.Fatalf("UndeployBlueprint symlink file = %v", err)
		}
		_ = os.MkdirAll(filepath.Join(root, "updates"), 0o700)
		_ = os.Symlink(t.TempDir(), filepath.Join(root, "updates", "symn"))
		if err := a.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "p1", TargetNodes: []string{"symn"}}); !errors.Is(err, errStage6PathBlocked) {
			t.Fatalf("ApplyUpdate symlink node = %v", err)
		}
		// ApplyBlueprint rejects symlink rootDir
		symRoot := filepath.Join(t.TempDir(), "symroot")
		_ = os.Symlink(t.TempDir(), symRoot)
		if err := (&localManifestStage6Applier{rootDir: symRoot}).ApplyBlueprint(ctx, stage6svc.BlueprintApplySpec{DeploymentID: "d1", NodeID: "n1"}); !errors.Is(err, errStage6PathBlocked) {
			t.Fatalf("ApplyBlueprint symlink root = %v", err)
		}
	}
	// Unreachable fake server / invalid URL in doPost
	if _, _, err := (&httpFakeStage6Adapter{baseURL: "://bad", client: http.DefaultClient}).doPost(ctx, "/x", map[string]any{}); err == nil {
		t.Fatal("expected error on bad URL")
	}
	if _, _, err := (&httpFakeStage6Adapter{baseURL: "http://127.0.0.1:1", client: http.DefaultClient}).doPost(ctx, "/x", make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}

	// F-02: ApplyUpdate pre-flight validation writes ZERO manifests when any node is invalid
	pfRoot := t.TempDir()
	pfApplier := &localManifestStage6Applier{rootDir: pfRoot}
	if err := pfApplier.ApplyUpdate(ctx, stage6svc.UpdateApplySpec{PlanID: "upd-pf", TargetNodes: []string{"n-ok", "../bad"}}); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("preflight ApplyUpdate = %v, want ErrInvalidInput", err)
	}
	if _, err := os.Stat(filepath.Join(pfRoot, "updates", "n-ok")); !os.IsNotExist(err) {
		t.Fatalf("expected no updates/n-ok dir after pre-flight failure, err=%v", err)
	}

	// F-06: strict VerifyApproval JSON rejects duplicates, case-folded keys, unknown fields, trailing tokens
	for _, badJSON := range []string{
		`{"approved":false,"approved":true}`,
		`{"APPROVED":true}`,
		`{"approved":true,"extra":1}`,
		`{"approved":true}{}`,
		`{"approved":"true"}`,
		`[]`,
	} {
		if decodeStrictApprovedJSON([]byte(badJSON)) {
			t.Fatalf("decodeStrictApprovedJSON(%q) = true, want false", badJSON)
		}
	}
	if !decodeStrictApprovedJSON([]byte(`{"approved":true}`)) {
		t.Fatal("expected valid {\"approved\":true} accepted")
	}

	// F-04: loadStage6MinisignVerifier rejects symlink ancestor dir, regular dir, and missing path
	if runtime.GOOS != "windows" {
		realDir := t.TempDir()
		pubInReal := filepath.Join(realDir, "k.pub")
		_ = os.WriteFile(pubInReal, []byte(newStage6TestKey(t).pubTxt), 0o600)
		symAnc := filepath.Join(t.TempDir(), "sym-parent")
		if err := os.Symlink(realDir, symAnc); err == nil {
			if _, err := loadStage6MinisignVerifier(filepath.Join(symAnc, "k.pub")); !errors.Is(err, errStage6InvalidMinisignPb) {
				t.Fatalf("symlink ancestor pub = %v, want errStage6InvalidMinisignPb", err)
			}
		}
		if _, err := loadStage6MinisignVerifier(realDir); !errors.Is(err, errStage6InvalidMinisignPb) {
			t.Fatalf("directory as pub path = %v, want errStage6InvalidMinisignPb", err)
		}
		if _, err := loadStage6MinisignVerifier(filepath.Join(realDir, "missing.pub")); !errors.Is(err, errStage6InvalidMinisignPb) {
			t.Fatalf("missing .pub path = %v, want errStage6InvalidMinisignPb", err)
		}
	}

	// Regression: inline standard base64 minisign public keys may legitimately contain '/'.
	var slashKey stage6TestKey
	for i := 0; i < 1000; i++ {
		cand := newStage6TestKey(t)
		if strings.Contains(cand.pubB64, "/") {
			slashKey = cand
			break
		}
	}
	if slashKey.pubB64 == "" {
		t.Fatal("failed to generate base64 minisign public key containing '/'")
	}
	v, err := loadStage6MinisignVerifier(slashKey.pubB64)
	if err != nil {
		t.Fatalf("loadStage6MinisignVerifier(base64 with '/') failed: %v", err)
	}
	if alg, vErr := v.VerifyDetached([]byte("ok"), slashKey.sign(minisign.AlgED, []byte("ok"))); vErr != nil || alg != minisign.AlgED {
		t.Fatalf("VerifyDetached with '/' key = (%q, %v), want (\"ED\", nil)", alg, vErr)
	}
}
