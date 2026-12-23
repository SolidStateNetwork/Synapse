package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
)

const (
	// DeployFakeRuntimeURLEnvVar enables a loopback-only HTTP fake TargetApplier for tests and smoke drills.
	DeployFakeRuntimeURLEnvVar = "SYNAPSE_DEPLOY_FAKE_RUNTIME_URL"
	// DeployLocalManifestDirEnvVar opts in to atomic 0600 local release-pointer manifests ("1" -> <DataDir>/deploy-targets, or explicit absolute path).
	DeployLocalManifestDirEnvVar = "SYNAPSE_DEPLOY_LOCAL_MANIFEST_DIR"

	deployFakeTimeout   = 5 * time.Second
	deployMaxRespBytes  = 1 << 20 // 1 MiB
	deployMaxFieldRunes = 512
)

var (
	errDeployRuntimeOp   = errors.New("deploy target operation failed")
	errDeployPathBlocked = errors.New("deploy manifest directory path rejected")
	deployRuntimeSlugRx  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	deploySHA256Rx       = regexp.MustCompile(`^[0-9a-f]{64}$`)

	deployRejectedExactDirs = map[string]bool{
		"/": true, "/tmp": true, "/var": true, "/var/tmp": true,
		"/var/lib": true, "/opt": true, "/home": true,
	}
	deployRejectedPrefixes = []string{
		"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32",
		"/proc", "/root", "/run", "/sbin", "/srv", "/sys", "/usr",
		"/var/run", "/var/lock", "/var/log", "/var/mail", "/var/spool", "/var/backups",
	}
)

// newDeployTargetApplier returns a closed-by-default TargetApplier unless an explicit
// loopback-only fake runtime URL or local manifest directory opt-in is configured.
// Zero os/exec or shell invocations exist anywhere in this adapter.
func newDeployTargetApplier(dataDir string) deploysvc.TargetApplier {
	noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") }
	if rawFake := os.Getenv(DeployFakeRuntimeURLEnvVar); rawFake != "" {
		baseURL, err := parseLoopbackFakeRuntimeURL(rawFake)
		if err != nil {
			// Fail closed: never fall through to local manifests on a malformed fake runtime URL.
			return closedDeployApplier{}
		}
		return &httpFakeDeployApplier{baseURL: baseURL, client: &http.Client{Timeout: deployFakeTimeout, CheckRedirect: noRedirect}}
	}
	if rawDir := os.Getenv(DeployLocalManifestDirEnvVar); rawDir != "" {
		if rootDir, err := resolveDeployLocalManifestDir(dataDir, rawDir); err == nil {
			return &localManifestDeployApplier{rootDir: rootDir}
		}
	}
	return closedDeployApplier{}
}

type closedDeployApplier struct{}

func (closedDeployApplier) TargetsAvailable(context.Context, []string) bool { return false }
func (closedDeployApplier) ApplyRelease(context.Context, deploysvc.TargetApplyRequest) error {
	return deploysvc.ErrTargetsUnavailable
}

func deployHasControl(raw string) bool {
	return !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl)
}

func validDeployRuntimeSlug(raw string) bool {
	return !deployHasControl(raw) && raw == strings.TrimSpace(raw) && deployRuntimeSlugRx.MatchString(raw) && !strings.Contains(raw, "..")
}

func validDeployNodes(nodes []string) bool {
	if len(nodes) == 0 {
		return false
	}
	for _, n := range nodes {
		if !validDeployRuntimeSlug(n) {
			return false
		}
	}
	return true
}

func validateDeployApplyRequest(req deploysvc.TargetApplyRequest) error {
	if !validDeployRuntimeSlug(req.PipelineID) || !validDeployRuntimeSlug(req.ProjectID) || !validDeployRuntimeSlug(req.ReleaseID) || !validDeployNodes(req.TargetNodes) {
		return deploysvc.ErrInvalidInput
	}
	if deployHasControl(req.Environment) || strings.TrimSpace(req.Environment) == "" ||
		deployHasControl(req.Stage) || strings.TrimSpace(req.Stage) == "" ||
		deployHasControl(req.ArtifactRef) || strings.TrimSpace(req.ArtifactRef) == "" ||
		utf8.RuneCountInString(req.ArtifactRef) > deployMaxFieldRunes ||
		!deploySHA256Rx.MatchString(req.ArtifactSHA256) {
		return deploysvc.ErrInvalidInput
	}
	return nil
}

