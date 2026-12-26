package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) handleCoreUpdateRoute(w http.ResponseWriter, r *http.Request) {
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
		s.serveCoreUpdateStatus(rw, req)
	})
}

func (s *Server) handleCoreUpdateSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/v2/core-update/")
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
			s.serveCoreUpdateStatus(rw, req)
		})
	case "events":
		if r.Method != http.MethodGet {
			s.requireMethodNotAllowed(w, r, http.MethodGet)
			return
		}
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			s.serveCoreUpdateEvents(rw, req)
		})
	case "check", "stage", "apply", "confirm", "rollback":
		if r.Method != http.MethodPost {
			s.requireMethodNotAllowed(w, r, http.MethodPost)
			return
		}
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveCoreUpdateMutation(rw, req, sess, sub)
		})
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) requireMethodNotAllowed(w http.ResponseWriter, r *http.Request, allow string) {
	s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
		rw.Header().Set("Allow", allow)
		writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
	})
}

func (s *Server) ensureCoreUpdateManager(w http.ResponseWriter) *coreupdate.Manager {
	if s.deps.CoreUpdate == nil {
		writeError(w, http.StatusServiceUnavailable, "core update manager unavailable")
		return nil
	}
	return s.deps.CoreUpdate
}

func (s *Server) serveCoreUpdateStatus(w http.ResponseWriter, r *http.Request) {
	mgr := s.ensureCoreUpdateManager(w)
	if mgr == nil {
		return
	}
	if r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	q, err := parseStrictArchiveQuery(r.URL.RawQuery, "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	limit, err := parseCoreUpdateLimit(q.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	stateInitialized := true
	var statePtr *coreupdate.UpdateState
	st, err := mgr.Status()
	if errors.Is(err, coreupdate.ErrStateMissing) {
		stateInitialized = false
	} else if err != nil {
		writeCoreUpdateError(w, err)
		return
	} else {
		statePtr = &st
	}
	checkpoints, err := mgr.ListCheckpoints(limit)
	if err != nil {
		writeCoreUpdateError(w, err)
		return
	}
	if checkpoints == nil {
		checkpoints = []coreupdate.Checkpoint{}
	}
	events, err := s.deps.Store.ListCoreUpdateEvents(r.Context(), "", "", limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load core update events")
		return
	}
	if events == nil {
		events = []store.CoreUpdateEvent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"configured":          true,
		"keys_configured":     s.deps.Config.CoreUpdateKeysConfigured,
		"allow_loopback_http": s.deps.Config.CoreUpdateAllowLoopbackHTTP,
		"default_channel":     s.defaultCoreUpdateChannel(),
		"state_initialized":   stateInitialized,
		"state":               statePtr,
		"checkpoints":         checkpoints,
		"events":              events,
	})
}

