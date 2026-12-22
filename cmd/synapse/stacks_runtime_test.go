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

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestClosedByDefaultRuntimeAndLoopbackValidation(t *testing.T) {
	t.Setenv(StacksFakeRuntimeURLEnvVar, "")
	t.Setenv(StacksEnableLocalDockerEnvVar, "")

	rt := newStacksRuntime(t.TempDir())
	ctx := context.Background()
	if rt.DockerAvailable(ctx, "local-node") {
		t.Fatal("default runtime must report docker unavailable")
	}
	if list, err := rt.InspectContainers(ctx, "local-node", "app"); err != nil || list != nil {
		t.Fatalf("default InspectContainers = %v %v, want nil, nil", list, err)
	}
	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{StackID: "app"}); !errors.Is(err, stackssvc.ErrDockerUnavailable) {
		t.Fatalf("default ApplyStack = %v, want ErrDockerUnavailable", err)
	}
	if err := rt.RemoveStack(ctx, "local-node", "app"); !errors.Is(err, stackssvc.ErrDockerUnavailable) {
		t.Fatalf("default RemoveStack = %v, want ErrDockerUnavailable", err)
	}

	// Reject non-loopback, https, missing/bad port, userinfo, query, fragment, subpath, control chars.
	badURLs := []string{
		"", "   ", "http://10.0.0.5:8080", "http://example.invalid:8080",
		"https://127.0.0.1:8080", "http://127.0.0.1", "http://127.0.0.1:0",
		"http://127.0.0.1:70000", "http://127.0.0.1:+8080",
		"http://user:pass@127.0.0.1:8080", "http://127.0.0.1:8080?x=1",
		"http://127.0.0.1:8080?", "http://127.0.0.1:8080#frag",
		"http://127.0.0.1:8080/sub", "http://127.0.0.1:8080\n",
	}
	for _, bad := range badURLs {
		if _, err := parseLoopbackFakeRuntimeURL(bad); err == nil {
			t.Fatalf("expected parseLoopbackFakeRuntimeURL(%q) to fail", bad)
		}
	}
	// Malformed fake URL must fail closed (never fall through to local Docker even if enabled).
	t.Setenv(StacksFakeRuntimeURLEnvVar, "http://10.0.0.5:8080")
	t.Setenv(StacksEnableLocalDockerEnvVar, "1")
	if rt := newStacksRuntime(t.TempDir()); rt.DockerAvailable(ctx, "local-node") {
		t.Fatal("malformed fake runtime URL must fail closed to closedStacksRuntime")
	}

	for _, tc := range []struct{ in, want string }{
		{"http://127.0.0.1:8081", "http://127.0.0.1:8081"},
		{"http://127.0.0.1:8081/", "http://127.0.0.1:8081"},
		{"http://[::1]:9090", "http://[::1]:9090"},
		{"http://LOCALHOST:9091", "http://localhost:9091"},
	} {
		got, err := parseLoopbackFakeRuntimeURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("parseLoopbackFakeRuntimeURL(%q) = %q, %v (want %q)", tc.in, got, err, tc.want)
		}
	}
}

