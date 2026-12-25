package stage6svc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var builtInCartridgeIDs = []string{
	"auto-ssl-caddy",
	"docker-first",
	"native-systemd",
	"solidstate-private-infra",
	"solidstate-public-cleanroom",
	"strict-security-telemetry-headers",
	"zero-trust-networking",
}

func isBuiltInCartridge(id string) bool {
	for _, b := range builtInCartridgeIDs {
		if b == id {
			return true
		}
	}
	return false
}

// ListCartridges returns the 7 read-only built-in cartridges plus custom cartridges from DataDir.
func (s *Service) ListCartridges(ctx context.Context, projectID string) ([]CartridgeInfo, error) {
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return nil, err
	}
	_, active, err := s.loadGovernanceState(ctx, pid)
	if err != nil {
		return nil, err
	}
	activeSet := make(map[string]bool, len(active))
	for _, id := range active {
		activeSet[id] = true
	}
	out := make([]CartridgeInfo, 0, len(builtInCartridgeIDs))
	for _, id := range builtInCartridgeIDs {
		out = append(out, CartridgeInfo{ID: id, ReadOnly: true, Active: activeSet[id]})
	}
	if s.dataDir == "" {
		return out, nil
	}
	dir, err := ensureSafeDir(s.dataDir, "cartridges")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var customIDs []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".md")
		if isBuiltInCartridge(id) {
			continue
		}
		if _, verr := validateCartridgeID(id); verr == nil {
			customIDs = append(customIDs, id)
		}
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		out = append(out, CartridgeInfo{ID: id, ReadOnly: false, Active: activeSet[id]})
	}
	return out, nil
}

// ToggleProjectCartridge activates or deactivates a cartridge for a project and syncs State.json.
func (s *Service) ToggleProjectCartridge(ctx context.Context, actor, projectID, cartridgeID string, active bool) ([]string, error) {
	act := validateActor(actor)
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return nil, err
	}
	cid, err := validateCartridgeID(cartridgeID)
	if err != nil {
		return nil, err
	}
	if active && !isBuiltInCartridge(cid) {
		if s.dataDir == "" {
			return nil, ErrNotFound
		}
		dir, derr := ensureSafeDir(s.dataDir, "cartridges")
		if derr != nil {
			return nil, derr
		}
		if err := checkSafeFileNoSymlink(filepath.Join(dir, cid+".md")); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, ErrNotFound
			}
			return nil, err
		}
	}
	vis, carts, err := s.loadGovernanceState(ctx, pid)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(carts))
	for _, c := range carts {
		set[c] = true
	}
	if active {
		set[cid] = true
	} else {
		delete(set, cid)
	}
	next := make([]string, 0, len(set))
	for c := range set {
		next = append(next, c)
	}
	sort.Strings(next)
	raw, _ := json.Marshal(next)
	now := s.nowRFC3339()
	if _, err := s.store.CommitProjectGovernanceTx(ctx, store.ProjectGovernanceRecord{
		ProjectID:            pid,
		Visibility:           vis,
		ActiveCartridgesJSON: string(raw),
		UpdatedBy:            act,
		CreatedAt:            now,
		UpdatedAt:            now,
	}, func(tx *sql.Tx) error {
		return s.publishProjectUpdated(ctx, tx, pid, "cartridge_toggle")
	}); err != nil {
		return nil, err
	}
	if err := s.syncStateJSON(ctx); err != nil {
		return nil, err
	}
	s.appendAudit(ctx, act, "stage6.cartridge.toggle", pid+"/"+cid, "ok", pid, fmt.Sprintf("Set cartridge %s active=%t", cid, active), nil)
	return next, nil
}

