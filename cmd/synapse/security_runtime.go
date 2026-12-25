package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/modules/security"
)

const (
	// SecurityAllowLoopbackHTTPEnvVar enables plain HTTP strictly for loopback CrowdSec LAPI probes (127.0.0.1, ::1, localhost).
	SecurityAllowLoopbackHTTPEnvVar = "SYNAPSE_SECURITY_ALLOW_LOOPBACK_HTTP"
	// SecurityFakeRuntimeURLEnvVar enables a loopback-only HTTP fake SecurityApplier for tests and smoke drills.
	SecurityFakeRuntimeURLEnvVar = "SYNAPSE_SECURITY_FAKE_RUNTIME_URL"
	// SecurityLocalManifestDirEnvVar opts in to atomic 0600 local blocklist manifests ("1" -> <DataDir>/security-manifests, or explicit absolute path).
	SecurityLocalManifestDirEnvVar = "SYNAPSE_SECURITY_LOCAL_MANIFEST_DIR"

	securityFakeTimeout  = 5 * time.Second
	securityMaxRespBytes = 1 << 20 // 1 MiB
)

var (
	errSecurityRuntimeOp       = errors.New("security applier operation failed")
	errSecurityPathBlocked     = errors.New("security manifest directory path rejected")
	errSecurityRuntimeConflict = errors.New("security runtime configuration conflict: fake runtime URL and local manifest dir cannot both be set")
)

func initSecurityService(cfg domainServicesConfig, enabledSet map[string]bool, ogSvc *opsguard.Service) (*securitysvc.Service, error) {
	if os.Getenv(SecurityFakeRuntimeURLEnvVar) != "" && os.Getenv(SecurityLocalManifestDirEnvVar) != "" {
		return nil, errSecurityRuntimeConflict
	}
	var caller securitysvc.ModuleCaller
	if enabledSet[security.ModuleName] && cfg.sup != nil {
		caller = cfg.sup
	}
	var secrets securitysvc.SecretStore
	if cfg.vault != nil {
		secrets = cfg.vault
	}
	var checkpoints securitysvc.CheckpointCoordinator
	if ogSvc != nil {
		checkpoints = &opsguardCheckpointCoordinator{og: ogSvc}
	}
	return securitysvc.New(securitysvc.Config{
		Store:                 cfg.store,
		Audit:                 cfg.audit,
		Outbox:                cfg.outbox,
		ModuleCaller:          caller,
		Secrets:               secrets,
		Checkpoints:           checkpoints,
		Applier:               newSecurityApplier(cfg.dataDir),
		AllowLoopbackLAPIHTTP: os.Getenv(SecurityAllowLoopbackHTTPEnvVar) == "1",
	})
}

// newSecurityApplier returns a closed-by-default SecurityApplier unless an explicit
// loopback-only fake runtime URL or local manifest directory opt-in is configured.
// If both env vars are set, or if the fake URL is malformed/non-loopback, it fails closed
// with zero fallback. Zero subprocess or shell invocations exist anywhere in this adapter.
func newSecurityApplier(dataDir string) securitysvc.SecurityApplier {
	rawFake := os.Getenv(SecurityFakeRuntimeURLEnvVar)
	rawDir := os.Getenv(SecurityLocalManifestDirEnvVar)
	if rawFake != "" && rawDir != "" {
		return closedSecurityApplier{}
	}
	noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirects disabled") }
	if rawFake != "" {
		baseURL, err := parseLoopbackFakeRuntimeURL(rawFake)
		if err != nil {
			return closedSecurityApplier{}
		}
		return &httpFakeSecurityApplier{
			baseURL: baseURL,
			client: &http.Client{
				Timeout:       securityFakeTimeout,
				CheckRedirect: noRedirect,
				Transport:     newLoopbackPinnedTransport(nil),
			},
		}
	}
	if rawDir != "" {
		if rootDir, err := resolveSecurityLocalManifestDir(dataDir, rawDir); err == nil {
			return &localManifestSecurityApplier{rootDir: rootDir}
		}
	}
	return closedSecurityApplier{}
}

