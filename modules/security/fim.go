package security

import (
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

const maxFIMPathBytes = 512

var (
	sha256HexPattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	octalModePattern = regexp.MustCompile(`^[0-7]{3,4}$`)
)

// FIMFileEntry represents a normalized file-integrity baseline or observed record.
type FIMFileEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   string `json:"mode,omitempty"`
}

// EvaluateFIMRequest is the JSON payload accepted by POST /v1/evaluate-fim.
type EvaluateFIMRequest struct {
	BaselineID  string         `json:"baseline_id"`
	NodeID      string         `json:"node_id,omitempty"`
	EvaluatedAt string         `json:"evaluated_at,omitempty"`
	Baseline    []FIMFileEntry `json:"baseline"`
	Observed    []FIMFileEntry `json:"observed"`
}

// FIMEntryResult describes the deterministic drift status of one union path.
type FIMEntryResult struct {
	Path           string `json:"path"`
	Status         string `json:"status"`
	Reason         string `json:"reason,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	ObservedSHA256 string `json:"observed_sha256,omitempty"`
	ExpectedMode   string `json:"expected_mode,omitempty"`
	ObservedMode   string `json:"observed_mode,omitempty"`
}

// FIMSummary aggregates drift counts across all evaluated paths.
type FIMSummary struct {
	TotalPaths    int  `json:"total_paths"`
	Unchanged     int  `json:"unchanged"`
	Modified      int  `json:"modified"`
	Added         int  `json:"added"`
	Removed       int  `json:"removed"`
	DriftDetected bool `json:"drift_detected"`
}

// EvaluateFIMResponse is the deterministic response returned by POST /v1/evaluate-fim.
type EvaluateFIMResponse struct {
	OK             bool             `json:"ok"`
	BaselineID     string           `json:"baseline_id"`
	NodeID         string           `json:"node_id"`
	EvaluatedAt    string           `json:"evaluated_at"`
	BaselineSHA256 string           `json:"baseline_sha256"`
	ObservedSHA256 string           `json:"observed_sha256"`
	Results        []FIMEntryResult `json:"results"`
	Summary        FIMSummary       `json:"summary"`
}

func (e *Engine) handleEvaluateFIM(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req EvaluateFIMRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	resp, err := EvaluateFIM(req, e.clock())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// EvaluateFIM deterministically compares baseline and observed file-integrity sets.
func EvaluateFIM(req EvaluateFIMRequest, now time.Time) (EvaluateFIMResponse, error) {
	if !isValidSlugID(req.BaselineID) {
		return EvaluateFIMResponse{}, errors.New("invalid baseline_id")
	}
	nodeID := req.NodeID
	if nodeID == "" {
		nodeID = DefaultNodeID
	} else if !isValidSlugID(nodeID) {
		return EvaluateFIMResponse{}, errors.New("invalid node_id")
	}

	evalTime := now.UTC()
	if strings.TrimSpace(req.EvaluatedAt) != "" {
		parsed, err := parseRFC3339Timestamp(req.EvaluatedAt)
		if err != nil {
			return EvaluateFIMResponse{}, errors.New("invalid evaluated_at timestamp")
		}
		evalTime = parsed
	}

	baseline, baseMap, err := normalizeFIMEntries(req.Baseline, "baseline")
	if err != nil {
		return EvaluateFIMResponse{}, err
	}
	observed, obsMap, err := normalizeFIMEntries(req.Observed, "observed")
	if err != nil {
		return EvaluateFIMResponse{}, err
	}

	paths := make([]string, 0, len(baseMap)+len(obsMap))
	for p := range baseMap {
		paths = append(paths, p)
	}
	for p := range obsMap {
		if _, exists := baseMap[p]; !exists {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)

	results := make([]FIMEntryResult, 0, len(paths))
	summary := FIMSummary{TotalPaths: len(paths)}
	for _, p := range paths {
		b, inBase := baseMap[p]
		o, inObs := obsMap[p]
		switch {
		case inBase && !inObs:
			results = append(results, FIMEntryResult{
				Path:           p,
				Status:         "removed",
				ExpectedSHA256: b.SHA256,
				ExpectedMode:   b.Mode,
			})
			summary.Removed++
		case !inBase && inObs:
			results = append(results, FIMEntryResult{
				Path:           p,
				Status:         "added",
				ObservedSHA256: o.SHA256,
				ObservedMode:   o.Mode,
			})
			summary.Added++
		default:
			shaMatch := b.SHA256 == o.SHA256
			modeMatch := b.Mode == o.Mode
			res := FIMEntryResult{
				Path:           p,
				ExpectedSHA256: b.SHA256,
				ObservedSHA256: o.SHA256,
				ExpectedMode:   b.Mode,
				ObservedMode:   o.Mode,
			}
			switch {
			case shaMatch && modeMatch:
				res.Status = "unchanged"
				summary.Unchanged++
			case !shaMatch && !modeMatch:
				res.Status = "modified"
				res.Reason = "sha256_and_mode_mismatch"
				summary.Modified++
			case !shaMatch:
				res.Status = "modified"
				res.Reason = "sha256_mismatch"
				summary.Modified++
			default:
				res.Status = "modified"
				res.Reason = "mode_mismatch"
				summary.Modified++
			}
			results = append(results, res)
		}
	}
	summary.DriftDetected = summary.Modified > 0 || summary.Added > 0 || summary.Removed > 0

	return EvaluateFIMResponse{
		OK:             true,
		BaselineID:     req.BaselineID,
		NodeID:         nodeID,
		EvaluatedAt:    evalTime.Format(time.RFC3339),
		BaselineSHA256: canonicalSHA256(baseline),
		ObservedSHA256: canonicalSHA256(observed),
		Results:        results,
		Summary:        summary,
	}, nil
}

func normalizeFIMEntries(entries []FIMFileEntry, label string) ([]FIMFileEntry, map[string]FIMFileEntry, error) {
	if len(entries) > MaxFIMEntries {
		return nil, nil, errors.New("too many " + label + " entries")
	}
	norm := make([]FIMFileEntry, 0, len(entries))
	byPath := make(map[string]FIMFileEntry, len(entries))
	for _, entry := range entries {
		if !isStrictPOSIXAbsPath(entry.Path) {
			return nil, nil, errors.New("invalid " + label + " path")
		}
		if _, dup := byPath[entry.Path]; dup {
			return nil, nil, errors.New("duplicate " + label + " path")
		}
		if !sha256HexPattern.MatchString(entry.SHA256) {
			return nil, nil, errors.New("invalid " + label + " sha256")
		}
		mode := entry.Mode
		if mode != "" {
			if !octalModePattern.MatchString(mode) {
				return nil, nil, errors.New("invalid " + label + " mode")
			}
			if len(mode) == 3 {
				mode = "0" + mode
			}
		}
		cleaned := FIMFileEntry{
			Path:   entry.Path,
			SHA256: strings.ToLower(entry.SHA256),
			Mode:   mode,
		}
		norm = append(norm, cleaned)
		byPath[cleaned.Path] = cleaned
	}
	sort.Slice(norm, func(i, j int) bool {
		return norm[i].Path < norm[j].Path
	})
	return norm, byPath, nil
}

func isStrictPOSIXAbsPath(p string) bool {
	if p == "" || p == "/" || len(p) > maxFIMPathBytes {
		return false
	}
	if hasControlOrInvalidUTF8(p) || strings.TrimSpace(p) != p {
		return false
	}
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	if strings.Contains(p, `\`) || strings.Contains(p, "//") {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}
