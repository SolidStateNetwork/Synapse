package api

import (
	"net/http"

	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) serveBackupVerifyResultsList(w http.ResponseWriter, r *http.Request, svc *backupsvc.Service) {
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
	results, err := svc.ListVerifyResults(r.Context(), policyID, limit)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	if results == nil {
		results = []store.BackupVerifyResultRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"mode":           "shadow",
		"verify_results": results,
	})
}

func (s *Server) serveBackupDrillsList(w http.ResponseWriter, r *http.Request, svc *backupsvc.Service) {
	policyID, err := parseOptionalBackupID(r.URL.Query().Get("policy_id"))
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	runID, err := parseOptionalBackupID(r.URL.Query().Get("run_id"))
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	limit, err := parseBackupsQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	drills, err := svc.ListRestoreDrills(r.Context(), policyID, runID, limit)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	if drills == nil {
		drills = []store.BackupRestoreDrillRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"mode":   "shadow",
		"drills": drills,
	})
}

func (s *Server) serveBackupPolicyRun(
	w http.ResponseWriter,
	r *http.Request,
	svc *backupsvc.Service,
	actor, policyID string,
) {
	if err := decodeOptionalEmptyBackupJSON(r); err != nil {
		writeBackupsError(w, err)
		return
	}
	run, err := svc.RunBackup(r.Context(), actor, policyID)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":   true,
		"mode": "shadow",
		"run":  run,
	})
}

func (s *Server) serveBackupPolicyVerifyPBS(
	w http.ResponseWriter,
	r *http.Request,
	svc *backupsvc.Service,
	actor, policyID string,
) {
	if err := decodeOptionalEmptyBackupJSON(r); err != nil {
		writeBackupsError(w, err)
		return
	}
	res, err := svc.VerifyPBS(r.Context(), actor, policyID)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":            true,
		"mode":          "shadow",
		"verify_result": res,
	})
}

func (s *Server) serveBackupRunDrill(
	w http.ResponseWriter,
	r *http.Request,
	svc *backupsvc.Service,
	actor, runID string,
) {
	if err := decodeOptionalEmptyBackupJSON(r); err != nil {
		writeBackupsError(w, err)
		return
	}
	drill, err := svc.RunRestoreDrill(r.Context(), actor, runID)
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":    true,
		"mode":  "shadow",
		"drill": drill,
	})
}

func (s *Server) serveBackupEvaluateDue(w http.ResponseWriter, r *http.Request, svc *backupsvc.Service) {
	if err := decodeOptionalEmptyBackupJSON(r); err != nil {
		writeBackupsError(w, err)
		return
	}
	summary, err := svc.EvaluateAndRunDue(r.Context())
	if err != nil {
		writeBackupsError(w, err)
		return
	}
	if summary.PrunedRunIDs == nil {
		summary.PrunedRunIDs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"mode":    "shadow",
		"summary": summary,
	})
}
