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

	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/modules/edge"
)

const (
	// EdgeAllowLoopbackHTTPEnvVar enables plain HTTP strictly for loopback edge adapter probes (127.0.0.1, ::1, localhost).
	EdgeAllowLoopbackHTTPEnvVar = "SYNAPSE_EDGE_ALLOW_LOOPBACK_HTTP"
	// EdgeFakeRuntimeURLEnvVar enables a loopback-only HTTP fake EdgeApplier for tests and smoke drills.
	EdgeFakeRuntimeURLEnvVar = "SYNAPSE_EDGE_FAKE_RUNTIME_URL"
	// EdgeLocalManifestDirEnvVar opts in to atomic 0600 local edge manifests ("1" -> <DataDir>/edge-manifests, or explicit absolute path).
	EdgeLocalManifestDirEnvVar = "SYNAPSE_EDGE_LOCAL_MANIFEST_DIR"

	edgeFakeTimeout  = 5 * time.Second
	edgeMaxRespBytes = 1 << 20 // 1 MiB
	edgeMaxZoneLen   = 253
)

var (
	errEdgeRuntimeOp   = errors.New("edge applier operation failed")
	errEdgePathBlocked = errors.New("edge manifest directory path rejected")
	edgeZoneLabelRx    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
)

func initEdgeService(cfg domainServicesConfig, enabledSet map[string]bool, ogSvc *opsguard.Service) (*edgesvc.Service, error) {
	var caller edgesvc.ModuleCaller
	if enabledSet[edge.ModuleName] && cfg.sup != nil {
		caller = cfg.sup
	}
	var secrets edgesvc.SecretStore
	if cfg.vault != nil {
		secrets = cfg.vault
	}
	var checkpoints edgesvc.CheckpointCoordinator
	if ogSvc != nil {
		checkpoints = &opsguardCheckpointCoordinator{og: ogSvc}
	}
	return edgesvc.New(edgesvc.Config{
		Store: cfg.store, Audit: cfg.audit, Outbox: cfg.outbox,
		ModuleCaller: caller, Secrets: secrets, Checkpoints: checkpoints,
		Applier:                  newEdgeApplier(cfg.dataDir),
		DataDir:                  cfg.dataDir,
		AllowLoopbackAdapterHTTP: os.Getenv(EdgeAllowLoopbackHTTPEnvVar) == "1",
	})
}

// newEdgeApplier returns a closed-by-default EdgeApplier unless an explicit
// loopback-only fake runtime URL or local manifest directory opt-in is configured.
// Zero subprocess or shell invocations exist anywhere in this adapter.
func newEdgeApplier(dataDir string) edgesvc.EdgeApplier {
	noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") }
	if rawFake := os.Getenv(EdgeFakeRuntimeURLEnvVar); rawFake != "" {
		baseURL, err := parseLoopbackFakeRuntimeURL(rawFake)
		if err != nil {
			// Fail closed: never fall through to local manifests on a malformed fake runtime URL.
			return closedEdgeApplier{}
		}
		return &httpFakeEdgeApplier{
			baseURL: baseURL,
			client:  &http.Client{Timeout: edgeFakeTimeout, CheckRedirect: noRedirect},
		}
	}
	if rawDir := os.Getenv(EdgeLocalManifestDirEnvVar); rawDir != "" {
		if rootDir, err := resolveEdgeLocalManifestDir(dataDir, rawDir); err == nil {
			return &localManifestEdgeApplier{rootDir: rootDir}
		}
	}
	return closedEdgeApplier{}
}

type closedEdgeApplier struct{}

func (closedEdgeApplier) ApplierAvailable(context.Context, string) bool { return false }
func (closedEdgeApplier) ApplyRoute(context.Context, string, edgesvc.NormalizedRoute) error {
	return edgesvc.ErrApplierUnavailable
}
func (closedEdgeApplier) RemoveRoute(context.Context, string, edgesvc.NormalizedRoute) error {
	return edgesvc.ErrApplierUnavailable
}
func (closedEdgeApplier) ApplyDNSRecord(context.Context, edgesvc.NormalizedDNSRecord) error {
	return edgesvc.ErrApplierUnavailable
}
func (closedEdgeApplier) RemoveDNSRecord(context.Context, edgesvc.NormalizedDNSRecord) error {
	return edgesvc.ErrApplierUnavailable
}