type httpFakeDeployApplier struct {
	baseURL string
	client  *http.Client
}

func (a *httpFakeDeployApplier) doJSON(ctx context.Context, method, path string, reqBody any) ([]byte, int, error) {
	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return nil, 0, errDeployRuntimeOp
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, body)
	if err != nil {
		return nil, 0, errDeployRuntimeOp
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, errDeployRuntimeOp
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, deployMaxRespBytes+1))
	if err != nil || len(data) > deployMaxRespBytes {
		return nil, resp.StatusCode, errDeployRuntimeOp
	}
	return data, resp.StatusCode, nil
}

func (a *httpFakeDeployApplier) TargetsAvailable(ctx context.Context, nodes []string) bool {
	if !validDeployNodes(nodes) {
		return false
	}
	q := url.Values{"nodes": {strings.Join(nodes, ",")}}
	data, code, err := a.doJSON(ctx, http.MethodGet, "/targets-available?"+q.Encode(), nil)
	if err != nil || code != http.StatusOK {
		return false
	}
	var p struct {
		Available        bool `json:"available"`
		TargetsAvailable bool `json:"targets_available"`
	}
	return json.Unmarshal(data, &p) == nil && (p.Available || p.TargetsAvailable)
}

func (a *httpFakeDeployApplier) ApplyRelease(ctx context.Context, req deploysvc.TargetApplyRequest) error {
	if err := validateDeployApplyRequest(req); err != nil {
		return err
	}
	payload := map[string]any{
		"pipeline_id": req.PipelineID, "project_id": req.ProjectID, "environment": req.Environment,
		"release_id": req.ReleaseID, "stage": req.Stage, "artifact_ref": req.ArtifactRef,
		"artifact_sha256": req.ArtifactSHA256, "target_nodes": req.TargetNodes, "is_rollback": req.IsRollback,
	}
	if _, code, err := a.doJSON(ctx, http.MethodPost, "/apply", payload); err != nil || code < 200 || code >= 300 {
		return errDeployRuntimeOp
	}
	return nil
}

type localManifestDeployApplier struct {
	rootDir string
}

