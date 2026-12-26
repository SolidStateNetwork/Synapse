package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/gatecheck"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultGatesListLimit = 20
	maxGatesListLimit     = 200
)

var gateEvalIDRx = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type gateEvaluatePayload struct {
	ShadowDays      int  `json:"shadow_days,omitempty"`
	PanicShadowDays int  `json:"panic_shadow_days,omitempty"`
	StandbyDays     int  `json:"standby_days,omitempty"`
	Persist         bool `json:"persist,omitempty"`
}

func (s *Server) handleGatesRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if r.Method != http.MethodGet {
		s.requireMethodNotAllowed(w, r, http.MethodGet)
		return
	}
	s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
		s.serveGatesStatus(rw, req)
	})
}

func (s *Server) handleGatesSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/v2/gates/")
	if sub == "" || strings.Contains(sub, "/") {
		s.notFoundAfterAuth(w, r)
		return
	}
	switch sub {
	case "status":
		if r.Method != http.MethodGet {
			s.requireMethodNotAllowed(w, r, http.MethodGet)
			return
		}
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			s.serveGatesStatus(rw, req)
		})
	case "evaluate":
		if r.Method != http.MethodPost {
			s.requireMethodNotAllowed(w, r, http.MethodPost)
			return
		}
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveGatesEvaluate(rw, req, sess)
		})
	case "export":
		if r.Method != http.MethodGet {
			s.requireMethodNotAllowed(w, r, http.MethodGet)
			return
		}
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveGatesExport(rw, req, sess)
		})
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) serveGatesStatus(w http.ResponseWriter, r *http.Request) {
	if r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	q, err := parseStrictArchiveQuery(r.URL.RawQuery, "limit", "verdict")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	verdict := strings.TrimSpace(q.Get("verdict"))
	if verdict != "" && verdict != gatecheck.VerdictReadyForOwnerReview && verdict != gatecheck.VerdictBlocked {
		writeError(w, http.StatusBadRequest, "invalid verdict filter")
		return
	}
	limit := defaultGatesListLimit
	if rawLim := strings.TrimSpace(q.Get("limit")); rawLim != "" {
		n, convErr := strconv.Atoi(rawLim)
		if convErr != nil || n < 1 || n > maxGatesListLimit {
			writeError(w, http.StatusBadRequest, "invalid limit parameter")
			return
		}
		limit = n
	}
	evals, err := s.deps.Store.ListReplacementGateEvaluations(r.Context(), verdict, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load replacement gate evaluations")
		return
	}
	if evals == nil {
		evals = []store.ReplacementGateEvaluation{}
	}
	var latest *store.ReplacementGateEvaluation
	if len(evals) > 0 {
		l := evals[0]
		latest = &l
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                     true,
		"cutover_allowed":        false,
		"advisory_estimate_e16":  true,
		"owner_signoff_required": true,
		"defaults": map[string]int{
			"shadow_days_target":       gatecheck.DefaultShadowDaysTarget,
			"panic_shadow_days_target": gatecheck.DefaultPanicShadowDaysTarget,
			"standby_days_target":      gatecheck.DefaultStandbyDaysTarget,
		},
		"latest":      latest,
		"evaluations": evals,
	})
}

func (s *Server) serveGatesEvaluate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body gateEvaluatePayload
	if err := decodeCoreUpdateJSON(r, &body, true); err != nil {
		writeCoreUpdateDecodeError(w, err)
		return
	}
	ctx, cancel := s.beginCoreUpdateMutation(r.Context(), w)
	defer cancel()

	actor := "user:" + sess.User.Username
	rep, err := gatecheck.Evaluate(ctx, s.deps.Store, s.deps.Audit, gatecheck.Config{
		ShadowDaysTarget:      body.ShadowDays,
		PanicShadowDaysTarget: body.PanicShadowDays,
		StandbyDaysTarget:     body.StandbyDays,
		Actor:                 actor,
		Persist:               body.Persist,
	})
	if err != nil {
		if errors.Is(err, gatecheck.ErrInvalidConfig) || errors.Is(err, gatecheck.ErrTracksPayloadTooLarge) {
			writeError(w, http.StatusUnprocessableEntity, "invalid gate evaluation configuration")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to evaluate replacement gates")
		return
	}
	if body.Persist {
		persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), coreUpdatePersistTimeout)
		defer persistCancel()
		if _, err := s.deps.Audit.Append(persistCtx, audit.EntryInput{
			Actor:   actor,
			Action:  "gates.evaluate",
			Target:  "replacement_gates",
			Status:  "ok",
			Summary: fmt.Sprintf("Evaluated replacement gates: verdict=%s ready=%d blocked=%d", rep.OverallVerdict, rep.ReadyTracks, rep.BlockedTracks),
			Details: map[string]any{
				"verdict":         rep.OverallVerdict,
				"ready_tracks":    rep.ReadyTracks,
				"blocked_tracks":  rep.BlockedTracks,
				"cutover_allowed": false,
			},
		}); err != nil {
			log.Printf("[gates] failed to persist evaluation audit entry")
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"persisted": body.Persist,
		"report":    rep,
	})
}

