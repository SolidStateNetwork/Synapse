package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
)

const (
	// StacksFakeRuntimeURLEnvVar enables a loopback-only HTTP fake runtime adapter for tests and smoke drills.
	StacksFakeRuntimeURLEnvVar = "SYNAPSE_STACKS_FAKE_RUNTIME_URL"
	// StacksEnableLocalDockerEnvVar opts in to fixed-argv local `docker compose` execution when set to "1".
	StacksEnableLocalDockerEnvVar = "SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER"

	fakeRuntimeTimeout       = 5 * time.Second
	maxFakeRuntimeRespBytes  = 1 << 20 // 1 MiB
	maxDockerComposeOutBytes = 2 << 20 // 2 MiB
)

var (
	errStacksRuntimeOp   = errors.New("stacks runtime operation failed")
	stacksRuntimeSlugRx  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	defaultComposeEnvArr = []string{"PATH", "HOME", "DOCKER_HOST"}
)

// newStacksRuntime returns a closed-by-default RuntimeRunner unless an explicit
// loopback-only fake runtime URL or local Docker opt-in env var is configured (ADR-010, N7).
func newStacksRuntime(dataDir string) stackssvc.RuntimeRunner {
	if rawFake := os.Getenv(StacksFakeRuntimeURLEnvVar); rawFake != "" {
		baseURL, err := parseLoopbackFakeRuntimeURL(rawFake)
		if err != nil {
			// Fail closed: never fall through to local Docker on a malformed fake runtime URL.
			return closedStacksRuntime{}
		}
		return &httpFakeStacksRuntime{
			baseURL: baseURL,
			client: &http.Client{
				Timeout:       fakeRuntimeTimeout,
				CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") },
			},
		}
	}
	if os.Getenv(StacksEnableLocalDockerEnvVar) == "1" {
		return &localDockerStacksRuntime{dataDir: filepath.Clean(dataDir), dockerBin: "docker"}
	}
	return closedStacksRuntime{}
}

type closedStacksRuntime struct{}

func (closedStacksRuntime) DockerAvailable(context.Context, string) bool { return false }
func (closedStacksRuntime) InspectContainers(context.Context, string, string) ([]stackssvc.ContainerStatus, error) {
	return nil, nil
}
func (closedStacksRuntime) ApplyStack(context.Context, stackssvc.StackApplyRequest) error {
	return stackssvc.ErrDockerUnavailable
}
func (closedStacksRuntime) RemoveStack(context.Context, string, string) error {
	return stackssvc.ErrDockerUnavailable
}

func parseLoopbackFakeRuntimeURL(raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", errors.New("invalid fake runtime url")
	}
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if trimmed == "" || err != nil || !strings.EqualFold(u.Scheme, "http") {
		return "", errors.New("fake runtime url must use http scheme")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("fake runtime url must not contain userinfo, path, query, or fragment")
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", errors.New("fake runtime url must include explicit port")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != portStr {
		return "", errors.New("invalid fake runtime port")
	}
	if host != "127.0.0.1" && host != "::1" && !strings.EqualFold(host, "localhost") {
		return "", errors.New("fake runtime url must target loopback")
	}
	return "http://" + net.JoinHostPort(strings.ToLower(host), portStr), nil
}

type httpFakeStacksRuntime struct {
	baseURL string
	client  *http.Client
}

func (r *httpFakeStacksRuntime) doJSON(ctx context.Context, method, path string, reqBody any) ([]byte, int, error) {
	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return nil, 0, errStacksRuntimeOp
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.baseURL+path, body)
	if err != nil {
		return nil, 0, errStacksRuntimeOp
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, errStacksRuntimeOp
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFakeRuntimeRespBytes+1))
	if err != nil || len(data) > maxFakeRuntimeRespBytes {
		return nil, resp.StatusCode, errStacksRuntimeOp
	}
	return data, resp.StatusCode, nil
}

func (r *httpFakeStacksRuntime) DockerAvailable(ctx context.Context, _ string) bool {
	data, code, err := r.doJSON(ctx, http.MethodGet, "/docker-available", nil)
	if err != nil || code != http.StatusOK {
		return false
	}
	var p struct {
		Available       bool `json:"available"`
		DockerAvailable bool `json:"docker_available"`
	}
	return json.Unmarshal(data, &p) == nil && (p.Available || p.DockerAvailable)
}

