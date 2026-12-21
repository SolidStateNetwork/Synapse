package stacks

import (
	"strings"
	"testing"
)

func TestRenderEnv_EscapingAndScrubbing(t *testing.T) {
	t.Parallel()

	skVal := "sk-" + strings.Repeat("z", 32)
	res, err := RenderEnv(RenderEnvRequest{
		StackID: "billing-api",
		Env: map[string]string{
			"Z_PLAIN":  `hello "world" $HOME \slash`,
			"API_KEY":  "my-super-key",
			"A_CUSTOM": skVal,
			"B_FLAG":   "explicit-secret",
		},
		SecretKeys: []string{"B_FLAG"},
	})
	if err != nil {
		t.Fatalf("RenderEnv error: %v", err)
	}
	if !res.OK || len(res.EnvSHA256) != 64 {
		t.Fatalf("unexpected RenderEnv response: %+v", res)
	}
	wantLine := `Z_PLAIN="hello \"world\" \$HOME \\slash"`
	if !strings.Contains(res.RenderedEnv, "SYNAPSE_STACK_ID=\"billing-api\"\n") || !strings.Contains(res.RenderedEnv, wantLine) {
		t.Fatalf("unexpected RenderedEnv:\n%s", res.RenderedEnv)
	}
	if strings.Contains(res.ScrubbedPreview, "my-super-key") || strings.Contains(res.ScrubbedPreview, skVal) || strings.Contains(res.ScrubbedPreview, "explicit-secret") {
		t.Fatalf("scrubbed_preview leaked secret:\n%s", res.ScrubbedPreview)
	}
	if !strings.Contains(res.ScrubbedPreview, `API_KEY="[REDACTED_SECRET]"`) || !strings.Contains(res.ScrubbedPreview, `B_FLAG="[REDACTED_SECRET]"`) || !strings.Contains(res.ScrubbedPreview, `A_CUSTOM="[REDACTED_SECRET]"`) {
		t.Fatalf("expected redactions in scrubbed_preview:\n%s", res.ScrubbedPreview)
	}
	wantKeys := "API_KEY,A_CUSTOM,B_FLAG"
	if strings.Join(res.InjectedSecretKeys, ",") != wantKeys {
		t.Fatalf("injected_secret_keys = %v, want %s", res.InjectedSecretKeys, wantKeys)
	}
}

