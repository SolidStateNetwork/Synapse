package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
)

type stage6SystemUpdatePayload struct {
	Action         string   `json:"action"`
	ID             string   `json:"id,omitempty"`
	PlanID         string   `json:"plan_id,omitempty"`
	ProjectID      string   `json:"project_id,omitempty"`
	TargetKind     string   `json:"target_kind,omitempty"`
	TargetVersion  string   `json:"target_version,omitempty"`
	TargetNodes    []string `json:"target_nodes,omitempty"`
	CanaryNodeID   string   `json:"canary_node_id,omitempty"`
	ArtifactURL    string   `json:"artifact_url,omitempty"`
	ArtifactSHA256 string   `json:"artifact_sha256,omitempty"`
	Signature      string   `json:"signature,omitempty"`
	Payload        []byte   `json:"payload,omitempty"`
	Stage          string   `json:"stage,omitempty"`
	ApprovalID     string   `json:"approval_id,omitempty"`
}

func (s *Server) handleSystemUpdateRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			q, err := parseStrictStage6Query(req.URL.RawQuery, "project_id", "limit")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			limit, err := parseStage6Limit(q["limit"])
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			st, err := s.deps.Stage6.GetUpdateStatus(req.Context(), q["project_id"], limit)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if st.RecentPlans == nil {
				st.RecentPlans = []stage6svc.UpdatePlanView{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "status": st})
		})
	case http.MethodPost:
		s.serveStage6Session(w, r, auth.RoleAdmin, s.serveSystemUpdatePost)
	default:
		s.rejectStage6Method(w, r, "GET, POST")
	}
}

func (s *Server) serveSystemUpdatePost(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	var body stage6SystemUpdatePayload
	if err := decodeStage6JSON(r, &body, false); err != nil {
		writeStage6Error(w, err)
		return
	}
	ctx, cancel := s.beginStage6Mutation(r.Context(), w)
	defer cancel()
	actor := "user:" + sess.User.Username
	switch strings.TrimSpace(body.Action) {
	case "check":
		res, err := s.deps.Stage6.CheckSystemUpdate(ctx, stage6svc.UpdateCheckInput{
			ArtifactURL: body.ArtifactURL, ArtifactSHA256: body.ArtifactSHA256,
			Signature: body.Signature, Payload: body.Payload,
		})
		if err != nil {
			if errors.Is(err, stage6svc.ErrInvalidInput) {
				writeError(w, http.StatusUnprocessableEntity, "invalid system update input")
				return
			}
			writeStage6Error(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "result": res})
	case "plan":
		plan, err := s.deps.Stage6.PlanSystemUpdate(ctx, actor, stage6svc.UpdatePlanInput{
			ID: body.ID, ProjectID: body.ProjectID, TargetKind: body.TargetKind,
			TargetVersion: body.TargetVersion, TargetNodes: body.TargetNodes,
			CanaryNodeID: body.CanaryNodeID, ArtifactURL: body.ArtifactURL,
			ArtifactSHA256: body.ArtifactSHA256, Signature: body.Signature, Payload: body.Payload,
		})
		if err != nil {
			if errors.Is(err, stage6svc.ErrInvalidInput) || errors.Is(err, stage6svc.ErrCanaryRequired) {
				writeError(w, http.StatusUnprocessableEntity, "invalid system update plan")
				return
			}
			writeStage6Error(w, err)
			return
		}
		if plan.TargetNodes == nil {
			plan.TargetNodes = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "plan": plan})
	case "apply":
		if body.PlanID != "" && body.ID != "" && body.PlanID != body.ID {
			writeError(w, http.StatusBadRequest, "conflicting id and plan_id")
			return
		}
		planID := body.PlanID
		if planID == "" {
			planID = body.ID
		}
		plan, err := s.deps.Stage6.ApplySystemUpdate(ctx, actor, stage6svc.UpdateApplyInput{
			PlanID: planID, Stage: body.Stage, ApprovalID: body.ApprovalID,
		})
		if err != nil {
			writeStage6Error(w, err)
			return
		}
		if plan.TargetNodes == nil {
			plan.TargetNodes = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "plan": plan})
	default:
		writeStage6Error(w, stage6svc.ErrInvalidInput)
	}
}

