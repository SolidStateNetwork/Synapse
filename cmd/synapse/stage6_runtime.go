package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
)

const (
	// Stage6FakeApplierURLEnvVar enables a loopback-only HTTP fake UpdateApplier and ApprovalVerifier.
	Stage6FakeApplierURLEnvVar = "SYNAPSE_STAGE6_FAKE_APPLIER_URL"
	// Stage6LocalManifestDirEnvVar opts in to atomic 0600 local Stage 6 manifests ("1" -> <DataDir>/stage6-manifests, or explicit absolute path).
	Stage6LocalManifestDirEnvVar = "SYNAPSE_STAGE6_LOCAL_MANIFEST_DIR"
	// Stage6MinisignPubEnvVar configures an inline minisign public key or regular non-symlink .pub file path.
	Stage6MinisignPubEnvVar = "SYNAPSE_STAGE6_MINISIGN_PUB"

	stage6FakeTimeout  = 5 * time.Second
	stage6MaxRespBytes = 1 << 20 // 1 MiB
)

var (
	errStage6RuntimeOp         = errors.New("stage6 applier operation failed")
	errStage6PathBlocked       = errors.New("stage6 manifest directory path rejected")
	errStage6RuntimeConflict   = errors.New("stage6 runtime configuration conflict: fake applier URL and local manifest dir cannot both be set")
	errStage6InvalidFakeURL    = errors.New("stage6 fake applier URL must be a valid loopback http:// URL")
	errStage6InvalidMinisignPb = errors.New("stage6 minisign public key is invalid")
)

func initStage6Service(cfg domainServicesConfig, ogSvc *opsguard.Service) (*stage6svc.Service, error) {
	rawFake := os.Getenv(Stage6FakeApplierURLEnvVar)
	rawDir := os.Getenv(Stage6LocalManifestDirEnvVar)
	rawPub := os.Getenv(Stage6MinisignPubEnvVar)

	if rawFake != "" && rawDir != "" {
		return nil, errStage6RuntimeConflict
	}

	var applier stage6svc.UpdateApplier
	var approvals stage6svc.ApprovalVerifier
	if rawFake != "" {
		baseURL, err := parseLoopbackFakeRuntimeURL(rawFake)
		if err != nil {
			return nil, errStage6InvalidFakeURL
		}
		noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") }
		adapter := &httpFakeStage6Adapter{
			baseURL: baseURL,
			client: &http.Client{
				Timeout:       stage6FakeTimeout,
				CheckRedirect: noRedirect,
				Transport:     newLoopbackPinnedTransport(nil),
			},
		}
		applier = adapter
		approvals = adapter
	} else if rawDir != "" {
		rootDir, err := resolveStage6LocalManifestDir(cfg.dataDir, rawDir)
		if err != nil {
			return nil, err
		}
		applier = &localManifestStage6Applier{rootDir: rootDir}
		// Approvals stays nil (closed by default per ADR-038).
	}

	var verifier stage6svc.SignatureVerifier
	if rawPub != "" {
		v, err := loadStage6MinisignVerifier(rawPub)
		if err != nil {
			return nil, err
		}
		verifier = v
	}

	var secrets stage6svc.SecretStore
	if cfg.vault != nil {
		secrets = cfg.vault
	}
	var checkpoints stage6svc.CheckpointCoordinator
	if ogSvc != nil {
		checkpoints = &opsguardCheckpointCoordinator{og: ogSvc}
	}

	return stage6svc.New(stage6svc.Config{
		Store:       cfg.store,
		Audit:       cfg.audit,
		Outbox:      cfg.outbox,
		Secrets:     secrets,
		Checkpoints: checkpoints,
		Applier:     applier,
		Verifier:    verifier,
		Approvals:   approvals,
		DataDir:     cfg.dataDir,
	})
}

type stage6MinisignVerifier struct {
	pub minisign.PublicKey
}

func (v stage6MinisignVerifier) VerifyDetached(payload, sigBytes []byte) (string, error) {
	sig, err := minisign.ParseSignature(sigBytes)
	if err != nil {
		return "", err
	}
	res, err := v.pub.VerifyBytes(payload, sig)
	if err != nil {
		return "", err
	}
	return res.Algorithm, nil
}

