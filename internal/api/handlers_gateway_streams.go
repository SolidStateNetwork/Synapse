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
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	// DefaultGatewayStreamHeaderTimeout bounds upstream response-header wait without limiting active SSE/stream lifetime.
	DefaultGatewayStreamHeaderTimeout = 15 * time.Second
	// MaxGatewayPtyInputBodyBytes caps POST /api/v2/pty/stream JSON payloads at 64 KiB.
	MaxGatewayPtyInputBodyBytes = 64 << 10
	// PreviewSandboxCSP enforces a restrictive sandbox CSP on proxied /api/v2/preview/* responses.
	PreviewSandboxCSP = "sandbox; default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'"

	maxPreviewRequestBodyBytes  = 1 << 20
	streamChunkWriteTimeout     = 30 * time.Second
	gatewayStreamUnavailableMsg = "gateway stream unavailable"
	livePreviewUnavailableMsg   = "live preview unavailable"
	gatewayStreamAuditTimeout   = 5 * time.Second
	maxStreamFrameTypeLen       = 32
	drainErrorCapBytes          = 4 << 10
)

var (
	streamProjectIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	streamNodeIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	streamSessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,128}$`)
	streamPortPattern      = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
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

func (s *Server) resolveStreamProxy(w http.ResponseWriter, unavailableMsg string) (*HTTPGatewayStreamProxy, string, bool) {
	proxy := s.deps.GatewayStreams
	if s.deps.Config.GatewayStreams != nil {
		proxy = s.deps.Config.GatewayStreams
	}
	tok, ok := proxy.resolveToken()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, unavailableMsg)
		return nil, "", false
	}
	return proxy, tok, true
}

func (s *Server) serveStreamRoute(w http.ResponseWriter, r *http.Request, allow string, isRead bool, readFn, writeFn authedHandlerFunc) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) || strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if isRead {
		s.requireAuthenticated(w, r, "", readFn)
		return
	}
	if writeFn != nil {
		s.requireAuthenticated(w, r, auth.RoleAdmin, writeFn)
		return
	}
	if _, err := s.authenticateRequest(r); err != nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func (s *Server) handlePtyStreamRoute(w http.ResponseWriter, r *http.Request) {
	var writeFn authedHandlerFunc
	if r.Method == http.MethodPost {
		writeFn = s.handlePtyStreamPost
	}
	s.serveStreamRoute(w, r, "GET, POST", r.Method == http.MethodGet, s.handlePtyStreamGet, writeFn)
}

func (s *Server) handlePreviewRoute(w http.ResponseWriter, r *http.Request) {
	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
	var writeFn authedHandlerFunc
	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
		writeFn = s.handlePreviewProxy
	}
	s.serveStreamRoute(w, r, "GET, HEAD, POST, PUT, DELETE", isRead, s.handlePreviewProxy, writeFn)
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

func readBoundedStreamBody(w http.ResponseWriter, r *http.Request, limit int64, limitMsg string) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	raw, err := io.ReadAll(r.Body)
	if err == nil {
		return raw, true
	}
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, limitMsg)
		return nil, false
	}
	writeError(w, http.StatusBadRequest, "failed to read request body")
	return nil, false
}

func drainAndWriteUpstreamError(w http.ResponseWriter, body io.Reader, upstreamStatus int, msg string) {
	if body != nil {
		_, _ = io.CopyN(io.Discard, body, drainErrorCapBytes)
	}
	status := http.StatusBadGateway
	if upstreamStatus == http.StatusServiceUnavailable {
		status = http.StatusServiceUnavailable
	}
	writeError(w, status, msg)
}

func copyStreamFlushed(w http.ResponseWriter, src io.Reader) {
	rc, buf := http.NewResponseController(w), make([]byte, 4096)
	flush := func() {
		_ = rc.SetWriteDeadline(time.Now().Add(streamChunkWriteTimeout))
		_ = rc.Flush()
		_ = rc.SetWriteDeadline(time.Time{})
	}
	flush()
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(streamChunkWriteTimeout))
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			flush()
		}
		if readErr != nil {
			return
		}
	}
}

func (p *HTTPGatewayStreamProxy) doUpstream(ctx context.Context, method, pathAndQuery string, body io.Reader, tok string, hdrs http.Header) (*http.Response, error) {
	upReq, err := http.NewRequestWithContext(ctx, method, p.baseURL+pathAndQuery, body)
	if err != nil {
		return nil, err
	}
	if hdrs != nil {
		upReq.Header = hdrs.Clone()
	}
	upReq.Header.Set(projects.InternalTokenHeader, tok)
	return p.client.Do(upReq)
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

func hasForbiddenPreviewSequence(raw string) bool {
	lo := strings.ToLower(raw)
	return hasStreamControlChar(raw) || strings.ContainsAny(raw, `\`) || strings.Contains(raw, "..") ||
		strings.Contains(lo, "%00") || strings.Contains(lo, "%2f") || strings.Contains(lo, "%5c") || strings.Contains(lo, "%2e%2e")
}

func parseGatewayPreviewTarget(u *url.URL) (string, error) {
	if u == nil || !strings.HasPrefix(u.Path, "/api/v2/preview/") {
		return "", errors.New("invalid preview path")
	}
	rawPath := u.RawPath
	if rawPath == "" {
		rawPath = u.EscapedPath()
	}
	if hasForbiddenPreviewSequence(rawPath) || hasForbiddenPreviewSequence(u.Path) {
		return "", errors.New("invalid preview path")
	}
	if u.RawQuery != "" {
		decQ, qErr := url.QueryUnescape(u.RawQuery)
		if qErr != nil || hasStreamControlChar(u.RawQuery) || hasStreamControlChar(decQ) || strings.Contains(strings.ToLower(u.RawQuery), "%00") {
			return "", errors.New("invalid preview query")
		}
	}
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/api/v2/preview/"), "/", 4)
	if len(parts) < 3 || !streamProjectIDPattern.MatchString(parts[0]) || !streamNodeIDPattern.MatchString(parts[1]) || !streamPortPattern.MatchString(parts[2]) {
		return "", errors.New("invalid preview target")
	}
	portNum, err := strconv.Atoi(parts[2])
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", errors.New("invalid port")
	}
	subPath := ""
	if len(parts) == 4 && parts[3] != "" {
		segs := strings.Split(parts[3], "/")
		for i, seg := range segs {
			if seg == ".." || hasStreamControlChar(seg) || strings.Contains(seg, `\`) {
				return "", errors.New("invalid preview subpath")
			}
			segs[i] = url.PathEscape(seg)
		}
		subPath = strings.Join(segs, "/")
	}
	out := fmt.Sprintf("/preview/%s/%s/%d/%s", parts[0], parts[1], portNum, subPath)
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out, nil
}

func copyAllowedPreviewHeaders(dst, src http.Header) {
	connDrop := map[string]bool{}
	for _, cv := range src.Values("Connection") {
		for _, tok := range strings.Split(cv, ",") {
			connDrop[strings.ToLower(strings.TrimSpace(tok))] = true
		}
	}
	for k, vals := range src {
		switch lk := strings.ToLower(k); lk {
		case "content-type", "content-language", "content-disposition", "content-encoding", "content-range", "accept-ranges", "etag", "last-modified", "vary":
			if !connDrop[lk] {
				for _, v := range vals {
					dst.Add(k, v)
				}
			}
		}
	}
	dst.Set("Content-Security-Policy", PreviewSandboxCSP)
	dst.Set("X-Content-Type-Options", "nosniff")
	dst.Set("X-Frame-Options", "DENY")
	dst.Set("Cache-Control", "no-store")
}

func (s *Server) handlePreviewProxy(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	proxy, tok, ok := s.resolveStreamProxy(w, livePreviewUnavailableMsg)
	if !ok {
		return
	}
	upstreamTarget, err := parseGatewayPreviewTarget(r.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var reqBody io.Reader
	if (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete) && r.Body != nil {
		bodyBytes, ok := readBoundedStreamBody(w, r, maxPreviewRequestBodyBytes, "request body exceeds 1 MiB limit")
		if !ok {
			return
		}
		defer clear(bodyBytes)
		reqBody = bytes.NewReader(bodyBytes)
	} else if r.Method == http.MethodGet {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	}
	hdrs := http.Header{}
	for _, h := range []string{"Accept", "Content-Type", "Accept-Language", "Range", "If-None-Match", "If-Modified-Since"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			hdrs.Set(h, v)
		}
	}
	resp, err := proxy.doUpstream(r.Context(), r.Method, upstreamTarget, reqBody, tok, hdrs)
	if err != nil {
		writeError(w, http.StatusBadGateway, livePreviewUnavailableMsg)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if (resp.StatusCode >= 300 && resp.StatusCode < 400) || resp.StatusCode == http.StatusUnauthorized ||
		resp.StatusCode == http.StatusForbidden || resp.StatusCode >= http.StatusInternalServerError {
		drainAndWriteUpstreamError(w, resp.Body, resp.StatusCode, livePreviewUnavailableMsg)
		return
	}
	copyAllowedPreviewHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	switch r.Method {
	case http.MethodHead:
	case http.MethodGet:
		copyStreamFlushed(w, resp.Body)
	default:
		_, _ = io.Copy(w, resp.Body)
	}
}