func validEdgeSegment(raw string) bool {
	return validDeployRuntimeSlug(raw) && !strings.ContainsAny(raw, `/\`)
}

func validEdgeZone(raw string) (string, bool) {
	if deployHasControl(raw) || raw != strings.TrimSpace(raw) {
		return "", false
	}
	zone := strings.ToLower(raw)
	if zone == "" || len(zone) > edgeMaxZoneLen || strings.Contains(zone, "..") || strings.ContainsAny(zone, `/\:*%`) {
		return "", false
	}
	labels := strings.Split(zone, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, lbl := range labels {
		if !edgeZoneLabelRx.MatchString(lbl) {
			return "", false
		}
	}
	return zone, true
}

type httpFakeEdgeApplier struct {
	baseURL string
	client  *http.Client
}

func (a *httpFakeEdgeApplier) doJSON(ctx context.Context, method, path string, reqBody any) ([]byte, int, error) {
	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return nil, 0, errEdgeRuntimeOp
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, body)
	if err != nil {
		return nil, 0, errEdgeRuntimeOp
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, errEdgeRuntimeOp
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, edgeMaxRespBytes+1))
	if err != nil || len(data) > edgeMaxRespBytes {
		return nil, resp.StatusCode, errEdgeRuntimeOp
	}
	return data, resp.StatusCode, nil
}

func (a *httpFakeEdgeApplier) ApplierAvailable(ctx context.Context, nodeID string) bool {
	if !validEdgeSegment(nodeID) {
		return false
	}
	data, code, err := a.doJSON(ctx, http.MethodGet, "/applier-available?node="+url.QueryEscape(nodeID), nil)
	if err != nil || code != http.StatusOK {
		return false
	}
	var p struct {
		Available        bool `json:"available"`
		ApplierAvailable bool `json:"applier_available"`
	}
	return json.Unmarshal(data, &p) == nil && (p.Available || p.ApplierAvailable)
}

func (a *httpFakeEdgeApplier) ApplyRoute(ctx context.Context, nodeID string, route edgesvc.NormalizedRoute) error {
	return a.postRoute(ctx, "/routes/apply", nodeID, route)
}
func (a *httpFakeEdgeApplier) RemoveRoute(ctx context.Context, nodeID string, route edgesvc.NormalizedRoute) error {
	return a.postRoute(ctx, "/routes/remove", nodeID, route)
}
func (a *httpFakeEdgeApplier) postRoute(ctx context.Context, path, nodeID string, route edgesvc.NormalizedRoute) error {
	if !validEdgeSegment(nodeID) || !validEdgeSegment(route.RouteID) {
		return edgesvc.ErrInvalidInput
	}
	if _, code, err := a.doJSON(ctx, http.MethodPost, path, map[string]any{"node_id": nodeID, "route": route}); err != nil || code < 200 || code >= 300 {
		return errEdgeRuntimeOp
	}
	return nil
}

func (a *httpFakeEdgeApplier) ApplyDNSRecord(ctx context.Context, record edgesvc.NormalizedDNSRecord) error {
	return a.postDNS(ctx, "/dns/apply", record)
}
func (a *httpFakeEdgeApplier) RemoveDNSRecord(ctx context.Context, record edgesvc.NormalizedDNSRecord) error {
	return a.postDNS(ctx, "/dns/remove", record)
}
func (a *httpFakeEdgeApplier) postDNS(ctx context.Context, path string, record edgesvc.NormalizedDNSRecord) error {
	if _, ok := validEdgeZone(record.Zone); !ok || !validEdgeSegment(record.RecordID) {
		return edgesvc.ErrInvalidInput
	}
	if _, code, err := a.doJSON(ctx, http.MethodPost, path, map[string]any{"record": record}); err != nil || code < 200 || code >= 300 {
		return errEdgeRuntimeOp
	}
	return nil
}

type localManifestEdgeApplier struct{ rootDir string }

func resolveEdgeLocalManifestDir(dataDir, rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" || deployHasControl(rawDir) {
		return "", errEdgePathBlocked
	}
	var rootDir string
	if trimmed == "1" {
		cleanData := strings.TrimSpace(dataDir)
		if cleanData == "" || deployHasControl(dataDir) {
			return "", errEdgePathBlocked
		}
		absData, err := filepath.Abs(filepath.Clean(cleanData))
		if err != nil || checkDeployAncestorsNoSymlink(absData) != nil || checkDeployNoSymlinkDir(absData) != nil {
			return "", errEdgePathBlocked
		}
		rootDir = filepath.Join(absData, "edge-manifests")
	} else {
		if !filepath.IsAbs(trimmed) || slices.Contains(strings.Split(filepath.ToSlash(trimmed), "/"), "..") {
			return "", errEdgePathBlocked
		}
		rootDir = filepath.Clean(trimmed)
	}
	if isRejectedDeployRoot(rootDir) || checkDeployAncestorsNoSymlink(rootDir) != nil || ensureDeployJailedDir0700(rootDir) != nil {
		return "", errEdgePathBlocked
	}
	return rootDir, nil
}

func isDirSafeOrAbsent(path string) bool {
	info, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist) || (err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir())
}

func (a *localManifestEdgeApplier) ApplierAvailable(_ context.Context, nodeID string) bool {
	if !validEdgeSegment(nodeID) || checkDeployAncestorsNoSymlink(a.rootDir) != nil || checkDeployNoSymlinkDir(a.rootDir) != nil {
		return false
	}
	routesDir := filepath.Join(a.rootDir, "routes")
	nodeDir := filepath.Join(routesDir, nodeID)
	rel, err := filepath.Rel(routesDir, nodeDir)
	return err == nil && rel == nodeID &&
		isDirSafeOrAbsent(routesDir) && isDirSafeOrAbsent(nodeDir) &&
		isDirSafeOrAbsent(filepath.Join(a.rootDir, "dns"))
}

func (a *localManifestEdgeApplier) resolveJailedManifestPath(bucket, subDir, fileName string, create bool) (string, string, error) {
	if checkDeployAncestorsNoSymlink(a.rootDir) != nil || (checkDeployNoSymlinkDir(a.rootDir) != nil && (!create || ensureDeployJailedDir0700(a.rootDir) != nil)) {
		return "", "", errEdgePathBlocked
	}
	cur := a.rootDir
	for _, seg := range []string{bucket, subDir} {
		next := filepath.Join(cur, seg)
		if rel, err := filepath.Rel(cur, next); err != nil || rel != seg {
			return "", "", errEdgePathBlocked
		}
		if create {
			if ensureDeployJailedDir0700(next) != nil {
				return "", "", errEdgePathBlocked
			}
		} else if !isDirSafeOrAbsent(next) {
			return "", "", errEdgePathBlocked
		}
		cur = next
	}
	manifestPath := filepath.Join(cur, fileName)
	if rel, err := filepath.Rel(cur, manifestPath); err != nil || rel != fileName {
		return "", "", errEdgePathBlocked
	}
	return cur, manifestPath, nil
}

func (a *localManifestEdgeApplier) writeManifest(bucket, subDir, fileName string, payload any) error {
	leafDir, manifestPath, err := a.resolveJailedManifestPath(bucket, subDir, fileName, true)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return errEdgeRuntimeOp
	}
	return writeDeployManifestAtomic(leafDir, manifestPath, append(raw, '\n'))
}

func (a *localManifestEdgeApplier) removeManifest(bucket, subDir, fileName string) error {
	_, manifestPath, err := a.resolveJailedManifestPath(bucket, subDir, fileName, false)
	if err != nil {
		return err
	}
	info, err := os.Lstat(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errEdgePathBlocked
	}
	if err := os.Remove(manifestPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errEdgeRuntimeOp
	}
	return nil
}

func (a *localManifestEdgeApplier) ApplyRoute(_ context.Context, nodeID string, route edgesvc.NormalizedRoute) error {
	if !validEdgeSegment(nodeID) || !validEdgeSegment(route.RouteID) {
		return edgesvc.ErrInvalidInput
	}
	return a.writeManifest("routes", nodeID, route.RouteID+".route.json", map[string]any{
		"node_id": nodeID, "route": route, "applied_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (a *localManifestEdgeApplier) RemoveRoute(_ context.Context, nodeID string, route edgesvc.NormalizedRoute) error {
	if !validEdgeSegment(nodeID) || !validEdgeSegment(route.RouteID) {
		return edgesvc.ErrInvalidInput
	}
	return a.removeManifest("routes", nodeID, route.RouteID+".route.json")
}

func (a *localManifestEdgeApplier) ApplyDNSRecord(_ context.Context, record edgesvc.NormalizedDNSRecord) error {
	zone, ok := validEdgeZone(record.Zone)
	if !ok || !validEdgeSegment(record.RecordID) {
		return edgesvc.ErrInvalidInput
	}
	return a.writeManifest("dns", zone, record.RecordID+".dns.json", map[string]any{
		"record": record, "applied_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (a *localManifestEdgeApplier) RemoveDNSRecord(_ context.Context, record edgesvc.NormalizedDNSRecord) error {
	zone, ok := validEdgeZone(record.Zone)
	if !ok || !validEdgeSegment(record.RecordID) {
		return edgesvc.ErrInvalidInput
	}
	return a.removeManifest("dns", zone, record.RecordID+".dns.json")
}
