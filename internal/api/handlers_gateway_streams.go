package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	// DefaultGatewayStreamHeaderTimeout bounds upstream response-header wait without limiting active SSE/stream lifetime.
	DefaultGatewayStreamHeaderTimeout = 15 * time.Second
	// MaxGatewayPtyInputBodyBytes caps POST /api/v2/pty/stream JSON payloads at 64 KiB.
	MaxGatewayPtyInputBodyBytes = 64 << 10

	streamChunkWriteTimeout     = 30 * time.Second
	gatewayStreamUnavailableMsg = "gateway stream unavailable"
	gatewayStreamAuditTimeout   = 5 * time.Second
	maxStreamFrameTypeLen       = 32
	drainErrorCapBytes          = 4 << 10
)

var (
	streamProjectIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	streamNodeIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	streamSessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,128}$`)
)

// HTTPGatewayStreamProxyConfig configures the Go Core proxy for /api/v2/preview/* and /api/v2/pty/stream.
type HTTPGatewayStreamProxyConfig struct {
	BaseURL     string
	TokenGetter func() (string, error)
	Transport   http.RoundTripper
}

// HTTPGatewayStreamProxy proxies preview and PTY streams without fixed client timeouts, proxy inheritance, or redirects.
type HTTPGatewayStreamProxy struct {
	configured  bool
	baseURL     string
	tokenGetter func() (string, error)
	client      *http.Client
}

// NewHTTPGatewayStreamProxy constructs a hardened proxy; empty, "off", "none", or invalid URLs fail closed with 503.
func NewHTTPGatewayStreamProxy(cfg HTTPGatewayStreamProxyConfig) *HTTPGatewayStreamProxy {
	rawURL := strings.TrimSpace(cfg.BaseURL)
	if rawURL == "" || strings.EqualFold(rawURL, "off") || strings.EqualFold(rawURL, "none") {
		return &HTTPGatewayStreamProxy{}
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return &HTTPGatewayStreamProxy{}
	}
	transport := cfg.Transport
	if transport == nil {
		tr := cloneNoProxyTransport()
		tr.ResponseHeaderTimeout = DefaultGatewayStreamHeaderTimeout
		transport = tr
	}
	return &HTTPGatewayStreamProxy{
		configured: true, baseURL: strings.TrimRight(parsed.String(), "/"), tokenGetter: cfg.TokenGetter,
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (p *HTTPGatewayStreamProxy) resolveToken() (string, bool) {
	if p == nil || !p.configured || p.baseURL == "" || p.tokenGetter == nil {
		return "", false
	}
	tok, err := p.tokenGetter()
	tok = strings.TrimSpace(tok)
	return tok, err == nil && tok != ""
}

func (s *Server) handlePtyStreamRoute(w http.ResponseWriter, r *http.Request) {
	var writeFn authedHandlerFunc
	if r.Method == http.MethodPost {
		writeFn = s.handlePtyStreamPost
	}
	s.serveStreamRoute(w, r, "GET, POST", r.Method == http.MethodGet, s.handlePtyStreamGet, writeFn)
}

type ptyStreamQuery struct {
	nodeID, projectID, sessionID string
	explicit                     bool
	values                       url.Values
}

func hasStreamControlChar(s string) bool { return strings.IndexFunc(s, unicode.IsControl) >= 0 }

func validateStreamID(raw string, pat *regexp.Regexp) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if hasStreamControlChar(raw) || trimmed == "" || strings.Contains(trimmed, "..") || !pat.MatchString(trimmed) {
		return "", false
	}
	return trimmed, true
}

func parseGatewayPtyQuery(rawQuery string) (ptyStreamQuery, error) {
	vals, err := url.ParseQuery(rawQuery)
	if hasStreamControlChar(rawQuery) || err != nil {
		return ptyStreamQuery{}, errors.New("invalid query string")
	}
	if len(vals["node_id"]) > 1 || len(vals["project_id"]) > 1 || len(vals["session_id"]) > 1 {
		return ptyStreamQuery{}, errors.New("duplicate query parameter")
	}
	nodeID, ok := validateStreamID(vals.Get("node_id"), streamNodeIDPattern)
	if !ok {
		return ptyStreamQuery{}, errors.New("invalid node_id")
	}
	out, projectID := url.Values{"node_id": {nodeID}}, ""
	if raw := vals.Get("project_id"); raw != "" {
		if projectID, ok = validateStreamID(raw, streamProjectIDPattern); !ok {
			return ptyStreamQuery{}, errors.New("invalid project_id")
		}
		out.Set("project_id", projectID)
	}
	sessionID, explicit := "default-"+projectID, false
	if raw := vals.Get("session_id"); raw != "" {
		if sessionID, ok = validateStreamID(raw, streamSessionIDPattern); !ok {
			return ptyStreamQuery{}, errors.New("invalid session_id")
		}
		explicit = true
		out.Set("session_id", sessionID)
	}
	return ptyStreamQuery{nodeID: nodeID, projectID: projectID, sessionID: sessionID, explicit: explicit, values: out}, nil
}

func (s *Server) handlePtyStreamGet(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	proxy, tok, ok := s.resolveStreamProxy(w, gatewayStreamUnavailableMsg)
	if !ok {
		return
	}
	q, err := parseGatewayPtyQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Clear server WriteTimeout per request so active SSE streams are not aborted at 30s.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	resp, err := proxy.doUpstream(r.Context(), http.MethodGet, "/api/v1/pty/stream?"+q.values.Encode(), nil, tok, http.Header{"Accept": {"text/event-stream"}})
	if err != nil {
		writeError(w, http.StatusBadGateway, gatewayStreamUnavailableMsg)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		drainAndWriteUpstreamError(w, resp.Body, resp.StatusCode, gatewayStreamUnavailableMsg)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	copyStreamFlushed(w, resp.Body)
}

func decodeAndBindPtyFrame(raw []byte, q *ptyStreamQuery) ([]byte, int, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, 0, errors.New("request body must not be empty")
	}
	var frame tunnelv1.PtyLiveFrame
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&frame); err != nil {
		return nil, 0, errors.New("invalid JSON payload")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, 0, errors.New("request body must contain a single JSON object")
	}
	defer clear(frame.Data)
	if hasStreamControlChar(frame.Type) || len(frame.Type) > maxStreamFrameTypeLen {
		return nil, 0, errors.New("invalid PTY frame")
	}
	if frame.SessionID != "" {
		trimmed, ok := validateStreamID(frame.SessionID, streamSessionIDPattern)
		if !ok {
			return nil, 0, errors.New("invalid session_id")
		}
		if q.explicit && trimmed != q.sessionID {
			return nil, 0, errors.New("session_id mismatch")
		}
		if !q.explicit {
			q.sessionID = trimmed
			q.values.Set("session_id", trimmed)
		}
	}
	frame.SessionID = q.sessionID
	cleanRaw, err := json.Marshal(frame)
	if err != nil {
		return nil, 0, errors.New("invalid PTY frame")
	}
	return cleanRaw, len(frame.Data), nil
}

func (s *Server) handlePtyStreamPost(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	proxy, tok, ok := s.resolveStreamProxy(w, gatewayStreamUnavailableMsg)
	if !ok {
		return
	}
	q, err := parseGatewayPtyQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "request body is required")
		return
	}
	raw, ok := readBoundedStreamBody(w, r, MaxGatewayPtyInputBodyBytes, "request body exceeds 64 KiB limit")
	if !ok {
		return
	}
	defer clear(raw)
	cleanRaw, dataBytes, err := decodeAndBindPtyFrame(raw, &q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer clear(cleanRaw)
	hdrs := http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json"}}
	resp, err := proxy.doUpstream(r.Context(), http.MethodPost, "/api/v1/pty/stream?"+q.values.Encode(), bytes.NewReader(cleanRaw), tok, hdrs)
	if err != nil {
		writeError(w, http.StatusBadGateway, gatewayStreamUnavailableMsg)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		drainAndWriteUpstreamError(w, resp.Body, resp.StatusCode, gatewayStreamUnavailableMsg)
		return
	}
	s.appendPtyInputAudit(r.Context(), sess, q.projectID, q.sessionID, dataBytes)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) appendPtyInputAudit(ctx context.Context, sess *auth.AuthenticatedSession, projectID, sessionID string, dataBytes int) {
	if s.deps.Audit == nil {
		return
	}
	actor := "unknown"
	if sess != nil && sess.User.Username != "" {
		actor = "user:" + sess.User.Username
	}
	safeProj, safeSess := scrubDebugText(projectID, nil), scrubDebugText(sessionID, nil)
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gatewayStreamAuditTimeout)
	defer cancel()
	_, _ = s.deps.Audit.Append(auditCtx, audit.EntryInput{
		Actor: actor, Action: "pty.stream.input", Target: "pty:" + safeSess, Status: "ok",
		Summary: fmt.Sprintf("Forwarded PTY stream input frame (%d bytes)", dataBytes),
		Details: map[string]any{"project_id": safeProj, "session_id": safeSess, "data_bytes": dataBytes},
	})
}
