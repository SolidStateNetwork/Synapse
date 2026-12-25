package edge

import (
	"net/http"
	"slices"
	"strings"
	"unicode"
)

// Route action and TLS mode constants.
const (
	RouteActionUpsert   = "upsert"
	RouteActionDelete   = "delete"
	TLSModeAutoTLS      = "auto_tls"
	TLSModePassthrough  = "passthrough"
	TLSModeInternalOnly = "internal_only"

	maxPathPrefixLen = 256
)

var protectedRoutePorts = map[int]bool{
	22:    true,
	51820: true,
	8443:  true,
}

// NormalizedRoute describes a canonicalized reverse-proxy route definition.
type NormalizedRoute struct {
	RouteID         string `json:"route_id"`
	ProjectID       string `json:"project_id"`
	Domain          string `json:"domain"`
	PathPrefix      string `json:"path_prefix"`
	UpstreamService string `json:"upstream_service"`
	UpstreamPort    int    `json:"upstream_port"`
	TLSMode         string `json:"tls_mode"`
	StripPrefix     bool   `json:"strip_prefix"`
}

// RoutePlanRequest is the JSON payload accepted by POST /v1/plan-route.
type RoutePlanRequest struct {
	Action          string           `json:"action,omitempty"`
	RouteID         string           `json:"route_id"`
	ProjectID       string           `json:"project_id"`
	Domain          string           `json:"domain"`
	PathPrefix      string           `json:"path_prefix,omitempty"`
	UpstreamService string           `json:"upstream_service"`
	UpstreamPort    int              `json:"upstream_port,omitempty"`
	TLSMode         string           `json:"tls_mode,omitempty"`
	StripPrefix     bool             `json:"strip_prefix,omitempty"`
	PreviousRoute   *NormalizedRoute `json:"previous_route,omitempty"`
}

// RoutePlanResponse is the deterministic response returned by POST /v1/plan-route.
type RoutePlanResponse struct {
	OK                   bool             `json:"ok"`
	Valid                bool             `json:"valid"`
	Action               string           `json:"action"`
	Noop                 bool             `json:"noop"`
	Reason               string           `json:"reason,omitempty"`
	RequiredAutonomyTier string           `json:"required_autonomy_tier,omitempty"`
	RequiresCheckpoint   bool             `json:"requires_checkpoint"`
	Violations           []string         `json:"violations"`
	NormalizedRoute      *NormalizedRoute `json:"normalized_route,omitempty"`
	PlanSHA256           string           `json:"plan_sha256"`
}

type routePlanDigestPayload struct {
	Action               string          `json:"action"`
	Noop                 bool            `json:"noop"`
	Reason               string          `json:"reason"`
	RequiredAutonomyTier string          `json:"required_autonomy_tier"`
	RequiresCheckpoint   bool            `json:"requires_checkpoint"`
	NormalizedRoute      NormalizedRoute `json:"normalized_route"`
}

func (e *Engine) handlePlanRoute(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req RoutePlanRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, PlanRoute(req))
}

