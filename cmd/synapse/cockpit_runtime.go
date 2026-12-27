package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

const (
	// CockpitFakeRuntimeURLEnvVar enables a loopback-only HTTP fake applier and approval verifier.
	CockpitFakeRuntimeURLEnvVar = "SYNAPSE_COCKPIT_FAKE_RUNTIME_URL"
	// CockpitLocalManifestDirEnvVar opts in to atomic 0600 local cockpit manifests ("1" -> <DataDir>/cockpit-manifests, or explicit absolute path).
	CockpitLocalManifestDirEnvVar = "SYNAPSE_COCKPIT_LOCAL_MANIFEST_DIR"
	// CockpitAllowLoopbackHTTPEnvVar opts in to loopback plain-HTTP LiteLLM/Bifrost gateway verification when set to "1".
	CockpitAllowLoopbackHTTPEnvVar = "SYNAPSE_COCKPIT_ALLOW_LOOPBACK_HTTP"

	cockpitFakeTimeout  = 5 * time.Second
	cockpitMaxRespBytes = 1 << 20 // 1 MiB
)

var (
	errCockpitRuntimeConflict = errors.New("cockpit runtime configuration conflict: fake runtime URL and local manifest dir cannot both be set")
	errCockpitInvalidFakeURL  = errors.New("cockpit fake runtime URL must be a valid loopback http:// URL")
	errCockpitPathBlocked     = errors.New("cockpit manifest directory path rejected")
	errCockpitRuntimeOp       = errors.New("cockpit runtime operation failed")
)

// cockpitCheckpointCoordinator records ADR-004 Pre-Flight Checkpoints for cockpit actions
// with actor "cockpitsvc" (never reusing opsguardCheckpointCoordinator's "stackssvc" actor).
type cockpitCheckpointCoordinator struct {
	og *opsguard.Service
}

func normalizeCockpitCheckpointSlug(raw string) (string, bool) {
	if !validDeployRuntimeSlug(raw) {
		return "", false
	}
	norm := strings.NewReplacer(".", "-", "_", "-").Replace(raw)
	for strings.Contains(norm, "--") {
		norm = strings.ReplaceAll(norm, "--", "-")
	}
	if len(norm) == 1 {
		norm = "id-" + norm
	}
	if len(norm) > 64 {
		norm = norm[:64]
	}
	norm = strings.TrimRight(norm, "-")
	if len(norm) < 2 {
		return "", false
	}
	return norm, true
}

func (c *cockpitCheckpointCoordinator) CreatePreFlightCheckpoint(
	ctx context.Context,
	projectID, nodeID, title, summary string,
	files []string,
) (string, error) {
	if c == nil || c.og == nil {
		return "", cockpitsvc.ErrCheckpointUnavailable
	}
	cpProj, okP := normalizeCockpitCheckpointSlug(projectID)
	cpNode, okN := normalizeCockpitCheckpointSlug(nodeID)
	if !okP || !okN {
		return "", opsguard.ErrInvalidInput
	}
	cpSummary := summary
	if cpProj != projectID || cpNode != nodeID {
		cpSummary = fmt.Sprintf("%s (project=%s, node=%s)", summary, projectID, nodeID)
	}
	cp, err := c.og.CreateCheckpoint(ctx, "cockpitsvc", opsguard.CreateCheckpointInput{
		ProjectID: cpProj,
		NodeID:    cpNode,
		Title:     title,
		Kind:      opsguard.KindManual,
		Summary:   cpSummary,
		Files:     files,
	})
	if err != nil {
		return "", err
	}
	return cp.ID, nil
}

// initCockpitServiceFromEnv builds a closed-by-default cockpitsvc.Service with zero os/exec.
func initCockpitServiceFromEnv(
	dataDir string,
	st *store.Store,
	v *vault.Vault,
	aud *audit.Logger,
	outbox *events.Outbox,
	og *opsguard.Service,
) (*cockpitsvc.Service, error) {
	rawFake := os.Getenv(CockpitFakeRuntimeURLEnvVar)
	rawDir := os.Getenv(CockpitLocalManifestDirEnvVar)
	allowLoopbackHTTP := strings.TrimSpace(os.Getenv(CockpitAllowLoopbackHTTPEnvVar)) == "1"

	if strings.TrimSpace(rawFake) != "" && strings.TrimSpace(rawDir) != "" {
		return nil, errCockpitRuntimeConflict
	}

	var applier cockpitsvc.CockpitApplier
	var approvals cockpitsvc.ApprovalVerifier
	if rawFake != "" {
		baseURL, err := parseLoopbackFakeRuntimeURL(rawFake)
		if err != nil {
			// Fail closed on startup without falling back to local manifest mode.
			return nil, errCockpitInvalidFakeURL
		}
		noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") }
		adapter := &httpFakeCockpitAdapter{
			baseURL: baseURL,
			client: &http.Client{
				Timeout:       cockpitFakeTimeout,
				CheckRedirect: noRedirect,
				Transport:     newLoopbackPinnedTransport(nil),
			},
		}
		applier = adapter
		approvals = adapter
	} else if rawDir != "" {
		rootDir, err := resolveCockpitLocalManifestDir(dataDir, rawDir)
		if err != nil {
			return nil, err
		}
		applier = &localManifestCockpitApplier{rootDir: rootDir}
		// Approvals intentionally remains nil (closed by default per ADR-041 §3).
	}

	var secrets cockpitsvc.SecretStore
	if v != nil {
		secrets = v
	}
	var checkpoints cockpitsvc.CheckpointCoordinator
	if og != nil {
		checkpoints = &cockpitCheckpointCoordinator{og: og}
	}

	return cockpitsvc.New(cockpitsvc.Config{
		Store:             st,
		Audit:             aud,
		Outbox:            outbox,
		Secrets:           secrets,
		Checkpoints:       checkpoints,
		Approvals:         approvals,
		Applier:           applier,
		AllowLoopbackHTTP: allowLoopbackHTTP,
	})
}

