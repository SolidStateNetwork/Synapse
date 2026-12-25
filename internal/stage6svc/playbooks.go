package stage6svc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var allowedPlaybookActions = map[string]bool{
	"audit_note":      true,
	"verify_lexicon":  true,
	"check_blueprint": true,
	"emit_event":      true,
	"noop_gate":       true,
	"fail_gate":       true,
}

func validateCronField(field string, minVal, maxVal int) error {
	if field == "" {
		return ErrInvalidInput
	}
	for _, part := range strings.Split(field, ",") {
		if part == "" || strings.ContainsRune(part, '+') {
			return ErrInvalidInput
		}
		base, stepStr, hasStep := strings.Cut(part, "/")
		if hasStep {
			step, err := strconv.Atoi(stepStr)
			if err != nil || step <= 0 || step > maxVal {
				return ErrInvalidInput
			}
		}
		if base == "*" {
			continue
		}
		loStr, hiStr, hasRange := strings.Cut(base, "-")
		lo, err := strconv.Atoi(loStr)
		if err != nil || lo < minVal || lo > maxVal {
			return ErrInvalidInput
		}
		if hasRange {
			hi, err := strconv.Atoi(hiStr)
			if err != nil || hi < minVal || hi > maxVal || hi < lo {
				return ErrInvalidInput
			}
		}
	}
	return nil
}

// validateCronExpr validates an optional strict 5-field cron expression.
func validateCronExpr(expr string) error {
	clean := strings.TrimSpace(expr)
	if clean == "" {
		return nil
	}
	if hasControl(clean) || len(clean) > 64 {
		return ErrInvalidInput
	}
	fields := strings.Fields(clean)
	if len(fields) != 5 {
		return ErrInvalidInput
	}
	bounds := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, f := range fields {
		if err := validateCronField(f, bounds[i][0], bounds[i][1]); err != nil {
			return fmt.Errorf("%w: invalid cron field %d", ErrInvalidInput, i+1)
		}
	}
	return nil
}

// validatePlaybookDAG enforces 1..32 steps, allowlisted actions, valid references,
// no self-edges, and acyclicity via 3-color DFS across all nodes.
func validatePlaybookDAG(steps []PlaybookStep) error {
	if len(steps) < 1 || len(steps) > MaxPlaybookSteps {
		return fmt.Errorf("%w: playbook requires 1..%d steps", ErrInvalidInput, MaxPlaybookSteps)
	}
	index := make(map[string]PlaybookStep, len(steps))
	ids := make([]string, len(steps))
	for i, st := range steps {
		id, err := validateSlugID(st.ID)
		if err != nil {
			return fmt.Errorf("%w: invalid step id", ErrInvalidInput)
		}
		if _, dup := index[id]; dup {
			return fmt.Errorf("%w: duplicate step id %q", ErrInvalidInput, id)
		}
		if !allowedPlaybookActions[st.Action] {
			return fmt.Errorf("%w: unsupported action %q", ErrInvalidInput, st.Action)
		}
		if hasControl(st.Note) || utf8.RuneCountInString(st.Note) > 200 {
			return fmt.Errorf("%w: invalid step note", ErrInvalidInput)
		}
		st.ID = id
		index[id] = st
		ids[i] = id
	}
	for _, id := range ids {
		st := index[id]
		for _, next := range []string{st.OnSuccess, st.OnFailure} {
			if next == "" {
				continue
			}
			if next == id {
				return fmt.Errorf("%w: self-edge on step %q", ErrCycleDetected, id)
			}
			if _, exists := index[next]; !exists {
				return fmt.Errorf("%w: missing target step %q", ErrInvalidInput, next)
			}
		}
	}
	// 0 = unvisited, 1 = visiting, 2 = visited
	color := make(map[string]uint8, len(steps))
	var dfs func(id string) error
	dfs = func(id string) error {
		color[id] = 1
		st := index[id]
		for _, next := range []string{st.OnSuccess, st.OnFailure} {
			if next == "" {
				continue
			}
			if color[next] == 1 {
				return ErrCycleDetected
			}
			if color[next] == 0 {
				if err := dfs(next); err != nil {
					return err
				}
			}
		}
		color[id] = 2
		return nil
	}
	for _, id := range ids {
		if color[id] == 0 {
			if err := dfs(id); err != nil {
				return err
			}
		}
	}
	return nil
}

func playbookViewFromRecord(r store.PlaybookRecord) PlaybookView {
	steps := make([]PlaybookStep, 0)
	_ = json.Unmarshal([]byte(r.StepsJSON), &steps)
	return PlaybookView{
		ID:                r.ID,
		ProjectID:         r.ProjectID,
		Name:              r.Name,
		CronExpr:          r.CronExpr,
		Enabled:           r.Enabled,
		Steps:             steps,
		WebhookConfigured: r.WebhookConfigured,
		LastStatus:        r.LastStatus,
		LastRunAt:         r.LastRunAt,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}
}

