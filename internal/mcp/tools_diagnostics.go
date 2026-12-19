package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) toolCoreGetNodeTelemetryHistory(ctx context.Context, _ Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "node_id"); err != nil {
		return nil, true, err
	}
	nodeID, err := optionalStringArg(args, "node_id")
	if err != nil {
		return nil, true, err
	}
	if nodeID != "" && !healthsvc.ValidNodeID(nodeID) {
		return nil, true, ErrInvalidParams
	}
	if nodeID == "" && s.health != nil {
		if hosts, hErr := s.health.LatestHosts(ctx); hErr == nil && len(hosts) > 0 {
			nodeID = hosts[0].NodeID
		}
	}
	samples := []store.HostMetric{}
	if nodeID != "" {
		if s.health != nil {
			if rows, rErr := s.health.HostMetrics(ctx, nodeID, maxTelemetryRows); rErr == nil && rows != nil {
				samples = rows
			}
		} else if s.store != nil {
			if rows, rErr := s.store.ListHostMetrics(ctx, nodeID, maxTelemetryRows); rErr == nil && rows != nil {
				samples = rows
			}
		}
	}
	return map[string]any{
		"node_id":      nodeID,
		"sample_count": len(samples),
		"max_samples":  maxTelemetryRows,
		"samples":      samples,
	}, false, nil
}

func (s *Server) toolCoreSystemOTAStatus(ctx context.Context, _ Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "inspect_nodes"); err != nil {
		return nil, true, err
	}
	inspectNodes, err := optionalBoolArg(args, "inspect_nodes")
	if err != nil {
		return nil, true, err
	}
	binDigest := "unavailable"
	if exe, eErr := os.Executable(); eErr == nil {
		if f, oErr := os.Open(exe); oErr == nil {
			h := sha256.New()
			if _, cErr := io.Copy(h, io.LimitReader(f, 128<<20)); cErr == nil {
				binDigest = hex.EncodeToString(h.Sum(nil))
			}
			_ = f.Close()
		}
	}
	mods := []map[string]any{}
	if s.modules != nil {
		for _, m := range s.modules.ListModules(ctx) {
			mods = append(mods, map[string]any{"name": m.Name, "version": m.Version, "status": m.Status, "circuit_state": m.CircuitState})
		}
	} else if s.store != nil {
		if list, lErr := s.store.ListModuleStates(ctx); lErr == nil {
			for _, m := range list {
				mods = append(mods, map[string]any{"name": m.Name, "version": m.Version, "status": m.Status, "circuit_state": m.CircuitState})
			}
		}
	}
	out := map[string]any{
		"version":       s.version,
		"go_version":    runtime.Version(),
		"os_arch":       runtime.GOOS + "/" + runtime.GOARCH,
		"binary_sha256": binDigest,
		"modules":       mods,
		"checked_at":    s.clock().UTC().Format(time.RFC3339),
	}
	if inspectNodes {
		nodesOut := []map[string]any{}
		if s.nodes != nil {
			for _, n := range s.nodes.SnapshotNodes() {
				nodesOut = append(nodesOut, map[string]any{"node_id": n.NodeID, "tier": string(n.Tier), "online": n.Online})
			}
		} else if s.health != nil {
			if hosts, hErr := s.health.LatestHosts(ctx); hErr == nil {
				for _, h := range hosts {
					nodesOut = append(nodesOut, map[string]any{"node_id": h.NodeID, "online": h.Online, "os_arch": h.OSArch})
				}
			}
		}
		out["nodes"] = nodesOut
	}
	return out, false, nil
}