type httpFakeCockpitAdapter struct {
	baseURL string
	client  *http.Client
}

func (a *httpFakeCockpitAdapter) Available() bool { return a != nil && a.baseURL != "" }

func (a *httpFakeCockpitAdapter) postJSON(ctx context.Context, path string, payload any) ([]byte, int, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, errCockpitRuntimeOp
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, errCockpitRuntimeOp
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, errCockpitRuntimeOp
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, cockpitMaxRespBytes+1))
	if err != nil || len(data) > cockpitMaxRespBytes {
		return nil, resp.StatusCode, errCockpitRuntimeOp
	}
	return data, resp.StatusCode, nil
}

func (a *httpFakeCockpitAdapter) VerifyApproval(ctx context.Context, projectID, action, targetID, planSHA256, approvalID string) error {
	payload := map[string]string{
		"project_id":  projectID,
		"action":      action,
		"target_id":   targetID,
		"plan_sha256": planSHA256,
		"approval_id": approvalID,
	}
	data, code, err := a.postJSON(ctx, "/approval/verify", payload)
	if err != nil {
		return errCockpitRuntimeOp
	}
	if code == http.StatusForbidden || code == http.StatusConflict {
		return cockpitsvc.ErrApprovalRequired
	}
	if code < 200 || code >= 300 {
		return errCockpitRuntimeOp
	}
	if !parseCockpitApprovedJSON(data) {
		return cockpitsvc.ErrApprovalRequired
	}
	return nil
}

func (a *httpFakeCockpitAdapter) ApplyServiceAction(ctx context.Context, plan cockpitsvc.ServiceActionPlan, checkpointID string) error {
	payload := map[string]any{
		"project_id":    plan.ProjectID,
		"node_id":       plan.NodeID,
		"unit_name":     plan.UnitName,
		"action":        plan.Action,
		"autonomy_tier": plan.AutonomyTier,
		"plan_sha256":   plan.PlanSHA256,
		"checkpoint_id": checkpointID,
	}
	if _, code, err := a.postJSON(ctx, "/services/apply", payload); err != nil || code < 200 || code >= 300 {
		return cockpitsvc.ErrApplierFailed
	}
	return nil
}

func (a *httpFakeCockpitAdapter) ApplyPackageUpgrade(ctx context.Context, plan cockpitsvc.UpgradePlan, checkpointID string) error {
	payload := map[string]any{
		"project_id":    plan.ProjectID,
		"node_id":       plan.NodeID,
		"mode":          plan.Mode,
		"reboot_policy": plan.RebootPolicy,
		"packages":      plan.Packages,
		"autonomy_tier": plan.AutonomyTier,
		"plan_sha256":   plan.PlanSHA256,
		"checkpoint_id": checkpointID,
	}
	if _, code, err := a.postJSON(ctx, "/upgrades/apply", payload); err != nil || code < 200 || code >= 300 {
		return cockpitsvc.ErrApplierFailed
	}
	return nil
}

func parseCockpitApprovedJSON(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	startTok, err := dec.Token()
	if err != nil {
		return false
	}
	if d, ok := startTok.(json.Delim); !ok || d != '{' {
		return false
	}
	seen := false
	approved := false
	for dec.More() {
		kTok, kErr := dec.Token()
		key, ok := kTok.(string)
		if kErr != nil || !ok || key != "approved" || seen {
			return false
		}
		vTok, vErr := dec.Token()
		val, ok := vTok.(bool)
		if vErr != nil || !ok {
			return false
		}
		seen, approved = true, val
	}
	endTok, err := dec.Token()
	if err != nil {
		return false
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return false
	}
	return seen && approved
}

type localManifestCockpitApplier struct {
	rootDir string
}

func (a *localManifestCockpitApplier) Available() bool { return a != nil && a.rootDir != "" }

