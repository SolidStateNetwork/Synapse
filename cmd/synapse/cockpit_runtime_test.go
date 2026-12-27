package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func openCockpitTestDeps(t *testing.T) (string, *store.Store, *audit.Logger, *events.Outbox, *opsguard.Service) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.OpenDataDir(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	outbox, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	og, err := opsguard.New(opsguard.Config{Store: st, Audit: aud, Outbox: outbox})
	if err != nil {
		t.Fatal(err)
	}
	return dir, st, aud, outbox, og
}

func TestCockpitRuntimeClosedByDefaultAndEnvGuards(t *testing.T) {
	dir, st, aud, outbox, og := openCockpitTestDeps(t)

	t.Setenv(CockpitFakeRuntimeURLEnvVar, "")
	t.Setenv(CockpitLocalManifestDirEnvVar, "")
	t.Setenv(CockpitAllowLoopbackHTTPEnvVar, "")
	svc, err := initCockpitServiceFromEnv(dir, st, nil, aud, outbox, og)
	if err != nil {
		t.Fatalf("closed-by-default init failed: %v", err)
	}
	snap, err := svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.ApplierAvailable || snap.ApprovalsAvailable || snap.LoopbackHTTPAllowed {
		t.Fatalf("expected closed-by-default snapshot, got %+v", snap)
	}

	// Conflict when both fake URL and local manifest dir are set.
	t.Setenv(CockpitFakeRuntimeURLEnvVar, "http://127.0.0.1:18080")
	t.Setenv(CockpitLocalManifestDirEnvVar, "1")
	if _, err := initCockpitServiceFromEnv(dir, st, nil, aud, outbox, og); !errors.Is(err, errCockpitRuntimeConflict) {
		t.Fatalf("expected conflict error, got %v", err)
	}

	// Fail closed on malformed / non-loopback fake runtime URLs without fallback.
	t.Setenv(CockpitLocalManifestDirEnvVar, "")
	for _, badURL := range []string{
		"http://example.com:8080",
		"https://127.0.0.1:8080",
		"http://user:pass@127.0.0.1:8080",
		"http://127.0.0.1:8080/path",
		"http://127.0.0.1:8080?",
		"http://127.0.0.1:8080?x=1",
		"http://127.0.0.1:8080#frag",
		"http://127.0.0.1",
		"http://127.0.0.1:99999",
		"http://127.0.0.2:8080",
	} {
		t.Setenv(CockpitFakeRuntimeURLEnvVar, badURL)
		if _, err := initCockpitServiceFromEnv(dir, st, nil, aud, outbox, og); !errors.Is(err, errCockpitInvalidFakeURL) {
			t.Fatalf("url %q: expected errCockpitInvalidFakeURL, got %v", badURL, err)
		}
	}

	// Loopback opt-in flag respected.
	t.Setenv(CockpitFakeRuntimeURLEnvVar, "")
	t.Setenv(CockpitAllowLoopbackHTTPEnvVar, "1")
	svcOpt, err := initCockpitServiceFromEnv(dir, st, nil, aud, outbox, og)
	if err != nil {
		t.Fatal(err)
	}
	if s2, err := svcOpt.Status(context.Background()); err != nil || !s2.LoopbackHTTPAllowed {
		t.Fatalf("expected LoopbackHTTPAllowed=true, got %+v err=%v", s2, err)
	}
}

