package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) handleCockpitRoute(w http.ResponseWriter, r *http.Request) {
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
		s.serveCockpitOverview(rw, req)
	})
}

func (s *Server) handleCockpitSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if hasCockpitControlOrFormat(r.URL.Path) || hasCockpitControlOrFormat(r.URL.RawPath) {
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			writeError(rw, http.StatusBadRequest, "invalid request path")
		})
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/v2/cockpit/")
	switch {
	case sub == "status":
		if r.Method != http.MethodGet {
			s.requireMethodNotAllowed(w, r, http.MethodGet)
			return
		}
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			s.serveCockpitStatus(rw, req)
		})
	case sub == "charts":
		if r.Method != http.MethodGet {
			s.requireMethodNotAllowed(w, r, http.MethodGet)
			return
		}
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			s.serveCockpitCharts(rw, req)
		})
	case sub == "services" || strings.HasPrefix(sub, "services/"):
		s.dispatchCockpitServices(w, r, sub)
	case sub == "upgrades" || strings.HasPrefix(sub, "upgrades/"):
		s.dispatchCockpitUpgrades(w, r, sub)
	case sub == "gateways" || strings.HasPrefix(sub, "gateways/"):
		s.dispatchCockpitGateways(w, r, sub)
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) serveCockpitOverview(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	st, err := svc.Status(r.Context())
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	services, err := svc.ListServiceUnits(r.Context(), "", "", cockpitDefaultLimit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	upgrades, err := svc.ListUpgradePlans(r.Context(), "", cockpitDefaultLimit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	gateways := []cockpitsvc.GatewayView{}
	if st.VaultAvailable {
		list, gErr := svc.ListGateways(r.Context())
		if gErr != nil && !errors.Is(gErr, cockpitsvc.ErrVaultUnavailable) {
			writeCockpitError(w, gErr)
			return
		}
		if list != nil {
			gateways = list
		}
	}
	checks, err := svc.ListGatewayChecks(r.Context(), "", cockpitDefaultLimit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	exports, err := svc.ListUsageExports(r.Context(), "", cockpitDefaultLimit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	if services == nil {
		services = []store.CockpitServiceUnit{}
	}
	if upgrades == nil {
		upgrades = []store.CockpitUpgradePlan{}
	}
	if checks == nil {
		checks = []store.CockpitGatewayCheck{}
	}
	if exports == nil {
		exports = []store.ERPUsageExport{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"status":         st,
		"services":       services,
		"upgrades":       upgrades,
		"gateways":       gateways,
		"gateway_checks": checks,
		"usage_exports":  exports,
	})
}

func (s *Server) serveCockpitStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	st, err := svc.Status(r.Context())
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st})
}

func (s *Server) serveCockpitCharts(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	q, err := parseStrictCockpitQuery(r, "metric", "window", "node_id", "tenant_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	series, err := svc.QueryChartSeries(r.Context(), q.Get("metric"), q.Get("window"), q.Get("node_id"), q.Get("tenant_id"))
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "series": series})
}

func (s *Server) handleUsageExportRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			s.serveUsageExportList(rw, req)
		})
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveUsageExportCreate(rw, req, sess)
		})
	default:
		s.requireMethodNotAllowed(w, r, "GET, POST")
	}
}

func (s *Server) handleUsageExportSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if hasCockpitControlOrFormat(r.URL.Path) || hasCockpitControlOrFormat(r.URL.RawPath) {
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			writeError(rw, http.StatusBadRequest, "invalid request path")
		})
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/v2/usage-export/")
	if sub != "download" {
		s.notFoundAfterAuth(w, r)
		return
	}
	if r.Method != http.MethodGet {
		s.requireMethodNotAllowed(w, r, http.MethodGet)
		return
	}
	s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
		s.serveUsageExportDownload(rw, req)
	})
}

func (s *Server) serveUsageExportList(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	q, err := parseStrictCockpitQuery(r, "tenant_id", "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	limit, err := parseCockpitLimit(q.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	exports, err := svc.ListUsageExports(r.Context(), q.Get("tenant_id"), limit)
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	if exports == nil {
		exports = []store.ERPUsageExport{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "exports": exports})
}

type usageExportCreatePayload struct {
	TenantID    string `json:"tenant_id,omitempty"`
	PeriodStart string `json:"period_start"`
	PeriodEnd   string `json:"period_end"`
	Format      string `json:"format"`
}

func (s *Server) serveUsageExportCreate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	if _, err := parseStrictCockpitQuery(r); err != nil {
		writeError(w, http.StatusBadRequest, "query parameters are not permitted")
		return
	}
	var body usageExportCreatePayload
	if err := decodeCockpitJSON(r, &body, false); err != nil {
		writeCockpitDecodeError(w, err)
		return
	}
	pStart, err := parseCockpitTimestamp(body.PeriodStart)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid period_start timestamp")
		return
	}
	pEnd, err := parseCockpitTimestamp(body.PeriodEnd)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid period_end timestamp")
		return
	}
	ctx, cancel := s.beginCockpitMutation(r.Context(), w)
	defer cancel()
	persisted, err := svc.GenerateUsageExport(ctx, cockpitActor(sess), cockpitsvc.UsageExportRequest{
		TenantID:    body.TenantID,
		PeriodStart: pStart,
		PeriodEnd:   pEnd,
		Format:      body.Format,
	})
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":                   true,
		"export":               persisted.Export,
		"content_hash":         persisted.Result.ContentHash,
		"row_count":            persisted.Result.RowCount,
		"total_ai_units":       persisted.Result.TotalAIUnits,
		"total_cost_micro_usd": persisted.Result.TotalCostMicroUSD,
		"total_cost_usd":       persisted.Result.TotalCostUSD,
	})
}

func (s *Server) serveUsageExportDownload(w http.ResponseWriter, r *http.Request) {
	svc := s.ensureCockpitService(w)
	if svc == nil {
		return
	}
	q, err := parseStrictCockpitQuery(r, "format", "period_start", "period_end", "tenant_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query parameters")
		return
	}
	pStart, err := parseCockpitTimestamp(q.Get("period_start"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid period_start timestamp")
		return
	}
	pEnd, err := parseCockpitTimestamp(q.Get("period_end"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid period_end timestamp")
		return
	}
	res, err := svc.DownloadUsageExport(r.Context(), cockpitsvc.UsageExportRequest{
		TenantID:    q.Get("tenant_id"),
		PeriodStart: pStart,
		PeriodEnd:   pEnd,
		Format:      q.Get("format"),
	})
	if err != nil {
		writeCockpitError(w, err)
		return
	}
	safeTenant := sanitizeDownloadSlug(res.TenantID)
	dateTag := pStart.UTC().Format("20060102")
	ext := cockpitsvc.FormatJSON
	contentType := "application/json; charset=utf-8"
	if res.Format == cockpitsvc.FormatCSV {
		ext = cockpitsvc.FormatCSV
		contentType = "text/csv; charset=utf-8"
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Synapse-Content-SHA256", res.ContentHash)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="synapse-usage-%s-%s.%s"`, safeTenant, dateTag, ext))
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Payload)
}
