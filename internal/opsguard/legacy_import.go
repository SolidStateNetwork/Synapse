package opsguard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const maxLegacyJSONBytes = 2 << 20 // 2 MiB hard cap per legacy JSON / .bak file

type legacyCheckpointEntry struct {
	ID               string                  `json:"id"`
	NodeID           string                  `json:"node_id"`
	Timestamp        string                  `json:"timestamp"`
	CreatedAt        string                  `json:"created_at"`
	Title            string                  `json:"title"`
	Actor            string                  `json:"actor"`
	Summary          string                  `json:"summary"`
	FilesBackedUp    []string                `json:"files_backed_up"`
	ServicesSnapshot []CheckpointServiceItem `json:"services_snapshot"`
	RestoredAt       string                  `json:"restored_at"`
	// rollback_cmd is intentionally omitted so legacy shell strings are never stored or executed.
}

type legacyFirewallRule struct {
	ID         string `json:"id"`
	RuleID     string `json:"rule_id"`
	IPOrCIDR   string `json:"ip_or_cidr"`
	Action     string `json:"action"`
	RuleAction string `json:"rule_action"`
	Protocol   string `json:"protocol"`
	Port       *int   `json:"port"`
	Note       string `json:"note"`
	CreatedAt  string `json:"created_at"`
}

type legacyFirewallPolicy struct {
	Profile              string               `json:"profile"`
	SSHPort              int                  `json:"ssh_port"`
	RollbackGuardSeconds int                  `json:"rollback_guard_seconds"`
	RollbackGuardS       int                  `json:"rollback_guard_s"`
	ShieldedPorts        []int                `json:"shielded_ports"`
	IPRules              []legacyFirewallRule `json:"ip_rules"`
	LastSyncedAt         string               `json:"last_synced_at"`
	UpdatedAt            string               `json:"updated_at"`
}

func resolveJailedLegacyProjectDir(dataDir, projectID string) (string, bool) {
	cleanBase := strings.TrimSpace(dataDir)
	if cleanBase == "" || ValidateSlugID(projectID) != nil {
		return "", false
	}
	baseInfo, err := os.Lstat(cleanBase)
	if err != nil || baseInfo.Mode()&os.ModeSymlink != 0 || !baseInfo.IsDir() {
		return "", false
	}
	projectsRoot := filepath.Clean(filepath.Join(cleanBase, "projects"))
	rootInfo, err := os.Lstat(projectsRoot)
	if err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return "", false
	}
	projDir := filepath.Clean(filepath.Join(projectsRoot, projectID))
	rel, err := filepath.Rel(projectsRoot, projDir)
	if err != nil || rel != projectID {
		return "", false
	}
	projInfo, err := os.Lstat(projDir)
	if err != nil || projInfo.Mode()&os.ModeSymlink != 0 || !projInfo.IsDir() {
		return "", false
	}
	return projDir, true
}

func readJailedLegacyJSON(filePath string) ([]byte, bool) {
	lInfo, err := os.Lstat(filePath)
	if err != nil || lInfo.Mode()&os.ModeSymlink != 0 || !lInfo.Mode().IsRegular() || lInfo.Size() <= 0 || lInfo.Size() > maxLegacyJSONBytes {
		return nil, false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	fInfo, err := f.Stat()
	if err != nil || !fInfo.Mode().IsRegular() || !os.SameFile(lInfo, fInfo) || fInfo.Size() <= 0 || fInfo.Size() > maxLegacyJSONBytes {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLegacyJSONBytes+1))
	if err != nil || len(raw) > maxLegacyJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil, false
	}
	return trimmed, true
}

func readLegacyFileWithBackup(projDir, filename string, parse func([]byte) bool) bool {
	primary := filepath.Join(projDir, filename)
	if raw, ok := readJailedLegacyJSON(primary); ok && parse(raw) {
		return true
	}
	if raw, ok := readJailedLegacyJSON(primary + ".bak"); ok && parse(raw) {
		return true
	}
	return false
}