func TestRenderEnv_RejectsUnsafeInputs(t *testing.T) {
	t.Parallel()

	tooMany := make(map[string]string, MaxEnvVars+1)
	for i := 0; i <= MaxEnvVars; i++ {
		tooMany[string(rune('A'+(i%26)))+string(rune('A'+(i/26)))+"_V"] = "1"
	}

	cases := []struct {
		name string
		req  RenderEnvRequest
	}{
		{name: "invalid stack_id", req: RenderEnvRequest{StackID: "../bad", Env: map[string]string{"A": "1"}}},
		{name: "lowercase key", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"bad": "1"}}},
		{name: "reserved SYNAPSE_STACK_ID", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"SYNAPSE_STACK_ID": "x"}}},
		{name: "loader LD_PRELOAD", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"LD_PRELOAD": "/tmp/x.so"}}},
		{name: "loader LD_LIBRARY_PATH", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"LD_LIBRARY_PATH": "/tmp"}}},
		{name: "shell PATH", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"PATH": "/tmp"}}},
		{name: "shell IFS", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"IFS": "x"}}},
		{name: "shell BASH_ENV", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"BASH_ENV": "/tmp/x"}}},
		{name: "shell ENV", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"ENV": "/tmp/x"}}},
		{name: "shell PROMPT_COMMAND", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"PROMPT_COMMAND": "id"}}},
		{name: "newline injection LF", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"FOO": "bar\nLD_PRELOAD=/evil"}}},
		{name: "newline injection CR", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"FOO": "bar\rbaz"}}},
		{name: "nul injection", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"FOO": "bar\x00baz"}}},
		{name: "invalid utf8", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"FOO": "bar\xff"}}},
		{name: "too many env vars", req: RenderEnvRequest{StackID: "ok", Env: tooMany}},
		{name: "invalid secret key name", req: RenderEnvRequest{StackID: "ok", Env: map[string]string{"A": "1"}, SecretKeys: []string{"bad-key"}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := RenderEnv(tc.req); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestPlanRevision_DiffAndAutonomyTiers(t *testing.T) {
	t.Parallel()

	base := "services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n"
	withPort := "services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n    ports:\n      - \"127.0.0.1:8080:80\"\n"
	withWorker := base + "  worker:\n    image: alpine:3.21\n    restart: unless-stopped\n"
	updated := "services:\n  web:\n    image: nginx:1.27.4\n    restart: unless-stopped\n"
	withBind := "services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n    volumes:\n      - /srv/apps/web:/data\n"
	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)

	cases := []struct {
		name           string
		req            PlanRevisionRequest
		wantValid      bool
		wantAction     string
		wantCheckpoint bool
		wantTier       string
		wantEnvChanged bool
		wantAdded      string
		wantUpdated    string
		wantRemoved    string
	}{
		{
			name:           "create low-risk uses TIER_2",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: base},
			wantValid:      true,
			wantAction:     "create",
			wantCheckpoint: true,
			wantTier:       AutonomyTier2WorkspaceJail,
			wantAdded:      "web",
		},
		{
			name:           "create with host port escalates to TIER_3",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: withPort},
			wantValid:      true,
			wantAction:     "create",
			wantCheckpoint: true,
			wantTier:       AutonomyTier3Supervised,
			wantAdded:      "web",
		},
		{
			name:           "create with allowed bind mount escalates to TIER_3",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: withBind, Policy: ValidationPolicy{AllowBindMounts: true, AllowedBindPrefixes: []string{"/srv/apps"}}},
			wantValid:      true,
			wantAction:     "create",
			wantCheckpoint: true,
			wantTier:       AutonomyTier3Supervised,
			wantAdded:      "web",
		},
		{
			name:           "noop when identical",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: base, CurrentCompose: base, DesiredEnvSHA256: shaA, CurrentEnvSHA256: shaA},
			wantValid:      true,
			wantAction:     "noop",
			wantCheckpoint: false,
		},
		{
			name:           "update on image bump",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: updated, CurrentCompose: base},
			wantValid:      true,
			wantAction:     "update",
			wantCheckpoint: true,
			wantTier:       AutonomyTier2WorkspaceJail,
			wantUpdated:    "web",
		},
		{
			name:           "update on env hash change only",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: base, CurrentCompose: base, DesiredEnvSHA256: shaB, CurrentEnvSHA256: shaA},
			wantValid:      true,
			wantAction:     "update",
			wantCheckpoint: true,
			wantTier:       AutonomyTier2WorkspaceJail,
			wantEnvChanged: true,
		},
		{
			name:           "update removing service escalates to TIER_3",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: base, CurrentCompose: withWorker},
			wantValid:      true,
			wantAction:     "update",
			wantCheckpoint: true,
			wantTier:       AutonomyTier3Supervised,
			wantRemoved:    "worker",
		},
		{
			name:           "remove action requires checkpoint and TIER_3",
			req:            PlanRevisionRequest{StackID: "demo", Action: "remove", CurrentCompose: base},
			wantValid:      true,
			wantAction:     "remove",
			wantCheckpoint: true,
			wantTier:       AutonomyTier3Supervised,
			wantRemoved:    "web",
		},
		{
			name:           "invalid compose returns invalid without checkpoint",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: "services:\n  web:\n    image: nginx:1.27.3\n    privileged: true\n"},
			wantValid:      false,
			wantAction:     "invalid",
			wantCheckpoint: false,
		},
		{
			name:           "invalid stack_id returns invalid",
			req:            PlanRevisionRequest{StackID: "bad/id", DesiredCompose: base},
			wantValid:      false,
			wantAction:     "invalid",
			wantCheckpoint: false,
		},
		{
			name:           "invalid action returns invalid",
			req:            PlanRevisionRequest{StackID: "demo", Action: "destroy", DesiredCompose: base},
			wantValid:      false,
			wantAction:     "invalid",
			wantCheckpoint: false,
		},
		{
			name:           "invalid desired_env_sha256 returns invalid",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: base, DesiredEnvSHA256: "not-hex"},
			wantValid:      false,
			wantAction:     "invalid",
			wantCheckpoint: false,
		},
		{
			name:           "invalid current_env_sha256 returns invalid",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: base, CurrentEnvSHA256: "BADHEX"},
			wantValid:      false,
			wantAction:     "invalid",
			wantCheckpoint: false,
		},
		{
			name:           "update adding service keeps unchanged service",
			req:            PlanRevisionRequest{StackID: "demo", DesiredCompose: withWorker, CurrentCompose: base},
			wantValid:      true,
			wantAction:     "update",
			wantCheckpoint: true,
			wantTier:       AutonomyTier2WorkspaceJail,
			wantAdded:      "worker",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := PlanRevision(tc.req)
			if res.Valid != tc.wantValid || res.Action != tc.wantAction || res.RequiresCheckpoint != tc.wantCheckpoint {
				t.Fatalf("PlanRevision() = %+v, want valid=%v action=%q checkpoint=%v", res, tc.wantValid, tc.wantAction, tc.wantCheckpoint)
			}
			if tc.wantTier != "" && res.RequiredAutonomyTier != tc.wantTier {
				t.Fatalf("RequiredAutonomyTier = %q, want %q", res.RequiredAutonomyTier, tc.wantTier)
			}
			if res.EnvChanged != tc.wantEnvChanged {
				t.Fatalf("EnvChanged = %v, want %v", res.EnvChanged, tc.wantEnvChanged)
			}
			if tc.wantAdded != "" && strings.Join(res.AddedServices, ",") != tc.wantAdded {
				t.Fatalf("AddedServices = %v, want %s", res.AddedServices, tc.wantAdded)
			}
			if tc.wantUpdated != "" && strings.Join(res.UpdatedServices, ",") != tc.wantUpdated {
				t.Fatalf("UpdatedServices = %v, want %s", res.UpdatedServices, tc.wantUpdated)
			}
			if tc.wantRemoved != "" && strings.Join(res.RemovedServices, ",") != tc.wantRemoved {
				t.Fatalf("RemovedServices = %v, want %s", res.RemovedServices, tc.wantRemoved)
			}
		})
	}
}
