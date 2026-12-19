package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

// aiChatHTTPRequest omits redact_secrets so DisallowUnknownFields deterministically
// rejects any external attempt to pass secret candidates over the public HTTP API.
type aiChatHTTPRequest struct {
	ConversationID string                 `json:"conversation_id,omitempty"`
	ProjectID      string                 `json:"project_id,omitempty"`
	Title          string                 `json:"title,omitempty"`
	SystemPrompt   string                 `json:"system_prompt,omitempty"`
	Message        string                 `json:"message"`
	Tools          []aisvc.ToolDefinition `json:"tools,omitempty"`
	MaxTokens      int                    `json:"max_tokens,omitempty"`
	Temperature    *float64               `json:"temperature,omitempty"`
	Scope          string                 `json:"scope,omitempty"`
}

func (s *Server) handleAISubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}

	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/ai/")
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}

	role := ""
	valid := false
	switch {
	case len(parts) == 1 && (parts[0] == "providers" || parts[0] == "budgets" || parts[0] == "usage"):
		valid = r.Method == http.MethodGet
		if !valid {
			role = auth.RoleAdmin
		}
	case len(parts) == 2 && (parts[0] == "providers" || parts[0] == "budgets"):
		valid = r.Method == http.MethodPut || r.Method == http.MethodDelete
		role = auth.RoleAdmin
	case len(parts) == 1 && parts[0] == "conversations":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
	case len(parts) == 2 && parts[0] == "conversations":
		valid = r.Method == http.MethodDelete
		role = auth.RoleAdmin
	case len(parts) == 3 && parts[0] == "conversations" && parts[2] == "messages":
		valid = r.Method == http.MethodGet
	case len(parts) == 1 && parts[0] == "chat":
		valid = r.Method == http.MethodPost
	case len(parts) == 1 && parts[0] == "mcp-keys":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
		role = auth.RoleAdmin
	case len(parts) == 2 && parts[0] == "mcp-keys":
		valid = r.Method == http.MethodDelete
		role = auth.RoleAdmin
	default:
		s.notFoundAfterAuth(w, r)
		return
	}

	if !valid {
		s.requireAuthenticated(w, r, role, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.AI == nil {
			writeAIError(rw, aisvc.ErrModuleUnavailable)
			return
		}
		s.serveAISubpath(rw, req, sess, parts)
	})
}

func (s *Server) serveAISubpath(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	parts []string,
) {
	svc := s.deps.AI
	actor := "user:" + sess.User.Username

	switch {
	case len(parts) == 1 && parts[0] == "providers":
		s.serveAIProvidersList(w, r, svc)
	case len(parts) == 2 && parts[0] == "providers":
		s.serveAIProviderByID(w, r, svc, actor, parts[1])
	case len(parts) == 1 && parts[0] == "budgets":
		s.serveAIBudgetsList(w, r, svc)
	case len(parts) == 2 && parts[0] == "budgets":
		s.serveAIBudgetByScope(w, r, svc, actor, parts[1])
	case len(parts) == 1 && parts[0] == "usage":
		s.serveAIUsageList(w, r, svc)
	case len(parts) == 1 && parts[0] == "conversations" && r.Method == http.MethodGet:
		s.serveAIConversationsList(w, r, svc)
	case len(parts) == 1 && parts[0] == "conversations":
		s.serveAIConversationCreate(w, r, svc, actor)
	case len(parts) == 2 && parts[0] == "conversations":
		s.serveAIConversationDelete(w, r, svc, actor, parts[1])
	case len(parts) == 3 && parts[0] == "conversations" && parts[2] == "messages":
		s.serveAIMessagesList(w, r, svc, parts[1])
	case len(parts) == 1 && parts[0] == "chat":
		s.serveAIChat(w, r, svc, actor)
	case len(parts) == 1 && parts[0] == "mcp-keys":
		s.serveAIMCPKeys(w, r, svc, actor)
	case len(parts) == 2 && parts[0] == "mcp-keys":
		s.serveAIMCPKeyDelete(w, r, svc, actor, parts[1])
	}
}

func (s *Server) serveAIUsageList(w http.ResponseWriter, r *http.Request, svc *aisvc.Service) {
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope != "" {
		if err := aisvc.ValidateID(scope); err != nil {
			writeAIError(w, err)
			return
		}
	}
	limit, err := parseAIQueryLimit(r.URL.Query().Get("limit"), 100, 500)
	if err != nil {
		writeAIError(w, err)
		return
	}
	usage, err := svc.ListUsage(r.Context(), scope, limit)
	if err != nil {
		writeAIError(w, err)
		return
	}
	if usage == nil {
		usage = []aisvc.UsageRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"usage": usage,
	})
}

