package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func sanitizeEnrollLog(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
		if b.Len() >= 256 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func hasEnrollControlChar(raw string) bool {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func registerEnrollmentRoutes(
	mux *http.ServeMux,
	authority *pki.Authority,
	nodeHub *hub.Hub,
	tunnelPort int,
	startedAt time.Time,
) {
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		connectedCount := 0
		debugOn := false
		if nodeHub != nil {
			connectedCount = len(nodeHub.ListNodes())
			debugOn = nodeHub.IsDebugEnabled()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":          "ok",
			"service":         "synapse-core-gateway",
			"version":         gatewayVersion,
			"uptime_sec":      int64(time.Since(startedAt).Seconds()),
			"tunnel_port":     tunnelPort,
			"debug_enabled":   debugOn,
			"connected_nodes": connectedCount,
		})
	})

	// CSR Bootstrap Endpoint called by `axon join` or `axon switch` using a one-time JoinToken
	mux.HandleFunc("/api/v1/bootstrap/csr", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		start := time.Now()
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req tunnelv1.CSRBootstrapRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, tunnelv1.CSRBootstrapResponse{
					Success: false,
					Error:   "request body too large",
				})
				return
			}
			writeJSON(w, http.StatusBadRequest, tunnelv1.CSRBootstrapResponse{
				Success: false,
				Error:   fmt.Sprintf("invalid JSON: %v", err),
			})
			return
		}
		if hasEnrollControlChar(req.NodeID) || hasEnrollControlChar(req.JoinToken) {
			writeJSON(w, http.StatusBadRequest, tunnelv1.CSRBootstrapResponse{
				Success: false,
				Error:   "control characters rejected",
			})
			return
		}
		certPEM, tier, projectID, err := authority.SignNodeCSR(req)
		if err != nil {
			safeNode := sanitizeEnrollLog(req.NodeID)
			log.Printf("[core-gateway] CSR bootstrap rejected for node %q: %s", safeNode, sanitizeEnrollLog(err.Error()))
			if nodeHub != nil {
				nodeHub.RecordEvent("bootstrap", safeNode, "CSR bootstrap rejected", time.Since(start).Milliseconds(), nil)
			}
			if errors.Is(err, pki.ErrTierMismatch) {
				writeJSON(w, http.StatusForbidden, tunnelv1.CSRBootstrapResponse{
					Success: false,
					Error:   pki.ErrTierMismatch.Error(),
				})
				return
			}
			writeJSON(w, http.StatusUnauthorized, tunnelv1.CSRBootstrapResponse{
				Success: false,
				Error:   "unauthorized bootstrap request",
			})
			return
		}
		if projectID != "" && nodeHub != nil {
			nodeHub.EnsureNodeAssignedToProject(projectID, req.NodeID, tier)
		}
		log.Printf("[core-gateway] signed X.509 mTLS certificate for node %q (tier=%s, project=%s)", req.NodeID, tier, projectID)
		if nodeHub != nil {
			nodeHub.RecordEvent("bootstrap", req.NodeID, fmt.Sprintf("Signed X.509 mTLS cert (tier=%s, project=%s)", tier, projectID), time.Since(start).Milliseconds(), nil)
		}
		writeJSON(w, http.StatusOK, tunnelv1.CSRBootstrapResponse{
			Success:    true,
			NodeID:     req.NodeID,
			CertPEM:    certPEM,
			CACertPEM:  authority.CACertPEM,
			TunnelPort: tunnelPort,
		})
	})

	mux.HandleFunc("/dl/axon-linux-amd64", serveAxonBinary("amd64"))
	mux.HandleFunc("/dl/axon-linux-arm64", serveAxonBinary("arm64"))
	mux.HandleFunc("/install.sh", handleInstallScript)
}

// buildEnrollmentMux serves ONLY the public node-enrollment plane (:8081) plus /healthz
// and token-gated /metrics (404 by default unless SYNAPSE_METRICS_TOKEN is set).
func buildEnrollmentMux(
	authority *pki.Authority,
	nodeHub *hub.Hub,
	tunnelPort int,
	startedAt time.Time,
) http.Handler {
	mux := http.NewServeMux()
	if authority != nil && nodeHub != nil {
		nodeHub.SetCertRenewer(authority.CACertPEM, authority.RenewClientCert)
	}
	registerEnrollmentRoutes(mux, authority, nodeHub, tunnelPort, startedAt)
	mux.HandleFunc("/metrics", newMetricsHandler(authority, nodeHub, startedAt))
	return securityHeadersMiddleware(mux)
}
