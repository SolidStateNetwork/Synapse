package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type resourceSpec struct {
	fileName string
	label    string
	mimeType string
}

var allowlistedResources = []resourceSpec{
	{fileName: "Architecture.md", label: "Architecture.md (System Blueprint & Mermaid Topology)", mimeType: "text/markdown"},
	{fileName: "Memory.md", label: "Memory.md (Blackbox [BB-XXX] Engineering Journal)", mimeType: "text/markdown"},
	{fileName: "Milestones.md", label: "Milestones.md (Project Roadmap & Phases)", mimeType: "text/markdown"},
	{fileName: "AGENTS.md", label: "AGENTS.md (5-Step SolidState AI Governance)", mimeType: "text/markdown"},
	{fileName: "State.json", label: "State.json (Live Peers, Services & Telemetry)", mimeType: "application/json"},
	{fileName: "Audit.jsonl", label: "Audit.jsonl (Immutable Security & Tool Trail)", mimeType: "application/json"},
}

func lookupResourceSpec(fileName string) (resourceSpec, bool) {
	for _, r := range allowlistedResources {
		if r.fileName == fileName {
			return r, true
		}
	}
	return resourceSpec{}, false
}

func (s *Server) handleResourcesList(caller Caller, id any, rawParams json.RawMessage) *Response {
	if !HasScope(caller.Scopes, ScopeRead) {
		return errorResponse(id, CodeForbidden, "MCP caller lacks required 'read' scope")
	}
	projectID := caller.ProjectID
	if len(bytes.TrimSpace(rawParams)) > 0 {
		var params struct {
			ProjectID string         `json:"project_id"`
			Cursor    string         `json:"cursor,omitempty"`
			Meta      map[string]any `json:"_meta,omitempty"`
		}
		if err := decodeStrictJSON(rawParams, &params); err != nil {
			return errorResponse(id, CodeInvalidParams, "invalid resources/list params")
		}
		if strings.TrimSpace(params.ProjectID) != "" {
			projectID = params.ProjectID
		}
	}
	if strings.TrimSpace(projectID) == "" {
		projectID = DefaultProjectID
	}
	if err := ValidateProjectID(projectID); err != nil {
		return errorResponse(id, CodeInvalidParams, "invalid project_id")
	}

	defs := make([]ResourceDefinition, 0, len(allowlistedResources))
	for _, r := range allowlistedResources {
		defs = append(defs, ResourceDefinition{
			URI:      "synapse://" + projectID + "/" + r.fileName,
			Name:     r.label,
			MimeType: r.mimeType,
		})
	}
	return okResponse(id, map[string]any{"resources": defs}, false)
}

func (s *Server) handleResourcesRead(ctx context.Context, caller Caller, id any, rawParams json.RawMessage) *Response {
	if !HasScope(caller.Scopes, ScopeRead) {
		return errorResponse(id, CodeForbidden, "MCP caller lacks required 'read' scope")
	}
	var params struct {
		URI  string         `json:"uri"`
		Meta map[string]any `json:"_meta,omitempty"`
	}
	if err := decodeStrictJSON(rawParams, &params); err != nil {
		return errorResponse(id, CodeInvalidParams, "invalid resources/read params")
	}
	projectID, fileName, mimeType, err := parseResourceURI(params.URI)
	if err != nil {
		return errorResponse(id, CodeInvalidParams, "invalid or disallowed MCP resource URI")
	}

	knownSecrets, secretErr := s.resolveKnownSecrets(ctx)
	if secretErr != nil {
		return errorResponse(id, CodeInternalError, "failed to load secret scrubbing context")
	}
	text, err := s.readResourceText(ctx, projectID, fileName, knownSecrets)
	if errors.Is(err, ErrInvalidParams) {
		return errorResponse(id, CodeInvalidParams, "resource path rejected by symlink or size guard")
	}
	if err != nil {
		return errorResponse(id, CodeInternalError, "failed to read MCP resource")
	}

	return okResponse(id, map[string]any{
		"contents": []ResourceContents{{
			URI:      params.URI,
			MimeType: mimeType,
			Text:     text,
		}},
	}, false)
}