type localReleaseManifest struct {
	PipelineID     string `json:"pipeline_id"`
	ProjectID      string `json:"project_id"`
	Environment    string `json:"environment"`
	NodeID         string `json:"node_id"`
	ReleaseID      string `json:"release_id"`
	Stage          string `json:"stage"`
	ArtifactRef    string `json:"artifact_ref"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	IsRollback     bool   `json:"is_rollback"`
	AppliedAt      string `json:"applied_at"`
}

func isRejectedDeployRoot(cleanPath string) bool {
	slash := filepath.ToSlash(cleanPath)
	if filepath.Dir(cleanPath) == cleanPath || deployRejectedExactDirs[slash] {
		return true
	}
	for _, prefix := range deployRejectedPrefixes {
		if slash == prefix || strings.HasPrefix(slash, prefix+"/") {
			return true
		}
	}
	return false
}

func checkDeployAncestorsNoSymlink(path string) error {
	for dir := filepath.Dir(filepath.Clean(path)); ; {
		info, err := os.Lstat(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return errDeployPathBlocked
		}
		if err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
			return errDeployPathBlocked
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func checkDeployNoSymlinkDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errDeployPathBlocked
	}
	return nil
}

func ensureDeployJailedDir0700(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if os.Mkdir(path, 0o700) != nil {
			return errDeployPathBlocked
		}
		return os.Chmod(path, 0o700)
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errDeployPathBlocked
	}
	return os.Chmod(path, 0o700)
}

func resolveDeployLocalManifestDir(dataDir, rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" || deployHasControl(rawDir) {
		return "", errDeployPathBlocked
	}
	var rootDir string
	if trimmed == "1" {
		cleanData := strings.TrimSpace(dataDir)
		if cleanData == "" || deployHasControl(dataDir) {
			return "", errDeployPathBlocked
		}
		absData, err := filepath.Abs(filepath.Clean(cleanData))
		if err != nil || checkDeployAncestorsNoSymlink(absData) != nil || checkDeployNoSymlinkDir(absData) != nil {
			return "", errDeployPathBlocked
		}
		rootDir = filepath.Join(absData, "deploy-targets")
	} else {
		if !filepath.IsAbs(trimmed) || slices.Contains(strings.Split(filepath.ToSlash(trimmed), "/"), "..") {
			return "", errDeployPathBlocked
		}
		rootDir = filepath.Clean(trimmed)
	}
	if isRejectedDeployRoot(rootDir) || checkDeployAncestorsNoSymlink(rootDir) != nil || ensureDeployJailedDir0700(rootDir) != nil {
		return "", errDeployPathBlocked
	}
	return rootDir, nil
}

func (a *localManifestDeployApplier) TargetsAvailable(_ context.Context, nodes []string) bool {
	if !validDeployNodes(nodes) || checkDeployAncestorsNoSymlink(a.rootDir) != nil || checkDeployNoSymlinkDir(a.rootDir) != nil {
		return false
	}
	for _, n := range nodes {
		nodeDir := filepath.Join(a.rootDir, n)
		if rel, err := filepath.Rel(a.rootDir, nodeDir); err != nil || rel != n {
			return false
		}
		if info, err := os.Lstat(nodeDir); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
			return false
		}
	}
	return true
}

func writeDeployManifestAtomic(nodeDir, manifestPath string, raw []byte) error {
	if info, err := os.Lstat(manifestPath); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return errDeployPathBlocked
	}
	tmp, err := os.CreateTemp(nodeDir, ".release-tmp-*")
	if err != nil {
		return errDeployRuntimeOp
	}
	tmpPath, cleanup := tmp.Name(), true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if tmp.Chmod(0o600) != nil || func() error { _, e := tmp.Write(raw); return e }() != nil || tmp.Sync() != nil || tmp.Close() != nil {
		_ = tmp.Close()
		return errDeployRuntimeOp
	}
	if info, err := os.Lstat(manifestPath); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return errDeployPathBlocked
	}
	if os.Rename(tmpPath, manifestPath) != nil {
		return errDeployRuntimeOp
	}
	cleanup = false
	_ = os.Chmod(manifestPath, 0o600)
	return nil
}

func (a *localManifestDeployApplier) ApplyRelease(_ context.Context, req deploysvc.TargetApplyRequest) error {
	if err := validateDeployApplyRequest(req); err != nil {
		return err
	}
	if checkDeployAncestorsNoSymlink(a.rootDir) != nil || ensureDeployJailedDir0700(a.rootDir) != nil {
		return errDeployPathBlocked
	}
	appliedAt := time.Now().UTC().Format(time.RFC3339Nano)
	for _, nodeID := range req.TargetNodes {
		nodeDir := filepath.Join(a.rootDir, nodeID)
		if rel, err := filepath.Rel(a.rootDir, nodeDir); err != nil || rel != nodeID || ensureDeployJailedDir0700(nodeDir) != nil {
			return errDeployPathBlocked
		}
		fileName := req.PipelineID + ".release.json"
		manifestPath := filepath.Join(nodeDir, fileName)
		if rel, err := filepath.Rel(nodeDir, manifestPath); err != nil || rel != fileName {
			return errDeployPathBlocked
		}
		raw, err := json.MarshalIndent(localReleaseManifest{
			PipelineID: req.PipelineID, ProjectID: req.ProjectID, Environment: req.Environment,
			NodeID: nodeID, ReleaseID: req.ReleaseID, Stage: req.Stage,
			ArtifactRef: req.ArtifactRef, ArtifactSHA256: req.ArtifactSHA256,
			IsRollback: req.IsRollback, AppliedAt: appliedAt,
		}, "", "  ")
		if err != nil {
			return errDeployRuntimeOp
		}
		if err := writeDeployManifestAtomic(nodeDir, manifestPath, append(raw, '\n')); err != nil {
			return err
		}
	}
	return nil
}
