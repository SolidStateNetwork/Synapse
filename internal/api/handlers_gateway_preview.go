package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

const (
	// PreviewSandboxCSP enforces a restrictive sandbox CSP on proxied /api/v2/preview/* responses.
	PreviewSandboxCSP = "sandbox; default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'"

	maxPreviewRequestBodyBytes = 1 << 20
	livePreviewUnavailableMsg  = "live preview unavailable"
)

var streamPortPattern = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)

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
	hasAuthHdr := false
	for _, v := range r.Header.Values("Authorization") {
		if strings.TrimSpace(v) != "" {
			hasAuthHdr = true
			break
		}
	}
	if hasMCPOrBearerAuthHeader(r) || hasAuthHdr {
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

func (s *Server) handlePreviewRoute(w http.ResponseWriter, r *http.Request) {
	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
	var writeFn authedHandlerFunc
	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
		writeFn = s.handlePreviewProxy
	}
	s.serveStreamRoute(w, r, "GET, HEAD, POST, PUT, DELETE", isRead, s.handlePreviewProxy, writeFn)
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
	defer clear(buf)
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
