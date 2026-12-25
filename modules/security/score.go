package security

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

const (
	fimPenaltyCap       = 35
	intrusionPenaltyCap = 40
	blocklistPenaltyCap = 15

	fimModifiedWeight   = 15
	fimRemovedWeight    = 15
	fimAddedWeight      = 10
	intrusionCritWeight = 25
	intrusionHighWeight = 15
	intrusionMedWeight  = 5
	blocklistFailWeight = 5

	lapiUnconfiguredPenalty = 5
	lapiUnreachablePenalty  = 15
	antiLockoutOffPenalty   = 30
)

// ScorePenalties breaks down deterministic point deductions per security category.
type ScorePenalties struct {
	FIM         int `json:"fim"`
	Intrusion   int `json:"intrusion"`
	LAPI        int `json:"lapi"`
	AntiLockout int `json:"anti_lockout"`
	Blocklist   int `json:"blocklist"`
}

// EvaluateScoreRequest is the JSON payload accepted by POST /v1/evaluate-score.
type EvaluateScoreRequest struct {
	NodeID               string `json:"node_id,omitempty"`
	EvaluatedAt          string `json:"evaluated_at,omitempty"`
	FIMModified          int    `json:"fim_modified,omitempty"`
	FIMRemoved           int    `json:"fim_removed,omitempty"`
	FIMAdded             int    `json:"fim_added,omitempty"`
	OpenCritical         int    `json:"open_critical,omitempty"`
	OpenHigh             int    `json:"open_high,omitempty"`
	OpenMedium           int    `json:"open_medium,omitempty"`
	LAPIConfigured       bool   `json:"lapi_configured,omitempty"`
	LAPIReachable        bool   `json:"lapi_reachable,omitempty"`
	AntiLockoutActive    *bool  `json:"anti_lockout_active,omitempty"`
	FailedBlocklistCount int    `json:"failed_blocklist_count,omitempty"`
}

// EvaluateScoreResponse is the deterministic posture score returned by POST /v1/evaluate-score.
type EvaluateScoreResponse struct {
	OK           bool           `json:"ok"`
	NodeID       string         `json:"node_id"`
	EvaluatedAt  string         `json:"evaluated_at"`
	Score        int            `json:"score"`
	Grade        string         `json:"grade"`
	TotalPenalty int            `json:"total_penalty"`
	Penalties    ScorePenalties `json:"penalties"`
}

func (e *Engine) handleEvaluateScore(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req EvaluateScoreRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	resp, err := EvaluateScore(req, e.clock())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// EvaluateScore computes a deterministic 0..100 security posture score and A-F letter grade.
func EvaluateScore(req EvaluateScoreRequest, now time.Time) (EvaluateScoreResponse, error) {
	nodeID := req.NodeID
	if nodeID == "" {
		nodeID = DefaultNodeID
	} else if !isValidSlugID(nodeID) {
		return EvaluateScoreResponse{}, errors.New("invalid node_id")
	}

	evalTime := now.UTC()
	if strings.TrimSpace(req.EvaluatedAt) != "" {
		parsed, err := parseRFC3339Timestamp(req.EvaluatedAt)
		if err != nil {
			return EvaluateScoreResponse{}, errors.New("invalid evaluated_at timestamp")
		}
		evalTime = parsed
	}

	if req.FIMModified < 0 || req.FIMRemoved < 0 || req.FIMAdded < 0 ||
		req.OpenCritical < 0 || req.OpenHigh < 0 || req.OpenMedium < 0 ||
		req.FailedBlocklistCount < 0 {
		return EvaluateScoreResponse{}, errors.New("score counts must be non-negative")
	}

	antiLockoutActive := true
	if req.AntiLockoutActive != nil {
		antiLockoutActive = *req.AntiLockoutActive
	}

	penalties := ScorePenalties{
		FIM: cappedMulAdd(fimPenaltyCap,
			weightedCount{count: req.FIMModified, weight: fimModifiedWeight},
			weightedCount{count: req.FIMRemoved, weight: fimRemovedWeight},
			weightedCount{count: req.FIMAdded, weight: fimAddedWeight},
		),
		Intrusion: cappedMulAdd(intrusionPenaltyCap,
			weightedCount{count: req.OpenCritical, weight: intrusionCritWeight},
			weightedCount{count: req.OpenHigh, weight: intrusionHighWeight},
			weightedCount{count: req.OpenMedium, weight: intrusionMedWeight},
		),
		Blocklist: cappedMulAdd(blocklistPenaltyCap,
			weightedCount{count: req.FailedBlocklistCount, weight: blocklistFailWeight},
		),
	}
	if !req.LAPIConfigured {
		penalties.LAPI = lapiUnconfiguredPenalty
	} else if !req.LAPIReachable {
		penalties.LAPI = lapiUnreachablePenalty
	}
	if !antiLockoutActive {
		penalties.AntiLockout = antiLockoutOffPenalty
	}

	totalPenalty := penalties.FIM + penalties.Intrusion + penalties.LAPI + penalties.AntiLockout + penalties.Blocklist
	score := max(0, 100-totalPenalty)

	return EvaluateScoreResponse{
		OK:           true,
		NodeID:       nodeID,
		EvaluatedAt:  evalTime.Format(time.RFC3339),
		Score:        score,
		Grade:        gradeForScore(score),
		TotalPenalty: totalPenalty,
		Penalties:    penalties,
	}, nil
}

type weightedCount struct {
	count  int
	weight int
}

// cappedMulAdd computes sum(count * weight) capped at limit without signed integer overflow.
func cappedMulAdd(limit int, terms ...weightedCount) int {
	total := 0
	for _, term := range terms {
		remaining := limit - total
		if remaining <= 0 {
			return limit
		}
		if term.count <= 0 || term.weight <= 0 {
			continue
		}
		if term.count >= remaining || term.count*term.weight >= remaining {
			return limit
		}
		total += term.count * term.weight
	}
	return total
}

func gradeForScore(score int) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 80:
		return "B"
	case score >= 70:
		return "C"
	case score >= 60:
		return "D"
	case score >= 50:
		return "E"
	default:
		return "F"
	}
}
