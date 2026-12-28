package frontdoor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/ui"
)

type fdSessionContextKey struct{}

// Config configures the Strangler Stage 1 Front-Door handler (ADR-024).
type Config struct {
	CoreHandler      http.Handler
	EmbeddedUI       http.Handler
	Auth             *auth.Service
	DataDir          string
	LegacyWebURL     string
	GatewayEnrollURL string
	TLSEnabled       bool
	Transport        http.RoundTripper
	Now              func() time.Time
}

// Proxy implements Strangler Stage 1 routing in front of Go Core, optional Next.js, and optional core-gateway :8081.
type Proxy struct {
	cfg           Config
	embeddedUI    http.Handler
	corePrefixUI  http.Handler
	signingKey    []byte
	nextTarget    *url.URL
	nextProxy     *httputil.ReverseProxy
	gatewayTarget *url.URL
	gatewayProxy  *httputil.ReverseProxy
	now           func() time.Time
}

// New validates Config and constructs a Front-Door Proxy.
// When LegacyWebURL is empty, Front-Door operates in standalone Go-only mode without requiring .synapse-internal.token.
func New(cfg Config) (*Proxy, error) {
	if cfg.CoreHandler == nil || cfg.Auth == nil {
		return nil, errors.New("frontdoor: CoreHandler and Auth service are required")
	}
	uiH := cfg.EmbeddedUI
	if uiH == nil {
		var err error
		uiH, err = ui.NewHandler()
		if err != nil {
			return nil, fmt.Errorf("frontdoor: init embedded UI: %w", err)
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	transport := cfg.Transport
	if transport == nil {
		transport = newDefaultTransport()
	}

	p := &Proxy{
		cfg:          cfg,
		embeddedUI:   uiH,
		corePrefixUI: http.StripPrefix("/core", uiH),
		now:          nowFn,
	}

	if rawNext := strings.TrimSpace(cfg.LegacyWebURL); !isDisabledUpstreamURL(rawNext) {
		parsedNext, err := parseUpstreamURL(rawNext, "--legacy-web-url")
		if err != nil {
			return nil, err
		}
		key, err := LoadInternalTokenKey(cfg.DataDir)
		if err != nil {
			return nil, err
		}
		p.signingKey = key
		p.nextTarget = parsedNext
		p.nextProxy = p.newReverseProxy(parsedNext, transport, true)
	}

	if rawGw := strings.TrimSpace(cfg.GatewayEnrollURL); !isDisabledUpstreamURL(rawGw) {
		parsedGw, err := parseUpstreamURL(rawGw, "--gateway-enroll-url")
		if err != nil {
			return nil, err
		}
		p.gatewayTarget = parsedGw
		p.gatewayProxy = p.newReverseProxy(parsedGw, transport, false)
	}

	return p, nil
}

// ServeHTTP dispatches requests across Go Core, /core/ embedded SPA, Next.js, and core-gateway :8081.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			p.applyCommonHeaders(w, r)
			writeJSONError(w, http.StatusInternalServerError, "internal server error")
		}
	}()

	reqPath := r.URL.Path

	// Standalone mode (no Next.js upstream): preserve P2b single-binary behavior identically,
	// optionally forwarding explicit enrollment allowlist paths if --gateway-enroll-url was set.
	if p.nextProxy == nil {
		if p.gatewayProxy != nil && IsGatewayEnrollmentAllowlisted(reqPath) {
			p.gatewayProxy.ServeHTTP(w, r)
			return
		}
		p.serveGoOwned(w, r, p.cfg.CoreHandler)
		return
	}

	// 1. Go-owned Core routes (/healthz and /api/v2/*)
	if reqPath == "/healthz" || reqPath == "/api/v2" || strings.HasPrefix(reqPath, "/api/v2/") {
		p.serveGoOwned(w, r, p.cfg.CoreHandler)
		return
	}

	// 2. Embedded Go SPA mounted at /core/ (redirecting bare /core to /core/ for relative ./assets/* resolution)
	if reqPath == "/core" {
		p.applyGoSecurityHeaders(w, r)
		http.Redirect(w, r, "/core/", http.StatusFound)
		return
	}
	if strings.HasPrefix(reqPath, "/core/") {
		p.serveGoOwned(w, r, p.corePrefixUI)
		return
	}

	// 3. Exact public node-enrollment allowlist -> core-gateway :8081 without Go session
	if IsGatewayEnrollmentAllowlisted(reqPath) {
		if p.gatewayProxy == nil {
			p.writeUpstreamUnavailable(w, r, "gateway enrollment upstream is not configured")
			return
		}
		p.gatewayProxy.ServeHTTP(w, r)
		return
	}

	// 4. Public Next.js liveness probe
	if reqPath == "/api/health" {
		p.nextProxy.ServeHTTP(w, r)
		return
	}

	// 5. Next.js AuthGate compatibility endpoint answered directly by Front-Door
	if reqPath == "/api/auth" {
		p.handleCompatAuth(w, r)
		return
	}

	// 6. All other /api/* routes require an active Go __Host- session (+ Origin & X-CSRF-Token on mutations)
	if reqPath == "/api" || strings.HasPrefix(reqPath, "/api/") {
		p.handleProtectedNextAPI(w, r)
		return
	}

	// 7. Unauthenticated browser HTML navigation on / redirects to /core/
	if reqPath == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) && acceptsHTML(r) {
		if sess, err := p.authenticateGoSession(r); err != nil || sess == nil {
			p.applyGoSecurityHeaders(w, r)
			http.Redirect(w, r, "/core/", http.StatusFound)
			return
		}
	}

	// 8. Remaining pages and /_next/* assets forward to Next.js without Go's default-src 'none' CSP
	p.nextProxy.ServeHTTP(w, r)
}

