package mcp

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeTier(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty defaults to tier 2", in: "", want: Tier2WorkspaceJail},
		{name: "tier 1", in: Tier1Unleashed, want: Tier1Unleashed},
		{name: "tier 2", in: Tier2WorkspaceJail, want: Tier2WorkspaceJail},
		{name: "tier 3", in: Tier3Supervised, want: Tier3Supervised},
		{name: "trimmed", in: "  TIER_3_SUPERVISED  ", want: Tier3Supervised},
		{name: "invalid", in: "TIER_99_ROOT", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NormalizeTier(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %q", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateWorkspaceJailPath(t *testing.T) {
	t.Parallel()
	dataDir := "/tmp/synapse-data"
	cases := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "empty allowed", path: "", wantErr: false},
		{name: "relative nested", path: "app/config.yaml", wantErr: false},
		{name: "workspace absolute", path: "/workspace/app/main.go", wantErr: false},
		{name: "dataDir absolute", path: "/tmp/synapse-data/projects/demo/State.json", wantErr: false},
		{name: "dotdot relative", path: "../etc/passwd", wantErr: true},
		{name: "dotdot mid-path", path: "app/../../etc/shadow", wantErr: true},
		{name: "absolute outside jail", path: "/etc/passwd", wantErr: true},
		{name: "backslash traversal", path: `app\..\secret`, wantErr: true},
		{name: "control char", path: "app/file\x00.txt", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateWorkspaceJailPath(tc.path, dataDir)
			if tc.wantErr && err == nil {
				t.Fatalf("expected jail rejection for %q", tc.path)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected rejection for %q: %v", tc.path, err)
			}
		})
	}
}

func TestApprovalStoreLifecycleAndTamperRejection(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 2, 0, 0, 0, time.UTC)
	store := NewApprovalStore(func() time.Time { return now })

	args := map[string]any{
		"action": "set",
		"key":    "DB_PASS",
		"value":  "super-secret-value-12345",
	}
	rec, err := store.CreatePending("core_manage_secret", "demo", "mcp:key:k1", args, []string{"super-secret-value-12345"})
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}
	if !strings.HasPrefix(rec.ID, "apr-") {
		t.Fatalf("expected apr- prefix, got %q", rec.ID)
	}
	if rec.Status != ApprovalStatusPending {
		t.Fatalf("expected pending status, got %q", rec.Status)
	}
	if rawVal, ok := rec.SanitizedArgs["value"].(string); ok && strings.Contains(rawVal, "super-secret-value-12345") {
		t.Fatalf("raw secret leaked in sanitized approval args: %+v", rec.SanitizedArgs)
	}

	// Cannot consume while still pending.
	if err := store.VerifyAndConsume(rec.ID, "core_manage_secret", args); err == nil {
		t.Fatal("expected pending approval not to be consumable")
	}

	// Approve it.
	approved, err := store.Approve(rec.ID, "user:admin")
	if err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	if approved.Status != ApprovalStatusApproved {
		t.Fatalf("expected approved status, got %q", approved.Status)
	}

	// Tampered args with same approval_id MUST fail.
	tampered := map[string]any{
		"action":      "set",
		"key":         "DB_PASS",
		"value":       "different-secret",
		"approval_id": rec.ID,
	}
	if err := store.VerifyAndConsume(rec.ID, "core_manage_secret", tampered); err == nil {
		t.Fatal("expected tampered args to be rejected")
	}

	// Wrong tool name MUST fail.
	if err := store.VerifyAndConsume(rec.ID, "core_manage_projects", args); err == nil {
		t.Fatal("expected wrong tool name to be rejected")
	}

	// Matching args (with approval_id attached) MUST succeed once.
	argsWithID := map[string]any{
		"action":      "set",
		"key":         "DB_PASS",
		"value":       "super-secret-value-12345",
		"approval_id": rec.ID,
	}
	if err := store.VerifyAndConsume(rec.ID, "core_manage_secret", argsWithID); err != nil {
		t.Fatalf("expected matching approval to succeed: %v", err)
	}

	// Replay of consumed approval_id MUST fail.
	if err := store.VerifyAndConsume(rec.ID, "core_manage_secret", argsWithID); err == nil {
		t.Fatal("expected second use of consumed approval_id to fail")
	}

	// Reject flow.
	rec2, err := store.CreatePending("core_manage_projects", "demo", "mcp:key:k1", map[string]any{"action": "create", "name": "x"}, nil)
	if err != nil {
		t.Fatalf("CreatePending 2 failed: %v", err)
	}
	rej, err := store.Reject(rec2.ID, "user:admin")
	if err != nil || rej.Status != ApprovalStatusRejected {
		t.Fatalf("Reject failed: %+v, err=%v", rej, err)
	}
	if _, err := store.Approve(rec2.ID, "user:admin"); err == nil {
		t.Fatal("expected approving already-rejected record to fail")
	}
	if len(store.List("demo")) != 2 {
		t.Fatalf("expected 2 approvals in demo project, got %d", len(store.List("demo")))
	}
}

func TestCheckpointStoreLifecycleAndScrubbing(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 2, 5, 0, 0, time.UTC)
	store := NewCheckpointStore(func() time.Time { return now })

	chk := store.Create(CheckpointInput{
		Tool:      "core_manage_secret",
		ProjectID: "demo",
		Actor:     "user:admin",
		Title:     "Pre-flight secret update",
		Metadata: map[string]any{
			"password": "top-secret-password-999",
			"key":      "API_KEY",
		},
	}, []string{"top-secret-password-999"})

	if !strings.HasPrefix(chk.ID, "chk-") {
		t.Fatalf("expected chk- prefix, got %q", chk.ID)
	}
	if gotPass, _ := chk.Metadata["password"].(string); strings.Contains(gotPass, "top-secret-password-999") {
		t.Fatalf("secret leaked in checkpoint metadata: %+v", chk.Metadata)
	}

	got, ok := store.Get(chk.ID)
	if !ok || got.ID != chk.ID {
		t.Fatalf("Get failed: ok=%v, got=%+v", ok, got)
	}
	if len(store.List("demo")) != 1 || len(store.List("other")) != 0 {
		t.Fatalf("unexpected List counts: demo=%d other=%d", len(store.List("demo")), len(store.List("other")))
	}

	rb, ok := store.MarkRolledBack(chk.ID)
	if !ok || !rb.RolledBack {
		t.Fatalf("MarkRolledBack failed: ok=%v, rb=%+v", ok, rb)
	}
}