// PlanRoute validates and deterministically hashes a reverse-proxy route change request.
func PlanRoute(req RoutePlanRequest) RoutePlanResponse {
	violations := []string{}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = RouteActionUpsert
	} else if action != RouteActionUpsert && action != RouteActionDelete {
		action = ""
		violations = append(violations, "invalid_action")
	}

	if !isValidSlugID(req.RouteID) {
		violations = append(violations, "invalid_route_id")
	}
	if !isValidSlugID(req.ProjectID) {
		violations = append(violations, "invalid_project_id")
	}
	if !isValidSlugID(req.UpstreamService) {
		violations = append(violations, "invalid_upstream_service")
	}

	domain := strings.ToLower(strings.TrimSpace(req.Domain))
	if !isValidFQDN(domain) {
		violations = append(violations, "invalid_domain")
	}

	pathPrefix := req.PathPrefix
	if pathPrefix == "" {
		pathPrefix = "/"
	}
	if !isValidPathPrefix(pathPrefix) {
		violations = append(violations, "invalid_path_prefix")
	}

	switch action {
	case RouteActionDelete:
		if req.UpstreamPort < 0 || req.UpstreamPort > 65535 {
			violations = append(violations, "invalid_upstream_port")
		}
	default:
		if req.UpstreamPort < 1 || req.UpstreamPort > 65535 {
			violations = append(violations, "invalid_upstream_port")
		} else if protectedRoutePorts[req.UpstreamPort] {
			violations = append(violations, "protected_port_exposure")
		}
	}

	tlsMode := strings.ToLower(strings.TrimSpace(req.TLSMode))
	if !isValidTLSMode(tlsMode, action == RouteActionDelete) {
		violations = append(violations, "invalid_tls_mode")
	}

	if req.PreviousRoute != nil {
		if req.PreviousRoute.RouteID != req.RouteID || req.PreviousRoute.ProjectID != req.ProjectID {
			violations = append(violations, "previous_route_mismatch")
		}
	}

	if len(violations) > 0 {
		return RoutePlanResponse{
			OK:                 true,
			Valid:              false,
			Action:             action,
			RequiresCheckpoint: true,
			Violations:         sortUniqueStrings(violations),
			PlanSHA256:         "",
		}
	}

	norm := NormalizedRoute{
		RouteID:         req.RouteID,
		ProjectID:       req.ProjectID,
		Domain:          domain,
		PathPrefix:      pathPrefix,
		UpstreamService: req.UpstreamService,
		UpstreamPort:    req.UpstreamPort,
		TLSMode:         tlsMode,
		StripPrefix:     req.StripPrefix,
	}

	noop := false
	reason := ""
	if action == RouteActionUpsert && req.PreviousRoute != nil {
		prev := normalizeRoute(*req.PreviousRoute)
		if norm == prev {
			noop = true
			reason = "same_route_noop"
		}
	}

	tier := AutonomyTier2WorkspaceJail
	isModifying := req.PreviousRoute != nil && !noop
	if action == RouteActionDelete || tlsMode != TLSModeInternalOnly || isModifying {
		tier = AutonomyTier3Supervised
	}

	digest := canonicalSHA256(routePlanDigestPayload{
		Action:               action,
		Noop:                 noop,
		Reason:               reason,
		RequiredAutonomyTier: tier,
		RequiresCheckpoint:   true,
		NormalizedRoute:      norm,
	})

	return RoutePlanResponse{
		OK:                   true,
		Valid:                true,
		Action:               action,
		Noop:                 noop,
		Reason:               reason,
		RequiredAutonomyTier: tier,
		RequiresCheckpoint:   true,
		Violations:           []string{},
		NormalizedRoute:      &norm,
		PlanSHA256:           digest,
	}
}

func normalizeRoute(r NormalizedRoute) NormalizedRoute {
	pathPrefix := r.PathPrefix
	if pathPrefix == "" {
		pathPrefix = "/"
	}
	return NormalizedRoute{
		RouteID:         r.RouteID,
		ProjectID:       r.ProjectID,
		Domain:          strings.ToLower(strings.TrimSpace(r.Domain)),
		PathPrefix:      pathPrefix,
		UpstreamService: r.UpstreamService,
		UpstreamPort:    r.UpstreamPort,
		TLSMode:         strings.ToLower(strings.TrimSpace(r.TLSMode)),
		StripPrefix:     r.StripPrefix,
	}
}

func isValidTLSMode(mode string, allowEmpty bool) bool {
	if allowEmpty && mode == "" {
		return true
	}
	switch mode {
	case TLSModeAutoTLS, TLSModePassthrough, TLSModeInternalOnly:
		return true
	default:
		return false
	}
}

func isValidPathPrefix(p string) bool {
	if len(p) == 0 || len(p) > maxPathPrefixLen || p[0] != '/' {
		return false
	}
	if hasControlOrInvalidUTF8(p) || strings.ContainsAny(p, `\?#`) {
		return false
	}
	for _, r := range p {
		if unicode.IsSpace(r) {
			return false
		}
	}
	lower := strings.ToLower(p)
	if strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return false
	}
	return !slices.Contains(strings.Split(p, "/"), "..")
}