func (s *Server) serveCoreUpdateEvents(w http.ResponseWriter, r *http.Request) {
	if s.ensureCoreUpdateManager(w) == nil {
		return
	}
	if r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	q, err := parseStrictArchiveQuery(r.URL.RawQuery, "action", "outcome", "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	action := strings.TrimSpace(q.Get("action"))
	if !isAllowedCoreUpdateActionFilter(action) {
		writeError(w, http.StatusBadRequest, "invalid action filter")
		return
	}
	outcome := strings.TrimSpace(q.Get("outcome"))
	if !isAllowedCoreUpdateOutcomeFilter(outcome) {
		writeError(w, http.StatusBadRequest, "invalid outcome filter")
		return
	}
	limit, err := parseCoreUpdateLimit(q.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	events, err := s.deps.Store.ListCoreUpdateEvents(r.Context(), action, outcome, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load core update events")
		return
	}
	if events == nil {
		events = []store.CoreUpdateEvent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "events": events})
}

func (s *Server) serveCoreUpdateMutation(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, action string) {
	mgr := s.ensureCoreUpdateManager(w)
	if mgr == nil {
		return
	}
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	actor := "user:" + sess.User.Username
	ctx, cancel := s.beginCoreUpdateMutation(r.Context(), w)
	defer cancel()

	switch action {
	case "check", "stage":
		s.serveCoreUpdateCheckOrStage(ctx, w, r, mgr, actor, action)
	case "apply":
		s.serveCoreUpdateApply(ctx, w, r, mgr, actor)
	case "confirm":
		s.serveCoreUpdateConfirm(ctx, w, r, mgr, actor)
	case "rollback":
		s.serveCoreUpdateRollback(ctx, w, r, mgr, actor)
	}
}

func (s *Server) serveCoreUpdateCheckOrStage(ctx context.Context, w http.ResponseWriter, r *http.Request, mgr *coreupdate.Manager, actor, action string) {
	var body coreUpdateCheckStagePayload
	if err := decodeCoreUpdateJSON(r, &body, false); err != nil {
		writeCoreUpdateDecodeError(w, err)
		return
	}
	manifestURL := strings.TrimSpace(body.ManifestURL)
	channel := strings.TrimSpace(body.Channel)
	if hasArchiveControlOrFormat(body.ManifestURL) || hasArchiveControlOrFormat(body.Channel) || manifestURL == "" || channel == "" {
		writeError(w, http.StatusBadRequest, "manifest_url and channel are required")
		return
	}
	if err := coreupdate.ValidateChannel(channel); err != nil {
		writeError(w, http.StatusBadRequest, "invalid release channel")
		return
	}
	if !s.deps.Config.CoreUpdateKeysConfigured {
		s.failCoreUpdateEvent(ctx, w, action, channel, actor, http.StatusUnprocessableEntity, "keys_not_configured", "core update signing keys are not configured")
		return
	}
	if _, err := coreupdate.ValidateFetchURL(manifestURL, s.deps.Config.CoreUpdateAllowLoopbackHTTP); err != nil {
		_, reasonClass, msg := classifyCoreUpdateError(err)
		s.failCoreUpdateEvent(ctx, w, action, channel, actor, http.StatusUnprocessableEntity, reasonClass, msg)
		return
	}
	if action == "check" {
		res, err := mgr.Check(ctx, manifestURL, channel)
		if err != nil {
			code, reasonClass, msg := classifyCoreUpdateError(err)
			s.failCoreUpdateEvent(ctx, w, "check", channel, actor, code, reasonClass, msg)
			return
		}
		s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
			Action: "check", Channel: res.Channel, Outcome: "ok",
			FromVersion: res.CurrentVersion, ToVersion: res.TargetVersion,
			ArtifactSHA256: res.ArtifactSHA256, Actor: actor, ReasonClass: "none",
		}, "ok", "Core update check completed")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
		return
	}
	res, err := mgr.Stage(ctx, manifestURL, channel)
	if err != nil {
		code, reasonClass, msg := classifyCoreUpdateError(err)
		s.failCoreUpdateEvent(ctx, w, "stage", channel, actor, code, reasonClass, msg)
		return
	}
	outcome := "ok"
	if res.Outcome == "noop" {
		outcome = "noop"
	}
	s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
		Action: "stage", Channel: res.Channel, Outcome: outcome,
		ActiveSlot: res.State.ActiveSlot, TargetSlot: res.TargetSlot,
		FromVersion: res.FromVersion, ToVersion: res.TargetVersion,
		ArtifactSHA256: res.SHA256, SignerID: res.KeyID,
		CheckpointID: res.CheckpointID, Actor: actor, ReasonClass: "none",
	}, outcome, "Core update stage completed")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (s *Server) serveCoreUpdateApply(ctx context.Context, w http.ResponseWriter, r *http.Request, mgr *coreupdate.Manager, actor string) {
	var empty struct{}
	if err := decodeCoreUpdateJSON(r, &empty, true); err != nil {
		writeCoreUpdateDecodeError(w, err)
		return
	}
	res, err := mgr.Apply(ctx)
	if err != nil {
		code, reasonClass, msg := classifyCoreUpdateError(err)
		s.failCoreUpdateEvent(ctx, w, "apply", "", actor, code, reasonClass, msg)
		return
	}
	s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
		Action: "apply", Channel: res.State.Channel, Outcome: "ok",
		ActiveSlot: res.ActiveSlot, TargetSlot: res.ActiveSlot,
		FromVersion: res.State.PreviousVersion, ToVersion: res.ActiveVersion,
		ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID,
		CheckpointID: res.State.CheckpointID, Actor: actor, ReasonClass: "none",
	}, "ok", "Core update applied; awaiting confirmation")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (s *Server) serveCoreUpdateConfirm(ctx context.Context, w http.ResponseWriter, r *http.Request, mgr *coreupdate.Manager, actor string) {
	var body coreUpdateConfirmPayload
	if err := decodeCoreUpdateJSON(r, &body, true); err != nil {
		writeCoreUpdateDecodeError(w, err)
		return
	}
	healthzURL := strings.TrimSpace(body.HealthzURL)
	if hasArchiveControlOrFormat(body.HealthzURL) {
		writeError(w, http.StatusBadRequest, "invalid healthz_url")
		return
	}
	if body.TimeoutMs < 0 || (body.TimeoutMs != 0 && (body.TimeoutMs < minWatchdogTimeoutMs || body.TimeoutMs > maxWatchdogTimeoutMs)) {
		writeError(w, http.StatusBadRequest, "timeout_ms must be between 100 and 25000")
		return
	}
	preState, preErr := mgr.Status()
	fromVersion := ""
	wasPending := true
	if preErr == nil {
		fromVersion = preState.ActiveVersion
		wasPending = preState.PendingConfirmation
	}
	if healthzURL == "" {
		st, err := mgr.Confirm(ctx)
		if err != nil {
			code, reasonClass, msg := classifyCoreUpdateError(err)
			s.failCoreUpdateEvent(ctx, w, "confirm", "", actor, code, reasonClass, msg)
			return
		}
		outcome := "ok"
		if !wasPending {
			outcome = "noop"
		}
		s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
			Action: "confirm", Channel: st.Channel, Outcome: outcome,
			ActiveSlot: st.ActiveSlot, FromVersion: fromVersion, ToVersion: st.ActiveVersion,
			ArtifactSHA256: st.ActiveSHA256, SignerID: st.ActiveKeyID,
			CheckpointID: st.CheckpointID, Actor: actor, ReasonClass: "none",
		}, outcome, "Core update confirmed manually")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "manual", "state": st})
		return
	}
	if _, err := coreupdate.ValidateFetchURL(healthzURL, s.deps.Config.CoreUpdateAllowLoopbackHTTP); err != nil {
		_, reasonClass, msg := classifyCoreUpdateError(err)
		s.failCoreUpdateEvent(ctx, w, "confirm", "", actor, http.StatusUnprocessableEntity, reasonClass, msg)
		return
	}
	timeoutMs := body.TimeoutMs
	if timeoutMs == 0 {
		timeoutMs = defaultWatchdogTimeoutMs
	}
	res, err := mgr.ConfirmOrRollback(ctx, healthzURL, time.Duration(timeoutMs)*time.Millisecond)
	s.writeWatchdogResult(ctx, w, actor, fromVersion, res, err)
}