// importLegacyCheckpointsLocked performs a one-time read-only import of Checkpoints.json (or .bak),
// stripping rollback_cmd and scrubbing secrets from all imported text fields.
func (s *Service) importLegacyCheckpointsLocked(ctx context.Context, projectID string) error {
	projDir, ok := resolveJailedLegacyProjectDir(s.dataDir, projectID)
	if !ok {
		return nil
	}
	known := s.resolveKnownSecrets(ctx)
	nowStr := stamp(s.clock())
	imported := 0

	parse := func(raw []byte) bool {
		var entries []legacyCheckpointEntry
		if err := json.Unmarshal(raw, &entries); err != nil {
			return false
		}
		for i, entry := range entries {
			if i >= store.MaxCheckpointsPerProject {
				break
			}
			cpID := strings.ToLower(strings.TrimSpace(entry.ID))
			if ValidateCheckpointID(cpID) != nil {
				continue
			}
			nodeID := strings.ToLower(strings.TrimSpace(entry.NodeID))
			if ValidateSlugID(nodeID) != nil {
				nodeID = DefaultNodeID
			}
			title := truncateRunes(scrubText(strings.TrimSpace(entry.Title), known), maxCheckpointTitleRunes)
			if title == "" {
				title = "Imported Checkpoint"
			}
			actor := truncateRunes(scrubText(strings.TrimSpace(entry.Actor), known), maxActorLen)
			if actor == "" {
				actor = "legacy"
			}
			summary := truncateRunes(scrubText(strings.TrimSpace(entry.Summary), known), maxCheckpointSummaryRunes)
			files := make([]string, 0, len(entry.FilesBackedUp))
			for _, fp := range entry.FilesBackedUp {
				if len(files) >= maxCheckpointFiles {
					break
				}
				if cleaned := truncateRunes(scrubText(strings.TrimSpace(fp), known), maxCheckpointFileLen); cleaned != "" {
					files = append(files, cleaned)
				}
			}
			services := make([]CheckpointServiceItem, 0, len(entry.ServicesSnapshot))
			for _, svc := range entry.ServicesSnapshot {
				if len(services) >= maxCheckpointServices || svc.Port < 1 || svc.Port > 65535 {
					continue
				}
				name := truncateRunes(scrubText(strings.TrimSpace(svc.Name), known), maxServiceNameLen)
				if name == "" {
					continue
				}
				services = append(services, CheckpointServiceItem{
					ServiceID: truncateRunes(scrubText(strings.TrimSpace(svc.ServiceID), known), maxServiceNameLen),
					Name:      name,
					Port:      svc.Port,
					Healthy:   svc.Healthy,
				})
			}
			createdAt := strings.TrimSpace(entry.Timestamp)
			if createdAt == "" {
				createdAt = strings.TrimSpace(entry.CreatedAt)
			}
			if createdAt == "" {
				createdAt = nowStr
			}
			restoredAt := strings.TrimSpace(entry.RestoredAt)
			restoreStatus := "imported"
			if restoredAt != "" {
				restoreStatus = "restored"
			}
			filesJSON, _ := json.Marshal(files)
			servicesJSON, _ := json.Marshal(services)
			if err := s.store.InsertCheckpoint(ctx, store.CheckpointRecord{
				ID:            cpID,
				ProjectID:     projectID,
				NodeID:        nodeID,
				Title:         title,
				Actor:         actor,
				Kind:          KindLegacyImport,
				Summary:       summary,
				FilesJSON:     string(filesJSON),
				ServicesJSON:  string(servicesJSON),
				CreatedAt:     createdAt,
				RestoredAt:    restoredAt,
				RestoreStatus: restoreStatus,
			}); err == nil {
				imported++
			}
		}
		return true
	}

	readLegacyFileWithBackup(projDir, "Checkpoints.json", parse)
	if imported > 0 {
		_ = s.auditAction(
			ctx,
			"system",
			"checkpoint.legacy_import",
			projectID,
			fmt.Sprintf("Read-only imported %d legacy checkpoint(s) for %s", imported, projectID),
			map[string]any{"project_id": projectID, "imported_count": imported},
		)
	}
	return nil
}

