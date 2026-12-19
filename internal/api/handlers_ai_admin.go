package api

import (
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
)

type createMCPKeyHTTPRequest struct {
	Label     string   `json:"label"`
	Scopes    []string `json:"scopes"`
	ExpiresAt string   `json:"expires_at,omitempty"`
}

func (s *Server) serveAIProvidersList(w http.ResponseWriter, r *http.Request, svc *aisvc.Service) {
	providers, err := svc.ListProviders(r.Context())
	if err != nil {
		writeAIError(w, err)
		return
	}
	if providers == nil {
		providers = []aisvc.ProviderStatus{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"providers":        providers,
		"module_available": svc.ModuleAvailable(r.Context()),
	})
}

func (s *Server) serveAIProviderByID(
	w http.ResponseWriter,
	r *http.Request,
	svc *aisvc.Service,
	actor, id string,
) {
	if r.Method == http.MethodDelete {
		if err := svc.DeleteProvider(r.Context(), actor, id); err != nil {
			writeAIError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"deleted": id,
		})
		return
	}

	var in aisvc.ProviderInput
	if r.Body == nil || aisvc.DecodeJSON(r.Body, &in) != nil {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	if bodyID := strings.TrimSpace(in.ID); bodyID != "" && bodyID != id {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	in.ID = id
	status, err := svc.SetProvider(r.Context(), actor, in)
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"provider": status,
	})
}

func (s *Server) serveAIBudgetsList(w http.ResponseWriter, r *http.Request, svc *aisvc.Service) {
	budgets, err := svc.ListBudgets(r.Context())
	if err != nil {
		writeAIError(w, err)
		return
	}
	if budgets == nil {
		budgets = []aisvc.Budget{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"budgets": budgets,
	})
}

func (s *Server) serveAIBudgetByScope(
	w http.ResponseWriter,
	r *http.Request,
	svc *aisvc.Service,
	actor, scope string,
) {
	if r.Method == http.MethodDelete {
		if err := svc.DeleteBudget(r.Context(), actor, scope); err != nil {
			writeAIError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"deleted": scope,
		})
		return
	}

	var in aisvc.BudgetInput
	if r.Body == nil || aisvc.DecodeJSON(r.Body, &in) != nil {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	if bodyScope := strings.TrimSpace(in.Scope); bodyScope != "" && bodyScope != scope {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	in.Scope = scope
	budget, err := svc.SetBudget(r.Context(), actor, in)
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"budget": budget,
	})
}

func (s *Server) serveAIMCPKeys(w http.ResponseWriter, r *http.Request, svc *aisvc.Service, actor string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		keys, err := svc.ListMCPKeys(r.Context())
		if err != nil {
			writeAIError(w, err)
			return
		}
		if keys == nil {
			keys = []aisvc.MCPKeyMetadata{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"keys": keys,
		})
		return
	}

	var body createMCPKeyHTTPRequest
	if r.Body == nil || aisvc.DecodeJSON(r.Body, &body) != nil {
		writeAIError(w, aisvc.ErrInvalidInput)
		return
	}
	created, err := svc.CreateMCPKey(r.Context(), actor, body.Label, body.Scopes, body.ExpiresAt)
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":  true,
		"key": created,
	})
}

func (s *Server) serveAIMCPKeyDelete(
	w http.ResponseWriter,
	r *http.Request,
	svc *aisvc.Service,
	actor, id string,
) {
	if err := svc.RevokeMCPKey(r.Context(), actor, id); err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"revoked": id,
	})
}
