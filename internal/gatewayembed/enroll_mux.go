package gatewayembed

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func buildEnrollmentMux(
	authority *pki.Authority,
	nodeHub *hub.Hub,
	tokenMu *sync.RWMutex,
	metricsToken string,
	version string,
	startedAt time.Time,
	tunnelPortFn func() int,
) http.Handler {
	return buildEnrollmentMuxWithGuard(authority, nodeHub, tokenMu, metricsToken, version, startedAt, tunnelPortFn, nil)
}

func buildEnrollmentMuxWithGuard(
	authority *pki.Authority,
	nodeHub *hub.Hub,
	tokenMu *sync.RWMutex,
	metricsToken string,
	version string,
	startedAt time.Time,
	tunnelPortFn func() int,
	csrGuard *csrBootstrapGuard,
) http.Handler {
	if csrGuard == nil {
		csrGuard = newCSRBootstrapGuard(DefaultCSRRateLimitPerMin, DefaultCSRMaxConcurrent, DefaultCSRMaxRateBuckets, nil)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", newHealthzHandler(nodeHub, version, startedAt, tunnelPortFn))
	mux.HandleFunc("/api/v1/bootstrap/csr", newBootstrapCSRHandler(authority, nodeHub, tokenMu, tunnelPortFn, csrGuard))
	mux.HandleFunc("/metrics", newMetricsHandler(authority, nodeHub, metricsToken, version, startedAt))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":    false,
			"error": "not found",
		})
	})
	return securityHeadersMiddleware(mux)
}

func newHealthzHandler(
	nodeHub *hub.Hub,
	version string,
	startedAt time.Time,
	tunnelPortFn func() int,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeMethodNotAllowed(w, "GET, HEAD")
			return
		}
		connected := 0
		if nodeHub != nil {
			connected = len(nodeHub.ListNodes())
		}
		tunnelPort := 0
		if tunnelPortFn != nil {
			tunnelPort = tunnelPortFn()
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			return
		}
		uptime := int64(time.Since(startedAt).Seconds())
		if uptime < 0 {
			uptime = 0
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":          "ok",
			"service":         ServiceName,
			"version":         version,
			"uptime_sec":      uptime,
			"tunnel_port":     tunnelPort,
			"connected_nodes": connected,
		})
	}
}

func preValidateCSRPEM(csrPEM []byte) error {
	if len(csrPEM) == 0 {
		return fmt.Errorf("csr_pem is required")
	}
	block, _ := pem.Decode(csrPEM)
	if block == nil || block.Type != "CERTIFICATE REQUEST" {
		return fmt.Errorf("invalid CSR PEM payload")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return fmt.Errorf("invalid certificate signing request")
	}
	switch pub := csr.PublicKey.(type) {
	case *ecdsa.PublicKey:
		if pub.Curve == nil || pub.Curve.Params().BitSize < 256 {
			return fmt.Errorf("CSR ECDSA key must be at least 256 bits")
		}
	case ed25519.PublicKey:
		// Ed25519 provides 128-bit security level.
	case *rsa.PublicKey:
		if pub.N == nil || pub.N.BitLen() < 2048 {
			return fmt.Errorf("CSR RSA key must be at least 2048 bits")
		}
	default:
		return fmt.Errorf("unsupported CSR public key algorithm")
	}
	if err := csr.CheckSignature(); err != nil {
		return fmt.Errorf("CSR signature verification failed")
	}
	return nil
}

