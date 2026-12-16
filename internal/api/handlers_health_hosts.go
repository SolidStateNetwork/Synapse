package api

import (
	"net/http"
	"strconv"

	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
)

func (s *Server) handleHealthHosts(w http.ResponseWriter, r *http.Request) {
	svc := s.deps.Health
	hosts, err := svc.LatestHosts(r.Context())
	if err != nil {
		writeHealthError(w, err)
		return
	}
	if hosts == nil {
		hosts = []healthsvc.HostMetric{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"hosts":            hosts,
		"module_available": svc.ModuleAvailable(r.Context()),
	})
}

func (s *Server) handleHealthHostMetrics(w http.ResponseWriter, r *http.Request, nodeID string) {
	limit := healthsvc.DefaultHostMetricsLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > healthsvc.MaxHostMetricsLimit {
			writeHealthError(w, healthsvc.ErrInvalidInput)
			return
		}
		limit = n
	}
	metrics, err := s.deps.Health.HostMetrics(r.Context(), nodeID, limit)
	if err != nil {
		writeHealthError(w, err)
		return
	}
	if metrics == nil {
		metrics = []healthsvc.HostMetric{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"node_id": nodeID,
		"metrics": metrics,
	})
}
