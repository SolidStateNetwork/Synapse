package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"github.com/SolidStateNetwork/Synapse/internal/statussvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/ui"
	"github.com/SolidStateNetwork/Synapse/internal/widgetsvc"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	// DefaultListenAddr binds cmd/synapse strictly to loopback in P2a.
	DefaultListenAddr = "127.0.0.1:8090"
	// CoreVersion tracks the active v2.5.1 repository baseline without a version bump in P2a.
	CoreVersion = "v2.5.1"
	// MetricsTokenEnvVar gates GET /api/v2/metrics (closed-by-default 404 when unset).
	MetricsTokenEnvVar = "SYNAPSE_METRICS_TOKEN"
	// DebugEnvVar gates /api/v2/debug (closed-by-default 404 unless SYNAPSE_DEBUG=1 and admin session).
	DebugEnvVar = "SYNAPSE_DEBUG"
	// MCPHMACSecretEnvVar optionally enables HMAC-SHA256 request signing & replay protection on /api/v2/mcp.
	MCPHMACSecretEnvVar = "SYNAPSE_MCP_HMAC_SECRET"
	// MCPAutonomyTierEnvVar configures the default autonomy tier enforced by the Go Core MCP server.
	MCPAutonomyTierEnvVar = "SYNAPSE_MCP_AUTONOMY_TIER"
	maxJSONBytes          = 1 << 20 // 1 MiB
)

// ServerConfig holds runtime configuration options for the Go Core HTTP server.
type ServerConfig struct {
	DataDir                     string
	MetricsToken                string
	DebugEnabled                bool
	GatewayDebug                GatewayDebugProber
	GatewayStreams              *HTTPGatewayStreamProxy
	MCPHMACSecret               string
	MCPHMACRequired             bool
	MCPAutonomyTier             string
	CoreUpdateKeysConfigured    bool
	CoreUpdateAllowLoopbackHTTP bool
	CoreUpdateChannel           string
}

// Dependencies groups all initialized subsystems wired into the v2 HTTP server.
type Dependencies struct {
	Store          *store.Store
	Audit          *audit.Logger
	Auth           *auth.Service
	NodeHub        *hub.Hub
	Modules        *modules.Supervisor
	Events         *events.Outbox
	Jobs           *jobs.Queue
	Projects       *projects.Service
	Tokens         *projects.TokenIssuer
	Widgets        *widgetsvc.Service
	Health         *healthsvc.Service
	Status         *statussvc.Service
	Alerts         *alertsvc.Service
	Logs           *logsvc.Service
	AI             *aisvc.Service
	Backups        *backupsvc.Service
	OpsGuard       *opsguard.Service
	Panic          *panicsvc.Service
	Stacks         *stackssvc.Service
	Deploy         *deploysvc.Service
	Edge           *edgesvc.Service
	Security       *securitysvc.Service
	Archive        *archivesvc.Service
	Stage6         *stage6svc.Service
	CoreUpdate     *coreupdate.Manager
	Cockpit        *cockpitsvc.Service
	Secrets        mcp.SecretStore
	MCPBridge      mcp.MutationBridge
	MCP            *mcp.Server
	UI             http.Handler
	Version        string
	StartedAt      time.Time
	DataDir        string
	MetricsToken   string
	DebugEnabled   bool
	GatewayDebug   GatewayDebugProber
	GatewayStreams *HTTPGatewayStreamProxy
	Config         ServerConfig
}

// Server serves the Synapse P2a/P2b Go Core HTTP API and embedded minimal cockpit UI.
type Server struct {
	deps                              Dependencies
	mcpServer                         *mcp.Server
	mcpHMAC                           *mcp.HMACVerifier
	uiHandler                         http.Handler
	handler                           http.Handler
	deployMutationTimeoutOverride     time.Duration
	edgeMutationTimeoutOverride       time.Duration
	securityMutationTimeoutOverride   time.Duration
	archiveMutationTimeoutOverride    time.Duration
	stage6MutationTimeoutOverride     time.Duration
	coreUpdateMutationTimeoutOverride time.Duration
	cockpitMutationTimeoutOverride    time.Duration
}