func parseResourceURI(uri string) (string, string, string, error) {
	if !strings.HasPrefix(uri, "synapse://") || hasControlChar(uri) {
		return "", "", "", ErrInvalidParams
	}
	if strings.ContainsAny(uri, `\?#`) {
		return "", "", "", ErrInvalidParams
	}
	rest := strings.TrimPrefix(uri, "synapse://")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return "", "", "", ErrInvalidParams
	}
	projectID, fileName := parts[0], parts[1]
	if err := ValidateProjectID(projectID); err != nil {
		return "", "", "", ErrInvalidParams
	}
	spec, ok := lookupResourceSpec(fileName)
	if !ok {
		return "", "", "", ErrInvalidParams
	}
	return projectID, spec.fileName, spec.mimeType, nil
}

func readJailedProjectFile(dataDir, projectID, fileName string) ([]byte, bool, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, false, nil
	}
	if err := ValidateProjectID(projectID); err != nil {
		return nil, false, ErrInvalidParams
	}
	if _, ok := lookupResourceSpec(fileName); !ok {
		return nil, false, ErrInvalidParams
	}

	cleanRoot := filepath.Clean(dataDir)
	projectsRoot := filepath.Join(cleanRoot, "projects")
	projDir := filepath.Join(projectsRoot, projectID)
	targetPath := filepath.Join(projDir, fileName)

	rel, err := filepath.Rel(projectsRoot, targetPath)
	if err != nil || rel != filepath.Join(projectID, fileName) {
		return nil, false, ErrInvalidParams
	}

	for _, p := range []string{cleanRoot, projectsRoot, projDir} {
		info, lErr := os.Lstat(p)
		if errors.Is(lErr, os.ErrNotExist) {
			return nil, false, nil
		}
		if lErr != nil {
			return nil, false, lErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, false, ErrInvalidParams
		}
		if !info.IsDir() {
			return nil, false, ErrInvalidParams
		}
	}

	info, err := os.Lstat(targetPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > MaxResourceBytes {
		return nil, false, ErrInvalidParams
	}

	f, err := os.Open(targetPath)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() || st.Size() > MaxResourceBytes {
		return nil, false, ErrInvalidParams
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxResourceBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(raw) > MaxResourceBytes {
		return nil, false, ErrInvalidParams
	}
	return raw, true, nil
}

func (s *Server) readResourceText(ctx context.Context, projectID, fileName string, knownSecrets []string) (string, error) {
	raw, exists, err := readJailedProjectFile(s.dataDir, projectID, fileName)
	if err != nil {
		return "", err
	}

	switch fileName {
	case "State.json":
		return s.buildSanitizedStateJSON(ctx, projectID, raw, exists, knownSecrets), nil
	case "Audit.jsonl":
		return s.buildSanitizedAuditJSON(ctx, raw, exists, knownSecrets), nil
	default:
		if !exists {
			return "", nil
		}
		scrubbed, _ := ScrubText(string(raw), knownSecrets)
		return scrubbed, nil
	}
}

func (s *Server) buildSanitizedStateJSON(ctx context.Context, projectID string, raw []byte, exists bool, knownSecrets []string) string {
	stateMap := map[string]any{
		"project_id":          projectID,
		"visibility":          "private",
		"source":              "go-core",
		"assigned_nodes":      []any{},
		"registered_services": []any{},
		"active_cartridges":   []any{},
	}
	if exists {
		var parsed map[string]any
		if json.Unmarshal(bytes.TrimSpace(raw), &parsed) == nil && parsed != nil {
			delete(parsed, "mcp_api_keys")
			delete(parsed, "secrets")
			stateMap = parsed
			stateMap["project_id"] = projectID
		}
	} else if s.projects != nil {
		if list, err := s.projects.List(ctx); err == nil {
			for _, p := range list {
				if p.ID == projectID {
					stateMap["name"] = p.Name
					stateMap["description"] = p.Description
					stateMap["source"] = p.Source
					break
				}
			}
		}
	}
	clean := ScrubValue(stateMap, knownSecrets)
	out, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(out)
}

func (s *Server) buildSanitizedAuditJSON(ctx context.Context, raw []byte, exists bool, knownSecrets []string) string {
	records := []any{}
	if exists {
		lines := strings.Split(string(raw), "\n")
		for i := len(lines) - 1; i >= 0 && len(records) < 50; i-- {
			line := strings.TrimSpace(lines[i])
			if line == "" {
				continue
			}
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) == nil && entry != nil {
				records = append(records, ScrubValue(entry, knownSecrets))
			}
		}
	} else if s.audit != nil {
		if list, err := s.audit.List(ctx, 50); err == nil {
			for _, e := range list {
				records = append(records, ScrubValue(e, knownSecrets))
			}
		}
	}
	out, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return "[]"
	}
	return string(out)
}
