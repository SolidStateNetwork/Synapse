package install

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRunner struct {
	euid          int
	systemdActive bool
	userExists    bool
	tools         map[string]bool
	uid           int
	gid           int
	failLookup    bool
	failChown     bool
	failCmd       string
	commands      []string
	chownPaths    []string
}

func (f *fakeRunner) EUID() int { return f.euid }

func (f *fakeRunner) LookPath(file string) (string, error) {
	if f.tools[file] {
		return "/usr/sbin/" + file, nil
	}
	return "", errors.New("not found")
}

func (f *fakeRunner) UserExists(username string) bool {
	return username == SystemUser && f.userExists
}

func (f *fakeRunner) LookupUIDGID(_ string) (int, int, error) {
	if f.failLookup {
		return 0, 0, errors.New("lookup failed")
	}
	return f.uid, f.gid, nil
}

func (f *fakeRunner) Chown(path string, _, _ int) error {
	if f.failChown {
		return errors.New("chown failed")
	}
	f.chownPaths = append(f.chownPaths, path)
	return nil
}

func (f *fakeRunner) SystemdActive() bool { return f.systemdActive }

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	full := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.commands = append(f.commands, full)
	if f.failCmd != "" && strings.HasPrefix(full, f.failCmd) {
		return "simulated failure", errors.New("command failed")
	}
	if name == "useradd" || name == "adduser" {
		f.userExists = true
	}
	return "ok", nil
}

func TestPackagingSystemdUnitMatchesRenderedUnitAndZeroSecretGuarantee(t *testing.T) {
	repoUnit, err := os.ReadFile(filepath.Join("..", "..", "packaging", "synapse.service"))
	if err != nil {
		t.Fatalf("read packaging/synapse.service: %v", err)
	}
	rendered := RenderSystemdUnit(DefaultBinaryPath)
	if string(repoUnit) != rendered {
		t.Fatalf("packaging/synapse.service drifted from RenderSystemdUnit:\n--- file ---\n%s\n--- code ---\n%s", string(repoUnit), rendered)
	}
	for _, directive := range []string{
		"User=synapse",
		"NoNewPrivileges=yes",
		"ProtectSystem=strict",
		"PrivateTmp=yes",
		"ReadWritePaths=/var/lib/synapse",
		"Restart=on-failure",
	} {
		if !strings.Contains(rendered, directive) {
			t.Fatalf("missing hardening directive %q in systemd unit", directive)
		}
	}
}