func (s *Server) serveAIConversationsList(w http.ResponseWriter, r *http.Request, svc *aisvc.Service) {
	rawProjectID := r.URL.Query().Get("project_id")
	if !utf8.ValidString(rawProjectID) || strings.ContainsFunc(rawProjectID, unicode.IsControl) {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	projectID := strings.TrimSpace(rawProjectID)
	if utf8.RuneCountInString(projectID) > 128 {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	limit, err := parseAIQueryLimit(r.URL.Query().Get("limit"), 100, 500)
	if err != nil {
		writeAIError(w, err)
		return
	}
	convs, err := svc.ListConversations(r.Context(), projectID, limit)
	if err != nil {
		writeAIError(w, err)
		return
	}
	if convs == nil {
		convs = []aisvc.Conversation{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"conversations":    convs,
		"module_available": svc.ModuleAvailable(r.Context()),
	})
}

func (s *Server) serveAIConversationCreate(w http.ResponseWriter, r *http.Request, svc *aisvc.Service, actor string) {
	var in aisvc.ConversationInput
	if r.Body == nil || aisvc.DecodeJSON(r.Body, &in) != nil {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	conv, err := svc.CreateConversation(r.Context(), actor, in)
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":           true,
		"conversation": conv,
	})
}

func (s *Server) serveAIConversationDelete(w http.ResponseWriter, r *http.Request, svc *aisvc.Service, actor, id string) {
	if err := svc.DeleteConversation(r.Context(), actor, id); err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"deleted": id,
	})
}

func (s *Server) serveAIMessagesList(w http.ResponseWriter, r *http.Request, svc *aisvc.Service, id string) {
	limit, err := parseAIQueryLimit(r.URL.Query().Get("limit"), 100, 500)
	if err != nil {
		writeAIError(w, err)
		return
	}
	conv, err := svc.GetConversation(r.Context(), id)
	if err != nil {
		writeAIError(w, err)
		return
	}
	msgs, err := svc.ListMessages(r.Context(), id, limit)
	if err != nil {
		writeAIError(w, err)
		return
	}
	if msgs == nil {
		msgs = []aisvc.MessageRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"conversation": conv,
		"messages":     msgs,
	})
}

func (s *Server) serveAIChat(w http.ResponseWriter, r *http.Request, svc *aisvc.Service, actor string) {
	var body aiChatHTTPRequest
	if r.Body == nil || aisvc.DecodeJSON(r.Body, &body) != nil {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	res, err := svc.CompleteChat(r.Context(), actor, aisvc.ChatInput{
		ConversationID: body.ConversationID,
		ProjectID:      body.ProjectID,
		Title:          body.Title,
		SystemPrompt:   body.SystemPrompt,
		Message:        body.Message,
		Tools:          body.Tools,
		MaxTokens:      body.MaxTokens,
		Temperature:    body.Temperature,
		Scope:          body.Scope,
	})
	if err != nil {
		writeAIError(w, err)
		return
	}
	if res.ToolCalls == nil {
		res.ToolCalls = []aisvc.ToolCall{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     res.OK,
		"result": res,
	})
}

func parseAIQueryLimit(raw string, defaultLimit, maxLimit int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxLimit {
		return 0, aisvc.ErrInvalidInput
	}
	return n, nil
}

func writeAIError(w http.ResponseWriter, err error) {
	code, message := http.StatusInternalServerError, "ai request failed"
	switch {
	case errors.Is(err, aisvc.ErrInvalidInput):
		code, message = http.StatusBadRequest, "invalid ai input"
	case errors.Is(err, aisvc.ErrNoProvidersConfigured):
		code, message = http.StatusBadRequest, "no enabled ai providers configured"
	case errors.Is(err, aisvc.ErrNotFound):
		code, message = http.StatusNotFound, "ai resource not found"
	case errors.Is(err, aisvc.ErrCapacity):
		code, message = http.StatusConflict, "ai resource limit reached"
	case errors.Is(err, aisvc.ErrExists):
		code, message = http.StatusConflict, "ai resource conflict"
	case errors.Is(err, aisvc.ErrBudgetExceeded):
		code, message = http.StatusTooManyRequests, "ai daily budget exceeded"
	case errors.Is(err, aisvc.ErrRateLimited):
		code, message = http.StatusTooManyRequests, "ai rate limit exceeded"
	case errors.Is(err, aisvc.ErrModuleUnavailable):
		code, message = http.StatusServiceUnavailable, "ai module unavailable"
	case errors.Is(err, aisvc.ErrSecretsUnavailable):
		code, message = http.StatusServiceUnavailable, "ai secret store unavailable"
	}
	writeError(w, code, message)
}
