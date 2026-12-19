package backup

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"time"
)

const (
	// MinPolicyIntervalS is the minimum backup interval (60 seconds).
	MinPolicyIntervalS = 60
	// MaxPolicyIntervalS is the maximum backup or drill interval (365 days).
	MaxPolicyIntervalS = 365 * 86400
	// MinPolicyDrillIntervalS is the minimum non-zero restore-drill interval (1 hour).
	MinPolicyDrillIntervalS = 3600
	// MaxSchedulePolicies caps policies evaluated per /v1/schedule-due request.
	MaxSchedulePolicies = 200
	// MaxScheduleRuns caps historical runs evaluated per /v1/schedule-due request.
	MaxScheduleRuns = 5000
	// MaxRetainCount caps retained succeeded runs per policy.
	MaxRetainCount = 10000

	// RunStatusSucceeded indicates a completed successful backup run.
	RunStatusSucceeded = "succeeded"
	// RunStatusFailed indicates a failed backup run.
	RunStatusFailed = "failed"
	// RunStatusRunning indicates an in-flight backup run.
	RunStatusRunning = "running"
)

// SchedulePolicy defines schedule, drill, and retention parameters for one backup policy.
type SchedulePolicy struct {
	ID             string `json:"id"`
	Enabled        bool   `json:"enabled"`
	IntervalS      int64  `json:"interval_s"`
	DrillIntervalS int64  `json:"drill_interval_s,omitempty"`
	RetainCount    int    `json:"retain_count"`
	LastDrillAt    string `json:"last_drill_at,omitempty"`
}

// ScheduleRun represents one historical or in-flight backup run passed to /v1/schedule-due.
type ScheduleRun struct {
	ID          string `json:"id"`
	PolicyID    string `json:"policy_id"`
	Status      string `json:"status"`
	CompletedAt string `json:"completed_at,omitempty"`
	DrillAt     string `json:"drill_at,omitempty"`
}

// ScheduleDueRequest is the JSON body accepted by POST /v1/schedule-due.
type ScheduleDueRequest struct {
	Now      string           `json:"now"`
	Policies []SchedulePolicy `json:"policies"`
	Runs     []ScheduleRun    `json:"runs,omitempty"`
}

// DueRun describes a policy whose next backup run is due at the evaluation timestamp.
type DueRun struct {
	PolicyID        string `json:"policy_id"`
	Reason          string `json:"reason"`
	LastSucceededAt string `json:"last_succeeded_at,omitempty"`
	DueAt           string `json:"due_at"`
}

// DueDrill describes a restore drill that is due for an enabled policy.
type DueDrill struct {
	PolicyID    string `json:"policy_id"`
	TargetRunID string `json:"target_run_id"`
	Reason      string `json:"reason"`
	LastDrillAt string `json:"last_drill_at,omitempty"`
	DueAt       string `json:"due_at"`
}

// ScheduleDueResponse is returned by POST /v1/schedule-due.
type ScheduleDueResponse struct {
	OK          bool       `json:"ok"`
	DueRuns     []DueRun   `json:"due_runs"`
	DueDrills   []DueDrill `json:"due_drills"`
	PruneRunIDs []string   `json:"prune_run_ids"`
}

type parsedRun struct {
	id          string
	status      string
	completedAt time.Time
	drillAt     time.Time
}