func playbookRunViewFromRecord(r store.PlaybookRunRecord) PlaybookRunView {
	return PlaybookRunView{
		ID:            r.ID,
		PlaybookID:    r.PlaybookID,
		ProjectID:     r.ProjectID,
		TriggerKind:   r.TriggerKind,
		Status:        r.Status,
		CheckpointID:  r.CheckpointID,
		Summary:       r.Summary,
		StepsExecuted: r.StepsExecuted,
		StartedAt:     r.StartedAt,
		FinishedAt:    r.FinishedAt,
	}
}

// ListPlaybooks returns secret-free playbooks optionally filtered by projectID.
func (s *Service) ListPlaybooks(ctx context.Context, projectID string, limit int) ([]PlaybookView, error) {
	pid := strings.TrimSpace(projectID)
	if pid != "" {
		if _, err := validateSlugID(pid); err != nil {
			return nil, err
		}
	}
	rows, err := s.store.ListPlaybooks(ctx, pid, limit)
	if err != nil {
		return nil, err
	}
	out := make([]PlaybookView, 0, len(rows))
	for _, r := range rows {
		out = append(out, playbookViewFromRecord(r))
	}
	return out, nil
}

// GetPlaybook returns a single playbook by ID or ErrNotFound.
func (s *Service) GetPlaybook(ctx context.Context, id string) (PlaybookView, error) {
	pid, err := validateSlugID(id)
	if err != nil {
		return PlaybookView{}, err
	}
	rec, err := s.store.GetPlaybook(ctx, pid)
	if err != nil {
		return PlaybookView{}, err
	}
	return playbookViewFromRecord(rec), nil
}

