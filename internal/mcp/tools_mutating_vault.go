package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

func (s *Server) registerVaultMutatingTools() {
	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_update_brain_doc",
		Description: "Updates project documentation in the 4-Document Brain Vault Lexicon (Architecture.md, Memory.md, Milestones.md, AGENTS.md) with Zero-Secret sanitization.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"mode"},
			"properties": map[string]any{
				"document":       map[string]any{"type": "string", "enum": []string{"Architecture.md", "Memory.md", "Milestones.md", "AGENTS.md"}},
				"mode":           map[string]any{"type": "string", "enum": []string{"replace_section", "append", "overwrite_full", "overwrite", "sync_lexicon_to_node"}},
				"section_header": map[string]any{"type": "string"},
				"content":        map[string]any{"type": "string"},
				"node_id":        map[string]any{"type": "string"},
			},
		},
		Annotations: ToolAnnotations{Title: "Update Brain Lexicon Document", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false},
	}, ScopeExecute, s.toolCoreUpdateBrainDoc)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_manage_cartridges",
		Description: "Lists, toggles, activates, or deactivates modular AI Rule Cartridges on the active project.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":       map[string]any{"type": "string", "enum": []string{"list", "toggle", "activate", "deactivate"}},
				"cartridge_id": map[string]any{"type": "string"},
			},
		},
		Annotations: ToolAnnotations{Title: "Manage Modular AI Rule Cartridges", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false},
	}, ScopeExecute, s.toolCoreManageCartridges)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_manage_secret",
		Description: "Generates or stores a secret inside the encrypted Core Vault without exposing plaintext in logs or LLM context.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action", "key"},
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"generate_random", "set_value", "set", "delete", "list"}},
				"key":    map[string]any{"type": "string"},
				"value":  map[string]any{"type": "string"},
				"length": map[string]any{"type": "integer", "default": 32},
			},
		},
		Annotations: ToolAnnotations{Title: "Manage AES-256-GCM Encrypted Secrets", ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: true, OpenWorldHint: false},
	}, ScopeAdmin, s.toolCoreManageSecret)
}

func (s *Server) toolCoreUpdateBrainDoc(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	mode, err := optionalStringArg(args, "mode")
	if err != nil || mode == "" {
		return nil, true, ErrInvalidParams
	}
	if mode == "sync_lexicon_to_node" {
		return s.invokeBridge(ctx, caller, "core_update_brain_doc", "P6", args)
	}
	doc, err := optionalStringArg(args, "document")
	if err != nil || !slices.Contains([]string{"Architecture.md", "Memory.md", "Milestones.md", "AGENTS.md"}, doc) {
		return nil, true, ErrInvalidParams
	}
	projID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	rawContent, _ := args["content"].(string)
	knownSecrets, _ := s.resolveKnownSecrets(ctx)
	cleanContent, _ := ScrubText(rawContent, knownSecrets)

	var finalText string
	switch mode {
	case "overwrite", "overwrite_full":
		finalText = cleanContent
	case "append":
		existing, _, rErr := readJailedProjectFile(s.dataDir, projID, doc)
		if rErr != nil {
			return nil, true, rErr
		}
		finalText = string(existing) + "\n" + cleanContent
	case "replace_section":
		header, _ := optionalStringArg(args, "section_header")
		existing, _, rErr := readJailedProjectFile(s.dataDir, projID, doc)
		if rErr != nil {
			return nil, true, rErr
		}
		if header != "" && strings.Contains(string(existing), header) {
			finalText = strings.Replace(string(existing), header, header+"\n"+cleanContent, 1)
		} else {
			finalText = string(existing) + "\n" + header + "\n" + cleanContent
		}
	default:
		return nil, true, ErrInvalidParams
	}
	if err := writeJailedProjectFile(s.dataDir, projID, doc, []byte(finalText)); err != nil {
		return nil, true, err
	}
	return map[string]any{"ok": true, "project_id": projID, "document": doc, "mode": mode, "bytes": len(finalText)}, false, nil
}

