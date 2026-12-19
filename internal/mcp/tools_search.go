package mcp

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
)

const maxSearchMatches = 50

func (s *Server) listCartridgeNames() []map[string]any {
	out := []map[string]any{}
	if strings.TrimSpace(s.dataDir) != "" {
		cartDir := filepath.Join(filepath.Clean(s.dataDir), "cartridges")
		if info, err := os.Lstat(cartDir); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if entries, rErr := os.ReadDir(cartDir); rErr == nil {
				for _, e := range entries {
					if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
						continue
					}
					id := strings.TrimSuffix(e.Name(), ".md")
					out = append(out, map[string]any{"id": id, "name": id, "category": "custom"})
				}
			}
		}
	}
	return out
}

func (s *Server) toolCoreVaultSearch(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "query", "scope", "project_id"); err != nil {
		return nil, true, err
	}
	projectID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	query, err := optionalStringArg(args, "query")
	if err != nil {
		return nil, true, err
	}
	if len([]rune(query)) > 256 {
		return nil, true, ErrInvalidParams
	}
	scope, err := optionalStringArg(args, "scope")
	if err != nil {
		return nil, true, err
	}
	if scope == "" {
		scope = "all"
	}
	scope = strings.ToLower(scope)
	switch scope {
	case "all", "architecture", "memory", "milestones", "agents", "services", "audit", "cartridges":
	default:
		return nil, true, ErrInvalidParams
	}

	knownSecrets, err := s.resolveKnownSecrets(ctx)
	if err != nil {
		return nil, true, err
	}
	readDoc := func(name string) string {
		txt, _ := s.readResourceText(ctx, projectID, name, knownSecrets)
		return txt
	}
	stateText := readDoc("State.json")
	var stateObj map[string]any
	_ = json.Unmarshal([]byte(stateText), &stateObj)
	if stateObj == nil {
		stateObj = map[string]any{}
	}

	res := map[string]any{
		"project_id": projectID,
		"query":      displayQuery(query),
		"scope":      scope,
	}
	if scope == "all" || scope == "services" {
		res["registered_services"] = filterJSONSlice(stateObj["registered_services"], query)
		res["assigned_nodes"] = stateObj["assigned_nodes"]
		res["secret_keys_available"] = s.collectSecretKeyNames(ctx, projectID)
	}
	if scope == "all" || scope == "architecture" {
		res["architecture_matches"] = filterDocLines(readDoc("Architecture.md"), query)
	}
	if scope == "all" || scope == "memory" {
		res["memory_matches"] = filterDocLines(readDoc("Memory.md"), query)
	}
	if scope == "all" || scope == "milestones" {
		res["milestones_matches"] = filterDocLines(readDoc("Milestones.md"), query)
	}
	if scope == "all" || scope == "agents" {
		res["agents_matches"] = filterDocLines(readDoc("AGENTS.md"), query)
	}
	if scope == "all" || scope == "audit" {
		auditText := readDoc("Audit.jsonl")
		var entries []map[string]any
		_ = json.Unmarshal([]byte(auditText), &entries)
		matches := []map[string]any{}
		qLower := strings.ToLower(query)
		for _, e := range entries {
			if len(matches) >= 15 {
				break
			}
			b, _ := json.Marshal(e)
			if query == "" || strings.Contains(strings.ToLower(string(b)), qLower) {
				matches = append(matches, e)
			}
		}
		res["recent_audit_matches"] = matches
	}
	if scope == "all" || scope == "cartridges" {
		res["active_cartridges"] = stateObj["active_cartridges"]
		res["available_cartridges"] = s.listCartridgeNames()
	}
	return res, false, nil
}

func displayQuery(q string) string {
	if q == "" {
		return "*"
	}
	return q
}

func filterJSONSlice(raw any, query string) []any {
	items, ok := raw.([]any)
	if !ok {
		return []any{}
	}
	if query == "" {
		return items
	}
	qLower := strings.ToLower(query)
	out := []any{}
	for _, it := range items {
		b, _ := json.Marshal(it)
		if strings.Contains(strings.ToLower(string(b)), qLower) {
			out = append(out, it)
		}
	}
	return out
}

func filterDocLines(doc, query string) []string {
	if doc == "" {
		return []string{}
	}
	lines := strings.Split(doc, "\n")
	if query == "" {
		if len(lines) > 60 {
			return lines[:60]
		}
		return lines
	}
	rx, err := regexp.Compile("(?i)" + query)
	if err != nil {
		rx = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	}
	matches := []string{}
	for i, line := range lines {
		if rx.MatchString(line) {
			matches = append(matches, line)
			if len(matches) >= 30 {
				break
			}
		}
		_ = i
	}
	return matches
}