func (s *Server) handleStage6ProjectSubpath(w http.ResponseWriter, r *http.Request, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}
	projectID := parts[0]
	sub := parts[1:]
	validRoute := (len(sub) == 1 && (sub[0] == "lexicon" || sub[0] == "cartridges" || sub[0] == "nodes" || sub[0] == "visibility")) ||
		(len(sub) == 2 && (sub[0] == "cartridges" || sub[0] == "nodes"))
	if !validRoute {
		s.notFoundAfterAuth(w, r)
		return
	}
	if !stage6SlugRx.MatchString(projectID) || strings.Contains(projectID, "..") {
		if _, err := s.authenticateRequest(r); err != nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		writeStage6Error(w, stage6svc.ErrInvalidInput)
		return
	}
	switch {
	case len(sub) == 1 && sub[0] == "lexicon":
		s.dispatchProjectLexicon(w, r, projectID)
	case len(sub) == 1 && sub[0] == "cartridges":
		s.dispatchProjectCartridges(w, r, projectID, "")
	case len(sub) == 2 && sub[0] == "cartridges":
		s.dispatchProjectCartridges(w, r, projectID, sub[1])
	case len(sub) == 1 && sub[0] == "nodes":
		s.dispatchProjectNodes(w, r, projectID, "")
	case len(sub) == 2 && sub[0] == "nodes":
		s.dispatchProjectNodes(w, r, projectID, sub[1])
	case len(sub) == 1 && sub[0] == "visibility":
		s.dispatchProjectVisibility(w, r, projectID)
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) dispatchProjectLexicon(w http.ResponseWriter, r *http.Request, projectID string) {
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			q, err := parseStrictStage6Query(req.URL.RawQuery, "name")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if name, ok := q["name"]; ok {
				if name == "" {
					writeStage6Error(rw, stage6svc.ErrInvalidInput)
					return
				}
				doc, err := s.deps.Stage6.GetLexiconDoc(req.Context(), projectID, name)
				if err != nil {
					writeStage6Error(rw, err)
					return
				}
				writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "doc": doc})
				return
			}
			docs, err := s.deps.Stage6.GetLexiconDocs(req.Context(), projectID)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if docs == nil {
				docs = []stage6svc.LexiconDocView{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "docs": docs})
		})
	case http.MethodPut, http.MethodPost:
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			q, err := parseStrictStage6Query(req.URL.RawQuery, "name")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			var body struct {
				Name        string `json:"name,omitempty"`
				Mode        string `json:"mode,omitempty"`
				Content     string `json:"content"`
				StartMarker string `json:"start_marker,omitempty"`
				EndMarker   string `json:"end_marker,omitempty"`
			}
			if err := decodeStage6JSON(req, &body, false); err != nil {
				writeStage6Error(rw, err)
				return
			}
			name := strings.TrimSpace(body.Name)
			if qName, ok := q["name"]; ok {
				if qName == "" || (name != "" && name != qName) {
					writeStage6Error(rw, stage6svc.ErrInvalidInput)
					return
				}
				name = qName
			}
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			doc, err := s.deps.Stage6.UpdateLexiconDoc(ctx, "user:"+sess.User.Username, projectID, name, stage6svc.LexiconUpdateInput{
				Mode: body.Mode, Content: body.Content, StartMarker: body.StartMarker, EndMarker: body.EndMarker,
			})
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "doc": doc})
		})
	default:
		s.rejectStage6Method(w, r, "GET, PUT, POST")
	}
}

