package api

import (
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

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
		case "/api/v2/archive":
			s.handleArchiveRoute(w, r)
		case "/api/v2/blueprints":
			s.handleBlueprintsRoute(w, r)
		case "/api/v2/playbooks":
			s.handlePlaybooksRoute(w, r)
		case "/api/v2/system-update":
			s.handleSystemUpdateRoute(w, r)
		case "/api/v2/core-update":
			s.handleCoreUpdateRoute(w, r)
		case "/api/v2/gates":
			s.handleGatesRoute(w, r)
		case "/api/v2/cockpit":
			s.handleCockpitRoute(w, r)
		case "/api/v2/usage-export":
			s.handleUsageExportRoute(w, r)
		case "/api/v2/pty/stream":
			s.handlePtyStreamRoute(w, r)
		case "/api/v2/preview":
			s.handlePreviewRoute(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/api/v2/preview/") {
				s.handlePreviewRoute(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/cockpit/") {
				s.handleCockpitSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/usage-export/") {
				s.handleUsageExportSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/core-update/") {
				s.handleCoreUpdateSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/gates/") {
				s.handleGatesSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/blueprints/") {
				s.handleBlueprintsSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/playbooks/") {
				s.handlePlaybooksSubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/security/") {
				s.handleSecuritySubpath(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/v2/archive/") {
				s.handleArchiveSubpath(w, r)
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
