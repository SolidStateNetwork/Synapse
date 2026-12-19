package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultBackupsListLimit = 50
	maxBackupsListLimit     = 500
)

type backupPolicyPatchPayload struct {
	ID                  *string `json:"id"`
	Name                *string `json:"name"`
	Kind                *string `json:"kind"`
	Enabled             *bool   `json:"enabled"`
	IntervalS           *int64  `json:"interval_s"`
	DrillIntervalS      *int64  `json:"drill_interval_s"`
	RetainCount         *int    `json:"retain_count"`
	IncludeLexicon      *bool   `json:"include_lexicon"`
	PBSDatastore        *string `json:"pbs_datastore"`
	PBSNode             *string `json:"pbs_node"`
	PBSStaleHours       *int    `json:"pbs_stale_hours"`
	PBSTimeoutMS        *int    `json:"pbs_timeout_ms"`
	PBSBaseURL          *string `json:"pbs_base_url"`
	PBSAuthID           *string `json:"pbs_auth_id"`
	PBSAuthSecret       *string `json:"pbs_auth_secret"`
	ClearPBSCredentials *bool   `json:"clear_pbs_credentials"`
}

func (s *Server) handleBackupsSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}

	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/backups/")
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}

	role := ""
	if r.Method != http.MethodGet {
		role = auth.RoleAdmin
	}

	valid := false
	switch {
	case len(parts) == 1 && (parts[0] == "status" || parts[0] == "runs" || parts[0] == "verify-results" || parts[0] == "drills"):
		valid = r.Method == http.MethodGet
	case len(parts) == 1 && parts[0] == "policies":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
	case len(parts) == 2 && parts[0] == "policies":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPatch || r.Method == http.MethodDelete
	case len(parts) == 2 && parts[0] == "runs":
		valid = r.Method == http.MethodGet
	case len(parts) == 3 && parts[0] == "policies" && (parts[2] == "run" || parts[2] == "verify-pbs"):
		valid = r.Method == http.MethodPost
	case len(parts) == 3 && parts[0] == "runs" && parts[2] == "drill":
		valid = r.Method == http.MethodPost
	case len(parts) == 1 && parts[0] == "evaluate-due":
		valid = r.Method == http.MethodPost
	default:
		s.notFoundAfterAuth(w, r)
		return
	}

	if !valid {
		s.requireAuthenticated(w, r, role, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Backups == nil {
			writeBackupsError(rw, backupsvc.ErrModuleUnavailable)
			return
		}
		s.serveBackupsSubpath(rw, req, sess, parts)
	})
}

func (s *Server) serveBackupsSubpath(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	parts []string,
) {
	svc := s.deps.Backups
	actor := "user:" + sess.User.Username

	switch {
	case len(parts) == 1 && parts[0] == "status":
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"mode":             "shadow",
			"module_available": svc.ModuleAvailable(r.Context()),
		})
	case len(parts) == 1 && parts[0] == "policies" && r.Method == http.MethodGet:
		s.serveBackupPoliciesList(w, r, svc)
	case len(parts) == 1 && parts[0] == "policies":
		s.serveBackupPolicyCreate(w, r, svc, actor)
	case len(parts) == 2 && parts[0] == "policies":
		s.serveBackupPolicyByID(w, r, svc, actor, parts[1])
	case len(parts) == 1 && parts[0] == "runs":
		s.serveBackupRunsList(w, r, svc)
	case len(parts) == 2 && parts[0] == "runs":
		s.serveBackupRunGet(w, r, svc, parts[1])
	case len(parts) == 1 && parts[0] == "verify-results":
		s.serveBackupVerifyResultsList(w, r, svc)
	case len(parts) == 1 && parts[0] == "drills":
		s.serveBackupDrillsList(w, r, svc)
	case len(parts) == 3 && parts[0] == "policies" && parts[2] == "run":
		s.serveBackupPolicyRun(w, r, svc, actor, parts[1])
	case len(parts) == 3 && parts[0] == "policies" && parts[2] == "verify-pbs":
		s.serveBackupPolicyVerifyPBS(w, r, svc, actor, parts[1])
	case len(parts) == 3 && parts[0] == "runs" && parts[2] == "drill":
		s.serveBackupRunDrill(w, r, svc, actor, parts[1])
	case len(parts) == 1 && parts[0] == "evaluate-due":
		s.serveBackupEvaluateDue(w, r, svc)
	}
}