// SavePlaybook validates cron syntax and bounded DAG rules and persists the playbook.
func (s *Service) SavePlaybook(ctx context.Context, actor string, in PlaybookInput) (PlaybookView, error) {
	act := validateActor(actor)
	pbID, err := validateSlugID(in.ID)
	if err != nil {
		return PlaybookView{}, err
	}
	projID, err := validateSlugID(defaultStr(strings.TrimSpace(in.ProjectID), DefaultProjectID))
	if err != nil {
		return PlaybookView{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || hasControl(name) || utf8.RuneCountInString(name) > 120 {
		return PlaybookView{}, ErrInvalidInput
	}
	if err := validateCronExpr(in.CronExpr); err != nil {
		return PlaybookView{}, err
	}
	if err := validatePlaybookDAG(in.Steps); err != nil {
		return PlaybookView{}, err
	}
	if existing, gerr := s.store.GetPlaybook(ctx, pbID); gerr == nil {
		if existing.ProjectID != projID {
			return PlaybookView{}, ErrConflict
		}
	} else if !errors.Is(gerr, ErrNotFound) {
		return PlaybookView{}, gerr
	}
	stepsRaw, err := json.Marshal(in.Steps)
	if err != nil || len(stepsRaw) > 65536 {
		return PlaybookView{}, ErrInvalidInput
	}
	now := s.nowRFC3339()
	saved, err := s.store.CommitPlaybookTx(ctx, store.PlaybookRecord{
		ID:        pbID,
		ProjectID: projID,
		Name:      name,
		CronExpr:  strings.TrimSpace(in.CronExpr),
		Enabled:   in.Enabled,
		StepsJSON: string(stepsRaw),
		CreatedAt: now,
		UpdatedAt: now,
	}, nil)
	if err != nil {
		return PlaybookView{}, err
	}
	s.appendAudit(ctx, act, "stage6.playbook.save", pbID, "ok", projID, "Saved playbook "+pbID, map[string]any{
		"step_count": len(in.Steps),
		"enabled":    in.Enabled,
	})
	return playbookViewFromRecord(saved), nil
}

// DeletePlaybook removes a playbook (cascading its runs) and deletes any Vault webhook secret.
func (s *Service) DeletePlaybook(ctx context.Context, actor, id string) error {
	act := validateActor(actor)
	pbID, err := validateSlugID(id)
	if err != nil {
		return err
	}
	deleted, err := s.store.CommitPlaybookDeleteTx(ctx, pbID, nil)
	if err != nil {
		return err
	}
	if s.secrets != nil {
		_ = s.secrets.Delete(ctx, VaultScopeStage6, "webhook:"+pbID)
	}
	s.appendAudit(ctx, act, "stage6.playbook.delete", pbID, "ok", deleted.ProjectID, "Deleted playbook "+pbID, nil)
	return nil
}

// ListPlaybookRuns returns recent runs for a playbook, newest first.
func (s *Service) ListPlaybookRuns(ctx context.Context, playbookID string, limit int) ([]PlaybookRunView, error) {
	pbID := strings.TrimSpace(playbookID)
	if pbID != "" {
		if _, err := validateSlugID(pbID); err != nil {
			return nil, err
		}
	}
	rows, err := s.store.ListPlaybookRuns(ctx, pbID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]PlaybookRunView, 0, len(rows))
	for _, r := range rows {
		out = append(out, playbookRunViewFromRecord(r))
	}
	return out, nil
}

// RunPlaybook creates an ADR-004 Pre-Flight Checkpoint, traverses the validated DAG from steps[0],
// emits stage6.playbook.ran via PublishTx, and records the run outcome.
func (s *Service) RunPlaybook(ctx context.Context, actor, playbookID, triggerKind string) (PlaybookRunView, error) {
	act := validateActor(actor)
	pbID, err := validateSlugID(playbookID)
	if err != nil {
		return PlaybookRunView{}, err
	}
	switch triggerKind {
	case "manual", "webhook", "mcp", "schedule":
	default:
		return PlaybookRunView{}, ErrInvalidInput
	}
	pb, err := s.store.GetPlaybook(ctx, pbID)
	if err != nil {
		return PlaybookRunView{}, err
	}
	if !pb.Enabled {
		return PlaybookRunView{}, ErrConflict
	}
	var steps []PlaybookStep
	if err := json.Unmarshal([]byte(pb.StepsJSON), &steps); err != nil {
		return PlaybookRunView{}, ErrInvalidInput
	}
	if err := validatePlaybookDAG(steps); err != nil {
		return PlaybookRunView{}, err
	}
	chkID, err := s.requireCheckpoint(ctx, pb.ProjectID, DefaultNodeID, "playbook-run:"+pb.ID, "Pre-flight checkpoint before running playbook "+pb.ID, []string{"playbook:" + pb.ID})
	if err != nil {
		return PlaybookRunView{}, err
	}

	stepMap := make(map[string]PlaybookStep, len(steps))
	for _, st := range steps {
		stepMap[strings.TrimSpace(st.ID)] = st
	}
	startedAt := s.nowRFC3339()
	curID := strings.TrimSpace(steps[0].ID)
	visited := make(map[string]bool, len(steps))
	executed := 0
	hadFailure := false
	lastStep := ""
	for curID != "" && executed < MaxPlaybookSteps && !visited[curID] {
		st, ok := stepMap[curID]
		if !ok {
			break
		}
		visited[curID] = true
		executed++
		lastStep = curID
		stepOK := st.Action != "fail_gate"
		if stepOK {
			curID = st.OnSuccess
		} else {
			hadFailure = true
			curID = st.OnFailure
		}
	}
	status := "succeeded"
	summary := fmt.Sprintf("Completed %d step(s) ending at %s", executed, lastStep)
	if hadFailure {
		status = "rolled_back"
		summary = fmt.Sprintf("Failure encountered (last step %s); checkpoint %s retained", lastStep, chkID)
	}
	finishedAt := s.nowRFC3339()
	runID := derivedID("pbrun", pb.ID, randomIdemSuffix())
	saved, err := s.store.CommitPlaybookRunTx(ctx, store.PlaybookRunRecord{
		ID:            runID,
		PlaybookID:    pb.ID,
		ProjectID:     pb.ProjectID,
		TriggerKind:   triggerKind,
		Status:        status,
		CheckpointID:  chkID,
		Summary:       truncateRunes(summary, maxReasonRunes),
		StepsExecuted: executed,
		StartedAt:     startedAt,
		FinishedAt:    finishedAt,
		CreatedAt:     finishedAt,
	}, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID:       "default",
			Topic:          TopicPlaybookRan,
			IdempotencyKey: "pb-run-" + runID,
			Payload: map[string]any{
				"run_id":         runID,
				"playbook_id":    pb.ID,
				"project_id":     pb.ProjectID,
				"trigger_kind":   triggerKind,
				"status":         status,
				"steps_executed": executed,
				"checkpoint_id":  chkID,
			},
		})
		return perr
	})
	if err != nil {
		return PlaybookRunView{}, err
	}
	s.appendAudit(ctx, act, "stage6.playbook.run", pb.ID, status, pb.ProjectID, summary, map[string]any{
		"run_id":         runID,
		"trigger_kind":   triggerKind,
		"steps_executed": executed,
		"checkpoint_id":  chkID,
	})
	return playbookRunViewFromRecord(saved), nil
}