func (e *Engine) handleScheduleDue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, DrillErrInvalidInput, "method not allowed")
		return
	}
	var req ScheduleDueRequest
	if msg, ok := decodeStrictJSON(w, r, MaxControlRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, msg)
		return
	}
	resp, err := e.EvaluateSchedule(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// EvaluateSchedule deterministically computes due backup runs, due restore drills,
// and succeeded run IDs eligible for retention pruning.
func (e *Engine) EvaluateSchedule(req ScheduleDueRequest) (ScheduleDueResponse, error) {
	nowUTC, err := e.resolveNow(req.Now)
	if err != nil {
		return ScheduleDueResponse{}, err
	}
	if len(req.Policies) > MaxSchedulePolicies || len(req.Runs) > MaxScheduleRuns {
		return ScheduleDueResponse{}, errors.New("schedule request exceeds limits")
	}

	policyDrillAt, err := validatePolicies(req.Policies)
	if err != nil {
		return ScheduleDueResponse{}, err
	}
	runsByPolicy, err := validateAndGroupRuns(req.Runs)
	if err != nil {
		return ScheduleDueResponse{}, err
	}

	dueRuns := []DueRun{}
	dueDrills := []DueDrill{}
	pruneIDs := []string{}

	for _, pol := range req.Policies {
		if !pol.Enabled {
			continue
		}
		runs := runsByPolicy[pol.ID]
		succeeded := make([]parsedRun, 0, len(runs))
		hasRunning := false
		lastDrill := policyDrillAt[pol.ID]

		for _, run := range runs {
			if run.status == RunStatusRunning {
				hasRunning = true
			}
			if run.status == RunStatusSucceeded {
				succeeded = append(succeeded, run)
			}
			if !run.drillAt.IsZero() && run.drillAt.After(lastDrill) {
				lastDrill = run.drillAt
			}
		}

		// Sort newest succeeded run first; tie-break by ID descending for determinism.
		sort.Slice(succeeded, func(i, j int) bool {
			if !succeeded[i].completedAt.Equal(succeeded[j].completedAt) {
				return succeeded[i].completedAt.After(succeeded[j].completedAt)
			}
			return succeeded[i].id > succeeded[j].id
		})

		if len(succeeded) > pol.RetainCount {
			for _, old := range succeeded[pol.RetainCount:] {
				pruneIDs = append(pruneIDs, old.id)
			}
		}

		if !hasRunning {
			if len(succeeded) == 0 {
				dueRuns = append(dueRuns, DueRun{
					PolicyID: pol.ID,
					Reason:   "initial",
					DueAt:    nowUTC.Format(time.RFC3339),
				})
			} else {
				latest := succeeded[0].completedAt
				nextDue := latest.Add(time.Duration(pol.IntervalS) * time.Second)
				if !nowUTC.Before(nextDue) {
					dueRuns = append(dueRuns, DueRun{
						PolicyID:        pol.ID,
						Reason:          "interval_elapsed",
						LastSucceededAt: latest.Format(time.RFC3339),
						DueAt:           nextDue.Format(time.RFC3339),
					})
				}
			}
		}

		if pol.DrillIntervalS >= MinPolicyDrillIntervalS && len(succeeded) > 0 {
			targetRunID := succeeded[0].id
			if lastDrill.IsZero() {
				dueDrills = append(dueDrills, DueDrill{
					PolicyID:    pol.ID,
					TargetRunID: targetRunID,
					Reason:      "initial",
					DueAt:       nowUTC.Format(time.RFC3339),
				})
			} else {
				nextDrill := lastDrill.Add(time.Duration(pol.DrillIntervalS) * time.Second)
				if !nowUTC.Before(nextDrill) {
					dueDrills = append(dueDrills, DueDrill{
						PolicyID:    pol.ID,
						TargetRunID: targetRunID,
						Reason:      "interval_elapsed",
						LastDrillAt: lastDrill.Format(time.RFC3339),
						DueAt:       nextDrill.Format(time.RFC3339),
					})
				}
			}
		}
	}

	sort.Slice(dueRuns, func(i, j int) bool { return dueRuns[i].PolicyID < dueRuns[j].PolicyID })
	sort.Slice(dueDrills, func(i, j int) bool { return dueDrills[i].PolicyID < dueDrills[j].PolicyID })
	slices.Sort(pruneIDs)

	return ScheduleDueResponse{
		OK:          true,
		DueRuns:     dueRuns,
		DueDrills:   dueDrills,
		PruneRunIDs: pruneIDs,
	}, nil
}

func (e *Engine) resolveNow(raw string) (time.Time, error) {
	if raw == "" {
		return e.clock().UTC(), nil
	}
	return parseStrictUTCRFC3339(raw)
}

func validatePolicies(policies []SchedulePolicy) (map[string]time.Time, error) {
	seen := make(map[string]bool, len(policies))
	drillTimes := make(map[string]time.Time, len(policies))
	for _, pol := range policies {
		if !isValidSlugID(pol.ID) || seen[pol.ID] {
			return nil, errors.New("invalid or duplicate policy id")
		}
		seen[pol.ID] = true
		if pol.IntervalS < MinPolicyIntervalS || pol.IntervalS > MaxPolicyIntervalS {
			return nil, errors.New("policy interval_s out of range")
		}
		if pol.DrillIntervalS != 0 && (pol.DrillIntervalS < MinPolicyDrillIntervalS || pol.DrillIntervalS > MaxPolicyIntervalS) {
			return nil, errors.New("policy drill_interval_s out of range")
		}
		if pol.RetainCount < 1 || pol.RetainCount > MaxRetainCount {
			return nil, errors.New("policy retain_count out of range")
		}
		if pol.LastDrillAt != "" {
			ts, err := parseStrictUTCRFC3339(pol.LastDrillAt)
			if err != nil {
				return nil, errors.New("invalid policy last_drill_at")
			}
			drillTimes[pol.ID] = ts
		}
	}
	return drillTimes, nil
}

func validateAndGroupRuns(runs []ScheduleRun) (map[string][]parsedRun, error) {
	seen := make(map[string]bool, len(runs))
	grouped := make(map[string][]parsedRun)
	for _, run := range runs {
		if !isValidSlugID(run.ID) || seen[run.ID] {
			return nil, errors.New("invalid or duplicate run id")
		}
		seen[run.ID] = true
		if !isValidSlugID(run.PolicyID) {
			return nil, errors.New("invalid run policy_id")
		}
		switch run.Status {
		case RunStatusSucceeded, RunStatusFailed, RunStatusRunning:
		default:
			return nil, errors.New("invalid run status")
		}

		pr := parsedRun{id: run.ID, status: run.Status}
		if run.Status == RunStatusSucceeded || run.Status == RunStatusFailed {
			ts, err := parseStrictUTCRFC3339(run.CompletedAt)
			if err != nil {
				return nil, errors.New("invalid run completed_at")
			}
			pr.completedAt = ts
		} else if run.CompletedAt != "" {
			ts, err := parseStrictUTCRFC3339(run.CompletedAt)
			if err != nil {
				return nil, errors.New("invalid run completed_at")
			}
			pr.completedAt = ts
		}
		if run.DrillAt != "" {
			ts, err := parseStrictUTCRFC3339(run.DrillAt)
			if err != nil {
				return nil, errors.New("invalid run drill_at")
			}
			pr.drillAt = ts
		}
		grouped[run.PolicyID] = append(grouped[run.PolicyID], pr)
	}
	return grouped, nil
}
