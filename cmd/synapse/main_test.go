package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestCLIModesLiveLoopbackServerAndAuditVerify(t *testing.T) {
	t.Setenv(vault.MasterKeyEnvVar, "")
	t.Setenv(ListenAddrEnvVar, "")

	// 1. --version flag via run, runMain, and main()
	var verOut, verErr bytes.Buffer
	if code := runMain([]string{"--version"}, &verOut, &verErr); code != 0 {
		t.Fatalf("runMain --version returned %d", code)
	}
	if !strings.Contains(verOut.String(), "synapse v2.5.1") {
		t.Fatalf("unexpected --version output: %s", verOut.String())
	}
	origArgs, origExit := os.Args, exitFn
	exitCode := -1
	os.Args = []string{"synapse", "--version"}
	exitFn = func(c int) { exitCode = c }
	main()
	os.Args, exitFn = origArgs, origExit
	if exitCode != 0 {
		t.Fatalf("expected main() --version exit 0, got %d", exitCode)
	}

	// 2. Invalid flag fails cleanly with code 1
	var flagErr bytes.Buffer
	if code := runMain([]string{"--unknown-flag"}, &verOut, &flagErr); code != 1 {
		t.Fatalf("expected exit code 1 for unknown CLI flag, got %d", code)
	}

	// 3. Stage a v2.5.1 legacy fixture inside dataDir to confirm startup read-only import + live HTTP server
	dataDir := t.TempDir()
	masterFixture, err := os.ReadFile(filepath.Join("..", "..", "internal", "vault", "testdata", "v251", "master_key.fixture.txt"))
	if err != nil {
		t.Fatal(err)
	}
	encFixture, err := os.ReadFile(filepath.Join("..", "..", "internal", "vault", "testdata", "v251", "secrets_legacy_sha256.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(dataDir, "projects", "boot-proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, ".synapse-master.key"), masterFixture, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Secrets.enc"), encFixture, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var srvOut, srvErr safeBuffer
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- run(ctx, []string{"--listen", "127.0.0.1:0", "--data-dir", dataDir}, &srvOut, &srvErr)
	}()

	addrRx := regexp.MustCompile(`listening on http://(127\.0\.0\.1:\d+)`)
	var baseURL string
	for i := 0; i < 100; i++ {
		if m := addrRx.FindStringSubmatch(srvErr.String()); len(m) == 2 {
			baseURL = "http://" + m[1]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if baseURL == "" {
		cancel()
		t.Fatalf("server did not start listening in time; stderr=%s", srvErr.String())
	}

	// Public /healthz
	resp, err := http.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", resp.StatusCode)
	}

	// Complete initial setup via the 0600 setup token file
	setupTokBytes, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatalf("read setup token: %v", err)
	}
	setupPayload, _ := json.Marshal(map[string]string{
		"setup_token": strings.TrimSpace(string(setupTokBytes)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})
	setupResp, err := http.Post(baseURL+"/api/v2/auth/setup", "application/json", bytes.NewReader(setupPayload))
	if err != nil {
		t.Fatalf("POST /api/v2/auth/setup: %v", err)
	}
	_ = setupResp.Body.Close()
	if setupResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on live setup, got %d", setupResp.StatusCode)
	}

	// Graceful shutdown
	cancel()
	if err := <-doneCh; err != nil {
		t.Fatalf("graceful shutdown returned error: %v", err)
	}

	// 4. --verify-audit succeeds on valid SQLite audit chain
	var audOut, audErr bytes.Buffer
	if err := run(context.Background(), []string{"--verify-audit", "--data-dir", dataDir}, &audOut, &audErr); err != nil {
		t.Fatalf("--verify-audit failed on valid chain: %v (%s)", err, audOut.String())
	}
	if !strings.Contains(audOut.String(), `"valid":true`) {
		t.Fatalf("expected valid:true in --verify-audit output: %s", audOut.String())
	}

	// 5. Tamper with one SQLite audit row -> --verify-audit MUST return non-zero error
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.WriterDB().Exec(`UPDATE audit_logs SET summary = 'tampered' WHERE seq = 1`)
	_ = st.Close()

	audOut.Reset()
	if err := run(context.Background(), []string{"--verify-audit", "--data-dir", dataDir}, &audOut, &audErr); err == nil {
		t.Fatal("expected --verify-audit to fail after row tamper")
	}

	// 6. Error branches: invalid listen address, blocked data-dir, SYNAPSE_DATA_DIR env path, bad master key, corrupt DB
	if err := run(context.Background(), []string{"--listen", "127.0.0.1:99999", "--data-dir", t.TempDir()}, &audOut, &audErr); err == nil {
		t.Fatal("expected error for invalid listen port")
	}
	blocker := filepath.Join(t.TempDir(), "blocker")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	if err := run(context.Background(), []string{"--data-dir", filepath.Join(blocker, "sub")}, &audOut, &audErr); err == nil {
		t.Fatal("expected error when --data-dir parent is a regular file")
	}

	// ResolveDataDir via SYNAPSE_DATA_DIR + SYNAPSE_CORE_HTTP_ADDR env vars
	envDir := t.TempDir()
	t.Setenv(store.DataDirEnvVar, envDir)
	t.Setenv(ListenAddrEnvVar, "127.0.0.1:0")
	shortCtx, shortCancel := context.WithCancel(context.Background())
	var envOut, envErr safeBuffer
	envDone := make(chan error, 1)
	go func() {
		envDone <- run(shortCtx, nil, &envOut, &envErr)
	}()
	for i := 0; i < 200; i++ {
		if strings.Contains(envErr.String(), "listening on http://") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	shortCancel()
	if err := <-envDone; err != nil {
		t.Fatalf("expected clean exit with env SYNAPSE_DATA_DIR + SYNAPSE_CORE_HTTP_ADDR, got %v", err)
	}

	// Blocked SYNAPSE_DATA_DIR env var without --data-dir
	t.Setenv(store.DataDirEnvVar, filepath.Join(blocker, "env-sub"))
	if err := run(context.Background(), nil, &audOut, &audErr); err == nil {
		t.Fatal("expected error when SYNAPSE_DATA_DIR env points under regular file")
	}

	// Invalid SYNAPSE_MASTER_KEY fails vault initialization cleanly
	t.Setenv(store.DataDirEnvVar, t.TempDir())
	t.Setenv(vault.MasterKeyEnvVar, "short")
	if err := run(context.Background(), nil, &audOut, &audErr); err == nil {
		t.Fatal("expected error when SYNAPSE_MASTER_KEY is invalid")
	}
	t.Setenv(vault.MasterKeyEnvVar, "")

	// Corrupted synapse.db fails store initialization cleanly
	corruptDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(corruptDir, store.DefaultDBFilename), []byte("not-sqlite-bytes-corrupt"), 0o600)
	if err := run(context.Background(), []string{"--data-dir", corruptDir}, &audOut, &audErr); err == nil {
		t.Fatal("expected error opening corrupted synapse.db")
	}
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