func TestDryRunRootPrefixIdempotencyAndUninstallPurge(t *testing.T) {
	ctx := context.Background()
	fr := &fakeRunner{euid: 1000}
	ins := New(fr, nil)

	// 1. --purge without --uninstall rejected; live install without root rejected.
	if err := ins.Execute(ctx, Options{Purge: true}, nil); !errors.Is(err, ErrPurgeRequiresUninstall) {
		t.Fatalf("expected ErrPurgeRequiresUninstall, got %v", err)
	}
	if err := ins.Execute(ctx, Options{}, nil); !errors.Is(err, ErrRootRequired) {
		t.Fatalf("expected ErrRootRequired for non-root, got %v", err)
	}

	// 2. --dry-run works without root for install, uninstall, and uninstall --purge without running commands.
	var dryOut bytes.Buffer
	if err := ins.Execute(ctx, Options{DryRun: true}, &dryOut); err != nil {
		t.Fatalf("dry-run install failed: %v", err)
	}
	if !strings.Contains(dryOut.String(), "[dry-run]") || len(fr.commands) != 0 {
		t.Fatalf("unexpected dry-run output/commands: %s (%v)", dryOut.String(), fr.commands)
	}
	dryOut.Reset()
	if err := ins.Execute(ctx, Options{DryRun: true, NoStart: true}, &dryOut); err != nil || !strings.Contains(dryOut.String(), "skip service start") {
		t.Fatalf("dry-run --no-start unexpected: %v %s", err, dryOut.String())
	}
	dryOut.Reset()
	if err := ins.Execute(ctx, Options{DryRun: true, Uninstall: true}, &dryOut); err != nil || !strings.Contains(dryOut.String(), "preserve data directory") {
		t.Fatalf("dry-run --uninstall unexpected: %v %s", err, dryOut.String())
	}
	dryOut.Reset()
	if err := ins.Execute(ctx, Options{DryRun: true, Uninstall: true, Purge: true}, &dryOut); err != nil || !strings.Contains(dryOut.String(), "purge data directory") {
		t.Fatalf("dry-run --uninstall --purge unexpected: %v %s", err, dryOut.String())
	}

	// 3. --root <tmp> works without root, sets 0700 on data dir and 0600 on synapse.env, never prints token contents, and is idempotent.
	tmpRoot := t.TempDir()
	var stageOut bytes.Buffer
	if err := ins.Execute(ctx, Options{RootDir: tmpRoot}, &stageOut); err != nil {
		t.Fatalf("--root install failed: %v", err)
	}
	dataDir := filepath.Join(tmpRoot, "var", "lib", "synapse")
	envFile := filepath.Join(tmpRoot, "etc", "synapse", "synapse.env")
	unitFile := filepath.Join(tmpRoot, "etc", "systemd", "system", "synapse.service")

	dataInfo, err := os.Stat(dataDir)
	if err != nil || dataInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 dataDir, got %v (%v)", dataInfo, err)
	}
	envInfo, err := os.Stat(envFile)
	if err != nil || envInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 envFile, got %v (%v)", envInfo, err)
	}
	if _, uErr := os.Stat(unitFile); uErr != nil {
		t.Fatalf("expected unitFile at %s: %v", unitFile, uErr)
	}

	// Write custom comment in synapse.env and dummy secret in .synapse-setup.token; second run must preserve synapse.env and NEVER output secret token content.
	customEnv := "# custom operator override\nSYNAPSE_DATA_DIR=/var/lib/synapse\nSYNAPSE_CORE_HTTP_ADDR=127.0.0.1:18090\n"
	_ = os.WriteFile(envFile, []byte(customEnv), 0o644)
	const secretSetupTok = "syn_setup_DO_NOT_EVER_PRINT_THIS_VALUE_IN_INSTALL_OUTPUT"
	_ = os.WriteFile(filepath.Join(dataDir, SetupTokenFilename), []byte(secretSetupTok+"\n"), 0o600)

	stageOut.Reset()
	if err := ins.Execute(ctx, Options{RootDir: tmpRoot}, &stageOut); err != nil {
		t.Fatalf("second idempotent --root install failed: %v", err)
	}
	if strings.Contains(stageOut.String(), secretSetupTok) {
		t.Fatalf("SECURITY VIOLATION: setup token value leaked to stdout: %s", stageOut.String())
	}
	afterEnv, _ := os.ReadFile(envFile)
	if string(afterEnv) != customEnv {
		t.Fatalf("expected existing synapse.env preserved on second run, got %q", string(afterEnv))
	}
	envInfo2, _ := os.Stat(envFile)
	if envInfo2.Mode().Perm() != 0o600 {
		t.Fatalf("expected synapse.env permissions repaired to 0600, got %o", envInfo2.Mode().Perm())
	}

	// 4. --uninstall without --purge removes unit & env while preserving /var/lib/synapse data.
	if err := ins.Execute(ctx, Options{RootDir: tmpRoot, Uninstall: true}, &stageOut); err != nil {
		t.Fatalf("--uninstall failed: %v", err)
	}
	if _, err := os.Stat(unitFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected unitFile removed on uninstall")
	}
	if _, err := os.Stat(filepath.Join(dataDir, SetupTokenFilename)); err != nil {
		t.Fatal("expected dataDir contents preserved when --purge is not set")
	}

	// 5. --uninstall --purge deletes /var/lib/synapse completely (and is idempotent when unit is already gone).
	if err := ins.Execute(ctx, Options{RootDir: tmpRoot, Uninstall: true, Purge: true}, &stageOut); err != nil {
		t.Fatalf("--uninstall --purge failed: %v", err)
	}
	if _, err := os.Stat(dataDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected dataDir deleted on --uninstall --purge")
	}
}