func TestCockpitFakeHTTPAdapterApprovalsRedirectsAndApply(t *testing.T) {
	ctx := context.Background()
	dir, st, aud, outbox, og := openCockpitTestDeps(t)

	mode := "approve"
	var sawPaths []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPaths = append(sawPaths, r.URL.Path)
		switch r.URL.Path {
		case "/approval/verify":
			switch mode {
			case "approve":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"approved":true}`))
			case "deny":
				_, _ = w.Write([]byte(`{"approved":false}`))
			case "extra":
				_, _ = w.Write([]byte(`{"approved":true,"extra":1}`))
			case "forbidden":
				w.WriteHeader(http.StatusForbidden)
			case "redirect":
				http.Redirect(w, r, "/other", http.StatusFound)
			case "error":
				w.WriteHeader(http.StatusInternalServerError)
			}
		case "/services/apply", "/upgrades/apply":
			if mode == "fail_apply" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fake.Close()

	t.Setenv(CockpitFakeRuntimeURLEnvVar, fake.URL)
	t.Setenv(CockpitLocalManifestDirEnvVar, "")
	svc, err := initCockpitServiceFromEnv(dir, st, nil, aud, outbox, og)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := svc.Status(ctx)
	if err != nil || !snap.ApplierAvailable || !snap.ApprovalsAvailable {
		t.Fatalf("expected applier and approvals available, got %+v err=%v", snap, err)
	}

	unit, err := svc.RegisterServiceUnit(ctx, "user:admin", cockpitsvc.RegisterServiceUnitInput{
		ID: "unit-web", ProjectID: "proj-1", NodeID: "node-1", UnitName: "nginx.service", DisplayName: "Web",
	})
	if err != nil {
		t.Fatal(err)
	}
	// TIER_3 restart approved -> 200 and checkpoint recorded with actor "cockpitsvc".
	out, err := svc.ExecuteServiceAction(ctx, "user:admin", cockpitsvc.ServiceActionInput{
		UnitID: unit.ID, Action: cockpitsvc.ActionRestart, ApprovalID: "appr-1",
	})
	if err != nil {
		t.Fatalf("expected approved restart to succeed: %v", err)
	}
	if !strings.HasPrefix(out.CheckpointID, "chk-") {
		t.Fatalf("expected chk- checkpoint ID, got %q", out.CheckpointID)
	}
	cp, err := og.GetCheckpoint(ctx, out.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Actor != "cockpitsvc" {
		t.Fatalf("expected checkpoint actor cockpitsvc, got %q", cp.Actor)
	}

	// Verify strict approval parsing & redirect blocking directly.
	adapter := &httpFakeCockpitAdapter{
		baseURL: fake.URL,
		client: &http.Client{
			Timeout:       cockpitFakeTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") },
			Transport:     newLoopbackPinnedTransport(nil),
		},
	}
	for _, tc := range []struct {
		mode string
		want error
	}{
		{"deny", cockpitsvc.ErrApprovalRequired},
		{"extra", cockpitsvc.ErrApprovalRequired},
		{"forbidden", cockpitsvc.ErrApprovalRequired},
		{"redirect", errCockpitRuntimeOp},
		{"error", errCockpitRuntimeOp},
	} {
		mode = tc.mode
		if err := adapter.VerifyApproval(ctx, "p", "a", "t", strings.Repeat("a", 64), "ap"); !errors.Is(err, tc.want) {
			t.Fatalf("mode %s: expected %v, got %v", tc.mode, tc.want, err)
		}
	}
	mode = "fail_apply"
	if err := adapter.ApplyServiceAction(ctx, cockpitsvc.ServiceActionPlan{}, "chk-1"); !errors.Is(err, cockpitsvc.ErrApplierFailed) {
		t.Fatalf("expected ErrApplierFailed on service apply, got %v", err)
	}
	if err := adapter.ApplyPackageUpgrade(ctx, cockpitsvc.UpgradePlan{}, "chk-1"); !errors.Is(err, cockpitsvc.ErrApplierFailed) {
		t.Fatalf("expected ErrApplierFailed on upgrade apply, got %v", err)
	}
	if len(sawPaths) == 0 {
		t.Fatal("expected fake server to receive calls")
	}

	// Nil checkpoint coordinator returns ErrCheckpointUnavailable.
	var nilCoord *cockpitCheckpointCoordinator
	if _, err := nilCoord.CreatePreFlightCheckpoint(ctx, "p", "n", "t", "s", nil); !errors.Is(err, cockpitsvc.ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
}

func TestCockpitLocalManifestDirOpenRootAndSymlinkRejection(t *testing.T) {
	ctx := context.Background()
	dir, st, aud, outbox, og := openCockpitTestDeps(t)

	// Reject relative path and symlink target.
	if _, err := resolveCockpitLocalManifestDir(dir, "relative/dir"); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected relative path rejected, got %v", err)
	}
	if _, err := resolveCockpitLocalManifestDir(dir, "/tmp/../etc"); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected traversal path rejected, got %v", err)
	}
	realTarget := filepath.Join(t.TempDir(), "target")
	if err := os.MkdirAll(realTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realTarget, linkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCockpitLocalManifestDir(dir, linkPath); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected symlink manifest dir rejected, got %v", err)
	}

	// "1" creates <dataDir>/cockpit-manifests with 0700 and leaves Approvals closed (nil).
	t.Setenv(CockpitFakeRuntimeURLEnvVar, "")
	t.Setenv(CockpitLocalManifestDirEnvVar, "1")
	svc, err := initCockpitServiceFromEnv(dir, st, nil, aud, outbox, og)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := svc.Status(ctx)
	if err != nil || !snap.ApplierAvailable || snap.ApprovalsAvailable {
		t.Fatalf("expected local manifest applier=true approvals=false, got %+v err=%v", snap, err)
	}
	manifestRoot := filepath.Join(dir, "cockpit-manifests")
	fi, err := os.Lstat(manifestRoot)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 manifest root, got mode=%v err=%v", fi.Mode().Perm(), err)
	}
	applier := &localManifestCockpitApplier{rootDir: manifestRoot}
	svcPlan := cockpitsvc.ServiceActionPlan{
		ProjectID: "proj-1", NodeID: "node-1", UnitName: "nginx.service",
		Action: cockpitsvc.ActionReload, AutonomyTier: cockpitsvc.AutonomyTier2,
		PlanSHA256: strings.Repeat("a", 64),
	}
	if err := applier.ApplyServiceAction(ctx, svcPlan, "chk-1234"); err != nil {
		t.Fatal(err)
	}
	upgPlan := cockpitsvc.UpgradePlan{
		ProjectID: "proj-1", NodeID: "node-1", Mode: cockpitsvc.UpgradeModeSecurityOnly,
		RebootPolicy: cockpitsvc.RebootNever, Packages: []string{"nginx"}, PackageCount: 1,
		AutonomyTier: cockpitsvc.AutonomyTier3, PlanSHA256: strings.Repeat("b", 64),
	}
	if err := applier.ApplyPackageUpgrade(ctx, upgPlan, "chk-5678"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		filepath.Join("services", "node-1-"+strings.Repeat("a", 16)+".json"),
		filepath.Join("upgrades", "node-1-"+strings.Repeat("b", 16)+".json"),
	} {
		full := filepath.Join(manifestRoot, rel)
		mfi, err := os.Lstat(full)
		if err != nil || mfi.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 manifest %s, got err=%v", full, err)
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid json manifest %s: %v", full, err)
		}
	}
	if err := applier.writeManifest("../escape", "x.json", map[string]string{}); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected invalid subdir blocked, got %v", err)
	}
	if !parseCockpitApprovedJSON([]byte(`{"approved":true}`)) || parseCockpitApprovedJSON([]byte(`{"approved":false}`)) ||
		parseCockpitApprovedJSON([]byte(`[]`)) || parseCockpitApprovedJSON([]byte(`{"approved":true} {}`)) ||
		parseCockpitApprovedJSON([]byte(`{"other":true}`)) || parseCockpitApprovedJSON([]byte(`{"approved":"yes"}`)) {
		t.Fatal("parseCockpitApprovedJSON strictness check failed")
	}
	if !cockpitHasControl("a\x00b") || cockpitHasControl("clean-name") {
		t.Fatal("cockpitHasControl check failed")
	}
	if _, err := resolveCockpitLocalManifestDir("", "1"); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected empty dataDir rejected, got %v", err)
	}
	if _, err := resolveCockpitLocalManifestDir(dir, "bad\x00path"); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected control char rejected, got %v", err)
	}
	if _, err := resolveCockpitLocalManifestDir(dir, "/"); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected root path rejected, got %v", err)
	}
	fileTarget := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileTarget, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCockpitLocalManifestDir(dir, fileTarget); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected file path rejected, got %v", err)
	}
	t.Setenv(CockpitLocalManifestDirEnvVar, fileTarget)
	if _, err := initCockpitServiceFromEnv(dir, st, nil, aud, outbox, og); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected env file manifest dir rejected, got %v", err)
	}
	if err := applier.writeManifest("services", "bad.json", func() {}); !errors.Is(err, cockpitsvc.ErrApplierFailed) {
		t.Fatalf("expected marshal error, got %v", err)
	}
	missingApplier := &localManifestCockpitApplier{rootDir: filepath.Join(t.TempDir(), "missing")}
	if err := missingApplier.writeManifest("services", "x.json", map[string]string{}); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected missing root blocked, got %v", err)
	}
	if parseCockpitApprovedJSON([]byte(``)) || parseCockpitApprovedJSON([]byte(`{`)) || parseCockpitApprovedJSON([]byte(`{"approved":true`)) {
		t.Fatal("parseCockpitApprovedJSON truncated input check failed")
	}
	coord := &cockpitCheckpointCoordinator{og: og}
	if _, err := coord.CreatePreFlightCheckpoint(ctx, "BAD!", "n", "t", "s", nil); err == nil {
		t.Fatal("expected checkpoint validation error")
	}
	for _, tc := range []struct {
		proj string
		node string
	}{
		{"p", "n"},
		{"proj_1", "node.1"},
	} {
		chkID, err := coord.CreatePreFlightCheckpoint(ctx, tc.proj, tc.node, "cockpit-restart-nginx.service", "pre-flight", nil)
		if err != nil || !strings.HasPrefix(chkID, "chk-") {
			t.Fatalf("slug (%q,%q): expected checkpoint created, got id=%q err=%v", tc.proj, tc.node, chkID, err)
		}
		cp, gErr := og.GetCheckpoint(ctx, chkID)
		if gErr != nil || !strings.Contains(cp.Summary, tc.proj) || !strings.Contains(cp.Summary, tc.node) {
			t.Fatalf("expected original slug preserved in summary, got %+v err=%v", cp, gErr)
		}
	}
	if s, ok := normalizeCockpitCheckpointSlug("a__b"); !ok || s != "a-b" {
		t.Fatalf("expected a-b, got %q %v", s, ok)
	}
	if _, ok := normalizeCockpitCheckpointSlug("a."); ok {
		t.Fatal("expected trailing dot rejected")
	}
	if _, ok := normalizeCockpitCheckpointSlug(strings.Repeat("a", 70)); ok {
		t.Fatal("expected >64 slug rejected")
	}
	if _, ok := normalizeCockpitCheckpointSlug(""); ok {
		t.Fatal("expected empty slug rejected")
	}
	if s, ok := normalizeCockpitCheckpointSlug("p"); !ok || s != "id-p" {
		t.Fatalf("expected id-p, got %q %v", s, ok)
	}
	if err := applier.writeManifest("../bad", "x.json", map[string]string{}); !errors.Is(err, errCockpitPathBlocked) {
		t.Fatalf("expected bad subdir rejected, got %v", err)
	}
	// Trigger writeManifest subdir conflict by creating a regular file named "blockedsub".
	if err := os.WriteFile(filepath.Join(manifestRoot, "blockedsub"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applier.writeManifest("blockedsub", "x.json", map[string]string{}); !errors.Is(err, cockpitsvc.ErrApplierFailed) {
		t.Fatalf("expected MkdirAll error on regular file subdir, got %v", err)
	}
	// Trigger OpenFile error by putting a directory at the temp-free manifest path (or non-writable dir).
	roSub := filepath.Join(manifestRoot, "rosub")
	if err := os.MkdirAll(roSub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roSub, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roSub, 0o700) })
	if os.Geteuid() != 0 {
		if err := applier.writeManifest("rosub", "x.json", map[string]string{}); !errors.Is(err, cockpitsvc.ErrApplierFailed) {
			t.Fatalf("expected OpenFile error on read-only dir, got %v", err)
		}
	}
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()
	okAdapter := &httpFakeCockpitAdapter{baseURL: okSrv.URL, client: okSrv.Client()}
	if err := okAdapter.ApplyPackageUpgrade(ctx, upgPlan, "chk-1"); err != nil {
		t.Fatalf("expected ApplyPackageUpgrade 200 to succeed, got %v", err)
	}
	if _, _, err := okAdapter.postJSON(ctx, "/x", func() {}); !errors.Is(err, errCockpitRuntimeOp) {
		t.Fatalf("expected marshal error from postJSON, got %v", err)
	}
	if _, _, err := okAdapter.postJSON(ctx, "/x\x00", nil); !errors.Is(err, errCockpitRuntimeOp) {
		t.Fatalf("expected bad request URL error from postJSON, got %v", err)
	}
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("z", cockpitMaxRespBytes+8)))
	}))
	defer bigSrv.Close()
	bigAdapter := &httpFakeCockpitAdapter{baseURL: bigSrv.URL, client: bigSrv.Client()}
	if _, _, err := bigAdapter.postJSON(ctx, "/x", map[string]string{"a": "b"}); !errors.Is(err, errCockpitRuntimeOp) {
		t.Fatalf("expected oversized response error from postJSON, got %v", err)
	}
}