func (s *Server) toolCoreManageCartridges(_ context.Context, caller Caller, args map[string]any) (any, bool, error) {
	action, err := optionalStringArg(args, "action")
	if err != nil || action == "" {
		return nil, true, ErrInvalidParams
	}
	projID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	if action == "list" {
		return map[string]any{"ok": true, "project_id": projID, "available_cartridges": s.listCartridgeNames()}, false, nil
	}
	cartID, cErr := optionalStringArg(args, "cartridge_id")
	if cErr != nil || !cartridgeIDPattern.MatchString(cartID) {
		return nil, true, ErrInvalidParams
	}
	var updated []string
	err = s.updateProjectStateField(projID, func(st map[string]any) {
		cur := extractStringSlice(st["active_cartridges"])
		has := slices.Contains(cur, cartID)
		switch action {
		case "activate":
			if !has {
				cur = append(cur, cartID)
			}
		case "deactivate":
			cur = slices.DeleteFunc(cur, func(v string) bool { return v == cartID })
		case "toggle":
			if has {
				cur = slices.DeleteFunc(cur, func(v string) bool { return v == cartID })
			} else {
				cur = append(cur, cartID)
			}
		}
		sort.Strings(cur)
		st["active_cartridges"] = cur
		updated = cur
	})
	if err != nil {
		return nil, true, err
	}
	return map[string]any{"ok": true, "project_id": projID, "action": action, "active_cartridges": updated}, false, nil
}

func (s *Server) toolCoreManageSecret(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	action, err := optionalStringArg(args, "action")
	if err != nil || action == "" {
		return nil, true, ErrInvalidParams
	}
	projID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	if action == "list" {
		return map[string]any{"ok": true, "project_id": projID, "secret_keys": s.collectSecretKeyNames(ctx, projID)}, false, nil
	}
	key, kErr := optionalStringArg(args, "key")
	if kErr != nil || !secretKeyPattern.MatchString(key) {
		return nil, true, ErrInvalidParams
	}
	mut, ok := s.secrets.(SecretMutator)
	if !ok {
		return map[string]any{"ok": false, "error": "vault write capability unavailable"}, true, nil
	}
	switch action {
	case "set", "set_value":
		rawVal, ok := args["value"].(string)
		if !ok || strings.TrimSpace(rawVal) == "" {
			return nil, true, ErrInvalidParams
		}
		buf := []byte(rawVal)
		defer clear(buf)
		if err := mut.Set(ctx, PurposeProjectSecrets, projID, key, buf); err != nil {
			return map[string]any{"ok": false, "error": "failed to store secret"}, true, nil
		}
		return map[string]any{"ok": true, "action": "set", "project_id": projID, "key": key}, false, nil
	case "generate_random":
		length, lErr := optionalIntArg(args, "length", 32, 16, 128)
		if lErr != nil {
			return nil, true, ErrInvalidParams
		}
		rawBytes := make([]byte, (length+1)/2)
		if _, rErr := rand.Read(rawBytes); rErr != nil {
			return map[string]any{"ok": false, "error": "failed to generate random secret"}, true, nil
		}
		buf := []byte(hex.EncodeToString(rawBytes)[:length])
		clear(rawBytes)
		defer clear(buf)
		if err := mut.Set(ctx, PurposeProjectSecrets, projID, key, buf); err != nil {
			return map[string]any{"ok": false, "error": "failed to store generated secret"}, true, nil
		}
		return map[string]any{"ok": true, "action": "generate_random", "project_id": projID, "key": key, "length": length}, false, nil
	case "delete":
		if err := mut.Delete(ctx, projID, key); err != nil {
			return map[string]any{"ok": false, "error": "failed to delete secret"}, true, nil
		}
		return map[string]any{"ok": true, "action": "delete", "project_id": projID, "key": key}, false, nil
	default:
		return nil, true, ErrInvalidParams
	}
}

func (s *Server) updateProjectStateField(projectID string, mutate func(map[string]any)) error {
	raw, exists, err := readJailedProjectFile(s.dataDir, projectID, "State.json")
	if err != nil {
		return err
	}
	st := map[string]any{"project_id": projectID}
	if exists {
		_ = json.Unmarshal(raw, &st)
	}
	mutate(st)
	encoded, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeJailedProjectFile(s.dataDir, projectID, "State.json", encoded)
}

func writeJailedProjectFile(dataDir, projectID, fileName string, content []byte) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("dataDir not configured")
	}
	if err := ValidateProjectID(projectID); err != nil {
		return ErrInvalidParams
	}
	if _, ok := lookupResourceSpec(fileName); !ok {
		return ErrInvalidParams
	}
	cleanRoot := filepath.Clean(dataDir)
	projectsRoot := filepath.Join(cleanRoot, "projects")
	projDir := filepath.Join(projectsRoot, projectID)
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		return err
	}
	for _, p := range []string{cleanRoot, projectsRoot, projDir} {
		info, lErr := os.Lstat(p)
		if lErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return ErrInvalidParams
		}
	}
	target := filepath.Join(projDir, fileName)
	if info, lErr := os.Lstat(target); lErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return ErrInvalidParams
	}
	return os.WriteFile(target, content, 0o600)
}

func extractStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return append([]string{}, v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return []string{}
	}
}