func (s *Server) serveBackupPoliciesList(w http.ResponseWriter, r *http.Request, svc *backupsvc.Service) {
	policies, err := svc.ListPolicies(r.Context())
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	if policies == nil {
		policies = []backupsvc.PolicyView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"mode":             "shadow",
		"module_available": svc.ModuleAvailable(r.Context()),
		"policies":         policies,
	})
}

func (s *Server) serveBackupPolicyCreate(
	w http.ResponseWriter,
	r *http.Request,
	svc *backupsvc.Service,
	actor string,
) {
	var in backupsvc.PolicyInput
	if r.Body == nil || backupsvc.DecodeJSON(r.Body, &in) != nil {
		writeBackupsError(w, backupsvc.ErrInvalidInput)
		return
	}
	pol, err := svc.CreatePolicy(r.Context(), actor, in)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":     true,
		"mode":   "shadow",
		"policy": pol,
	})
}

func (s *Server) serveBackupPolicyByID(
	w http.ResponseWriter,
	r *http.Request,
	svc *backupsvc.Service,
	actor, id string,
) {
	if r.Method == http.MethodDelete {
		if err := svc.DeletePolicy(r.Context(), actor, id); err != nil {
			writeBackupsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"mode":    "shadow",
			"deleted": id,
		})
		return
	}

	existing, err := svc.GetPolicy(r.Context(), id)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"mode":   "shadow",
			"policy": existing,
		})
		return
	}

	var patch backupPolicyPatchPayload
	if r.Body == nil || backupsvc.DecodeJSON(r.Body, &patch) != nil {
		writeBackupsError(w, backupsvc.ErrInvalidInput)
		return
	}
	merged, err := mergeBackupPolicyPatch(existing, id, patch)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	updated, err := svc.UpdatePolicy(r.Context(), actor, id, merged)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"mode":   "shadow",
		"policy": updated,
	})
}

func mergeBackupPolicyPatch(
	existing backupsvc.PolicyView,
	id string,
	patch backupPolicyPatchPayload,
) (backupsvc.PolicyInput, error) {
	if patch.ID != nil && *patch.ID != id {
		return backupsvc.PolicyInput{}, backupsvc.ErrInvalidInput
	}
	if patch.Kind != nil && *patch.Kind != existing.Kind {
		return backupsvc.PolicyInput{}, backupsvc.ErrInvalidInput
	}
	merged := backupsvc.PolicyInput{
		ID:             existing.ID,
		Name:           existing.Name,
		Kind:           existing.Kind,
		Enabled:        existing.Enabled,
		IntervalS:      existing.IntervalS,
		DrillIntervalS: existing.DrillIntervalS,
		RetainCount:    existing.RetainCount,
		IncludeLexicon: existing.IncludeLexicon,
		PBSDatastore:   existing.PBSDatastore,
		PBSNode:        existing.PBSNode,
		PBSStaleHours:  existing.PBSStaleHours,
		PBSTimeoutMS:   existing.PBSTimeoutMS,
	}
	if patch.Name != nil {
		merged.Name = *patch.Name
	}
	if patch.Enabled != nil {
		merged.Enabled = *patch.Enabled
	}
	if patch.IntervalS != nil {
		merged.IntervalS = *patch.IntervalS
	}
	if patch.DrillIntervalS != nil {
		merged.DrillIntervalS = *patch.DrillIntervalS
	}
	if patch.RetainCount != nil {
		if *patch.RetainCount < 1 {
			return backupsvc.PolicyInput{}, backupsvc.ErrInvalidInput
		}
		merged.RetainCount = *patch.RetainCount
	}
	if patch.IncludeLexicon != nil {
		merged.IncludeLexicon = *patch.IncludeLexicon
	}
	if patch.PBSDatastore != nil {
		merged.PBSDatastore = *patch.PBSDatastore
	}
	if patch.PBSNode != nil {
		merged.PBSNode = *patch.PBSNode
	}
	if patch.PBSStaleHours != nil {
		if *patch.PBSStaleHours < 1 {
			return backupsvc.PolicyInput{}, backupsvc.ErrInvalidInput
		}
		merged.PBSStaleHours = *patch.PBSStaleHours
	}
	if patch.PBSTimeoutMS != nil {
		if *patch.PBSTimeoutMS < backupsvc.MinPBSTimeoutMS {
			return backupsvc.PolicyInput{}, backupsvc.ErrInvalidInput
		}
		merged.PBSTimeoutMS = *patch.PBSTimeoutMS
	}
	if patch.PBSBaseURL != nil {
		merged.PBSBaseURL = *patch.PBSBaseURL
	}
	if patch.PBSAuthID != nil {
		merged.PBSAuthID = *patch.PBSAuthID
	}
	if patch.PBSAuthSecret != nil {
		merged.PBSAuthSecret = *patch.PBSAuthSecret
	}
	if patch.ClearPBSCredentials != nil {
		merged.ClearPBSCredentials = *patch.ClearPBSCredentials
	}
	return merged, nil
}