func (s *Server) serveGatesExport(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	q, err := parseStrictArchiveQuery(r.URL.RawQuery, "format", "evaluation_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "markdown" {
		writeError(w, http.StatusBadRequest, "format must be json or markdown")
		return
	}
	evalID := strings.TrimSpace(q.Get("evaluation_id"))
	if evalID != "" && (!gateEvalIDRx.MatchString(evalID) || strings.Contains(evalID, "..")) {
		writeError(w, http.StatusBadRequest, "invalid evaluation_id")
		return
	}

	var rep *gatecheck.Report
	fileSlug := "latest"
	if evalID != "" {
		fileSlug = evalID
		rep, err = s.loadGateReportByID(r.Context(), evalID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "replacement gate evaluation not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load replacement gate evaluation")
			return
		}
	} else {
		rep, err = gatecheck.Evaluate(r.Context(), s.deps.Store, s.deps.Audit, gatecheck.Config{
			Actor:   "user:" + sess.User.Username,
			Persist: false,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to evaluate replacement gates")
			return
		}
	}

	if format == "markdown" {
		md, renderErr := gatecheck.RenderMarkdown(rep)
		if renderErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to render gate report")
			return
		}
		writeRawGateDownload(w, "text/markdown; charset=utf-8", "replacement-gates-"+fileSlug+".md", []byte(md))
		return
	}
	raw, renderErr := gatecheck.RenderJSON(rep)
	if renderErr != nil {
		writeError(w, http.StatusInternalServerError, "failed to render gate report")
		return
	}
	writeRawGateDownload(w, "application/json; charset=utf-8", "replacement-gates-"+fileSlug+".json", raw)
}

func (s *Server) loadGateReportByID(ctx context.Context, evalID string) (*gatecheck.Report, error) {
	row, err := s.deps.Store.GetReplacementGateEvaluation(ctx, evalID)
	if err != nil {
		return nil, err
	}
	var tracks []gatecheck.TrackReport
	if err := json.Unmarshal([]byte(row.TracksJSON), &tracks); err != nil {
		return nil, err
	}
	reasonSet := make(map[string]struct{})
	auditReason := ""
	if !row.AuditChainValid {
		auditReason = "audit_chain_invalid"
		reasonSet[auditReason] = struct{}{}
	} else if row.AuditEntryCount == 0 {
		auditReason = "audit_chain_empty"
		reasonSet[auditReason] = struct{}{}
	}
	for _, tr := range tracks {
		if tr.Verdict != gatecheck.VerdictReadyForOwnerReview {
			for _, rc := range tr.ReasonCodes {
				reasonSet[rc] = struct{}{}
			}
		}
	}
	reasons := make([]string, 0, len(reasonSet))
	for rc := range reasonSet {
		reasons = append(reasons, rc)
	}
	sort.Strings(reasons)
	return &gatecheck.Report{
		SchemaVersion:         gatecheck.SchemaVersion,
		OverallVerdict:        row.OverallVerdict,
		ReadyTracks:           row.ReadyTracks,
		BlockedTracks:         row.BlockedTracks,
		ShadowDaysTarget:      row.ShadowDaysTarget,
		PanicShadowDaysTarget: row.PanicShadowDaysTarget,
		StandbyDaysTarget:     row.StandbyDaysTarget,
		AdvisoryEstimateE16:   true,
		OwnerSignoffRequired:  true,
		CutoverAllowed:        false,
		AuditChainValid:       row.AuditChainValid,
		AuditEntryCount:       row.AuditEntryCount,
		AuditReason:           auditReason,
		ReasonCodes:           reasons,
		Tracks:                tracks,
		ReportSHA256:          row.ReportSHA256,
		Actor:                 row.Actor,
		EvaluatedAt:           row.EvaluatedAt,
	}, nil
}

func writeRawGateDownload(rawW http.ResponseWriter, contentType, filename string, data []byte) {
	rawW.Header().Set("Cache-Control", "no-store")
	rawW.Header().Set("X-Content-Type-Options", "nosniff")
	rawW.Header().Set("Content-Type", contentType)
	rawW.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	rawW.WriteHeader(http.StatusOK)
	_, _ = rawW.Write(data)
}