func (r *httpFakeStacksRuntime) InspectContainers(ctx context.Context, nodeID, stackID string) ([]stackssvc.ContainerStatus, error) {
	q := url.Values{"node_id": {nodeID}, "stack_id": {stackID}}
	data, code, err := r.doJSON(ctx, http.MethodGet, "/containers?"+q.Encode(), nil)
	if err != nil || code != http.StatusOK {
		return nil, errStacksRuntimeOp
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return []stackssvc.ContainerStatus{}, nil
	}
	var list []stackssvc.ContainerStatus
	var w struct {
		Containers []stackssvc.ContainerStatus `json:"containers"`
	}
	if trimmed[0] == '[' {
		if json.Unmarshal(trimmed, &list) != nil {
			return nil, errStacksRuntimeOp
		}
	} else if json.Unmarshal(trimmed, &w) != nil {
		return nil, errStacksRuntimeOp
	} else {
		list = w.Containers
	}
	if list == nil {
		return []stackssvc.ContainerStatus{}, nil
	}
	return list, nil
}

func (r *httpFakeStacksRuntime) ApplyStack(ctx context.Context, req stackssvc.StackApplyRequest) error {
	// Never read EnvFilePath or transmit rendered_env contents over HTTP (INFO-01).
	p := map[string]string{
		"stack_id": req.StackID, "project_id": req.ProjectID, "node_id": req.NodeID,
		"filename": req.Filename, "compose_text": req.ComposeText, "env_file_path": req.EnvFilePath, "action": req.Action,
	}
	if _, code, err := r.doJSON(ctx, http.MethodPost, "/apply", p); err != nil || code < 200 || code >= 300 {
		return errStacksRuntimeOp
	}
	return nil
}

func (r *httpFakeStacksRuntime) RemoveStack(ctx context.Context, nodeID, stackID string) error {
	p := map[string]string{"node_id": nodeID, "stack_id": stackID}
	if _, code, err := r.doJSON(ctx, http.MethodPost, "/remove", p); err != nil || code < 200 || code >= 300 {
		return errStacksRuntimeOp
	}
	return nil
}

type localDockerStacksRuntime struct {
	dataDir   string
	dockerBin string
}

type cappedWriter struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.limit {
		w.exceeded = true
		return 0, errors.New("stdout cap exceeded")
	}
	return w.buf.Write(p)
}

func validStacksRuntimeSlug(id string) bool {
	return utf8.ValidString(id) && !strings.ContainsFunc(id, unicode.IsControl) &&
		stacksRuntimeSlugRx.MatchString(id) && !strings.Contains(id, "..")
}

func (r *localDockerStacksRuntime) runDockerCompose(ctx context.Context, args ...string) ([]byte, error) {
	bin := r.dockerBin
	if bin == "" {
		bin = "docker"
	}
	env := make([]string, 0, len(defaultComposeEnvArr))
	for _, k := range defaultComposeEnvArr {
		if v := os.Getenv(k); v != "" && utf8.ValidString(v) && !strings.ContainsFunc(v, unicode.IsControl) {
			env = append(env, k+"="+v)
		}
	}
	cmd := exec.CommandContext(ctx, bin, append([]string{"compose"}, args...)...)
	cmd.Env, cmd.ExtraFiles, cmd.Stderr = env, nil, io.Discard
	out := &cappedWriter{limit: maxDockerComposeOutBytes}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil || out.exceeded {
		return nil, errStacksRuntimeOp
	}
	return out.buf.Bytes(), nil
}

func (r *localDockerStacksRuntime) DockerAvailable(ctx context.Context, _ string) bool {
	_, err := r.runDockerCompose(ctx, "version")
	return err == nil
}

func (r *localDockerStacksRuntime) jailedStackDir(stackID string) (string, error) {
	if !validStacksRuntimeSlug(stackID) {
		return "", stackssvc.ErrInvalidInput
	}
	stacksRoot := filepath.Join(r.dataDir, "stacks")
	stackDir := filepath.Join(stacksRoot, stackID)
	for _, dir := range []string{r.dataDir, stacksRoot, stackDir} {
		info, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", stackssvc.ErrPathViolation
		}
	}
	if rel, err := filepath.Rel(stacksRoot, stackDir); err != nil || rel != stackID {
		return "", stackssvc.ErrPathViolation
	}
	return stackDir, nil
}

