package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/widgetsvc"
)

const (
	widgetsNotConfigured  = "widgets service is not configured"
	widgetsModuleNotReady = "widgets module not running"
)

// reservedWidgetIDs are path segments routed to collection actions and therefore never valid tile IDs.
var reservedWidgetIDs = map[string]bool{"import": true, "refresh": true}

func (s *Server) handleWidgetsRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", s.handleWidgetsList)
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleWidgetsCreate)
	default:
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	}
}

func (s *Server) handleWidgetsSubpath(w http.ResponseWriter, r *http.Request) {
	seg := strings.TrimPrefix(r.URL.Path, "/api/v2/widgets/")
	if seg == "" || strings.Contains(seg, "/") {
		s.notFoundAfterAuth(w, r)
		return
	}
	switch seg {
	case "import":
		if r.Method != http.MethodPost {
			s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
			return
		}
		s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleWidgetsImport)
		return
	case "refresh":
		if r.Method != http.MethodPost {
			s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
			return
		}
		s.requireAuthenticated(w, r, "", s.handleWidgetsRefresh)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.handleWidgetsUpdate(rw, req, sess, seg)
		})
	case http.MethodDelete:
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.handleWidgetsDelete(rw, req, sess, seg)
		})
	default:
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	}
}

func (s *Server) handleWidgetsList(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.Widgets == nil {
		writeError(w, http.StatusServiceUnavailable, widgetsNotConfigured)
		return
	}
	items, err := s.deps.Widgets.List(r.Context(), sess.User.Role)
	if err != nil {
		writeWidgetsError(w, err, "failed to list widgets")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"items":            items,
		"module_available": s.deps.Widgets.ModuleAvailable(r.Context()),
	})
}

func (s *Server) handleWidgetsCreate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.Widgets == nil {
		writeError(w, http.StatusServiceUnavailable, widgetsNotConfigured)
		return
	}
	var in widgetsvc.ItemInput
	if err := decodeStrictJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if reservedWidgetIDs[strings.TrimSpace(in.ID)] {
		writeError(w, http.StatusBadRequest, "widgets: invalid input: reserved id")
		return
	}
	item, err := s.deps.Widgets.Create(r.Context(), "user:"+sess.User.Username, in)
	if err != nil {
		writeWidgetsError(w, err, "failed to create widget")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "item": item})
}

func (s *Server) handleWidgetsUpdate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	if s.deps.Widgets == nil {
		writeError(w, http.StatusServiceUnavailable, widgetsNotConfigured)
		return
	}
	var patch widgetsvc.ItemPatch
	if err := decodeStrictJSON(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	item, err := s.deps.Widgets.Update(r.Context(), "user:"+sess.User.Username, id, patch)
	if err != nil {
		writeWidgetsError(w, err, "failed to update widget")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": item})
}

func (s *Server) handleWidgetsDelete(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	if s.deps.Widgets == nil {
		writeError(w, http.StatusServiceUnavailable, widgetsNotConfigured)
		return
	}
	if err := s.deps.Widgets.Delete(r.Context(), "user:"+sess.User.Username, id); err != nil {
		writeWidgetsError(w, err, "failed to delete widget")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
}

func (s *Server) handleWidgetsImport(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.Widgets == nil {
		writeError(w, http.StatusServiceUnavailable, widgetsNotConfigured)
		return
	}
	items, err := decodeWidgetImport(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	for _, it := range items {
		if reservedWidgetIDs[strings.TrimSpace(it.ID)] {
			writeError(w, http.StatusBadRequest, "widgets: invalid input: reserved id")
			return
		}
	}
	n, err := s.deps.Widgets.Import(r.Context(), "user:"+sess.User.Username, items)
	if err != nil {
		writeWidgetsError(w, err, "failed to import widgets")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imported": n})
}

func (s *Server) handleWidgetsRefresh(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.Widgets == nil {
		writeError(w, http.StatusServiceUnavailable, widgetsNotConfigured)
		return
	}
	res, err := s.deps.Widgets.Refresh(r.Context(), sess.User.Role)
	if err != nil {
		writeWidgetsError(w, err, "failed to refresh widgets")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"items":     res.Items,
		"coalesced": res.Coalesced,
		"probed":    res.Probed,
	})
}

// decodeWidgetImport accepts either a top-level JSON array of tiles or an object {"items":[...]}.
func decodeWidgetImport(r *http.Request) ([]widgetsvc.ItemInput, error) {
	if r.Body == nil {
		return nil, errors.New("request body is required")
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	var items []widgetsvc.ItemInput
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := strictUnmarshal(trimmed, &items); err != nil {
			return nil, err
		}
		return items, nil
	}
	var wrapper struct {
		Items []widgetsvc.ItemInput `json:"items"`
	}
	if err := strictUnmarshal(trimmed, &wrapper); err != nil {
		return nil, err
	}
	if wrapper.Items == nil {
		return nil, errors.New("items array is required")
	}
	return wrapper.Items, nil
}

func writeWidgetsError(w http.ResponseWriter, err error, fallback string) {
	switch {
	case errors.Is(err, widgetsvc.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, widgetsvc.ErrNotFound):
		writeError(w, http.StatusNotFound, "widget not found")
	case errors.Is(err, widgetsvc.ErrExists):
		writeError(w, http.StatusConflict, "widget already exists")
	case errors.Is(err, widgetsvc.ErrCapacity):
		writeError(w, http.StatusConflict, "widget limit reached")
	case errors.Is(err, widgetsvc.ErrModuleUnavailable):
		writeError(w, http.StatusServiceUnavailable, widgetsModuleNotReady)
	default:
		writeError(w, http.StatusInternalServerError, fallback)
	}
}

// decodeStrictJSON decodes exactly one JSON value and rejects unknown fields and trailing data.
func decodeStrictJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	return strictUnmarshal(raw, dst)
}

func strictUnmarshal(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if dec.More() {
		return errors.New("invalid JSON body: trailing data")
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON body: trailing data")
	}
	return nil
}

func methodNotAllowed(w http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func (s *Server) notFoundAfterAuth(w http.ResponseWriter, r *http.Request) {
	if _, err := s.authenticateRequest(r); err != nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeError(w, http.StatusNotFound, "endpoint not found")
}