// CreateCustomCartridge saves a scrubbed custom cartridge inside symlink-jailed <DataDir>/cartridges/.
func (s *Service) CreateCustomCartridge(ctx context.Context, actor string, in CustomCartridgeInput) (CartridgeInfo, error) {
	act := validateActor(actor)
	cid, err := validateCartridgeID(in.ID)
	if err != nil {
		return CartridgeInfo{}, err
	}
	if isBuiltInCartridge(cid) {
		return CartridgeInfo{}, ErrProtectedCartridge
	}
	if s.dataDir == "" {
		return CartridgeInfo{}, fmt.Errorf("%w: data dir unavailable", ErrInvalidInput)
	}
	if len(in.Content) > MaxDocBytes {
		return CartridgeInfo{}, ErrInvalidInput
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	dir, err := ensureSafeDir(s.dataDir, "cartridges")
	if err != nil {
		return CartridgeInfo{}, err
	}
	targetPath := filepath.Join(dir, cid+".md")
	_, statErr := os.Lstat(targetPath)
	if errors.Is(statErr, os.ErrNotExist) {
		entries, rerr := os.ReadDir(dir)
		if rerr != nil {
			return CartridgeInfo{}, rerr
		}
		count := 0
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				count++
			}
		}
		if count >= MaxCustomCartridges {
			return CartridgeInfo{}, ErrCapacityExceeded
		}
	} else if statErr == nil {
		if err := checkSafeFileNoSymlink(targetPath); err != nil {
			return CartridgeInfo{}, err
		}
	} else {
		return CartridgeInfo{}, statErr
	}
	scrubbed, err := s.scrubAndCheckCustomCartridge(ctx, in.Content)
	if err != nil {
		return CartridgeInfo{}, err
	}
	if err := atomicWriteFile(targetPath, []byte(scrubbed), 0o600); err != nil {
		return CartridgeInfo{}, err
	}
	s.appendAudit(ctx, act, "stage6.cartridge.create", cid, "ok", DefaultProjectID, "Saved custom cartridge "+cid, nil)
	return CartridgeInfo{ID: cid, ReadOnly: false, Content: scrubbed}, nil
}

func (s *Service) scrubAndCheckCustomCartridge(ctx context.Context, content string) (string, error) {
	projectIDs := []string{DefaultProjectID}
	seen := map[string]bool{DefaultProjectID: true}
	anyPublic := false

	govs, err := s.store.ListAllProjectGovernance(ctx)
	if err != nil {
		return "", err
	}
	for _, g := range govs {
		if g.Visibility == "public" {
			anyPublic = true
		}
		if g.ProjectID != "" && !seen[g.ProjectID] {
			seen[g.ProjectID] = true
			projectIDs = append(projectIDs, g.ProjectID)
		}
	}

	var allSecrets []string
	var cleanups []func()
	defer func() {
		for _, fn := range cleanups {
			fn()
		}
	}()
	for _, pid := range projectIDs {
		vals, cleanup := s.collectKnownSecrets(ctx, pid)
		cleanups = append(cleanups, cleanup)
		allSecrets = append(allSecrets, vals...)
	}
	scrubbed := scrubWithKnownSecrets(content, allSecrets)
	if anyPublic {
		if err := checkCleanRoomContent(scrubbed); err != nil {
			return "", err
		}
	}
	return scrubbed, nil
}

// DeleteCustomCartridge deletes a custom cartridge, rejecting built-in IDs with ErrProtectedCartridge.
func (s *Service) DeleteCustomCartridge(ctx context.Context, actor, cartridgeID string) error {
	act := validateActor(actor)
	cid, err := validateCartridgeID(cartridgeID)
	if err != nil {
		return err
	}
	if isBuiltInCartridge(cid) {
		return ErrProtectedCartridge
	}
	if s.dataDir == "" {
		return ErrNotFound
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	dir, err := ensureSafeDir(s.dataDir, "cartridges")
	if err != nil {
		return err
	}
	targetPath := filepath.Join(dir, cid+".md")
	if err := checkSafeFileNoSymlink(targetPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if err := os.Remove(targetPath); err != nil {
		return err
	}
	s.appendAudit(ctx, act, "stage6.cartridge.delete", cid, "ok", DefaultProjectID, "Deleted custom cartridge "+cid, nil)
	return nil
}
