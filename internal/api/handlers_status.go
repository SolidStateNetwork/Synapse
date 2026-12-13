package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/statussvc"
)

const (
	statusNotConfigured  = "status service is not configured"
	statusModuleNotReady = "status module not running"
)

// handleStatusSubpath routes /api/v2/status/pages[/{slug}[/snapshot|/components[/{id}]|/incidents[/{id}]]].
func (s *Server) handleStatusSubpath(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/status/")
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}
	if parts[0] != "pages" || len(parts) > 4 {
		s.notFoundAfterAuth(w, r)
		return
	}
	switch len(parts) {
	case 1:
		s.routeStatusPages(w, r)
	case 2:
		s.routeStatusPage(w, r, parts[1])
	case 3:
		s.routeStatusPageCollection(w, r, parts[1], parts[2])
	default:
		s.routeStatusPageItem(w, r, parts[1], parts[2], parts[3])
	}
}

func (s *Server) routeStatusPages(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", s.handleStatusPagesList)
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleStatusPageCreate)
	default:
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	}
}

func (s *Server) routeStatusPage(w http.ResponseWriter, r *http.Request, slug string) {
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.withStatus(rw, func(svc *statussvc.Service) {
				detail, err := svc.GetPage(req.Context(), slug, sess.User.Role)
				if err != nil {
					writeStatusError(rw, err, "failed to load status page")
					return
				}
				writeShadow(rw, http.StatusOK, map[string]any{
					"page": detail.Page, "components": detail.Components, "incidents": detail.Incidents,
					"module_available": svc.ModuleAvailable(req.Context()),
				})
			})
		})
	case http.MethodPatch:
		s.statusAdminMutation(w, r, func(svc *statussvc.Service, req *http.Request, actor string) (int, map[string]any, error) {
			var patch statussvc.PagePatch
			if err := decodeStrictJSON(req, &patch); err != nil {
				return 0, nil, errInvalidJSON
			}
			page, err := svc.UpdatePage(req.Context(), actor, slug, patch)
			return http.StatusOK, map[string]any{"page": page}, err
		})
	case http.MethodDelete:
		s.statusAdminMutation(w, r, func(svc *statussvc.Service, req *http.Request, actor string) (int, map[string]any, error) {
			err := svc.DeletePage(req.Context(), actor, slug)
			return http.StatusOK, map[string]any{"deleted": slug}, err
		})
	default:
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	}
}