func (s *Server) serveBackupRunsList(w http.ResponseWriter, r *http.Request, svc *backupsvc.Service) {
	policyID, err := parseOptionalBackupID(r.URL.Query().Get("policy_id"))
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	limit, err := parseBackupsQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	runs, err := svc.ListRuns(r.Context(), policyID, limit)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	if runs == nil {
		runs = []store.BackupRunRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"mode": "shadow",
		"runs": runs,
	})
}

func (s *Server) serveBackupRunGet(w http.ResponseWriter, r *http.Request, svc *backupsvc.Service, id string) {
	run, err := svc.GetRun(r.Context(), id)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"mode": "shadow",
		"run":  run,
	})
}

func parseOptionalBackupID(raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", backupsvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if err := backupsvc.ValidateID(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

func parseBackupsQueryLimit(raw string) (int, error) {
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return 0, backupsvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultBackupsListLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxBackupsListLimit {
		return 0, backupsvc.ErrInvalidInput
	}
	return n, nil
}

func decodeOptionalEmptyBackupJSON(r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		return backupsvc.ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var empty struct{}
	return backupsvc.DecodeJSON(bytes.NewReader(trimmed), &empty)
}

func writeBackupsError(w http.ResponseWriter, err error) {
	code, message := http.StatusBadGateway, "backup request failed"
	switch {
	case errors.Is(err, backupsvc.ErrInvalidInput), errors.Is(err, backupsvc.ErrPathViolation):
		code, message = http.StatusBadRequest, "invalid backup input"
	case errors.Is(err, backupsvc.ErrNotFound):
		code, message = http.StatusNotFound, "backup resource not found"
	case errors.Is(err, backupsvc.ErrExists):
		code, message = http.StatusConflict, "backup resource conflict"
	case errors.Is(err, backupsvc.ErrCapacity):
		code, message = http.StatusConflict, "backup resource limit reached"
	case errors.Is(err, backupsvc.ErrArchiveTooLarge):
		code, message = http.StatusRequestEntityTooLarge, "backup archive exceeds size limit"
	case errors.Is(err, backupsvc.ErrModuleUnavailable):
		code, message = http.StatusServiceUnavailable, "backup module unavailable"
	case errors.Is(err, backupsvc.ErrSecretsUnavailable):
		code, message = http.StatusServiceUnavailable, "backup secret store unavailable"
	}
	writeError(w, code, message)
}