func (s *Server) dispatchProjectCartridges(w http.ResponseWriter, r *http.Request, projectID, cartridgeID string) {
	if cartridgeID != "" {
		if r.Method != http.MethodDelete {
			s.rejectStage6Method(w, r, http.MethodDelete)
			return
		}
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			if err := s.deps.Stage6.DeleteCustomCartridge(ctx, "user:"+sess.User.Username, cartridgeID); err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "deleted": cartridgeID})
		})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			if _, err := parseStrictStage6Query(req.URL.RawQuery); err != nil {
				writeStage6Error(rw, err)
				return
			}
			carts, err := s.deps.Stage6.ListCartridges(req.Context(), projectID)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			vis, err := s.deps.Stage6.GetProjectVisibility(req.Context(), projectID)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if carts == nil {
				carts = []stage6svc.CartridgeInfo{}
			}
			active := vis.ActiveCartridges
			if active == nil {
				active = []string{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{
				"ok": true, "mode": "stage6", "cartridges": carts, "active_cartridges": active,
			})
		})
	case http.MethodPost:
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			var body struct {
				Action  string  `json:"action,omitempty"`
				ID      string  `json:"id"`
				Active  *bool   `json:"active,omitempty"`
				Content *string `json:"content,omitempty"`
			}
			if err := decodeStage6JSON(req, &body, false); err != nil {
				writeStage6Error(rw, err)
				return
			}
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			actor := "user:" + sess.User.Username
			action := strings.TrimSpace(body.Action)
			switch {
			case action == "create" || (action == "" && body.Content != nil && body.Active == nil):
				if body.Active != nil {
					writeStage6Error(rw, stage6svc.ErrInvalidInput)
					return
				}
				content := ""
				if body.Content != nil {
					content = *body.Content
				}
				cart, err := s.deps.Stage6.CreateCustomCartridge(ctx, actor, stage6svc.CustomCartridgeInput{ID: body.ID, Content: content})
				if err != nil {
					writeStage6Error(rw, err)
					return
				}
				writeJSON(rw, http.StatusCreated, map[string]any{"ok": true, "mode": "stage6", "cartridge": cart})
			case action == "toggle" || (action == "" && body.Active != nil && body.Content == nil):
				if body.Active == nil || body.Content != nil {
					writeStage6Error(rw, stage6svc.ErrInvalidInput)
					return
				}
				active, err := s.deps.Stage6.ToggleProjectCartridge(ctx, actor, projectID, body.ID, *body.Active)
				if err != nil {
					writeStage6Error(rw, err)
					return
				}
				if active == nil {
					active = []string{}
				}
				writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "active_cartridges": active})
			default:
				writeStage6Error(rw, stage6svc.ErrInvalidInput)
			}
		})
	default:
		s.rejectStage6Method(w, r, "GET, POST")
	}
}

func (s *Server) dispatchProjectNodes(w http.ResponseWriter, r *http.Request, projectID, nodeID string) {
	if nodeID != "" {
		if r.Method != http.MethodDelete {
			s.rejectStage6Method(w, r, http.MethodDelete)
			return
		}
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			if err := s.deps.Stage6.UnassignProjectNode(ctx, "user:"+sess.User.Username, projectID, nodeID); err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "deleted": nodeID})
		})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			q, err := parseStrictStage6Query(req.URL.RawQuery, "limit")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			limit, err := parseStage6Limit(q["limit"])
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			nodes, err := s.deps.Stage6.ListProjectNodes(req.Context(), projectID, limit)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if nodes == nil {
				nodes = []stage6svc.ProjectNodeView{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "nodes": nodes})
		})
	case http.MethodPost:
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			var body struct {
				NodeID       string `json:"node_id"`
				AutonomyTier string `json:"autonomy_tier"`
				ApprovalID   string `json:"approval_id,omitempty"`
			}
			if err := decodeStage6JSON(req, &body, false); err != nil {
				writeStage6Error(rw, err)
				return
			}
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			node, err := s.deps.Stage6.AssignProjectNode(ctx, "user:"+sess.User.Username, stage6svc.ProjectNodeInput{
				ProjectID: projectID, NodeID: body.NodeID, AutonomyTier: body.AutonomyTier, ApprovalID: body.ApprovalID,
			})
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "node": node})
		})
	default:
		s.rejectStage6Method(w, r, "GET, POST")
	}
}

func (s *Server) dispatchProjectVisibility(w http.ResponseWriter, r *http.Request, projectID string) {
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			if _, err := parseStrictStage6Query(req.URL.RawQuery); err != nil {
				writeStage6Error(rw, err)
				return
			}
			vis, err := s.deps.Stage6.GetProjectVisibility(req.Context(), projectID)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if vis.ActiveCartridges == nil {
				vis.ActiveCartridges = []string{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "visibility": vis})
		})
	case http.MethodPut, http.MethodPost:
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			var body struct {
				Visibility string `json:"visibility"`
			}
			if err := decodeStage6JSON(req, &body, false); err != nil {
				writeStage6Error(rw, err)
				return
			}
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			vis, err := s.deps.Stage6.SetProjectVisibility(ctx, "user:"+sess.User.Username, projectID, body.Visibility)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if vis.ActiveCartridges == nil {
				vis.ActiveCartridges = []string{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "visibility": vis})
		})
	default:
		s.rejectStage6Method(w, r, "GET, PUT, POST")
	}
}
