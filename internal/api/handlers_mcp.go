package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
)

type apiGatewayMCPProber struct {
	prober GatewayDebugProber
}

func (p apiGatewayMCPProber) ProbeCoreGateway(ctx context.Context) (bool, bool, int, string) {
	if p.prober == nil {
		return false, false, 0, "unconfigured"
	}
	st := p.prober.ProbeDebug(ctx)
	return st.Configured, st.Reachable, st.ConnectedNodes, st.ErrorClass
}

func writeMCPRPCError(w http.ResponseWriter, status int, code int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      nil,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func (s *Server) handleMCPRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	caller, sess, isBrowserSession, authOK := s.authenticateMCPRequest(w, r)
	if !authOK {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeMCPRPCError(w, http.StatusMethodNotAllowed, mcp.CodeInvalidRequest, "method not allowed: use POST")
		return
	}
	if isBrowserSession {
		if !sameOriginOrAbsent(r) {
			writeMCPRPCError(w, http.StatusForbidden, mcp.CodeForbidden, "cross-origin state mutation blocked")
			return
		}
		if csrfErr := s.deps.Auth.VerifyCSRF(sess, r.Header.Get(auth.CSRFHeaderName)); csrfErr != nil {
			writeMCPRPCError(w, http.StatusForbidden, mcp.CodeForbidden, "missing or invalid X-CSRF-Token")
			return
		}
	}

	if rawProj := strings.TrimSpace(r.URL.Query().Get("project_id")); rawProj != "" {
		if err := mcp.ValidateProjectID(rawProj); err != nil {
			writeMCPRPCError(w, http.StatusBadRequest, mcp.CodeInvalidParams, "invalid project_id query parameter")
			return
		}
		caller.ProjectID = rawProj
	}

	dec := s.mcpServer.CheckRateLimit(caller.KeyID, caller.RateLimitPerMin)
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(dec.Limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(dec.Remaining))
	if !dec.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(dec.RetryAfterSec))
		writeMCPRPCError(w, http.StatusTooManyRequests, mcp.CodeRateLimited, "rate limit exceeded")
		return
	}

	if r.Body == nil {
		writeMCPRPCError(w, http.StatusBadRequest, mcp.CodeInvalidRequest, "request body is required")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, mcp.MaxRequestBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeMCPRPCError(w, http.StatusBadRequest, mcp.CodeInvalidRequest, "request body exceeds 1 MiB limit")
			return
		}
		writeMCPRPCError(w, http.StatusBadRequest, mcp.CodeParseError, "failed to read request body")
		return
	}
	if len(raw) > mcp.MaxRequestBytes {
		writeMCPRPCError(w, http.StatusBadRequest, mcp.CodeInvalidRequest, "request body exceeds 1 MiB limit")
		return
	}
	if s.mcpHMAC != nil {
		if sigErr := s.mcpHMAC.Verify(
			r.Header.Get(mcp.HeaderMCPTimestamp),
			r.Header.Get(mcp.HeaderMCPNonce),
			r.Header.Get(mcp.HeaderMCPSignature),
			raw,
		); sigErr != nil {
			writeMCPRPCError(w, http.StatusUnauthorized, mcp.CodeForbidden, "invalid, expired, or replayed MCP HMAC signature")
			return
		}
	}

	resp := s.mcpServer.HandleBytes(r.Context(), caller, raw)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) authenticateMCPRequest(w http.ResponseWriter, r *http.Request) (mcp.Caller, *auth.AuthenticatedSession, bool, bool) {
	rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
	rawCustom := strings.TrimSpace(r.Header.Get("X-Synapse-MCP-Key"))

	// If either API key header is present, NEVER fall back to session cookie auth.
	if rawAuth != "" || rawCustom != "" {
		var bearerKey string
		if rawAuth != "" {
			lower := strings.ToLower(rawAuth)
			if !strings.HasPrefix(lower, "bearer ") {
				writeMCPRPCError(w, http.StatusUnauthorized, mcp.CodeForbidden, "invalid Authorization header")
				return mcp.Caller{}, nil, false, false
			}
			bearerKey = strings.TrimSpace(rawAuth[len("Bearer "):])
			if bearerKey == "" {
				writeMCPRPCError(w, http.StatusUnauthorized, mcp.CodeForbidden, "empty bearer token")
				return mcp.Caller{}, nil, false, false
			}
		}
		if bearerKey != "" && rawCustom != "" && bearerKey != rawCustom {
			writeMCPRPCError(w, http.StatusUnauthorized, mcp.CodeForbidden, "conflicting MCP key headers")
			return mcp.Caller{}, nil, false, false
		}
		rawKey := bearerKey
		if rawKey == "" {
			rawKey = rawCustom
		}
		if s.deps.AI == nil {
			writeMCPRPCError(w, http.StatusUnauthorized, mcp.CodeForbidden, "MCP key verification unavailable")
			return mcp.Caller{}, nil, false, false
		}
		keyMeta, err := s.deps.AI.VerifyMCPKey(r.Context(), rawKey)
		if err != nil {
			writeMCPRPCError(w, http.StatusUnauthorized, mcp.CodeForbidden, "invalid or expired MCP API key")
			return mcp.Caller{}, nil, false, false
		}
		return mcp.Caller{
			Actor:  "mcp:key:" + keyMeta.ID,
			KeyID:  "key:" + keyMeta.ID,
			Scopes: keyMeta.Scopes,
		}, nil, false, true
	}

	sess, err := s.authenticateRequest(r)
	if err != nil || sess == nil {
		writeMCPRPCError(w, http.StatusUnauthorized, mcp.CodeForbidden, "authentication required")
		return mcp.Caller{}, nil, false, false
	}
	scopes := []string{mcp.ScopeRead}
	if auth.RequireRole(sess, auth.RoleAdmin) == nil {
		scopes = []string{mcp.ScopeRead, mcp.ScopeExecute, mcp.ScopeAdmin}
	}
	return mcp.Caller{
		Actor:  "user:" + sess.User.Username,
		KeyID:  "user:" + sess.User.ID,
		Scopes: scopes,
	}, sess, true, true
}
