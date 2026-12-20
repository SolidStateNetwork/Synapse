package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestFirewallAuthRBACCSRFNilServiceAndMethodGuards(t *testing.T) {
	env := newOpsGuardAPITestEnv(t, true)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Unauthenticated -> 401 no-store.
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		rec := h.doJSON(t, method, "/api/v2/firewall", nil, nil, nil)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unauth %s /api/v2/firewall = %d (cc=%q), want 401 no-store", method, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}

	// 2. Operator allowed on GET (200 empty ip_rules []), forbidden on POST (403).
	rec := h.doJSON(t, http.MethodGet, "/api/v2/firewall?project_id=proj-a&node_id=node-1", nil, opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ip_rules":[]`) {
		t.Fatalf("operator GET /api/v2/firewall = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{"action": "shield_port", "port": 8080}, opCookie, opHeaders); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST /api/v2/firewall = %d, want 403", rec.Code)
	}

	// 3. Admin missing CSRF or cross-origin Origin -> 403.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{"action": "shield_port", "port": 8080}, adminCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", rec.Code)
	}
	badOrigin := map[string]string{auth.CSRFHeaderName: adminCSRF, "Origin": "https://attacker.example.invalid"}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{"action": "shield_port", "port": 8080}, adminCookie, badOrigin); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", rec.Code)
	}

	// 4. Unsupported method -> 405.
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/firewall", nil, adminCookie, adminHeaders); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v2/firewall = %d, want 405", rec.Code)
	}

	// 5. Nil OpsGuard service -> 503.
	nilEnv := newOpsGuardAPITestEnv(t, false)
	nc, ncsrf, _, _ := bootstrapAdminAndOperator(t, nilEnv.h)
	if rec := nilEnv.h.doJSON(t, http.MethodGet, "/api/v2/firewall", nil, nc, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil GET /api/v2/firewall = %d, want 503", rec.Code)
	}
	if rec := nilEnv.h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{"action": "shield_port", "port": 8080}, nc, map[string]string{auth.CSRFHeaderName: ncsrf}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil POST /api/v2/firewall = %d, want 503", rec.Code)
	}
}

func TestFirewallAntiLockoutUnknownFieldsPreflightAndRollback(t *testing.T) {
	env := newOpsGuardAPITestEnv(t, true)
	h := env.h
	adminCookie, adminCSRF, opCookie, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// 1. Unknown field rejected (400).
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{
		"action": "shield_port", "port": 8080, "shell_cmd": "iptables -F",
	}, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", rec.Code)
	}

	// 2. Invalid query params rejected (400).
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/firewall?project_id=../bad", nil, opCookie, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad project_id = %d, want 400", rec.Code)
	}

	// 3. Anti-Lockout rejections -> 400 with static error message.
	for _, payload := range []map[string]any{
		{"project_id": "fw-demo", "node_id": "node-1", "action": "shield_port", "port": 22},
		{"project_id": "fw-demo", "node_id": "node-1", "action": "add_ip_rule", "ip_or_cidr": "0.0.0.0/0", "rule_action": "block", "protocol": "tcp", "port": 0},
		{"project_id": "fw-demo", "node_id": "node-1", "action": "add_ip_rule", "ip_or_cidr": "127.0.0.1", "rule_action": "block", "protocol": "tcp", "port": 443},
		{"project_id": "fw-demo", "node_id": "node-1", "action": "set_profile", "profile": "custom", "anti_lockout_active": false},
	} {
		rec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", payload, adminCookie, adminHeaders)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "anti-lockout") {
			t.Fatalf("expected 400 anti-lockout for %v, got %d %s", payload, rec.Code, rec.Body.String())
		}
	}

	// 4. Apply synapse_stealth -> returns checkpoint_id.
	rec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{
		"project_id": "fw-demo", "node_id": "node-1", "action": "set_profile", "profile": "synapse_stealth",
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK {
		t.Fatalf("set_profile = %d %s", rec.Code, rec.Body.String())
	}
	var s1 opsguard.FirewallStateView
	if err := json.Unmarshal(rec.Body.Bytes(), &s1); err != nil {
		t.Fatal(err)
	}
	if s1.CheckpointID == "" || s1.Policy.Profile != opsguard.ProfileSynapseStealth {
		t.Fatalf("unexpected s1: %+v", s1)
	}

	// 5. Add IP rule with secret in note (must be scrubbed!) and canonical CIDR.
	rec = h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{
		"project_id": "fw-demo", "node_id": "node-1", "action": "add_ip_rule",
		"ip_or_cidr": "198.51.100.25/24", "rule_action": "allow", "protocol": "tcp", "port": 443,
		"note": "bearer token=ShouldNeverAppearInFirewall",
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK {
		t.Fatalf("add_ip_rule = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ShouldNeverAppearInFirewall") {
		t.Fatalf("secret leaked in firewall response: %s", rec.Body.String())
	}
	var s2 opsguard.FirewallStateView
	if err := json.Unmarshal(rec.Body.Bytes(), &s2); err != nil {
		t.Fatal(err)
	}
	if s2.Summary.AllowRulesCount != 1 || s2.IPRules[0].IPOrCIDR != "198.51.100.0/24" {
		t.Fatalf("unexpected s2: %+v", s2)
	}

	// 6. Rollback to s2.CheckpointID restores stealth policy with 0 IP rules (firewall_restored=true).
	rbRec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints/"+s2.CheckpointID+"/rollback", nil, adminCookie, adminHeaders)
	if rbRec.Code != http.StatusOK || !strings.Contains(rbRec.Body.String(), `"firewall_restored":true`) {
		t.Fatalf("rollback = %d %s", rbRec.Code, rbRec.Body.String())
	}
	getAfter := h.doJSON(t, http.MethodGet, "/api/v2/firewall?project_id=fw-demo&node_id=node-1", nil, opCookie, nil)
	if getAfter.Code != http.StatusOK || !strings.Contains(getAfter.Body.String(), `"ip_rules":[]`) || !strings.Contains(getAfter.Body.String(), `"profile":"synapse_stealth"`) {
		t.Fatalf("GET after rollback = %d %s", getAfter.Code, getAfter.Body.String())
	}

	// 7. Removing missing rule returns 404.
	if missRec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{
		"project_id": "fw-demo", "node_id": "node-1", "action": "remove_ip_rule", "rule_id": "fwr-missing",
	}, adminCookie, adminHeaders); missRec.Code != http.StatusNotFound {
		t.Fatalf("remove missing rule = %d, want 404", missRec.Code)
	}

	// 8. Capacity cap -> 409 Conflict.
	for i := 0; i < store.MaxFirewallIPRulesPerNode; i++ {
		r := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{
			"project_id": "fw-cap", "node_id": "node-1", "action": "add_ip_rule",
			"ip_or_cidr": fmt.Sprintf("192.0.2.%d", (i%250)+1), "rule_action": "allow", "protocol": "tcp", "port": 1000 + i,
		}, adminCookie, adminHeaders)
		if r.Code != http.StatusOK {
			t.Fatalf("cap rule %d = %d %s", i, r.Code, r.Body.String())
		}
	}
	capRec := h.doJSON(t, http.MethodPost, "/api/v2/firewall", map[string]any{
		"project_id": "fw-cap", "node_id": "node-1", "action": "add_ip_rule",
		"ip_or_cidr": "203.0.113.10", "rule_action": "allow", "protocol": "tcp", "port": 2500,
	}, adminCookie, adminHeaders)
	if capRec.Code != http.StatusConflict {
		t.Fatalf("201st rule = %d %s, want 409", capRec.Code, capRec.Body.String())
	}
}