func cockpitHasControl(raw string) bool {
	return !utf8.ValidString(raw) || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
}

func resolveCockpitLocalManifestDir(dataDir, rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" || cockpitHasControl(rawDir) {
		return "", errCockpitPathBlocked
	}
	var rootDir string
	if trimmed == "1" {
		cleanData := strings.TrimSpace(dataDir)
		if cleanData == "" || cockpitHasControl(dataDir) {
			return "", errCockpitPathBlocked
		}
		absData, err := filepath.Abs(filepath.Clean(cleanData))
		if err != nil || checkDeployAncestorsNoSymlink(absData) != nil || checkDeployNoSymlinkDir(absData) != nil {
			return "", errCockpitPathBlocked
		}
		rootDir = filepath.Join(absData, "cockpit-manifests")
	} else {
		if !filepath.IsAbs(trimmed) || slices.Contains(strings.Split(filepath.ToSlash(trimmed), "/"), "..") {
			return "", errCockpitPathBlocked
		}
		rootDir = filepath.Clean(trimmed)
	}
	if isRejectedDeployRoot(rootDir) || checkDeployAncestorsNoSymlink(rootDir) != nil {
		return "", errCockpitPathBlocked
	}
	if fi, err := os.Lstat(rootDir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return "", errCockpitPathBlocked
		}
	}
	if ensureDeployJailedDir0700(rootDir) != nil {
		return "", errCockpitPathBlocked
	}
	return rootDir, nil
}

func (a *localManifestCockpitApplier) writeManifest(subdir, fileName string, doc any) error {
	if !validDeployRuntimeSlug(subdir) || strings.ContainsAny(fileName, `/\`) || strings.Contains(fileName, "..") || cockpitHasControl(fileName) {
		return errCockpitPathBlocked
	}
	if checkDeployAncestorsNoSymlink(a.rootDir) != nil || checkDeployNoSymlinkDir(a.rootDir) != nil {
		return errCockpitPathBlocked
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return cockpitsvc.ErrApplierFailed
	}
	encoded = append(encoded, '\n')

	root, err := os.OpenRoot(a.rootDir)
	if err != nil {
		return cockpitsvc.ErrApplierFailed
	}
	defer root.Close()
	if err := root.MkdirAll(subdir, 0o700); err != nil {
		return cockpitsvc.ErrApplierFailed
	}
	relPath := filepath.Join(subdir, fileName)
	var nonce [6]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return cockpitsvc.ErrApplierFailed
	}
	tmpName := filepath.Join(subdir, fmt.Sprintf(".%s.%s.tmp", fileName, hex.EncodeToString(nonce[:])))
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return cockpitsvc.ErrApplierFailed
	}
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return cockpitsvc.ErrApplierFailed
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return cockpitsvc.ErrApplierFailed
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return cockpitsvc.ErrApplierFailed
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return cockpitsvc.ErrApplierFailed
	}
	if err := root.Rename(tmpName, relPath); err != nil {
		_ = root.Remove(tmpName)
		return cockpitsvc.ErrApplierFailed
	}
	return nil
}

func (a *localManifestCockpitApplier) ApplyServiceAction(_ context.Context, plan cockpitsvc.ServiceActionPlan, checkpointID string) error {
	shortHash := plan.PlanSHA256
	if len(shortHash) > 16 {
		shortHash = shortHash[:16]
	}
	doc := map[string]any{
		"kind":          "service_action",
		"project_id":    plan.ProjectID,
		"node_id":       plan.NodeID,
		"unit_name":     plan.UnitName,
		"action":        plan.Action,
		"autonomy_tier": plan.AutonomyTier,
		"plan_sha256":   plan.PlanSHA256,
		"checkpoint_id": checkpointID,
		"recorded_at":   time.Now().UTC().Format(time.RFC3339Nano),
	}
	return a.writeManifest("services", fmt.Sprintf("%s-%s.json", plan.NodeID, shortHash), doc)
}

func (a *localManifestCockpitApplier) ApplyPackageUpgrade(_ context.Context, plan cockpitsvc.UpgradePlan, checkpointID string) error {
	shortHash := plan.PlanSHA256
	if len(shortHash) > 16 {
		shortHash = shortHash[:16]
	}
	doc := map[string]any{
		"kind":          "package_upgrade",
		"project_id":    plan.ProjectID,
		"node_id":       plan.NodeID,
		"mode":          plan.Mode,
		"reboot_policy": plan.RebootPolicy,
		"packages":      plan.Packages,
		"package_count": plan.PackageCount,
		"autonomy_tier": plan.AutonomyTier,
		"plan_sha256":   plan.PlanSHA256,
		"checkpoint_id": checkpointID,
		"recorded_at":   time.Now().UTC().Format(time.RFC3339Nano),
	}
	return a.writeManifest("upgrades", fmt.Sprintf("%s-%s.json", plan.NodeID, shortHash), doc)
}