func (s *Server) routeStatusPageCollection(w http.ResponseWriter, r *http.Request, slug, collection string) {
	switch {
	case collection == "snapshot" && r.Method == http.MethodGet:
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			s.withStatus(rw, func(svc *statussvc.Service) {
				snap, err := svc.Snapshot(req.Context(), slug)
				if err != nil {
					writeStatusError(rw, err, "failed to build status snapshot")
					return
				}
				writeShadow(rw, http.StatusOK, map[string]any{"snapshot": snap})
			})
		})
	case collection == "components" && r.Method == http.MethodPost:
		s.statusAdminMutation(w, r, func(svc *statussvc.Service, req *http.Request, actor string) (int, map[string]any, error) {
			var in statussvc.ComponentInput
			if err := decodeStrictJSON(req, &in); err != nil {
				return 0, nil, errInvalidJSON
			}
			comp, err := svc.CreateComponent(req.Context(), actor, slug, in)
			return http.StatusCreated, map[string]any{"component": comp}, err
		})
	case collection == "incidents" && r.Method == http.MethodPost:
		s.statusAdminMutation(w, r, func(svc *statussvc.Service, req *http.Request, actor string) (int, map[string]any, error) {
			var in statussvc.IncidentInput
			if err := decodeStrictJSON(req, &in); err != nil {
				return 0, nil, errInvalidJSON
			}
			inc, err := svc.CreateIncident(req.Context(), actor, slug, in)
			return http.StatusCreated, map[string]any{"incident": inc}, err
		})
	case collection == "snapshot" || collection == "components" || collection == "incidents":
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) routeStatusPageItem(w http.ResponseWriter, r *http.Request, slug, collection, id string) {
	switch {
	case collection == "components" && r.Method == http.MethodPatch:
		s.statusAdminMutation(w, r, func(svc *statussvc.Service, req *http.Request, actor string) (int, map[string]any, error) {
			var patch statussvc.ComponentPatch
			if err := decodeStrictJSON(req, &patch); err != nil {
				return 0, nil, errInvalidJSON
			}
			comp, err := svc.UpdateComponent(req.Context(), actor, slug, id, patch)
			return http.StatusOK, map[string]any{"component": comp}, err
		})
	case collection == "components" && r.Method == http.MethodDelete:
		s.statusAdminMutation(w, r, func(svc *statussvc.Service, req *http.Request, actor string) (int, map[string]any, error) {
			err := svc.DeleteComponent(req.Context(), actor, slug, id)
			return http.StatusOK, map[string]any{"deleted": id}, err
		})
	case collection == "incidents" && r.Method == http.MethodPatch:
		s.statusAdminMutation(w, r, func(svc *statussvc.Service, req *http.Request, actor string) (int, map[string]any, error) {
			var patch statussvc.IncidentPatch
			if err := decodeStrictJSON(req, &patch); err != nil {
				return 0, nil, errInvalidJSON
			}
			inc, err := svc.UpdateIncident(req.Context(), actor, slug, id, patch)
			return http.StatusOK, map[string]any{"incident": inc}, err
		})
	case collection == "components" || collection == "incidents":
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) handleStatusPagesList(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	s.withStatus(w, func(svc *statussvc.Service) {
		pages, err := svc.ListPages(r.Context())
		if err != nil {
			writeStatusError(w, err, "failed to list status pages")
			return
		}
		writeShadow(w, http.StatusOK, map[string]any{
			"pages":            pages,
			"module_available": svc.ModuleAvailable(r.Context()),
		})
	})
}

func (s *Server) handleStatusPageCreate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	s.withStatus(w, func(svc *statussvc.Service) {
		var in statussvc.PageInput
		if err := decodeStrictJSON(r, &in); err != nil {
			writeStatusError(w, errInvalidJSON, "")
			return
		}
		page, err := svc.CreatePage(r.Context(), "user:"+sess.User.Username, in)
		if err != nil {
			writeStatusError(w, err, "failed to create status page")
			return
		}
		writeShadow(w, http.StatusCreated, map[string]any{"page": page})
	})
}

type statusMutationFunc func(svc *statussvc.Service, r *http.Request, actor string) (int, map[string]any, error)

// statusAdminMutation enforces admin role + CSRF, a configured service, and uniform error mapping.
func (s *Server) statusAdminMutation(w http.ResponseWriter, r *http.Request, fn statusMutationFunc) {
	s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		s.withStatus(rw, func(svc *statussvc.Service) {
			code, payload, err := fn(svc, req, "user:"+sess.User.Username)
			if err != nil {
				writeStatusError(rw, err, "failed to update status data")
				return
			}
			writeShadow(rw, code, payload)
		})
	})
}

func (s *Server) withStatus(w http.ResponseWriter, fn func(svc *statussvc.Service)) {
	if s.deps.Status == nil {
		writeShadowError(w, http.StatusServiceUnavailable, statusNotConfigured)
		return
	}
	fn(s.deps.Status)
}

var errInvalidJSON = errors.New("invalid JSON payload")

func writeStatusError(w http.ResponseWriter, err error, fallback string) {
	switch {
	case errors.Is(err, errInvalidJSON):
		writeShadowError(w, http.StatusBadRequest, errInvalidJSON.Error())
	case errors.Is(err, statussvc.ErrInvalidInput):
		writeShadowError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, statussvc.ErrNotFound):
		writeShadowError(w, http.StatusNotFound, "status resource not found")
	case errors.Is(err, statussvc.ErrExists):
		writeShadowError(w, http.StatusConflict, "status page already exists")
	case errors.Is(err, statussvc.ErrModuleUnavailable):
		writeShadowError(w, http.StatusServiceUnavailable, statusModuleNotReady)
	default:
		writeShadowError(w, http.StatusInternalServerError, fallback)
	}
}

// writeShadow emits a success envelope tagged "mode":"shadow" (ADR-026: never authoritative in P3a).
func writeShadow(w http.ResponseWriter, code int, payload map[string]any) {
	out := map[string]any{"ok": true, "mode": statussvc.Mode}
	for k, v := range payload {
		out[k] = v
	}
	writeJSON(w, code, out)
}

func writeShadowError(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]any{"ok": false, "mode": statussvc.Mode, "error": message})
}