type closedSecurityApplier struct{}

func (closedSecurityApplier) ApplierAvailable(context.Context, string) bool { return false }
func (closedSecurityApplier) ApplyBlocklistEntry(context.Context, string, securitysvc.NormalizedBlocklistEntry) error {
	return securitysvc.ErrApplierUnavailable
}
func (closedSecurityApplier) RemoveBlocklistEntry(context.Context, string, securitysvc.NormalizedBlocklistEntry) error {
	return securitysvc.ErrApplierUnavailable
}

func validSecuritySegment(raw string) bool {
	return validDeployRuntimeSlug(raw) && !strings.ContainsAny(raw, `/\`)
}

type httpFakeSecurityApplier struct {
	baseURL string
	client  *http.Client
}

func isStrictLoopbackIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	addr, ok := netip.AddrFromSlice(ip)
	return ok && addr.IsLoopback()
}

func newLoopbackPinnedTransport(lookup func(context.Context, string) ([]net.IP, error)) *http.Transport {
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]net.IP, error) {
			return net.DefaultResolver.LookupIP(ctx, "ip", host)
		}
	}
	dialer := &net.Dialer{Timeout: securityFakeTimeout}
	return &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, errSecurityRuntimeOp
			}
			var targetIP net.IP
			if parsed := net.ParseIP(host); parsed != nil {
				if !isStrictLoopbackIP(parsed) {
					return nil, errSecurityRuntimeOp
				}
				targetIP = parsed
			} else {
				ips, lErr := lookup(ctx, host)
				if lErr != nil || len(ips) == 0 {
					return nil, errSecurityRuntimeOp
				}
				for _, ip := range ips {
					if !isStrictLoopbackIP(ip) {
						return nil, errSecurityRuntimeOp
					}
				}
				targetIP = ips[0]
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(targetIP.String(), port))
		},
	}
}

func (a *httpFakeSecurityApplier) doJSON(ctx context.Context, method, path string, reqBody any) ([]byte, int, error) {
	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return nil, 0, errSecurityRuntimeOp
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, body)
	if err != nil {
		return nil, 0, errSecurityRuntimeOp
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, errSecurityRuntimeOp
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, securityMaxRespBytes+1))
	if err != nil || len(data) > securityMaxRespBytes {
		return nil, resp.StatusCode, errSecurityRuntimeOp
	}
	return data, resp.StatusCode, nil
}

func (a *httpFakeSecurityApplier) ApplierAvailable(ctx context.Context, nodeID string) bool {
	if !validSecuritySegment(nodeID) {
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

func (a *httpFakeSecurityApplier) ApplyBlocklistEntry(ctx context.Context, nodeID string, entry securitysvc.NormalizedBlocklistEntry) error {
	return a.postEntry(ctx, "/blocklist/apply", nodeID, entry)
}

func (a *httpFakeSecurityApplier) RemoveBlocklistEntry(ctx context.Context, nodeID string, entry securitysvc.NormalizedBlocklistEntry) error {
	return a.postEntry(ctx, "/blocklist/remove", nodeID, entry)
}

func (a *httpFakeSecurityApplier) postEntry(ctx context.Context, path, nodeID string, entry securitysvc.NormalizedBlocklistEntry) error {
	if !validSecuritySegment(nodeID) || !validSecuritySegment(entry.EntryID) {
		return securitysvc.ErrInvalidInput
	}
	if _, code, err := a.doJSON(ctx, http.MethodPost, path, map[string]any{"node_id": nodeID, "entry": entry}); err != nil || code < 200 || code >= 300 {
		return errSecurityRuntimeOp
	}
	return nil
}

type localManifestSecurityApplier struct{ rootDir string }

func resolveSecurityLocalManifestDir(dataDir, rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" || deployHasControl(rawDir) {
		return "", errSecurityPathBlocked
	}
	var rootDir string
	if trimmed == "1" {
		cleanData := strings.TrimSpace(dataDir)
		if cleanData == "" || deployHasControl(dataDir) {
			return "", errSecurityPathBlocked
		}
		absData, err := filepath.Abs(filepath.Clean(cleanData))
		if err != nil || checkDeployAncestorsNoSymlink(absData) != nil || checkDeployNoSymlinkDir(absData) != nil {
			return "", errSecurityPathBlocked
		}
		rootDir = filepath.Join(absData, "security-manifests")
	} else {
		if !filepath.IsAbs(trimmed) || slices.Contains(strings.Split(filepath.ToSlash(trimmed), "/"), "..") {
			return "", errSecurityPathBlocked
		}
		rootDir = filepath.Clean(trimmed)
	}
	if isRejectedDeployRoot(rootDir) || checkDeployAncestorsNoSymlink(rootDir) != nil || ensureDeployJailedDir0700(rootDir) != nil {
		return "", errSecurityPathBlocked
	}
	return rootDir, nil
}

func (a *localManifestSecurityApplier) ApplierAvailable(_ context.Context, nodeID string) bool {
	if !validSecuritySegment(nodeID) || checkDeployAncestorsNoSymlink(a.rootDir) != nil || checkDeployNoSymlinkDir(a.rootDir) != nil {
		return false
	}
	bucketDir := filepath.Join(a.rootDir, "blocklist")
	nodeDir := filepath.Join(bucketDir, nodeID)
	rel, err := filepath.Rel(bucketDir, nodeDir)
	return err == nil && rel == nodeID && isDirSafeOrAbsent(bucketDir) && isDirSafeOrAbsent(nodeDir)
}

func (a *localManifestSecurityApplier) resolveJailedManifestPath(nodeID, fileName string, create bool) (string, string, error) {
	if checkDeployAncestorsNoSymlink(a.rootDir) != nil || (checkDeployNoSymlinkDir(a.rootDir) != nil && (!create || ensureDeployJailedDir0700(a.rootDir) != nil)) {
		return "", "", errSecurityPathBlocked
	}
	cur := a.rootDir
	for _, seg := range []string{"blocklist", nodeID} {
		next := filepath.Join(cur, seg)
		if rel, err := filepath.Rel(cur, next); err != nil || rel != seg {
			return "", "", errSecurityPathBlocked
		}
		if create {
			if ensureDeployJailedDir0700(next) != nil {
				return "", "", errSecurityPathBlocked
			}
		} else if !isDirSafeOrAbsent(next) {
			return "", "", errSecurityPathBlocked
		}
		cur = next
	}
	manifestPath := filepath.Join(cur, fileName)
	if rel, err := filepath.Rel(cur, manifestPath); err != nil || rel != fileName {
		return "", "", errSecurityPathBlocked
	}
	return cur, manifestPath, nil
}

func (a *localManifestSecurityApplier) ApplyBlocklistEntry(_ context.Context, nodeID string, entry securitysvc.NormalizedBlocklistEntry) error {
	if !validSecuritySegment(nodeID) || !validSecuritySegment(entry.EntryID) {
		return securitysvc.ErrInvalidInput
	}
	leafDir, manifestPath, err := a.resolveJailedManifestPath(nodeID, entry.EntryID+".blocklist.json", true)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(map[string]any{
		"node_id":    nodeID,
		"entry":      entry,
		"applied_at": time.Now().UTC().Format(time.RFC3339Nano),
	}, "", "  ")
	if err != nil {
		return errSecurityRuntimeOp
	}
	return writeDeployManifestAtomic(leafDir, manifestPath, append(raw, '\n'))
}

func (a *localManifestSecurityApplier) RemoveBlocklistEntry(_ context.Context, nodeID string, entry securitysvc.NormalizedBlocklistEntry) error {
	if !validSecuritySegment(nodeID) || !validSecuritySegment(entry.EntryID) {
		return securitysvc.ErrInvalidInput
	}
	_, manifestPath, err := a.resolveJailedManifestPath(nodeID, entry.EntryID+".blocklist.json", false)
	if err != nil {
		return err
	}
	info, err := os.Lstat(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errSecurityPathBlocked
	}
	if err := os.Remove(manifestPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errSecurityRuntimeOp
	}
	return nil
}