func newBootstrapCSRHandler(
	authority *pki.Authority,
	nodeHub *hub.Hub,
	tokenMu *sync.RWMutex,
	tunnelPortFn func() int,
	csrGuard *csrBootstrapGuard,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, "POST")
			return
		}
		if csrGuard != nil {
			if !csrGuard.tryAcquire() {
				w.Header().Set("Retry-After", "1")
				writeJSON(w, http.StatusTooManyRequests, tunnelv1.CSRBootstrapResponse{
					Success: false,
					Error:   "too many bootstrap requests",
				})
				return
			}
			defer csrGuard.release()
			if allowed, retryAfter := csrGuard.allowIP(extractCSRClientKey(r)); !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeJSON(w, http.StatusTooManyRequests, tunnelv1.CSRBootstrapResponse{
					Success: false,
					Error:   "too many bootstrap requests",
				})
				return
			}
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Second))
		start := time.Now()
		var req tunnelv1.CSRBootstrapRequest
		if status, err := decodeStrictJSON(w, r, &req); err != nil {
			writeJSON(w, status, tunnelv1.CSRBootstrapResponse{Success: false, Error: err.Error()})
			return
		}
		if hasControlChar(req.NodeID) || hasControlChar(req.JoinToken) {
			writeJSON(w, http.StatusBadRequest, tunnelv1.CSRBootstrapResponse{Success: false, Error: "control characters rejected"})
			return
		}
		req.NodeID = strings.TrimSpace(req.NodeID)
		req.JoinToken = strings.TrimSpace(req.JoinToken)
		if !validNodeID(req.NodeID) {
			writeJSON(w, http.StatusBadRequest, tunnelv1.CSRBootstrapResponse{Success: false, Error: "invalid node_id"})
			return
		}
		if len(req.JoinToken) == 0 || len(req.JoinToken) > maxJoinTokenLen || !isPrintableNoWS(req.JoinToken) {
			writeJSON(w, http.StatusBadRequest, tunnelv1.CSRBootstrapResponse{Success: false, Error: "invalid join_token"})
			return
		}
		if req.Tier != "" && req.Tier != tunnelv1.AutonomyTierUnspecified && !validAutonomyTier(req.Tier) {
			writeJSON(w, http.StatusBadRequest, tunnelv1.CSRBootstrapResponse{Success: false, Error: "invalid tier"})
			return
		}
		// Pre-validate CSR before SignNodeCSR so malformed requests cannot burn one-time tokens.
		if err := preValidateCSRPEM(req.CSRPerm); err != nil {
			writeJSON(w, http.StatusBadRequest, tunnelv1.CSRBootstrapResponse{Success: false, Error: err.Error()})
			return
		}
		// Guard SignNodeCSR and token inspection with tokenMu so GET /api/v1/tokens cannot race JoinTokenEntry fields.
		requestedTier := req.Tier
		req.Tier = ""
		var (
			tierMismatch bool
			certPEM      []byte
			tier         tunnelv1.AutonomyTier
			projectID    string
			signErr      error
		)
		func() {
			if tokenMu != nil {
				tokenMu.Lock()
				defer tokenMu.Unlock()
			}
			if requestedTier != "" && requestedTier != tunnelv1.AutonomyTierUnspecified && authority != nil {
				now := time.Now()
				for _, tok := range authority.ListTokens() {
					if tok == nil || tok.Used || now.After(tok.ExpiresAt) {
						continue
					}
					if constantTimeTokenEqual(tok.Token, req.JoinToken) && tok.Tier != requestedTier {
						tierMismatch = true
						return
					}
				}
			}
			certPEM, tier, projectID, signErr = authority.SignNodeCSR(req)
		}()
		if tierMismatch {
			writeJSON(w, http.StatusForbidden, tunnelv1.CSRBootstrapResponse{
				Success: false,
				Error:   "requested tier does not match join token tier",
			})
			return
		}
		err := signErr
		if err != nil {
			if nodeHub != nil {
				nodeHub.RecordEvent("bootstrap", req.NodeID, "CSR bootstrap rejected", time.Since(start).Milliseconds(), nil)
			}
			writeJSON(w, http.StatusUnauthorized, tunnelv1.CSRBootstrapResponse{
				Success: false,
				Error:   "unauthorized bootstrap request",
			})
			return
		}
		if projectID != "" && validProjectID(projectID) && nodeHub != nil {
			nodeHub.EnsureNodeAssignedToProject(projectID, req.NodeID, tier)
		}
		if nodeHub != nil {
			nodeHub.RecordEvent(
				"bootstrap",
				req.NodeID,
				fmt.Sprintf("Signed X.509 mTLS cert (tier=%s, project=%s)", tier, projectID),
				time.Since(start).Milliseconds(),
				nil,
			)
		}
		tunnelPort := 0
		if tunnelPortFn != nil {
			tunnelPort = tunnelPortFn()
		}
		writeJSON(w, http.StatusOK, tunnelv1.CSRBootstrapResponse{
			Success:    true,
			NodeID:     req.NodeID,
			CertPEM:    certPEM,
			CACertPEM:  authority.CACertPEM,
			TunnelPort: tunnelPort,
		})
	}
}

func escapeOpenMetricsLabel(val string) string {
	r := strings.NewReplacer("\\", "\\\\", "\r", "\\r", "\n", "\\n", "\"", "\\\"")
	return r.Replace(val)
}

