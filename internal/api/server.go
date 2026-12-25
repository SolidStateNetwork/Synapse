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
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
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
	maxJSONBytes        = 1 << 20 // 1 MiB
)

// ServerConfig holds runtime configuration options for the Go Core HTTP server.
type ServerConfig struct {
	DataDir         string
	MetricsToken    string
	DebugEnabled    bool
	GatewayDebug    GatewayDebugProber
	MCPHMACSecret   string
	MCPHMACRequired bool
}

// Dependencies groups all initialized subsystems wired into the v2 HTTP server.
type Dependencies struct {
	Store        *store.Store
	Audit        *audit.Logger
	Auth         *auth.Service
	NodeHub      *hub.Hub
	Modules      *modules.Supervisor
	Events       *events.Outbox
	Jobs         *jobs.Queue
	Projects     *projects.Service
	Tokens       *projects.TokenIssuer
	Widgets      *widgetsvc.Service
	Health       *healthsvc.Service
	Status       *statussvc.Service
	Alerts       *alertsvc.Service
	Logs         *logsvc.Service
	AI           *aisvc.Service
	Backups      *backupsvc.Service
	OpsGuard     *opsguard.Service
	Panic        *panicsvc.Service
	Stacks       *stackssvc.Service
	Deploy       *deploysvc.Service
	Edge         *edgesvc.Service
	Security     *securitysvc.Service
	Secrets      mcp.SecretStore
	MCP          *mcp.Server
	UI           http.Handler
	Version      string
	StartedAt    time.Time
	DataDir      string
	MetricsToken string
	DebugEnabled bool
	GatewayDebug GatewayDebugProber
	Config       ServerConfig
}

// Server serves the Synapse P2a/P2b Go Core HTTP API and embedded minimal cockpit UI.
type Server struct {
	deps                            Dependencies
	mcpServer                       *mcp.Server
	mcpHMAC                         *mcp.HMACVerifier
	uiHandler                       http.Handler
	handler                         http.Handler
	deployMutationTimeoutOverride   time.Duration
	edgeMutationTimeoutOverride     time.Duration
	securityMutationTimeoutOverride time.Duration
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
			Store:    deps.Store,
			Audit:    deps.Audit,
			Secrets:  deps.Secrets,
			Nodes:    deps.NodeHub,
			Health:   deps.Health,
			Logs:     deps.Logs,
			Projects: deps.Projects,
			Modules:  deps.Modules,
			Jobs:     deps.Jobs,
			Gateway:  gwProber,
			Alerts:   deps.Alerts,
			MCPKeys:  deps.AI,
			DataDir:  deps.DataDir,
			Version:  deps.Version,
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

func (s *Server) buildRouter() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			s.handleHealthz(w, r)
		case "/api/v2/auth/status":
			s.handleAuthStatus(w, r)
		case "/api/v2/auth/setup":
			s.handleAuthSetup(w, r)
		case "/api/v2/auth/login":
			s.handleAuthLogin(w, r)
		case "/api/v2/auth/logout":
			s.requireAuthenticated(w, r, "", s.handleAuthLogout)
		case "/api/v2/auth/me":
			s.requireAuthenticated(w, r, "", s.handleAuthMe)
		case "/api/v2/auth/totp":
			s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.handleAuthTOTP(rw, req, sess, "")
			})
		case "/api/v2/auth/totp/enroll":
			s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.handleAuthTOTP(rw, req, sess, "enroll")
			})
		case "/api/v2/auth/totp/verify":
			s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.handleAuthTOTP(rw, req, sess, "verify")
			})
		case "/api/v2/auth/totp/disable":
			s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
				s.handleAuthTOTP(rw, req, sess, "disable")
			})
		case "/api/v2/auth/users":
			s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleAuthCreateUser)
		case "/api/v2/audit":
			s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleAuditListAndVerify)
		case "/api/v2/nodes":
			s.requireAuthenticated(w, r, "", s.handleNodesReadOnly)
		case "/api/v2/modules":
			s.handleModulesRoute(w, r)
		case "/api/v2/jobs":
			s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleJobsReadOnly)
		case "/api/v2/projects":
			s.handleProjectsRoute(w, r)
		case "/api/v2/tokens":
			s.handleTokensRoute(w, r)
		case "/api/v2/widgets":
			s.handleWidgetsRoute(w, r)
		case "/api/v2/health":
			s.handleHealthRoute(w, r)
		case "/api/v2/metrics":
			s.handleMetricsRoute(w, r)
		case "/api/v2/alerts":
			s.handleAlertsRoute(w, r)
		case "/api/v2/debug":
			s.handleDebugRoute(w, r)
		case "/api/v2/service-ops":
			s.handleServiceOpsRoute(w, r)
		case "/api/v2/mcp":
			s.handleMCPRoute(w, r)
		case "/api/v2/checkpoints":
			s.handleCheckpointsRoute(w, r)
		case "/api/v2/firewall":
			s.handleFirewallRoute(w, r)
		case "/api/v2/stacks":
			s.handleStacksRoute(w, r)
		case "/api/v2/deploy":
			s.handleDeployRoute(w, r)
		case "/api/v2/edge":
			s.handleEdgeRoute(w, r)
		case "/api/v2/security":
			s.handleSecurityRoute(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/api/v2/security/") {
				s.handleSecuritySubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/edge/") {
				s.handleEdgeSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/deploy/") {
				s.handleDeploySubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/stacks/") {
				s.handleStacksSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/panic/") {
				s.handlePanicSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/checkpoints/") {
				s.handleCheckpointsSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/backups/") {
				s.handleBackupsSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/ai/") {
				s.handleAISubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/logs/") {
				s.handleLogsSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/alerts/") {
				s.handleAlertsSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/health/") {
				s.handleHealthRoute(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/widgets/") {
				s.handleWidgetsSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/status/") {
				s.handleStatusSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/modules/") {
				s.handleModulesSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/projects/") {
				s.handleProjectsSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				if _, err := s.authenticateRequest(r); err != nil {
					writeError(w, http.StatusUnauthorized, "authentication required")
					return
				}
				writeError(w, http.StatusNotFound, "endpoint not found")
				return
			}
			s.uiHandler.ServeHTTP(w, r)
		}
	})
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