func loadStage6MinisignVerifier(raw string) (stage6svc.SignatureVerifier, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return nil, errStage6InvalidMinisignPb
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errStage6InvalidMinisignPb
	}
	if strings.ContainsAny(trimmed, "\r\n") || strings.HasPrefix(trimmed, "untrusted comment:") {
		pk, err := minisign.ParsePublicKey(trimmed)
		if err != nil {
			return nil, errStage6InvalidMinisignPb
		}
		return stage6MinisignVerifier{pub: pk}, nil
	}
	absPath, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return nil, errStage6InvalidMinisignPb
	}
	lstatInfo, lerr := os.Lstat(absPath)
	if errors.Is(lerr, os.ErrNotExist) {
		if strings.ContainsAny(trimmed, `/\`) || strings.HasSuffix(strings.ToLower(trimmed), ".pub") {
			return nil, errStage6InvalidMinisignPb
		}
		pk, perr := minisign.ParsePublicKey(trimmed)
		if perr != nil {
			return nil, errStage6InvalidMinisignPb
		}
		return stage6MinisignVerifier{pub: pk}, nil
	}
	if lerr != nil || checkDeployAncestorsNoSymlink(absPath) != nil || lstatInfo.Mode()&os.ModeSymlink != 0 || !lstatInfo.Mode().IsRegular() {
		return nil, errStage6InvalidMinisignPb
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil, errStage6InvalidMinisignPb
	}
	defer func() { _ = f.Close() }()
	fstatInfo, err := f.Stat()
	if err != nil || !fstatInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fstatInfo) {
		return nil, errStage6InvalidMinisignPb
	}
	data, err := io.ReadAll(io.LimitReader(f, minisign.MaxPublicKeyFileBytes+1))
	if err != nil || len(data) > minisign.MaxPublicKeyFileBytes {
		return nil, errStage6InvalidMinisignPb
	}
	pk, err := minisign.ParsePublicKeyBytes(data)
	if err != nil {
		return nil, errStage6InvalidMinisignPb
	}
	return stage6MinisignVerifier{pub: pk}, nil
}

type httpFakeStage6Adapter struct {
	baseURL string
	client  *http.Client
}

func (a *httpFakeStage6Adapter) doPost(ctx context.Context, path string, reqBody any) ([]byte, int, error) {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, 0, errStage6RuntimeOp
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, errStage6RuntimeOp
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, errStage6RuntimeOp
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, stage6MaxRespBytes+1))
	if err != nil || len(data) > stage6MaxRespBytes {
		return nil, resp.StatusCode, errStage6RuntimeOp
	}
	return data, resp.StatusCode, nil
}

func (a *httpFakeStage6Adapter) ApplyBlueprint(ctx context.Context, spec stage6svc.BlueprintApplySpec) error {
	if _, code, err := a.doPost(ctx, "/blueprints/apply", spec); err != nil || code < 200 || code >= 300 {
		return errStage6RuntimeOp
	}
	return nil
}

func (a *httpFakeStage6Adapter) UndeployBlueprint(ctx context.Context, spec stage6svc.BlueprintApplySpec) error {
	if _, code, err := a.doPost(ctx, "/blueprints/undeploy", spec); err != nil || code < 200 || code >= 300 {
		return errStage6RuntimeOp
	}
	return nil
}

func (a *httpFakeStage6Adapter) ApplyUpdate(ctx context.Context, spec stage6svc.UpdateApplySpec) error {
	if _, code, err := a.doPost(ctx, "/updates/apply", spec); err != nil || code < 200 || code >= 300 {
		return errStage6RuntimeOp
	}
	return nil
}

func (a *httpFakeStage6Adapter) VerifyApproval(ctx context.Context, check stage6svc.ApprovalCheck) error {
	payload := map[string]string{
		"project_id":  check.ProjectID,
		"action":      check.Action,
		"target_id":   check.TargetID,
		"plan_sha256": check.PlanSHA256,
		"approval_id": check.ApprovalID,
	}
	data, code, err := a.doPost(ctx, "/approval/verify", payload)
	if err != nil || code != http.StatusOK {
		return stage6svc.ErrApprovalRequired
	}
	if !decodeStrictApprovedJSON(data) {
		return stage6svc.ErrApprovalRequired
	}
	return nil
}

// decodeStrictApprovedJSON accepts only a single JSON object {"approved": <bool>} with no
// duplicate keys, case-folded keys, unknown fields, or trailing tokens, returning true iff approved==true.
func decodeStrictApprovedJSON(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return false
	}
	seen, approved := false, false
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

type localManifestStage6Applier struct {
	rootDir string
}

func validStage6Segment(raw string) bool {
	return validDeployRuntimeSlug(raw) && !strings.ContainsAny(raw, `/\`)
}

func resolveStage6LocalManifestDir(dataDir, rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" || deployHasControl(rawDir) {
		return "", errStage6PathBlocked
	}
	var rootDir string
	if trimmed == "1" {
		cleanData := strings.TrimSpace(dataDir)
		if cleanData == "" || deployHasControl(dataDir) {
			return "", errStage6PathBlocked
		}
		absData, err := filepath.Abs(filepath.Clean(cleanData))
		if err != nil || checkDeployAncestorsNoSymlink(absData) != nil || checkDeployNoSymlinkDir(absData) != nil {
			return "", errStage6PathBlocked
		}
		rootDir = filepath.Join(absData, "stage6-manifests")
	} else {
		if !filepath.IsAbs(trimmed) || slices.Contains(strings.Split(filepath.ToSlash(trimmed), "/"), "..") {
			return "", errStage6PathBlocked
		}
		rootDir = filepath.Clean(trimmed)
	}
	if isRejectedDeployRoot(rootDir) || checkDeployAncestorsNoSymlink(rootDir) != nil || ensureDeployJailedDir0700(rootDir) != nil {
		return "", errStage6PathBlocked
	}
	return rootDir, nil
}

func (a *localManifestStage6Applier) resolveJailedPath(bucket, nodeID, fileName string, create bool) (string, string, error) {
	if !validStage6Segment(bucket) || !validStage6Segment(nodeID) || strings.ContainsAny(fileName, `/\`) {
		return "", "", errStage6PathBlocked
	}
	if checkDeployAncestorsNoSymlink(a.rootDir) != nil || (checkDeployNoSymlinkDir(a.rootDir) != nil && (!create || ensureDeployJailedDir0700(a.rootDir) != nil)) {
		return "", "", errStage6PathBlocked
	}
	cur := a.rootDir
	for _, seg := range []string{bucket, nodeID} {
		next := filepath.Join(cur, seg)
		if rel, err := filepath.Rel(cur, next); err != nil || rel != seg {
			return "", "", errStage6PathBlocked
		}
		if create {
			if ensureDeployJailedDir0700(next) != nil {
				return "", "", errStage6PathBlocked
			}
		} else if !isDirSafeOrAbsent(next) {
			return "", "", errStage6PathBlocked
		}
		cur = next
	}
	manifestPath := filepath.Join(cur, fileName)
	if rel, err := filepath.Rel(cur, manifestPath); err != nil || rel != fileName {
		return "", "", errStage6PathBlocked
	}
	return cur, manifestPath, nil
}

func (a *localManifestStage6Applier) ApplyBlueprint(_ context.Context, spec stage6svc.BlueprintApplySpec) error {
	if !validStage6Segment(spec.NodeID) || !validStage6Segment(spec.DeploymentID) {
		return stage6svc.ErrInvalidInput
	}
	leafDir, manifestPath, err := a.resolveJailedPath("blueprints", spec.NodeID, spec.DeploymentID+".json", true)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(map[string]any{
		"spec":       spec,
		"applied_at": time.Now().UTC().Format(time.RFC3339Nano),
	}, "", "  ")
	if err != nil {
		return errStage6RuntimeOp
	}
	return writeDeployManifestAtomic(leafDir, manifestPath, append(raw, '\n'))
}

func (a *localManifestStage6Applier) UndeployBlueprint(_ context.Context, spec stage6svc.BlueprintApplySpec) error {
	if !validStage6Segment(spec.NodeID) || !validStage6Segment(spec.DeploymentID) {
		return stage6svc.ErrInvalidInput
	}
	_, manifestPath, err := a.resolveJailedPath("blueprints", spec.NodeID, spec.DeploymentID+".json", false)
	if err != nil {
		return err
	}
	info, err := os.Lstat(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errStage6PathBlocked
	}
	if err := os.Remove(manifestPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errStage6RuntimeOp
	}
	return nil
}

func (a *localManifestStage6Applier) ApplyUpdate(_ context.Context, spec stage6svc.UpdateApplySpec) error {
	if !validStage6Segment(spec.PlanID) {
		return stage6svc.ErrInvalidInput
	}
	var nodes []string
	switch {
	case spec.Stage == "canary" && spec.CanaryNodeID != "":
		nodes = []string{spec.CanaryNodeID}
	case len(spec.TargetNodes) > 0:
		nodes = spec.TargetNodes
	case spec.CanaryNodeID != "":
		nodes = []string{spec.CanaryNodeID}
	default:
		nodes = []string{stage6svc.DefaultNodeID}
	}
	// Pre-flight validate every node path before creating directories or writing any manifest.
	for _, nodeID := range nodes {
		if !validStage6Segment(nodeID) {
			return stage6svc.ErrInvalidInput
		}
		if _, _, err := a.resolveJailedPath("updates", nodeID, spec.PlanID+".json", false); err != nil {
			return err
		}
	}
	appliedAt := time.Now().UTC().Format(time.RFC3339Nano)
	for _, nodeID := range nodes {
		leafDir, manifestPath, err := a.resolveJailedPath("updates", nodeID, spec.PlanID+".json", true)
		if err != nil {
			return err
		}
		raw, err := json.MarshalIndent(map[string]any{
			"node_id":    nodeID,
			"spec":       spec,
			"applied_at": appliedAt,
		}, "", "  ")
		if err != nil {
			return errStage6RuntimeOp
		}
		if err := writeDeployManifestAtomic(leafDir, manifestPath, append(raw, '\n')); err != nil {
			return err
		}
	}
	return nil
}