func (s *Server) toolNodeDeepSearch(ctx context.Context, _ Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "node_id", "search_mode", "query", "target_dir", "file_glob", "context_lines"); err != nil {
		return nil, true, err
	}
	nodeID, err := optionalStringArg(args, "node_id")
	if err != nil || !healthsvc.ValidNodeID(nodeID) {
		return nil, true, ErrInvalidParams
	}
	mode, err := optionalStringArg(args, "search_mode")
	if err != nil {
		return nil, true, err
	}
	switch mode {
	case "content_grep", "file_find", "log_scan", "process_and_port_map", "sqlite_inspect", "security_forensics":
	default:
		return nil, true, ErrInvalidParams
	}
	query, err := optionalStringArg(args, "query")
	if err != nil || len([]rune(query)) > 256 {
		return nil, true, ErrInvalidParams
	}
	fileGlob, err := optionalStringArg(args, "file_glob")
	if err != nil {
		return nil, true, ErrInvalidParams
	}
	targetDir, err := optionalStringArg(args, "target_dir")
	if err != nil {
		return nil, true, err
	}
	ctxLines, err := optionalIntArg(args, "context_lines", 2, 0, 10)
	if err != nil {
		return nil, true, err
	}

	wsRoot := ""
	if strings.TrimSpace(s.dataDir) != "" {
		wsRoot = filepath.Join(filepath.Clean(s.dataDir), "workspaces")
	}
	scanRoot := wsRoot
	if targetDir != "" {
		resolved, ok := resolveContainedWorkspacePath(s.dataDir, targetDir)
		if !ok {
			return nil, true, ErrInvalidParams
		}
		scanRoot = resolved
	}

	knownSecrets, err := s.resolveKnownSecrets(ctx)
	if err != nil {
		return nil, true, err
	}

	switch mode {
	case "content_grep", "log_scan":
		return map[string]any{
			"node_id":     nodeID,
			"search_mode": mode,
			"query":       displayQuery(query),
			"matches":     searchWorkspaceLines(wsRoot, scanRoot, query, fileGlob, mode == "log_scan", ctxLines, knownSecrets),
		}, false, nil
	case "file_find":
		return map[string]any{
			"node_id":     nodeID,
			"search_mode": mode,
			"files":       findWorkspaceFiles(wsRoot, scanRoot, query, fileGlob),
		}, false, nil
	case "process_and_port_map":
		return s.deepSearchProcessMap(ctx, nodeID), false, nil
	case "sqlite_inspect":
		return s.deepSearchSQLiteInspect(ctx, nodeID), false, nil
	default:
		return s.deepSearchSecurityForensics(ctx, nodeID), false, nil
	}
}

func shouldSkipSearchPath(name string) bool {
	lower := strings.ToLower(name)
	return name == ".git" || name == "node_modules" || name == ".next" ||
		strings.HasPrefix(lower, ".synapse-") || strings.HasPrefix(lower, "secrets.enc")
}

func searchWorkspaceLines(wsRoot, scanRoot, query, fileGlob string, logsOnly bool, ctxLines int, knownSecrets []string) []map[string]any {
	matches := []map[string]any{}
	if scanRoot == "" {
		return matches
	}
	info, err := os.Lstat(scanRoot)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return matches
	}
	pat := query
	if pat == "" && logsOnly {
		pat = "error|warn|fatal|panic|critical"
	}
	rx, err := regexp.Compile("(?i)" + pat)
	if err != nil {
		rx = regexp.MustCompile("(?i)" + regexp.QuoteMeta(pat))
	}

	_ = filepath.WalkDir(scanRoot, func(path string, d os.DirEntry, wErr error) error {
		if wErr != nil || len(matches) >= maxSearchMatches {
			return filepath.SkipAll
		}
		if d.Type()&os.ModeSymlink != 0 || shouldSkipSearchPath(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if logsOnly && !strings.HasSuffix(strings.ToLower(d.Name()), ".log") {
			return nil
		}
		if fileGlob != "" {
			if matched, _ := filepath.Match(fileGlob, d.Name()); !matched {
				return nil
			}
		}
		fInfo, fErr := d.Info()
		if fErr != nil || !fInfo.Mode().IsRegular() || fInfo.Size() > MaxResourceBytes {
			return nil
		}
		raw, rErr := readBoundedFile(path, MaxResourceBytes)
		if rErr != nil {
			return nil
		}
		scrubbed, _ := ScrubText(string(raw), knownSecrets)
		rel, _ := filepath.Rel(wsRoot, path)
		lines := strings.Split(scrubbed, "\n")
		for idx, line := range lines {
			if pat == "" || rx.MatchString(line) {
				start := idx - ctxLines
				if start < 0 {
					start = 0
				}
				end := idx + ctxLines + 1
				if end > len(lines) {
					end = len(lines)
				}
				matches = append(matches, map[string]any{
					"file":    filepath.ToSlash(rel),
					"line":    idx + 1,
					"snippet": strings.Join(lines[start:end], "\n"),
				})
				if len(matches) >= maxSearchMatches {
					break
				}
			}
		}
		return nil
	})
	return matches
}

