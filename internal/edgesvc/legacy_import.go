package edgesvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxLegacyDomainsBytes = 2 << 20 // 2 MiB hard cap
	maxLegacyDomainsItems = 100
)

type rawLegacyDomainEntry struct {
	ServiceID string `json:"service_id"`
	Port      int    `json:"port"`
	Domain    string `json:"domain"`
	AutoTLS   bool   `json:"auto_tls"`
	TLSStatus string `json:"tls_status"`
	UpdatedAt string `json:"updated_at"`
}

func checkSymlinkJailedFile(rootDir, targetFile string) error {
	cleanRoot := filepath.Clean(rootDir)
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return err
	}
	cleanTarget := filepath.Clean(targetFile)
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ErrInvalidInput
	}
	cur := cleanRoot
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, lerr := os.Lstat(cur)
		if lerr != nil {
			return lerr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrInvalidInput
		}
		if i < len(parts)-1 && !info.IsDir() {
			return ErrInvalidInput
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return ErrInvalidInput
		}
	}
	realTarget, err := filepath.EvalSymlinks(cleanTarget)
	if err != nil {
		return err
	}
	relReal, err := filepath.Rel(realRoot, realTarget)
	if err != nil || relReal == "." || relReal == ".." || strings.HasPrefix(relReal, ".."+string(filepath.Separator)) {
		return ErrInvalidInput
	}
	return nil
}

func readJailedDomainsFile(rootDir, filePath string) ([]byte, error) {
	if err := checkSymlinkJailedFile(rootDir, filePath); err != nil {
		return nil, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxLegacyDomainsBytes {
		return nil, ErrInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLegacyDomainsBytes+1))
	if err != nil || len(raw) > maxLegacyDomainsBytes {
		return nil, ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil, ErrInvalidInput
	}
	return trimmed, nil
}

func parseLegacyDomains(raw []byte) ([]rawLegacyDomainEntry, bool) {
	var out []rawLegacyDomainEntry
	switch raw[0] {
	case '{':
		var m map[string]rawLegacyDomainEntry
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, false
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			entry := m[k]
			if strings.TrimSpace(entry.ServiceID) == "" {
				entry.ServiceID = k
			}
			out = append(out, entry)
		}
	case '[':
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, false
		}
	default:
		return nil, false
	}
	if len(out) > maxLegacyDomainsItems {
		out = out[:maxLegacyDomainsItems]
	}
	return out, true
}

// ImportLegacyDomains performs a read-only, symlink-jailed shadow import of legacy
// <DataDir>/projects/<project_id>/Domains.json (with .bak fallback on missing/corrupt primary).
func (s *Service) ImportLegacyDomains(ctx context.Context, projectID, actor string) (LegacyImportResult, error) {
	cleanProj, err := validateSlug(projectID)
	if err != nil {
		return LegacyImportResult{}, err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return LegacyImportResult{}, err
	}
	if s.dataDir == "" {
		return LegacyImportResult{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return LegacyImportResult{}, ErrModuleUnavailable
	}

	projDir := filepath.Join(s.dataDir, "projects", cleanProj)
	primaryPath := filepath.Join(projDir, "Domains.json")
	backupPath := primaryPath + ".bak"

	var entries []rawLegacyDomainEntry
	sourceFile := ""
	if raw, rerr := readJailedDomainsFile(s.dataDir, primaryPath); rerr == nil {
		if parsed, ok := parseLegacyDomains(raw); ok {
			entries, sourceFile = parsed, "Domains.json"
		}
	} else if errors.Is(rerr, ErrInvalidInput) {
		return LegacyImportResult{}, ErrInvalidInput
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return LegacyImportResult{}, rerr
	}

	if sourceFile == "" {
		raw, rerr := readJailedDomainsFile(s.dataDir, backupPath)
		if rerr != nil {
			if errors.Is(rerr, os.ErrNotExist) {
				return LegacyImportResult{}, ErrNotFound
			}
			return LegacyImportResult{}, rerr
		}
		parsed, ok := parseLegacyDomains(raw)
		if !ok {
			return LegacyImportResult{}, ErrInvalidInput
		}
		entries, sourceFile = parsed, "Domains.json.bak"
	}

	res := LegacyImportResult{SourceFile: sourceFile}
	now := s.nowRFC3339()
	for _, entry := range entries {
		svcID := sanitizeSlug(entry.ServiceID, 64)
		routeID := "leg-" + sanitizeSlug(cleanProj+"-"+svcID, 60)
		if _, gerr := s.store.GetEdgeRoute(ctx, routeID); gerr == nil {
			res.Skipped++
			continue
		}
		tlsMode := "internal_only"
		tlsStatus := strings.TrimSpace(entry.TLSStatus)
		if tlsStatus == "ISSUED_AUTO_TLS" || (tlsStatus == "" && entry.AutoTLS) {
			tlsMode = "auto_tls"
		}
		var plan RoutePlanResponse
		if merr := s.callModule(ctx, "/v1/plan-route", RoutePlanRequest{
			Action: "upsert", RouteID: routeID, ProjectID: cleanProj,
			Domain: entry.Domain, PathPrefix: "/", UpstreamService: svcID,
			UpstreamPort: entry.Port, TLSMode: tlsMode,
		}, &plan, DefaultPlanTimeout); merr != nil {
			s.appendAudit(ctx, cleanActor, "edge.legacy_domains.imported", cleanProj, "error", cleanProj, "legacy Domains.json import aborted mid-loop", map[string]any{
				"imported": res.Imported, "skipped": res.Skipped, "source_file": res.SourceFile,
			})
			return res, merr
		}
		if !plan.Valid || plan.NormalizedRoute == nil {
			res.Skipped++
			continue
		}
		nr := *plan.NormalizedRoute
		rec := store.EdgeRouteRecord{
			ID: nr.RouteID, TenantID: "default", ProjectID: nr.ProjectID,
			NodeID: "local-node", Domain: nr.Domain, PathPrefix: nr.PathPrefix,
			UpstreamService: nr.UpstreamService, UpstreamPort: nr.UpstreamPort,
			TLSMode: nr.TLSMode, StripPrefix: nr.StripPrefix,
			AutonomyTier:  defaultStr(plan.RequiredAutonomyTier, AutonomyTier2WorkspaceJail),
			PlanSHA256:    plan.PlanSHA256,
			CurrentStatus: "disabled", StatusReason: "imported_shadow_only",
			Source: "legacy_import", CreatedAt: now, UpdatedAt: now,
		}
		if _, cerr := s.store.CommitEdgeRouteTx(ctx, rec, nil); cerr != nil {
			if isConflictErr(cerr) {
				res.Skipped++
				continue
			}
			return res, cerr
		}
		res.Imported++
	}

	s.appendAudit(ctx, cleanActor, "edge.legacy_domains.imported", cleanProj, "success", cleanProj, "legacy Domains.json imported as shadow routes", map[string]any{
		"imported": res.Imported, "skipped": res.Skipped, "source_file": res.SourceFile,
	})
	return res, nil
}