func TestHTTPFakeStacksRuntimeNeverSendsRenderedEnvAndCapsResponses(t *testing.T) {
	ctx := context.Background()
	const envSecret = "NEVER-SEND-RENDERED-ENV-OVER-HTTP-999"
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("DB_PASSWORD=\""+envSecret+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mode string
	var lastApplyBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/docker-available":
			switch mode {
			case "redirect":
				http.Redirect(w, r, "/other", http.StatusFound)
			case "huge":
				_, _ = w.Write([]byte(strings.Repeat("a", maxFakeRuntimeRespBytes+16)))
			case "bad":
				w.WriteHeader(http.StatusInternalServerError)
			case "badjson":
				_, _ = w.Write([]byte("{not-json"))
			default:
				_, _ = w.Write([]byte(`{"available":true}`))
			}
		case "/containers":
			switch mode {
			case "array":
				_, _ = w.Write([]byte(`[{"service":"web","state":"running","health":"healthy"}]`))
			case "wrapped":
				_, _ = w.Write([]byte(`{"containers":[{"service":"api","state":"running","health":"unhealthy"}]}`))
			case "empty":
				w.WriteHeader(http.StatusOK)
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		case "/apply":
			b, _ := io.ReadAll(r.Body)
			lastApplyBody = string(b)
			if mode == "bad" {
				http.Error(w, "raw stderr secret", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/remove":
			if mode == "bad" {
				http.Error(w, "raw stderr secret", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	t.Setenv(StacksFakeRuntimeURLEnvVar, srv.URL)
	rt := newStacksRuntime(t.TempDir())

	if !rt.DockerAvailable(ctx, "node-1") {
		t.Fatal("expected DockerAvailable true")
	}
	for _, m := range []string{"redirect", "huge", "bad", "badjson"} {
		mode = m
		if rt.DockerAvailable(ctx, "node-1") {
			t.Fatalf("expected DockerAvailable false for mode=%s", m)
		}
	}

	mode = "array"
	if list, err := rt.InspectContainers(ctx, "node-1", "app"); err != nil || len(list) != 1 || list[0].Service != "web" {
		t.Fatalf("InspectContainers array = %+v err=%v", list, err)
	}
	mode = "wrapped"
	if list, err := rt.InspectContainers(ctx, "node-1", "app"); err != nil || len(list) != 1 || list[0].Service != "api" {
		t.Fatalf("InspectContainers wrapped = %+v err=%v", list, err)
	}
	mode = "empty"
	if list, err := rt.InspectContainers(ctx, "node-1", "app"); err != nil || len(list) != 0 {
		t.Fatalf("InspectContainers empty = %+v err=%v", list, err)
	}
	mode = "bad"
	if _, err := rt.InspectContainers(ctx, "node-1", "app"); err == nil {
		t.Fatal("expected error for non-200 /containers")
	}

	mode = ""
	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{
		StackID: "app", ProjectID: "proj-1", NodeID: "node-1", Filename: "compose.yaml",
		ComposeText: "services:\n  web:\n    image: nginx:1.27.3\n", EnvFilePath: envFile, Action: "create",
	}); err != nil {
		t.Fatalf("ApplyStack failed: %v", err)
	}
	if strings.Contains(lastApplyBody, envSecret) || !strings.Contains(lastApplyBody, `"env_file_path"`) {
		t.Fatalf("ApplyStack leaked rendered env or omitted env_file_path: %s", lastApplyBody)
	}
	if err := rt.RemoveStack(ctx, "node-1", "app"); err != nil {
		t.Fatalf("RemoveStack failed: %v", err)
	}

	mode = "bad"
	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{StackID: "app"}); err == nil || strings.Contains(err.Error(), "raw stderr") {
		t.Fatalf("expected sanitized apply error, got %v", err)
	}
	if err := rt.RemoveStack(ctx, "node-1", "app"); err == nil || strings.Contains(err.Error(), "raw stderr") {
		t.Fatalf("expected sanitized remove error, got %v", err)
	}
}

func TestLocalDockerStacksRuntimeArgvEnvAndJail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake docker script test")
	}
	ctx := context.Background()
	dataDir := t.TempDir()
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	envLog := filepath.Join(t.TempDir(), "env.log")
	fakeDocker := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
echo "$@" >> "` + argvLog + `"
env > "` + envLog + `"
if [ "$2" = "version" ]; then
  echo "Docker Compose version v2.29.0"
  exit 0
fi
if [ "$2" = "--project-name" ] && [ "$4" = "ps" ]; then
  if [ "$FAKE_PS_MODE" = "array" ]; then
    echo '[{"Service":"web","ID":"cid1","Image":"nginx:1.27.3","State":"running","Health":"healthy","ExitCode":0}]'
  elif [ "$FAKE_PS_MODE" = "empty" ]; then
    exit 0
  elif [ "$FAKE_PS_MODE" = "fail" ]; then
    echo "SECRET-STDERR-DO-NOT-ECHO" >&2
    exit 1
  else
    echo '{"Service":"web","ID":"cid2","Image":"nginx:1.27.3","State":"running","Health":"unhealthy","ExitCode":0}'
    echo '{"Service":"db","ID":"cid3","Image":"postgres:16.4","State":"running","Health":"healthy","ExitCode":0}'
  fi
  exit 0
fi
exit 0
`
	if err := os.WriteFile(fakeDocker, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEAKED_PARENT_SECRET", "must-not-reach-docker")
	t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")

	rt := &localDockerStacksRuntime{dataDir: dataDir, dockerBin: fakeDocker}
	if !rt.DockerAvailable(ctx, "local-node") {
		t.Fatal("expected DockerAvailable true with fake docker")
	}

	stackDir := filepath.Join(dataDir, "stacks", "demo")
	if err := os.MkdirAll(stackDir, 0o700); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(stackDir, ".env")
	if err := os.WriteFile(envPath, []byte("APP_ENV=\"prod\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{
		StackID: "demo", ComposeText: "services:\n  web:\n    image: nginx:1.27.3\n", EnvFilePath: envPath,
	}); err != nil {
		t.Fatalf("ApplyStack failed: %v", err)
	}
	composePath := filepath.Join(stackDir, "compose.yaml")
	if info, err := os.Lstat(composePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 compose.yaml, info=%v err=%v", info, err)
	}

	// Verify minimal env excludes LEAKED_PARENT_SECRET.
	envRaw, _ := os.ReadFile(envLog)
	if strings.Contains(string(envRaw), "must-not-reach-docker") || strings.Contains(string(envRaw), "LEAKED_PARENT_SECRET") {
		t.Fatalf("parent secret env leaked into docker subprocess: %s", string(envRaw))
	}

	// Verify newStacksRuntime returns localDockerStacksRuntime when opted in.
	t.Setenv(StacksFakeRuntimeURLEnvVar, "")
	t.Setenv(StacksEnableLocalDockerEnvVar, "1")
	if _, ok := newStacksRuntime(dataDir).(*localDockerStacksRuntime); !ok {
		t.Fatal("expected *localDockerStacksRuntime when SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER=1")
	}

	// Non-zero docker exit must never echo raw stderr (dedicated script because minimal env strips FAKE_PS_MODE).
	failDocker := filepath.Join(t.TempDir(), "docker-fail")
	if err := os.WriteFile(failDocker, []byte("#!/bin/sh\necho \"SECRET-STDERR-DO-NOT-ECHO\" >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	failRT := &localDockerStacksRuntime{dataDir: dataDir, dockerBin: failDocker}
	if _, err := failRT.InspectContainers(ctx, "local-node", "demo"); err == nil || strings.Contains(err.Error(), "SECRET-STDERR") {
		t.Fatalf("expected sanitized error on docker failure, got %v", err)
	}

	// InspectContainers NDJSON, array, and empty.
	if list, err := rt.InspectContainers(ctx, "local-node", "demo"); err != nil || len(list) != 2 || list[0].Health != "unhealthy" {
		t.Fatalf("NDJSON InspectContainers = %+v err=%v", list, err)
	}
	if _, err := parseDockerComposePS([]byte(`[{"Service":"web","ID":"c1","State":"running"}]`)); err != nil {
		t.Fatalf("array parse failed: %v", err)
	}
	if list, err := parseDockerComposePS(nil); err != nil || list != nil {
		t.Fatalf("empty parse = %v %v", list, err)
	}
	if _, err := parseDockerComposePS([]byte("{bad")); err == nil {
		t.Fatal("expected parse error for invalid NDJSON")
	}

	// RemoveStack must NEVER pass -v or --volumes and must unlink compose.yaml.
	if err := rt.RemoveStack(ctx, "local-node", "demo"); err != nil {
		t.Fatalf("RemoveStack failed: %v", err)
	}
	if _, err := os.Lstat(composePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected compose.yaml unlinked after RemoveStack, err=%v", err)
	}
	argvRaw, _ := os.ReadFile(argvLog)
	for _, line := range strings.Split(string(argvRaw), "\n") {
		for _, tok := range strings.Fields(line) {
			if tok == "-v" || tok == "--volumes" {
				t.Fatalf("destructive volume flag %q found in docker argv: %s", tok, line)
			}
		}
	}

	// Bad slug, wrong/non-0600 env path, symlink stackDir, missing stackDir, and symlink compose.yaml rejected.
	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{StackID: "-bad", EnvFilePath: envPath}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad slug = %v, want ErrInvalidInput", err)
	}
	if _, err := rt.InspectContainers(ctx, "local-node", "-bad"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("InspectContainers bad slug = %v, want ErrInvalidInput", err)
	}
	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{StackID: "demo", EnvFilePath: filepath.Join(t.TempDir(), ".env")}); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("outside env path = %v, want ErrPathViolation", err)
	}
	if err := os.Chmod(envPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{StackID: "demo", EnvFilePath: envPath}); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("world-readable env path = %v, want ErrPathViolation", err)
	}
	_ = os.Chmod(envPath, 0o600)
	if err := rt.RemoveStack(ctx, "local-node", "absent-stack"); !errors.Is(err, errStacksRuntimeOp) {
		t.Fatalf("missing stackDir RemoveStack = %v, want errStacksRuntimeOp", err)
	}
	if err := os.Symlink("/etc/hosts", composePath); err != nil {
		t.Fatal(err)
	}
	if err := rt.ApplyStack(ctx, stackssvc.StackApplyRequest{StackID: "demo", EnvFilePath: envPath, ComposeText: "x"}); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink compose.yaml ApplyStack = %v, want ErrPathViolation", err)
	}
	if err := rt.RemoveStack(ctx, "local-node", "demo"); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink compose.yaml RemoveStack = %v, want ErrPathViolation", err)
	}
	symDir := filepath.Join(dataDir, "stacks", "sym-dir")
	if err := os.Symlink(t.TempDir(), symDir); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.jailedStackDir("sym-dir"); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink stackDir = %v, want ErrPathViolation", err)
	}
	if _, err := stageComposeFileAtomic(filepath.Join(dataDir, "no-such-dir"), "x"); !errors.Is(err, errStacksRuntimeOp) {
		t.Fatalf("missing compose target dir = %v, want errStacksRuntimeOp", err)
	}
	cw := &cappedWriter{limit: 4}
	if _, err := cw.Write([]byte("12345")); err == nil || !cw.exceeded {
		t.Fatalf("expected cappedWriter overflow, exceeded=%v err=%v", cw.exceeded, err)
	}
	if _, err := parseDockerComposePS([]byte(`[{"bad"`)); err == nil {
		t.Fatal("expected parse error for invalid array JSON")
	}
	if _, _, err := (&httpFakeStacksRuntime{baseURL: "http://127.0.0.1:1", client: http.DefaultClient}).doJSON(ctx, "BAD\nMETHOD", "/", nil); err == nil {
		t.Fatal("expected doJSON error for invalid method")
	}
}

func TestOpsguardCheckpointCoordinator(t *testing.T) {
	ctx := context.Background()
	var nilCoord *opsguardCheckpointCoordinator
	if _, err := nilCoord.CreatePreFlightCheckpoint(ctx, "proj-1", "node-1", "t", "s", nil); !errors.Is(err, stackssvc.ErrCheckpointFailed) {
		t.Fatalf("nil coordinator = %v, want ErrCheckpointFailed", err)
	}

	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, _ := audit.New(st)
	ob, _ := events.New(st, events.Config{})
	v, _ := vault.NewFromDataDir(dataDir, st)
	og, err := opsguard.New(opsguard.Config{Store: st, Audit: aud, Outbox: ob, Secrets: v, DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	coord := &opsguardCheckpointCoordinator{og: og}
	if _, err := coord.CreatePreFlightCheckpoint(ctx, "BAD/PROJECT", "node-1", "Stack Deploy", "summary", nil); err == nil {
		t.Fatal("expected error for invalid projectID")
	}
	cpID, err := coord.CreatePreFlightCheckpoint(ctx, "proj-1", "node-1", "Stack Deploy", "summary", []string{"compose.yaml"})
	if err != nil || !strings.HasPrefix(cpID, "chk-") {
		t.Fatalf("CreatePreFlightCheckpoint = %q err=%v", cpID, err)
	}
	got, err := og.GetCheckpoint(ctx, cpID)
	if err != nil || got.Kind != opsguard.KindManual {
		t.Fatalf("checkpoint = %+v err=%v, want Kind=manual", got, err)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "rollback_cmd") {
		t.Fatalf("checkpoint JSON unexpectedly included rollback_cmd: %s", string(raw))
	}
}