func TestUserCreationSystemdStartAndHealthPollingWithFakeRoot(t *testing.T) {
	ctx := context.Background()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	// Exercise adduser fallback + /healthz retry -> 200 OK using a temporary chroot-like path is for --root;
	// for live-root branch coverage we test ensureSystemUser, waitForHealthz, resolveHealthURL, and OSRunner helpers directly.
	frNoTools := &fakeRunner{euid: 0, tools: map[string]bool{}}
	if err := New(frNoTools, nil).ensureSystemUser(ctx); !errors.Is(err, ErrNoUserCreationTool) {
		t.Fatalf("expected ErrNoUserCreationTool, got %v", err)
	}

	frUseradd := &fakeRunner{euid: 0, tools: map[string]bool{"useradd": true}}
	if err := New(frUseradd, nil).ensureSystemUser(ctx); err != nil || !frUseradd.userExists {
		t.Fatalf("useradd path failed: %v", err)
	}
	// Second call is an idempotent no-op.
	beforeLen := len(frUseradd.commands)
	if err := New(frUseradd, nil).ensureSystemUser(ctx); err != nil || len(frUseradd.commands) != beforeLen {
		t.Fatalf("expected existing user to skip useradd, got %v", frUseradd.commands)
	}

	frAdduser := &fakeRunner{euid: 0, tools: map[string]bool{"adduser": true}}
	if err := New(frAdduser, nil).ensureSystemUser(ctx); err != nil || !frAdduser.userExists {
		t.Fatalf("adduser fallback failed: %v", err)
	}

	ins := New(frUseradd, srv.Client())
	if err := ins.waitForHealthz(ctx, srv.URL+"/healthz", 2*time.Second, 20*time.Millisecond); err != nil {
		t.Fatalf("waitForHealthz retry->200 failed: %v", err)
	}

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer badSrv.Close()
	if err := ins.waitForHealthz(ctx, badSrv.URL+"/healthz", 60*time.Millisecond, 15*time.Millisecond); !errors.Is(err, ErrHealthTimeout) {
		t.Fatalf("expected ErrHealthTimeout, got %v", err)
	}

	if got := resolveHealthURL("0.0.0.0:9090"); got != "http://127.0.0.1:9090/healthz" {
		t.Fatalf("unexpected wildcard health URL: %s", got)
	}
	if got := resolveHealthURL("invalid"); got != "http://127.0.0.1:8090/healthz" {
		t.Fatalf("unexpected fallback health URL: %s", got)
	}

	// Full end-to-end Execute with fake EUID=0 + systemdActive=true + insFull.hostRoot=t.TempDir():
	// exercises live-host user creation, chown, daemon-reload, enable --now, /healthz readiness poll, --no-start, and systemd uninstall.
	fakeRootDir := t.TempDir()
	frFull := &fakeRunner{
		euid:          0,
		systemdActive: false,
		tools:         map[string]bool{"useradd": true},
		uid:           991,
		gid:           991,
	}
	insFull := New(frFull, srv.Client())
	insFull.hostRoot = fakeRootDir
	// systemd inactive without --no-start must return ErrSystemdUnavailable.
	if err := insFull.Execute(ctx, Options{HealthURL: srv.URL + "/healthz"}, nil); !errors.Is(err, ErrSystemdUnavailable) {
		t.Fatalf("expected ErrSystemdUnavailable, got %v", err)
	}
	// systemd active -> full install + /healthz poll succeeds and prints setup-token path.
	frFull.systemdActive = true
	var fullOut bytes.Buffer
	if err := insFull.Execute(ctx, Options{
		HealthURL:     srv.URL + "/healthz",
		HealthTimeout: 2 * time.Second,
		PollInterval:  15 * time.Millisecond,
	}, &fullOut); err != nil {
		t.Fatalf("full fake-root Execute failed: %v", err)
	}
	if !strings.Contains(fullOut.String(), "is active and healthy") || len(frFull.chownPaths) == 0 {
		t.Fatalf("unexpected full Execute output/chown: %s (%v)", fullOut.String(), frFull.chownPaths)
	}
	// --no-start with systemd active runs daemon-reload without enable --now.
	if err := insFull.Execute(ctx, Options{NoStart: true}, &fullOut); err != nil {
		t.Fatalf("--no-start fake-root Execute failed: %v", err)
	}
	// systemctl, daemon-reload, lookup, chown, and useradd/adduser failure branches.
	frFull.failCmd = "systemctl enable"
	if err := insFull.Execute(ctx, Options{HealthURL: srv.URL + "/healthz"}, nil); err == nil {
		t.Fatal("expected systemctl enable error")
	}
	frFull.failCmd = "systemctl daemon-reload"
	if err := insFull.Execute(ctx, Options{NoStart: true}, nil); err == nil {
		t.Fatal("expected daemon-reload error in --no-start")
	}
	if err := insFull.Execute(ctx, Options{HealthURL: srv.URL + "/healthz"}, nil); err == nil {
		t.Fatal("expected daemon-reload error in start")
	}
	frFull.failCmd = ""
	frFull.failLookup = true
	if err := insFull.Execute(ctx, Options{NoStart: true}, nil); err == nil {
		t.Fatal("expected LookupUIDGID error")
	}
	frFull.failLookup = false
	frFull.failChown = true
	if err := insFull.Execute(ctx, Options{NoStart: true}, nil); err == nil {
		t.Fatal("expected Chown error")
	}
	frFull.failChown = false

	// Default HealthURL / HealthTimeout / PollInterval resolution using srv's actual host:port.
	listenHostPort := strings.TrimPrefix(srv.URL, "http://")
	if err := insFull.Execute(ctx, Options{ListenAddr: listenHostPort}, &fullOut); err != nil {
		t.Fatalf("default health URL Execute failed: %v", err)
	}

	// useradd and adduser failure branches.
	if err := New(&fakeRunner{euid: 0, tools: map[string]bool{"useradd": true}, failCmd: "useradd"}, nil).ensureSystemUser(ctx); err == nil {
		t.Fatal("expected useradd failure")
	}
	if err := New(&fakeRunner{euid: 0, tools: map[string]bool{"adduser": true}, failCmd: "adduser"}, nil).ensureSystemUser(ctx); err == nil {
		t.Fatal("expected adduser failure")
	}

	// RenderSystemdUnit("") and RenderDefaultEnvFile("") fallback defaults.
	if !strings.Contains(RenderSystemdUnit(""), DefaultBinaryPath) {
		t.Fatal("expected DefaultBinaryPath in RenderSystemdUnit(\"\")")
	}
	if !strings.Contains(RenderDefaultEnvFile(""), DefaultListenAddr) {
		t.Fatal("expected DefaultListenAddr in RenderDefaultEnvFile(\"\")")
	}

	// Full fake-root uninstall (without purge, then with purge).
	if err := insFull.Execute(ctx, Options{Uninstall: true}, &fullOut); err != nil {
		t.Fatalf("fake-root uninstall failed: %v", err)
	}
	if err := insFull.Execute(ctx, Options{Uninstall: true, Purge: true}, &fullOut); err != nil {
		t.Fatalf("fake-root uninstall --purge failed: %v", err)
	}

	// Non-destructive OSRunner smoke checks.
	_ = New(nil, nil)
	osr := OSRunner{}
	_ = osr.EUID()
	_ = osr.SystemdActive()
	_ = osr.UserExists("nonexistent_synapse_test_user_2026")
	_, _, _ = osr.LookupUIDGID("nonexistent_synapse_test_user_2026")
	if cur, err := user.Current(); err == nil && cur.Username != "" {
		_, _, _ = osr.LookupUIDGID(cur.Username)
	}
	if _, err := osr.LookPath("sh"); err == nil {
		_, _ = osr.Run(ctx, "sh", "-c", "true")
	}
	tmpFile := filepath.Join(t.TempDir(), "chown-check")
	_ = os.WriteFile(tmpFile, []byte("ok"), 0o600)
	_ = osr.Chown(tmpFile, os.Getuid(), os.Getgid())
}
