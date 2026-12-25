package security

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestPlanBlocklistHappyPathsAndNoop(t *testing.T) {
	t.Parallel()

	t.Run("upsert external IP with port 0 allowed and canonical digest", func(t *testing.T) {
		t.Parallel()
		resp := PlanBlocklist(BlocklistPlanRequest{
			EntryID:   "blk-1",
			ProjectID: "proj-1",
			NodeID:    "node-1",
			CIDROrIP:  "198.51.100.42",
			Reason:    "repeated brute force",
		})
		if !resp.OK || !resp.Valid || resp.Action != BlocklistActionUpsert || resp.Noop {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if resp.RequiredAutonomyTier != AutonomyTier3Supervised || !resp.RequiresCheckpoint || len(resp.PlanSHA256) != 64 {
			t.Fatalf("unexpected tier/digest: %+v", resp)
		}
		if resp.NormalizedEntry == nil || resp.NormalizedEntry.Protocol != "any" || resp.NormalizedEntry.Port != 0 {
			t.Fatalf("unexpected normalized entry: %+v", resp.NormalizedEntry)
		}
	})

	t.Run("upsert CIDR masks host bits and detects noop", func(t *testing.T) {
		t.Parallel()
		prev := &NormalizedBlocklistEntry{
			EntryID:   "blk-2",
			ProjectID: "proj-1",
			NodeID:    "node-1",
			CIDROrIP:  "203.0.113.0/24",
			Protocol:  "tcp",
			Port:      443,
			Reason:    "scanner subnet",
		}
		resp := PlanBlocklist(BlocklistPlanRequest{
			EntryID:       "blk-2",
			ProjectID:     "proj-1",
			NodeID:        "node-1",
			CIDROrIP:      "203.0.113.55/24",
			Protocol:      "TCP",
			Port:          443,
			Reason:        "  scanner subnet  ",
			PreviousEntry: prev,
		})
		if !resp.Valid || !resp.Noop || resp.Reason != "same_entry_noop" {
			t.Fatalf("expected noop: %+v", resp)
		}
	})

	t.Run("remove relaxes supernet, protected network, protected port, and reason checks", func(t *testing.T) {
		t.Parallel()
		resp := PlanBlocklist(BlocklistPlanRequest{
			Action:    "remove",
			EntryID:   "blk-bad",
			ProjectID: "proj-1",
			NodeID:    "node-1",
			CIDROrIP:  "192.168.0.0/16",
			Protocol:  "tcp",
			Port:      22,
			Reason:    "password=leakedSecretValue",
		})
		if !resp.Valid || resp.Action != BlocklistActionRemove || resp.RequiredAutonomyTier != AutonomyTier3Supervised {
			t.Fatalf("expected remove to succeed: %+v", resp)
		}
		if strings.Contains(resp.NormalizedEntry.Reason, "leakedSecretValue") {
			t.Fatalf("remove leaked secret in reason: %+v", resp.NormalizedEntry)
		}
	})
}

func TestPlanBlocklistAntiLockoutAndViolations(t *testing.T) {
	t.Parallel()
	tooManyCIDRs := make([]string, MaxProtectedCIDRs+1)
	for i := range tooManyCIDRs {
		tooManyCIDRs[i] = "198.51.100.0/24"
	}
	baseReq := BlocklistPlanRequest{
		EntryID:   "blk-1",
		ProjectID: "proj-1",
		NodeID:    "node-1",
		CIDROrIP:  "198.51.100.10",
		Protocol:  "tcp",
		Port:      443,
	}

	cases := []struct {
		name string
		edit func(*BlocklistPlanRequest)
		want string
	}{
		{name: "invalid action", edit: func(r *BlocklistPlanRequest) { r.Action = "drop" }, want: "invalid_action"},
		{name: "invalid entry_id", edit: func(r *BlocklistPlanRequest) { r.EntryID = "bad id" }, want: "invalid_entry_id"},
		{name: "invalid project_id", edit: func(r *BlocklistPlanRequest) { r.ProjectID = "" }, want: "invalid_project_id"},
		{name: "invalid node_id", edit: func(r *BlocklistPlanRequest) { r.NodeID = "bad..node" }, want: "invalid_node_id"},
		{name: "invalid protocol", edit: func(r *BlocklistPlanRequest) { r.Protocol = "icmp" }, want: "invalid_protocol"},
		{name: "invalid ssh_port", edit: func(r *BlocklistPlanRequest) { r.SSHPort = 70000 }, want: "invalid_ssh_port"},
		{name: "invalid port", edit: func(r *BlocklistPlanRequest) { r.Port = -1 }, want: "invalid_port"},
		{name: "protected port 22", edit: func(r *BlocklistPlanRequest) { r.Port = 22 }, want: "anti_lockout_protected_port"},
		{name: "protected port 51820", edit: func(r *BlocklistPlanRequest) { r.Port = 51820 }, want: "anti_lockout_protected_port"},
		{name: "protected port 8443", edit: func(r *BlocklistPlanRequest) { r.Port = 8443 }, want: "anti_lockout_protected_port"},
		{name: "caller ssh port", edit: func(r *BlocklistPlanRequest) { r.SSHPort = 2222; r.Port = 2222 }, want: "anti_lockout_protected_port"},
		{name: "zoned ipv6", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "fe80::1%eth0" }, want: "invalid_cidr_or_ip"},
		{name: "ipv4-mapped ipv6", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "::ffff:198.51.100.1" }, want: "invalid_cidr_or_ip"},
		{name: "ipv4-mapped overlap", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "::ffff:0:0/96" }, want: "invalid_cidr_or_ip"},
		{name: "malformed cidr", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "not-an-ip" }, want: "invalid_cidr_or_ip"},
		{name: "loopback", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "127.0.0.1" }, want: "anti_lockout_loopback_or_unspecified"},
		{name: "ipv6 loopback", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "::1" }, want: "anti_lockout_loopback_or_unspecified"},
		{name: "unspecified", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "0.0.0.0/0" }, want: "anti_lockout_loopback_or_unspecified"},
		{name: "broadcast", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "255.255.255.255/32" }, want: "anti_lockout_loopback_or_unspecified"},
		{name: "link local", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "169.254.1.1" }, want: "anti_lockout_loopback_or_unspecified"},
		{name: "multicast", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "224.0.0.1" }, want: "anti_lockout_loopback_or_unspecified"},
		{name: "broad v4 supernet", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "198.51.100.0/23" }, want: "anti_lockout_broad_supernet"},
		{name: "broad v6 supernet", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "2001:db8::/47" }, want: "anti_lockout_broad_supernet"},
		{name: "rfc1918 192.168", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "192.168.1.5" }, want: "anti_lockout_protected_network"},
		{name: "rfc1918 172.16", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "172.16.0.10" }, want: "anti_lockout_protected_network"},
		{name: "rfc6598 cgnat", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "100.64.0.1" }, want: "anti_lockout_protected_network"},
		{name: "ipv6 ula", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "fd00::1" }, want: "anti_lockout_protected_network"},
		{name: "caller protected cidr overlap", edit: func(r *BlocklistPlanRequest) { r.ProtectedCIDRs = []string{"198.51.100.0/24"} }, want: "anti_lockout_protected_network"},
		{name: "invalid protected cidr", edit: func(r *BlocklistPlanRequest) { r.ProtectedCIDRs = []string{"bad"} }, want: "invalid_protected_cidr"},
		{name: "too many protected cidrs", edit: func(r *BlocklistPlanRequest) { r.ProtectedCIDRs = tooManyCIDRs }, want: "invalid_protected_cidr"},
		{name: "secret in reason", edit: func(r *BlocklistPlanRequest) { r.Reason = "token=secretDoNotEcho123" }, want: "secret_in_reason"},
		{name: "control char reason", edit: func(r *BlocklistPlanRequest) { r.Reason = "bad\nreason" }, want: "invalid_reason"},
		{name: "c1 control char reason", edit: func(r *BlocklistPlanRequest) { r.Reason = "bad\u0085reason" }, want: "invalid_reason"},
		{name: "too long reason", edit: func(r *BlocklistPlanRequest) { r.Reason = strings.Repeat("a", 241) }, want: "invalid_reason"},
		{name: "previous mismatch", edit: func(r *BlocklistPlanRequest) {
			r.PreviousEntry = &NormalizedBlocklistEntry{EntryID: "other", ProjectID: "proj-1", NodeID: "node-1"}
		}, want: "previous_entry_mismatch"},
		{name: "previous node mismatch", edit: func(r *BlocklistPlanRequest) {
			r.PreviousEntry = &NormalizedBlocklistEntry{EntryID: "blk-1", ProjectID: "proj-1", NodeID: "other-node"}
		}, want: "previous_entry_mismatch"},
		{name: "ipv6 ::/0 upsert rejected", edit: func(r *BlocklistPlanRequest) { r.CIDROrIP = "::/0" }, want: "invalid_cidr_or_ip"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := baseReq
			tc.edit(&req)
			resp := PlanBlocklist(req)
			if !resp.OK || resp.Valid || !resp.RequiresCheckpoint || resp.RequiredAutonomyTier != "" || resp.NormalizedEntry != nil || resp.PlanSHA256 != "" {
				t.Fatalf("expected invalid clean envelope, got %+v", resp)
			}
			if !slices.Contains(resp.Violations, tc.want) {
				t.Fatalf("violations = %v, want %q", resp.Violations, tc.want)
			}
			raw, _ := json.Marshal(resp)
			if strings.Contains(string(raw), "secretDoNotEcho123") {
				t.Fatalf("leaked secret in response: %s", string(raw))
			}
		})
	}

	// Ensure mapped IPv6 is rejected on remove, while broad non-mapped IPv6 supernet ::/0 is removable.
	rmMapped := PlanBlocklist(BlocklistPlanRequest{
		Action:    "remove",
		EntryID:   "blk-1",
		ProjectID: "proj-1",
		NodeID:    "node-1",
		CIDROrIP:  "::ffff:198.51.100.1",
	})
	if rmMapped.Valid || !slices.Contains(rmMapped.Violations, "invalid_cidr_or_ip") {
		t.Fatalf("expected remove to reject mapped IPv6, got %+v", rmMapped)
	}
	rmV6All := PlanBlocklist(BlocklistPlanRequest{
		Action:    "remove",
		EntryID:   "blk-1",
		ProjectID: "proj-1",
		NodeID:    "node-1",
		CIDROrIP:  "::/0",
	})
	if !rmV6All.Valid || rmV6All.NormalizedEntry == nil || rmV6All.NormalizedEntry.CIDROrIP != "::/0" {
		t.Fatalf("expected remove of ::/0 to succeed, got %+v", rmV6All)
	}

	eng, _ := New(Config{ModuleToken: "tok"})
	h := eng.Handler()
	req := httptest.NewRequest(http.MethodPost, "/v1/plan-blocklist", bytes.NewBufferString(`{"entry_id":"blk-1","project_id":"p1","node_id":"n1","cidr_or_ip":"127.0.0.1"}`))
	req.Header.Set(modulecontract.ModuleTokenHeader, "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}