// IsGatewayEnrollmentAllowlisted enforces the exact public enrollment route allowlist for core-gateway :8081.
func IsGatewayEnrollmentAllowlisted(reqPath string) bool {
	if reqPath == "/api/v1/bootstrap/csr" || reqPath == "/install.sh" {
		return true
	}
	if strings.HasPrefix(reqPath, "/dl/") {
		rest := strings.TrimPrefix(reqPath, "/dl/")
		return rest != "" && !strings.Contains(rest, "/") && !strings.Contains(rest, "..")
	}
	return false
}

func (p *Proxy) handleCompatAuth(w http.ResponseWriter, r *http.Request) {
	p.applyGoSecurityHeaders(w, r)
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		setupReq, err := p.cfg.Auth.IsSetupRequired(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusServiceUnavailable, "auth status check failed")
			return
		}
		if sess, authErr := p.authenticateGoSession(r); authErr == nil && sess != nil {
			writeJSON(w, r.Method == http.MethodHead, http.StatusOK, map[string]any{
				"ok":                    true,
				"enabled":               true,
				"setup_required":        setupReq,
				"has_admin_password":    !setupReq,
				"has_operator_password": false,
				"has_totp":              sess.User.TOTPEnabled,
				"has_totp_pin":          sess.User.TOTPEnabled,
				"authenticated":         true,
				"role":                  sess.User.Role,
				"user":                  sess.User,
				"csrf_token":            sess.CSRFToken,
			})
			return
		}
		writeJSON(w, r.Method == http.MethodHead, http.StatusOK, map[string]any{
			"ok":                    true,
			"enabled":               true,
			"setup_required":        setupReq,
			"has_admin_password":    !setupReq,
			"has_operator_password": false,
			"has_totp":              false,
			"has_totp_pin":          false,
			"authenticated":         false,
			"role":                  nil,
		})
	case http.MethodPost:
		writeJSON(w, false, http.StatusConflict, map[string]any{
			"ok":       false,
			"error":    "Authentication and initial setup are managed by Synapse Go Core at /core/.",
			"redirect": "/core/",
		})
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (p *Proxy) handleProtectedNextAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		p.applyGoSecurityHeaders(w, r)
		writeJSONError(w, http.StatusForbidden, "cross-origin preflight is not permitted")
		return
	}
	sess, err := p.authenticateGoSession(r)
	if err != nil || sess == nil {
		p.applyGoSecurityHeaders(w, r)
		writeJSONError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !sameOriginOrAbsent(r) {
			p.applyGoSecurityHeaders(w, r)
			writeJSONError(w, http.StatusForbidden, "cross-origin state mutation blocked")
			return
		}
		if csrfErr := p.cfg.Auth.VerifyCSRF(sess, r.Header.Get(auth.CSRFHeaderName)); csrfErr != nil {
			p.applyGoSecurityHeaders(w, r)
			writeJSONError(w, http.StatusForbidden, "missing or invalid X-CSRF-Token")
			return
		}
	}
	ctx := context.WithValue(r.Context(), fdSessionContextKey{}, sess)
	p.nextProxy.ServeHTTP(w, r.WithContext(ctx))
}