// importLegacyFirewallLocked performs a one-time read-only import of State.json firewall_policies[nodeID],
// scrubbing notes, enforcing anti_lockout_active=true, and dropping malformed or lockout-violating rules.
func (s *Service) importLegacyFirewallLocked(ctx context.Context, projectID, nodeID string) error {
	projDir, ok := resolveJailedLegacyProjectDir(s.dataDir, projectID)
	if !ok {
		return nil
	}
	known := s.resolveKnownSecrets(ctx)
	nowStr := stamp(s.clock())
	imported := false

	parse := func(raw []byte) bool {
		var state struct {
			FirewallPolicies map[string]legacyFirewallPolicy `json:"firewall_policies"`
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			return false
		}
		legPol, exists := state.FirewallPolicies[nodeID]
		if !exists {
			return true
		}
		profile := strings.TrimSpace(legPol.Profile)
		if profile != ProfileWebStandard && profile != ProfileSynapseStealth && profile != ProfileCustom {
			profile = ProfileWebStandard
		}
		sshPort := legPol.SSHPort
		if sshPort < 1 || sshPort > 65535 {
			sshPort = defaultSSHPort
		}
		guardS := legPol.RollbackGuardS
		if guardS == 0 {
			guardS = legPol.RollbackGuardSeconds
		}
		if guardS < minRollbackGuardS || guardS > maxRollbackGuardS {
			guardS = defaultRollbackGuardS
		}
		shielded := sanitizePortsExcluding(legPol.ShieldedPorts, sshPort)
		updatedAt := strings.TrimSpace(legPol.UpdatedAt)
		if updatedAt == "" {
			updatedAt = strings.TrimSpace(legPol.LastSyncedAt)
		}
		if updatedAt == "" {
			updatedAt = nowStr
		}

		seenRuleIDs := make(map[string]bool)
		rules := make([]FirewallIPRuleView, 0, len(legPol.IPRules))
		for idx, lr := range legPol.IPRules {
			if len(rules) >= store.MaxFirewallIPRulesPerNode {
				break
			}
			action := strings.TrimSpace(lr.RuleAction)
			if action == "" {
				action = strings.TrimSpace(lr.Action)
			}
			if action != "allow" && action != "block" {
				continue
			}
			canonicalIP, ipErr := parseAndValidateIPOrCIDR(lr.IPOrCIDR, action)
			if ipErr != nil {
				continue
			}
			proto := strings.TrimSpace(lr.Protocol)
			if proto == "" {
				proto = "tcp"
			}
			if proto != "tcp" && proto != "udp" && proto != "any" {
				continue
			}
			port := 0
			if lr.Port != nil {
				if *lr.Port < 0 || *lr.Port > 65535 {
					continue
				}
				port = *lr.Port
			}
			if action == "block" && port == sshPort {
				continue
			}
			rid := strings.ToLower(strings.TrimSpace(lr.ID))
			if rid == "" {
				rid = strings.ToLower(strings.TrimSpace(lr.RuleID))
			}
			if ValidateSlugID(rid) != nil || seenRuleIDs[rid] {
				rid = fmt.Sprintf("fwr-imp-%d-%d", s.clock().Unix(), idx)
			}
			seenRuleIDs[rid] = true
			createdAt := strings.TrimSpace(lr.CreatedAt)
			if createdAt == "" {
				createdAt = updatedAt
			}
			rules = append(rules, FirewallIPRuleView{
				ID:         rid,
				IPOrCIDR:   canonicalIP,
				RuleAction: action,
				Protocol:   proto,
				Port:       port,
				Note:       truncateRunes(scrubText(strings.TrimSpace(lr.Note), known), maxRuleNoteRunes),
				CreatedAt:  createdAt,
			})
		}

		polRec, ruleRecs, convErr := policyViewToRecords(FirewallPolicyView{
			ProjectID:         projectID,
			NodeID:            nodeID,
			Profile:           profile,
			SSHPort:           sshPort,
			AntiLockoutActive: true,
			RollbackGuardS:    guardS,
			ShieldedPorts:     shielded,
			UpdatedAt:         updatedAt,
		}, rules)
		if convErr != nil {
			return false
		}
		if err := s.store.ReplaceFirewallPolicyAndRulesTx(ctx, nil, polRec, ruleRecs); err != nil {
			return false
		}
		imported = true
		return true
	}

	readLegacyFileWithBackup(projDir, "State.json", parse)
	if imported {
		_ = s.auditAction(
			ctx,
			"system",
			"firewall.legacy_import",
			projectID+"/"+nodeID,
			fmt.Sprintf("Read-only imported legacy firewall policy for %s/%s", projectID, nodeID),
			map[string]any{"project_id": projectID, "node_id": nodeID},
		)
	}
	return nil
}