func stageComposeFileAtomic(stackDir, composeText string) (string, error) {
	composePath := filepath.Join(stackDir, "compose.yaml")
	if info, err := os.Lstat(composePath); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return "", stackssvc.ErrPathViolation
	}
	tmp, err := os.CreateTemp(stackDir, ".compose-tmp-*")
	if err != nil {
		return "", errStacksRuntimeOp
	}
	tmpPath, cleanup := tmp.Name(), true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if tmp.Chmod(0o600) != nil {
		_ = tmp.Close()
		return "", errStacksRuntimeOp
	}
	if _, err := tmp.Write([]byte(composeText)); err != nil || tmp.Sync() != nil {
		_ = tmp.Close()
		return "", errStacksRuntimeOp
	}
	if tmp.Close() != nil || os.Rename(tmpPath, composePath) != nil {
		return "", errStacksRuntimeOp
	}
	cleanup = false
	_ = os.Chmod(composePath, 0o600)
	return composePath, nil
}

func (r *localDockerStacksRuntime) ApplyStack(ctx context.Context, req stackssvc.StackApplyRequest) error {
	stackDir, err := r.jailedStackDir(req.StackID)
	if err != nil {
		return err
	}
	expectedEnv := filepath.Join(stackDir, ".env")
	if filepath.Clean(req.EnvFilePath) != expectedEnv {
		return stackssvc.ErrPathViolation
	}
	if info, err := os.Lstat(expectedEnv); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return stackssvc.ErrPathViolation
	}
	composePath, err := stageComposeFileAtomic(stackDir, req.ComposeText)
	if err != nil {
		return err
	}
	_, err = r.runDockerCompose(ctx, "--project-name", req.StackID, "-f", composePath, "--env-file", expectedEnv, "up", "-d", "--remove-orphans")
	return err
}

func (r *localDockerStacksRuntime) RemoveStack(ctx context.Context, _, stackID string) error {
	stackDir, err := r.jailedStackDir(stackID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errStacksRuntimeOp
		}
		return err
	}
	composePath := filepath.Join(stackDir, "compose.yaml")
	info, lerr := os.Lstat(composePath)
	if lerr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return stackssvc.ErrPathViolation
	}
	args := []string{"--project-name", stackID}
	if lerr == nil {
		args = append(args, "-f", composePath)
	}
	// Never pass -v or --volumes so named volumes and database data stay intact (docker-compose-patterns).
	if _, err := r.runDockerCompose(ctx, append(args, "down", "--remove-orphans")...); err != nil {
		return err
	}
	if lerr == nil {
		if recheck, rerr := os.Lstat(composePath); rerr == nil && recheck.Mode()&os.ModeSymlink == 0 && recheck.Mode().IsRegular() {
			_ = os.Remove(composePath)
		}
	}
	return nil
}

func (r *localDockerStacksRuntime) InspectContainers(ctx context.Context, _, stackID string) ([]stackssvc.ContainerStatus, error) {
	if !validStacksRuntimeSlug(stackID) {
		return nil, stackssvc.ErrInvalidInput
	}
	raw, err := r.runDockerCompose(ctx, "--project-name", stackID, "ps", "--format", "json")
	if err != nil {
		return nil, err
	}
	return parseDockerComposePS(raw)
}

func parseDockerComposePS(raw []byte) ([]stackssvc.ContainerStatus, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	type psItem struct {
		Service  string `json:"Service"`
		ID       string `json:"ID"`
		Image    string `json:"Image"`
		State    string `json:"State"`
		Health   string `json:"Health"`
		ExitCode int    `json:"ExitCode"`
	}
	var items []psItem
	if trimmed[0] == '[' {
		if json.Unmarshal(trimmed, &items) != nil {
			return nil, errStacksRuntimeOp
		}
	} else {
		for _, line := range bytes.Split(trimmed, []byte{'\n'}) {
			if line = bytes.TrimSpace(line); len(line) == 0 {
				continue
			}
			var it psItem
			if json.Unmarshal(line, &it) != nil {
				return nil, errStacksRuntimeOp
			}
			items = append(items, it)
		}
	}
	out := make([]stackssvc.ContainerStatus, 0, len(items))
	for _, it := range items {
		out = append(out, stackssvc.ContainerStatus{
			Service: it.Service, ContainerID: it.ID, Image: it.Image, State: it.State, Health: it.Health, ExitCode: it.ExitCode,
		})
	}
	return out, nil
}