func findWorkspaceFiles(wsRoot, scanRoot, query, fileGlob string) []map[string]any {
	files := []map[string]any{}
	if scanRoot == "" {
		return files
	}
	info, err := os.Lstat(scanRoot)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return files
	}
	qLower := strings.ToLower(query)
	_ = filepath.WalkDir(scanRoot, func(path string, d os.DirEntry, wErr error) error {
		if wErr != nil || len(files) >= maxSearchMatches {
			return filepath.SkipAll
		}
		if d.Type()&os.ModeSymlink != 0 || shouldSkipSearchPath(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if fileGlob != "" {
			if matched, _ := filepath.Match(fileGlob, d.Name()); !matched {
				return nil
			}
		}
		rel, _ := filepath.Rel(wsRoot, path)
		relSlash := filepath.ToSlash(rel)
		if qLower != "" && !strings.Contains(strings.ToLower(relSlash), qLower) {
			return nil
		}
		fInfo, fErr := d.Info()
		if fErr != nil || !fInfo.Mode().IsRegular() {
			return nil
		}
		files = append(files, map[string]any{
			"path": relSlash,
			"size": fInfo.Size(),
			"mode": fInfo.Mode().Perm().String(),
		})
		return nil
	})
	return files
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit))
}

func (s *Server) deepSearchProcessMap(ctx context.Context, nodeID string) map[string]any {
	hosts := []any{}
	if s.health != nil {
		if list, err := s.health.LatestHosts(ctx); err == nil {
			for _, h := range list {
				if h.NodeID == nodeID {
					hosts = append(hosts, h)
				}
			}
		}
	}
	mods := []map[string]any{}
	if s.modules != nil {
		for _, m := range s.modules.ListModules(ctx) {
			mods = append(mods, map[string]any{"name": m.Name, "status": m.Status, "circuit_state": m.CircuitState})
		}
	}
	return map[string]any{"node_id": nodeID, "search_mode": "process_and_port_map", "host_telemetry": hosts, "modules": mods}
}

func (s *Server) deepSearchSQLiteInspect(ctx context.Context, nodeID string) map[string]any {
	tables := []string{}
	integrity := "unavailable"
	if s.store != nil {
		_ = s.store.ReaderDB().QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&integrity)
		rows, err := s.store.ReaderDB().QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
		if err == nil {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var name string
				if rows.Scan(&name) == nil {
					lower := strings.ToLower(name)
					if strings.Contains(lower, "vault") || strings.Contains(lower, "session") || strings.Contains(lower, "mcp_key") || strings.Contains(lower, "user") {
						continue
					}
					tables = append(tables, name)
				}
			}
		}
	}
	sort.Strings(tables)
	return map[string]any{"node_id": nodeID, "search_mode": "sqlite_inspect", "integrity": integrity, "non_sensitive_tables": tables}
}

func (s *Server) deepSearchSecurityForensics(ctx context.Context, nodeID string) map[string]any {
	auditOK := false
	auditTotal := 0
	if s.audit != nil {
		if rep, err := s.audit.Verify(ctx); err == nil && rep != nil {
			auditOK = rep.Valid
			auditTotal = rep.TotalEntries
		}
	}
	return map[string]any{
		"node_id":             nodeID,
		"search_mode":         "security_forensics",
		"audit_chain_valid":   auditOK,
		"audit_entries_total": auditTotal,
		"note":                "Read-only Go Core posture check; no host secrets or raw paths exported.",
	}
}