func newMetricsHandler(
	authority *pki.Authority,
	nodeHub *hub.Hub,
	metricsToken string,
	version string,
	startedAt time.Time,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if metricsToken == "" {
			writeJSON(w, http.StatusNotFound, map[string]any{
				"ok":    false,
				"error": "not found",
			})
			return
		}
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, "GET")
			return
		}
		if r.URL.Query().Has("token") {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":    false,
				"error": "unauthorized",
			})
			return
		}
		candidate := extractHeaderOrBearerToken(r, metricsTokenHeader)
		if isForeignTokenPrefix(candidate) || !constantTimeTokenEqual(metricsToken, candidate) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":    false,
				"error": "unauthorized",
			})
			return
		}

		var nodes []hub.NodeSummary
		if nodeHub != nil {
			nodes = nodeHub.ListNodes()
		}
		revokedCount := 0
		issuedTokens := 0
		if authority != nil {
			revokedCount = len(authority.ListRevokedCerts())
			issuedTokens = len(authority.ListTokens())
		}
		uptime := int64(time.Since(startedAt).Seconds())
		if uptime < 0 {
			uptime = 0
		}

		if strings.Contains(r.Header.Get("Accept"), "application/json") {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":              true,
				"service":         ServiceName,
				"version":         version,
				"uptime_sec":      uptime,
				"connected_nodes": len(nodes),
				"revoked_certs":   revokedCount,
				"issued_tokens":   issuedTokens,
			})
			return
		}

		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("# HELP synapse_gateway_uptime_seconds Uptime of embedded gateway in seconds\n")
		sb.WriteString("# TYPE synapse_gateway_uptime_seconds gauge\n")
		fmt.Fprintf(&sb, "synapse_gateway_uptime_seconds %d\n", uptime)
		sb.WriteString("# HELP synapse_connected_nodes_total Number of active mTLS Yamux Muscle nodes\n")
		sb.WriteString("# TYPE synapse_connected_nodes_total gauge\n")
		fmt.Fprintf(&sb, "synapse_connected_nodes_total %d\n", len(nodes))
		sb.WriteString("# HELP synapse_crl_revoked_certificates_total Number of revoked certificates in CRL.json\n")
		sb.WriteString("# TYPE synapse_crl_revoked_certificates_total gauge\n")
		fmt.Fprintf(&sb, "synapse_crl_revoked_certificates_total %d\n", revokedCount)
		sb.WriteString("# HELP synapse_node_active_streams Active Yamux streams per Muscle node\n")
		sb.WriteString("# TYPE synapse_node_active_streams gauge\n")
		sb.WriteString("# HELP synapse_node_cpu_percent Current CPU usage percentage per Muscle node\n")
		sb.WriteString("# TYPE synapse_node_cpu_percent gauge\n")
		sb.WriteString("# HELP synapse_node_ram_percent Current RAM usage percentage per Muscle node\n")
		sb.WriteString("# TYPE synapse_node_ram_percent gauge\n")
		sb.WriteString("# HELP synapse_node_disk_percent Current Disk usage percentage per Muscle node\n")
		sb.WriteString("# TYPE synapse_node_disk_percent gauge\n")
		sb.WriteString("# HELP synapse_node_anomaly_alerts_total Active anomaly alerts per Muscle node\n")
		sb.WriteString("# TYPE synapse_node_anomaly_alerts_total gauge\n")
		for _, n := range nodes {
			nid := escapeOpenMetricsLabel(n.NodeID)
			tier := escapeOpenMetricsLabel(string(n.Tier))
			fmt.Fprintf(&sb, "synapse_node_active_streams{node_id=\"%s\",tier=\"%s\"} %d\n", nid, tier, n.ActiveStreams)
			if n.LastHeartbeat != nil {
				hb := n.LastHeartbeat
				fmt.Fprintf(&sb, "synapse_node_cpu_percent{node_id=\"%s\"} %.2f\n", nid, hb.CPUPercent)
				fmt.Fprintf(&sb, "synapse_node_ram_percent{node_id=\"%s\"} %.2f\n", nid, hb.RAMPercent)
				fmt.Fprintf(&sb, "synapse_node_disk_percent{node_id=\"%s\"} %.2f\n", nid, hb.DiskPercent)
				fmt.Fprintf(&sb, "synapse_node_anomaly_alerts_total{node_id=\"%s\"} %d\n", nid, len(hb.AnomalyAlerts))
			}
		}
		_, _ = w.Write([]byte(sb.String()))
	}
}