func (s *Server) serveCoreUpdateRollback(ctx context.Context, w http.ResponseWriter, r *http.Request, mgr *coreupdate.Manager, actor string) {
	var body coreUpdateRollbackPayload
	if err := decodeCoreUpdateJSON(r, &body, true); err != nil {
		writeCoreUpdateDecodeError(w, err)
		return
	}
	if len(body.Reason) > maxCoreUpdateRollbackReason || hasArchiveControlOrFormat(body.Reason) ||
		strings.Contains(body.Reason, "://") || strings.Contains(body.Reason, "//") {
		s.failCoreUpdateEvent(ctx, w, "rollback", "", actor, http.StatusUnprocessableEntity, "invalid_reason", "rollback reason is invalid or contains forbidden URL syntax")
		return
	}
	fromVersion := ""
	if preState, preErr := mgr.Status(); preErr == nil {
		fromVersion = preState.ActiveVersion
	}
	res, err := mgr.Rollback(ctx, strings.TrimSpace(body.Reason))
	if err != nil {
		code, reasonClass, msg := classifyCoreUpdateError(err)
		s.failCoreUpdateEvent(ctx, w, "rollback", "", actor, code, reasonClass, msg)
		return
	}
	s.recordCoreUpdateEventAndAudit(ctx, store.CoreUpdateEvent{
		Action: "rollback", Channel: res.State.Channel, Outcome: "rolled_back",
		ActiveSlot: res.RestoredSlot, FromVersion: fromVersion, ToVersion: res.RestoredVersion,
		ArtifactSHA256: res.State.ActiveSHA256, SignerID: res.State.ActiveKeyID,
		CheckpointID: res.State.CheckpointID, Actor: actor, ReasonClass: "manual_rollback",
	}, "rolled_back", "Core update rolled back to previous slot")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}