func (p *Proxy) authenticateGoSession(r *http.Request) (*auth.AuthenticatedSession, error) {
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || c == nil || strings.TrimSpace(c.Value) == "" {
		return nil, auth.ErrSessionInvalid
	}
	return p.cfg.Auth.AuthenticateSession(r.Context(), c.Value)
}

func (p *Proxy) newReverseProxy(target *url.URL, transport http.RoundTripper, attachSignedSession bool) *httputil.ReverseProxy {
	rp := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: 100 * time.Millisecond,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			if !attachSignedSession {
				StripEnrollmentCallerHeaders(pr.Out.Header)
				return
			}
			StripClientFrontDoorHeaders(pr.Out.Header)
			StripSessionCookie(pr.Out)

			if sess, ok := pr.In.Context().Value(fdSessionContextKey{}).(*auth.AuthenticatedSession); ok && sess != nil {
				ts := strconv.FormatInt(p.now().Unix(), 10)
				sig := SignRequest(p.signingKey, sess.User.Username, sess.User.Role, ts, pr.Out.Method, pr.Out.URL.EscapedPath())
				pr.Out.Header.Set(HeaderFDUser, sess.User.Username)
				pr.Out.Header.Set(HeaderFDRole, sess.User.Role)
				pr.Out.Header.Set(HeaderFDTs, ts)
				pr.Out.Header.Set(HeaderFDSig, sig)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Server")
			if resp.Header.Get("X-Content-Type-Options") == "" {
				resp.Header.Set("X-Content-Type-Options", "nosniff")
			}
			if p.isTLSRequest(resp.Request) {
				resp.Header.Set("Strict-Transport-Security", HSTSHeaderValue)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			p.writeUpstreamUnavailable(w, r, "upstream service unavailable")
		},
	}
	return rp
}

func (p *Proxy) serveGoOwned(w http.ResponseWriter, r *http.Request, h http.Handler) {
	p.applyCommonHeaders(w, r)
	h.ServeHTTP(&headerSanitizingResponseWriter{ResponseWriter: w}, r)
}

func (p *Proxy) applyCommonHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Del("Server")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if p.isTLSRequest(r) {
		w.Header().Set("Strict-Transport-Security", HSTSHeaderValue)
	}
}

func (p *Proxy) applyGoSecurityHeaders(w http.ResponseWriter, r *http.Request) {
	p.applyCommonHeaders(w, r)
	w.Header().Set("Content-Security-Policy", ui.ContentSecurityPolicy)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
}

func (p *Proxy) isTLSRequest(r *http.Request) bool {
	return p.cfg.TLSEnabled || (r != nil && r.TLS != nil)
}

func (p *Proxy) writeUpstreamUnavailable(w http.ResponseWriter, r *http.Request, msg string) {
	p.applyCommonHeaders(w, r)
	if !strings.HasPrefix(r.URL.Path, "/api/") && acceptsHTML(r) {
		w.Header().Set("Content-Security-Policy", ui.ContentSecurityPolicy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>502 Bad Gateway</title></head><body><h1>502 Upstream Unavailable</h1><p>The transitional web upstream is currently unreachable. <a href=\"/core/\">Open Synapse Go Core (/core/)</a>.</p></body></html>\n"))
		}
		return
	}
	writeJSONError(w, http.StatusBadGateway, msg)
}

type headerSanitizingResponseWriter struct {
	http.ResponseWriter
}

func (w *headerSanitizingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *headerSanitizingResponseWriter) WriteHeader(statusCode int) {
	w.Header().Del("Server")
	w.ResponseWriter.WriteHeader(statusCode)
}

func isDisabledUpstreamURL(raw string) bool {
	return raw == "" || strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none")
}

func parseUpstreamURL(raw, flagName string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("frontdoor: invalid %s %q (expected http:// or https:// URL)", flagName, raw)
	}
	return parsed, nil
}

func newDefaultTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

func acceptsHTML(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

func sameOriginOrAbsent(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func writeJSON(w http.ResponseWriter, headOnly bool, status int, payload any) {
	w.Header().Del("Server")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if !headOnly {
		_ = json.NewEncoder(w).Encode(payload)
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, false, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}