// NewServer constructs a hardened Server with strict CSP, zero wildcard CORS, and RBAC/CSRF gates.
func NewServer(deps Dependencies) (*Server, error) {
	if deps.Store == nil || deps.Audit == nil || deps.Auth == nil || deps.NodeHub == nil {
		return nil, errors.New("api: Store, Audit, Auth, and NodeHub are required")
	}
	if strings.TrimSpace(deps.Version) == "" {
		deps.Version = CoreVersion
	}
	if deps.StartedAt.IsZero() {
		deps.StartedAt = time.Now().UTC()
	}
	if strings.TrimSpace(deps.Config.DataDir) == "" {
		deps.Config.DataDir = strings.TrimSpace(deps.DataDir)
	}
	deps.DataDir = strings.TrimSpace(deps.Config.DataDir)
	if strings.TrimSpace(deps.Config.MetricsToken) == "" {
		deps.Config.MetricsToken = strings.TrimSpace(deps.MetricsToken)
	}
	deps.MetricsToken = strings.TrimSpace(deps.Config.MetricsToken)
	if deps.DebugEnabled {
		deps.Config.DebugEnabled = true
	}
	deps.DebugEnabled = deps.Config.DebugEnabled
	if deps.Config.GatewayDebug == nil && deps.GatewayDebug != nil {
		deps.Config.GatewayDebug = deps.GatewayDebug
	}
	deps.GatewayDebug = deps.Config.GatewayDebug
	if deps.Config.GatewayStreams == nil && deps.GatewayStreams != nil {
		deps.Config.GatewayStreams = deps.GatewayStreams
	}
	deps.GatewayStreams = deps.Config.GatewayStreams
	mcpHMAC, err := mcp.NewHMACVerifier(deps.Config.MCPHMACSecret, deps.Config.MCPHMACRequired, nil)
	if err != nil {
		return nil, fmt.Errorf("init mcp hmac verifier: %w", err)
	}
	uiH := deps.UI
	if uiH == nil {
		var err error
		uiH, err = ui.NewHandler()
		if err != nil {
			return nil, fmt.Errorf("init embedded UI: %w", err)
		}
	}
	mcpSrv := deps.MCP
	if mcpSrv == nil {
		var gwProber mcp.GatewayProber
		if deps.GatewayDebug != nil {
			gwProber = apiGatewayMCPProber{prober: deps.GatewayDebug}
		}
		var err error
		mcpSrv, err = mcp.New(mcp.Config{
			Store:        deps.Store,
			Audit:        deps.Audit,
			Secrets:      deps.Secrets,
			Nodes:        deps.NodeHub,
			Health:       deps.Health,
			Logs:         deps.Logs,
			Projects:     deps.Projects,
			Modules:      deps.Modules,
			Jobs:         deps.Jobs,
			Gateway:      gwProber,
			Alerts:       deps.Alerts,
			MCPKeys:      deps.AI,
			Bridge:       deps.MCPBridge,
			AutonomyTier: deps.Config.MCPAutonomyTier,
			DataDir:      deps.DataDir,
			Version:      deps.Version,
		})
		if err != nil {
			return nil, fmt.Errorf("init mcp server: %w", err)
		}
	}
	s := &Server{deps: deps, mcpServer: mcpSrv, mcpHMAC: mcpHMAC, uiHandler: uiH}
	s.handler = s.withSecurityMiddleware(s.buildRouter())
	return s, nil
}

// Handler returns the root http.Handler for Server.
func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) withSecurityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()

		w.Header().Set("Content-Security-Policy", ui.ContentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}

		// Explicitly reject cross-origin preflight requests; wildcard CORS is never emitted.
		if r.Method == http.MethodOptions {
			writeError(w, http.StatusForbidden, "cross-origin preflight is not permitted")
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxJSONBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	setupReq, err := s.deps.Auth.IsSetupRequired(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database health check failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"service":        "synapse-core",
		"version":        s.deps.Version,
		"setup_required": setupReq,
		"uptime_sec":     int64(time.Since(s.deps.StartedAt).Seconds()),
	})
}

func (s *Server) handleAuditListAndVerify(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit := audit.DefaultListLimit
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		if parsed, err := strconv.Atoi(rawLim); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	report, err := s.deps.Audit.Verify(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify audit chain")
		return
	}
	entries, err := s.deps.Audit.List(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to query audit entries")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"integrity": report,
		"entries":   entries,
	})
}

func (s *Server) handleNodesReadOnly(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	gatewayNodes := s.deps.NodeHub.SnapshotNodes()
	seen := make(map[string]bool, len(gatewayNodes))
	for _, n := range gatewayNodes {
		seen[n.NodeID] = true
	}
	if storedNodes, err := s.deps.Store.ListNodes(r.Context()); err == nil {
		for _, sn := range storedNodes {
			if seen[sn.NodeID] {
				continue
			}
			tier := tunnelv1.AutonomyTier(sn.Tier)
			if tier == "" {
				tier = tunnelv1.Tier2WorkspaceJail
			}
			gatewayNodes = append(gatewayNodes, hub.NodeSummary{
				NodeID:     sn.NodeID,
				Tier:       tier,
				RemoteAddr: sn.RemoteAddr,
				Online:     sn.Online,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"nodes": gatewayNodes,
	})
}

type authedHandlerFunc func(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession)

func (s *Server) requireAuthenticated(w http.ResponseWriter, r *http.Request, requiredRole string, next authedHandlerFunc) {
	sess, err := s.authenticateRequest(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if requiredRole != "" {
		if roleErr := auth.RequireRole(sess, requiredRole); roleErr != nil {
			writeError(w, http.StatusForbidden, "insufficient role permissions")
			return
		}
	}
	if isMutatingMethod(r.Method) {
		if !sameOriginOrAbsent(r) {
			writeError(w, http.StatusForbidden, "cross-origin state mutation blocked")
			return
		}
		csrfHeader := r.Header.Get(auth.CSRFHeaderName)
		if csrfErr := s.deps.Auth.VerifyCSRF(sess, csrfHeader); csrfErr != nil {
			writeError(w, http.StatusForbidden, "missing or invalid X-CSRF-Token")
			return
		}
	}
	next(w, r, sess)
}

func (s *Server) authenticateRequest(r *http.Request) (*auth.AuthenticatedSession, error) {
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || c == nil || strings.TrimSpace(c.Value) == "" {
		return nil, auth.ErrSessionInvalid
	}
	return s.deps.Auth.AuthenticateSession(r.Context(), c.Value)
}
