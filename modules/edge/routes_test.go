package edge

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func baseRouteReq() RoutePlanRequest {
	return RoutePlanRequest{
		RouteID:         "route-api",
		ProjectID:       "proj-core",
		Domain:          "API.Example.Test",
		UpstreamService: "api-svc",
		UpstreamPort:    8080,
		TLSMode:         TLSModeInternalOnly,
	}
}

func TestPlanRouteValidTiersAndNoop(t *testing.T) {
	t.Parallel()

	t.Run("new internal_only route gets TIER_2 and deterministic hash", func(t *testing.T) {
		t.Parallel()
		req := baseRouteReq()
		r1 := PlanRoute(req)
		r2 := PlanRoute(req)

		if !r1.OK || !r1.Valid || !r1.RequiresCheckpoint || r1.Noop {
			t.Fatalf("unexpected route plan: %+v", r1)
		}
		if r1.Action != RouteActionUpsert {
			t.Fatalf("action = %q, want upsert", r1.Action)
		}
		if r1.RequiredAutonomyTier != AutonomyTier2WorkspaceJail {
			t.Fatalf("tier = %q, want %s", r1.RequiredAutonomyTier, AutonomyTier2WorkspaceJail)
		}
		if r1.Violations == nil || len(r1.Violations) != 0 {
			t.Fatalf("expected empty non-nil violations, got %#v", r1.Violations)
		}
		if r1.NormalizedRoute == nil || r1.NormalizedRoute.Domain != "api.example.test" || r1.NormalizedRoute.PathPrefix != "/" {
			t.Fatalf("unexpected normalized route: %+v", r1.NormalizedRoute)
		}
		if len(r1.PlanSHA256) != 64 || r1.PlanSHA256 != r2.PlanSHA256 {
			t.Fatalf("plan_sha256 invalid or non-deterministic: %q vs %q", r1.PlanSHA256, r2.PlanSHA256)
		}
	})

	t.Run("auto_tls and passthrough require TIER_3", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{TLSModeAutoTLS, TLSModePassthrough} {
			req := baseRouteReq()
			req.TLSMode = mode
			resp := PlanRoute(req)
			if !resp.Valid || resp.RequiredAutonomyTier != AutonomyTier3Supervised {
				t.Fatalf("mode %s: got valid=%v tier=%q", mode, resp.Valid, resp.RequiredAutonomyTier)
			}
		}
	})

	t.Run("same_route_noop on identical upsert", func(t *testing.T) {
		t.Parallel()
		req := baseRouteReq()
		req.PathPrefix = "/v1"
		req.PreviousRoute = &NormalizedRoute{
			RouteID:         req.RouteID,
			ProjectID:       req.ProjectID,
			Domain:          "api.example.test",
			PathPrefix:      "/v1",
			UpstreamService: req.UpstreamService,
			UpstreamPort:    req.UpstreamPort,
			TLSMode:         req.TLSMode,
			StripPrefix:     false,
		}
		resp := PlanRoute(req)
		if !resp.Valid || !resp.Noop || resp.Reason != "same_route_noop" {
			t.Fatalf("expected same_route_noop, got %+v", resp)
		}
		if resp.RequiredAutonomyTier != AutonomyTier2WorkspaceJail {
			t.Fatalf("internal_only noop tier = %q, want %s", resp.RequiredAutonomyTier, AutonomyTier2WorkspaceJail)
		}
	})

	t.Run("modifying existing internal_only route requires TIER_3", func(t *testing.T) {
		t.Parallel()
		req := baseRouteReq()
		req.PreviousRoute = &NormalizedRoute{
			RouteID:         req.RouteID,
			ProjectID:       req.ProjectID,
			Domain:          "api.example.test",
			PathPrefix:      "/",
			UpstreamService: req.UpstreamService,
			UpstreamPort:    9090,
			TLSMode:         TLSModeInternalOnly,
		}
		resp := PlanRoute(req)
		if !resp.Valid || resp.Noop || resp.RequiredAutonomyTier != AutonomyTier3Supervised {
			t.Fatalf("expected TIER_3 for modified route, got %+v", resp)
		}
	})

	t.Run("delete allows omitted port and tls_mode and protected port for remediation", func(t *testing.T) {
		t.Parallel()
		req := RoutePlanRequest{
			Action:          RouteActionDelete,
			RouteID:         "route-ssh",
			ProjectID:       "proj-core",
			Domain:          "old.example.test",
			UpstreamService: "legacy-ssh",
			UpstreamPort:    22,
			TLSMode:         "",
		}
		resp := PlanRoute(req)
		if !resp.Valid || resp.RequiredAutonomyTier != AutonomyTier3Supervised || !resp.RequiresCheckpoint {
			t.Fatalf("expected valid TIER_3 delete, got %+v", resp)
		}

		reqZero := req
		reqZero.UpstreamPort = 0
		respZero := PlanRoute(reqZero)
		if !respZero.Valid {
			t.Fatalf("expected delete with port 0 to be valid, got %+v", respZero)
		}
	})
}

func TestPlanRouteRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		mutate    func(*RoutePlanRequest)
		violation string
	}{
		{name: "invalid action", mutate: func(r *RoutePlanRequest) { r.Action = "replace" }, violation: "invalid_action"},
		{name: "invalid route_id", mutate: func(r *RoutePlanRequest) { r.RouteID = "bad..id" }, violation: "invalid_route_id"},
		{name: "invalid project_id", mutate: func(r *RoutePlanRequest) { r.ProjectID = "" }, violation: "invalid_project_id"},
		{name: "invalid upstream_service", mutate: func(r *RoutePlanRequest) { r.UpstreamService = "-bad" }, violation: "invalid_upstream_service"},
		{name: "wildcard domain", mutate: func(r *RoutePlanRequest) { r.Domain = "*.example.test" }, violation: "invalid_domain"},
		{name: "literal ipv4 domain", mutate: func(r *RoutePlanRequest) { r.Domain = "198.51.100.10" }, violation: "invalid_domain"},
		{name: "scheme in domain", mutate: func(r *RoutePlanRequest) { r.Domain = "https://api.example.test" }, violation: "invalid_domain"},
		{name: "trailing dot domain", mutate: func(r *RoutePlanRequest) { r.Domain = "api.example.test." }, violation: "invalid_domain"},
		{name: "numeric tld domain", mutate: func(r *RoutePlanRequest) { r.Domain = "api.123" }, violation: "invalid_domain"},
		{name: "single label domain", mutate: func(r *RoutePlanRequest) { r.Domain = "localhost" }, violation: "invalid_domain"},
		{name: "path missing leading slash", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "api" }, violation: "invalid_path_prefix"},
		{name: "path dotdot segment", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "/api/../admin" }, violation: "invalid_path_prefix"},
		{name: "path encoded dot", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "/api/%2e%2e/admin" }, violation: "invalid_path_prefix"},
		{name: "path encoded slash", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "/api%2Fadmin" }, violation: "invalid_path_prefix"},
		{name: "path encoded backslash", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "/api%5cadmin" }, violation: "invalid_path_prefix"},
		{name: "path query char", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "/api?x=1" }, violation: "invalid_path_prefix"},
		{name: "path fragment char", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "/api#frag" }, violation: "invalid_path_prefix"},
		{name: "path whitespace", mutate: func(r *RoutePlanRequest) { r.PathPrefix = "/api v1" }, violation: "invalid_path_prefix"},
		{name: "protected port 22", mutate: func(r *RoutePlanRequest) { r.UpstreamPort = 22 }, violation: "protected_port_exposure"},
		{name: "protected port 51820", mutate: func(r *RoutePlanRequest) { r.UpstreamPort = 51820 }, violation: "protected_port_exposure"},
		{name: "protected port 8443", mutate: func(r *RoutePlanRequest) { r.UpstreamPort = 8443 }, violation: "protected_port_exposure"},
		{name: "port zero on upsert", mutate: func(r *RoutePlanRequest) { r.UpstreamPort = 0 }, violation: "invalid_upstream_port"},
		{name: "port out of range", mutate: func(r *RoutePlanRequest) { r.UpstreamPort = 70000 }, violation: "invalid_upstream_port"},
		{name: "missing tls_mode on upsert", mutate: func(r *RoutePlanRequest) { r.TLSMode = "" }, violation: "invalid_tls_mode"},
		{name: "unknown tls_mode on delete", mutate: func(r *RoutePlanRequest) { r.Action = RouteActionDelete; r.TLSMode = "plain" }, violation: "invalid_tls_mode"},
		{
			name: "previous_route mismatch",
			mutate: func(r *RoutePlanRequest) {
				r.PreviousRoute = &NormalizedRoute{RouteID: "other-id", ProjectID: r.ProjectID}
			},
			violation: "previous_route_mismatch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := baseRouteReq()
			tc.mutate(&req)
			resp := PlanRoute(req)
			if !resp.OK || resp.Valid {
				t.Fatalf("expected ok=true valid=false, got %+v", resp)
			}
			if !slices.Contains(resp.Violations, tc.violation) {
				t.Fatalf("violations = %v, want %q", resp.Violations, tc.violation)
			}
			if tc.violation == "invalid_action" && resp.Action != "" {
				t.Fatalf("invalid_action must not echo action, got %q", resp.Action)
			}
			if resp.NormalizedRoute != nil || resp.PlanSHA256 != "" {
				t.Fatalf("invalid plan must omit normalized_route and plan_sha256: %+v", resp)
			}
		})
	}
}

func TestHandlePlanRouteHTTP(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	payload, _ := json.Marshal(baseRouteReq())
	req := httptest.NewRequest(http.MethodPost, "/v1/plan-route", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp RoutePlanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK || !resp.Valid || resp.PlanSHA256 == "" {
		t.Fatalf("unexpected HTTP response: %+v", resp)
	}
}