func (s *Server) toolCorePlatformSelfTest(ctx context.Context, _ Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "action", "enabled"); err != nil {
		return nil, true, err
	}
	action, err := optionalStringArg(args, "action")
	if err != nil {
		return nil, true, err
	}
	if action == "toggle_debug" {
		return nil, true, ErrForbiddenScope
	}
	if action != "self_test" {
		return nil, true, ErrInvalidParams
	}

	type checkItem struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Status    string `json:"status"`
		LatencyMS int64  `json:"latency_ms"`
		Detail    string `json:"detail"`
	}
	checks := make([]checkItem, 0, 6)
	failCount := 0
	addCheck := func(id, name, status, detail string, start time.Time) {
		if status == "FAIL" {
			failCount++
		}
		checks = append(checks, checkItem{ID: id, Name: name, Status: status, LatencyMS: time.Since(start).Milliseconds(), Detail: detail})
	}

	// 1. sqlite_store
	t0 := time.Now()
	if s.store != nil {
		var integrity string
		var schemaVer int
		e1 := s.store.ReaderDB().QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&integrity)
		e2 := s.store.ReaderDB().QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&schemaVer)
		if e1 == nil && e2 == nil && strings.EqualFold(strings.TrimSpace(integrity), "ok") {
			addCheck("sqlite_store", "SQLite WAL Store & Migrations", "PASS", fmt.Sprintf("quick_check=ok, schema_version=%d", schemaVer), t0)
		} else {
			addCheck("sqlite_store", "SQLite WAL Store & Migrations", "FAIL", "sqlite integrity check failed", t0)
		}
	} else {
		addCheck("sqlite_store", "SQLite WAL Store & Migrations", "WARN", "store not wired", t0)
	}

	// 2. audit_chain
	t1 := time.Now()
	if s.audit != nil {
		if rep, verErr := s.audit.Verify(ctx); verErr == nil && rep != nil && rep.Valid {
			addCheck("audit_chain", "SHA-256 Hash-Chained Audit Log", "PASS", fmt.Sprintf("chain valid (%d entries)", rep.TotalEntries), t1)
		} else {
			addCheck("audit_chain", "SHA-256 Hash-Chained Audit Log", "FAIL", "audit chain verification failed", t1)
		}
	} else {
		addCheck("audit_chain", "SHA-256 Hash-Chained Audit Log", "WARN", "audit logger not wired", t1)
	}

	// 3. vault_metadata (strictly read-only, zero test writes)
	t2 := time.Now()
	if s.secrets != nil && s.store != nil {
		if scopes, scErr := s.store.ListVaultScopesByPurpose(ctx, PurposeProjectSecrets); scErr == nil {
			addCheck("vault_metadata", "Vault Read-Only Metadata", "PASS", fmt.Sprintf("project-secret scopes accessible (%d)", len(scopes)), t2)
		} else {
			addCheck("vault_metadata", "Vault Read-Only Metadata", "FAIL", "vault scope lookup failed", t2)
		}
	} else {
		addCheck("vault_metadata", "Vault Read-Only Metadata", "WARN", "vault not wired", t2)
	}

	// 4. module_supervisor
	t3 := time.Now()
	var modStates []store.ModuleStateRecord
	if s.modules != nil {
		modStates = s.modules.ListModules(ctx)
	} else if s.store != nil {
		modStates, _ = s.store.ListModuleStates(ctx)
	}
	unhealthy := 0
	for _, m := range modStates {
		if m.Status == modules.StatusFailed || m.Status == modules.StatusCircuitOpen || m.CircuitState == "open" {
			unhealthy++
		}
	}
	if unhealthy > 0 {
		addCheck("module_supervisor", "Module Supervisor (module.v1)", "WARN", fmt.Sprintf("registered=%d, unhealthy=%d", len(modStates), unhealthy), t3)
	} else {
		addCheck("module_supervisor", "Module Supervisor (module.v1)", "PASS", fmt.Sprintf("registered=%d, unhealthy=0", len(modStates)), t3)
	}

	// 5. outbox_and_jobs
	t4 := time.Now()
	failedJobs, deadLetters := 0, 0
	if s.jobs != nil {
		if st, stErr := s.jobs.Stats(ctx); stErr == nil {
			failedJobs = st.Failed + st.DeadLetter
		}
	}
	if s.store != nil {
		_ = s.store.ReaderDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM event_deliveries WHERE status = 'dead_letter'`).Scan(&deadLetters)
	}
	if failedJobs+deadLetters > 0 {
		addCheck("outbox_and_jobs", "Event Outbox & Job Queue", "WARN", fmt.Sprintf("failed_jobs=%d, dead_letters=%d", failedJobs, deadLetters), t4)
	} else {
		addCheck("outbox_and_jobs", "Event Outbox & Job Queue", "PASS", "failed_jobs=0, dead_letters=0", t4)
	}

	// 6. gateway_and_nodes
	t5 := time.Now()
	switch {
	case s.gateway != nil:
		conf, reach, count, errClass := s.gateway.ProbeCoreGateway(ctx)
		if conf && reach {
			addCheck("gateway_and_nodes", "Core Gateway & Node Hub", "PASS", fmt.Sprintf("gateway reachable (%d nodes)", count), t5)
		} else if conf {
			addCheck("gateway_and_nodes", "Core Gateway & Node Hub", "WARN", fmt.Sprintf("gateway offline (error_class=%s)", errClass), t5)
		} else {
			addCheck("gateway_and_nodes", "Core Gateway & Node Hub", "PASS", "standalone mode (no external gateway configured)", t5)
		}
	case s.nodes != nil:
		var snap []hub.NodeSummary = s.nodes.SnapshotNodes()
		addCheck("gateway_and_nodes", "Core Gateway & Node Hub", "PASS", fmt.Sprintf("local hub active (%d live nodes)", len(snap)), t5)
	default:
		addCheck("gateway_and_nodes", "Core Gateway & Node Hub", "WARN", "node hub not wired", t5)
	}

	return map[string]any{
		"ok":         true,
		"version":    s.version,
		"all_passed": failCount == 0,
		"checks":     checks,
	}, false, nil
}

func (s *Server) toolCoreTailServiceLogs(ctx context.Context, _ Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "service_id", "port", "node_id", "container_name", "unit_name", "lines"); err != nil {
		return nil, true, err
	}
	serviceID, err := optionalStringArg(args, "service_id")
	if err != nil {
		return nil, true, err
	}
	container, err := optionalStringArg(args, "container_name")
	if err != nil {
		return nil, true, err
	}
	unit, err := optionalStringArg(args, "unit_name")
	if err != nil {
		return nil, true, err
	}
	nodeID, err := optionalStringArg(args, "node_id")
	if err != nil {
		return nil, true, err
	}
	port, err := optionalIntArg(args, "port", 0, 0, 65535)
	if err != nil {
		return nil, true, err
	}
	lines, err := optionalIntArg(args, "lines", defaultTailLines, 1, maxTailLines)
	if err != nil {
		return nil, true, err
	}

	source, target := resolveLogTarget(serviceID, container, unit)
	if s.logs != nil && s.logs.ModuleAvailable(ctx) && target != "" {
		res, qErr := s.logs.Query(ctx, logsvc.QueryInput{Source: source, Target: target, Limit: lines})
		if qErr == nil {
			errLines := []string{}
			for _, e := range res.Entries {
				if strings.EqualFold(e.Level, "error") || strings.Contains(strings.ToUpper(e.Message), "ERROR") {
					errLines = append(errLines, e.Message)
				}
			}
			return map[string]any{
				"ok":               res.OK,
				"module_available": true,
				"source":           source,
				"target":           target,
				"node_id":          nodeID,
				"port":             port,
				"entries":          res.Entries,
				"detected_errors":  errLines,
				"truncated":        res.Truncated,
				"error_class":      res.ErrorClass,
			}, !res.OK, nil
		}
	}

	entries, errLines := readWorkspaceLogTail(s.dataDir, target, lines)
	return map[string]any{
		"ok":               true,
		"module_available": false,
		"source":           source,
		"target":           target,
		"node_id":          nodeID,
		"port":             port,
		"entries":          entries,
		"detected_errors":  errLines,
	}, false, nil
}

func resolveLogTarget(serviceID, container, unit string) (string, string) {
	if container != "" {
		return logsvc.SourceDocker, container
	}
	if unit != "" {
		return logsvc.SourceJournald, unit
	}
	return logsvc.SourceWorkspace, serviceID
}

func readWorkspaceLogTail(dataDir, target string, lines int) ([]map[string]any, []string) {
	entries := []map[string]any{}
	detected := []string{}
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(target) == "" {
		return entries, detected
	}
	full, ok := resolveContainedWorkspacePath(dataDir, target)
	if !ok {
		return entries, detected
	}
	info, err := os.Lstat(full)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > MaxResourceBytes {
		return entries, detected
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return entries, detected
	}
	split := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	start := len(split) - lines
	if start < 0 {
		start = 0
	}
	for _, line := range split[start:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		entries = append(entries, map[string]any{"message": line})
		if strings.Contains(strings.ToUpper(line), "ERROR") || strings.Contains(strings.ToUpper(line), "FATAL") {
			detected = append(detected, line)
		}
	}
	return entries, detected
}

func resolveContainedWorkspacePath(dataDir, relTarget string) (string, bool) {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relTarget)))
	if clean == "." || clean == "" || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", false
	}
	root := filepath.Join(filepath.Clean(dataDir), "workspaces")
	full := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, full)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", false
	}
	if _, ok := isSymlinkInChain(root, full); ok {
		return "", false
	}
	return full, true
}

func isSymlinkInChain(root, target string) (string, bool) {
	cur := filepath.Clean(target)
	rootClean := filepath.Clean(root)
	for {
		info, err := os.Lstat(cur)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return cur, true
		}
		if cur == rootClean {
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}
