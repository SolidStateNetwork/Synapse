package stacks

import (
	"strings"
	"testing"
)

func TestEvaluateStatus_DockerDisabled(t *testing.T) {
	t.Parallel()

	res := EvaluateStatus(EvaluateStatusRequest{
		StackID:         "demo-app",
		DockerAvailable: false,
		ExpectedServices: []ExpectedServiceStatus{
			{Name: "web", Image: "nginx:1.27.3"},
		},
	})
	if !res.OK || res.Status != "disabled" || res.Reason != "docker_engine_unavailable" || res.Degraded {
		t.Fatalf("unexpected disabled response: %+v", res)
	}
	if res.Services == nil || len(res.Services) != 0 || res.DegradedReasons == nil || len(res.DegradedReasons) != 0 {
		t.Fatalf("expected empty non-nil slices when disabled: %+v", res)
	}
}

func TestEvaluateStatus_HealthMatrix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		req          EvaluateStatusRequest
		wantStatus   string
		wantDegraded bool
		wantEvent    string
		wantReason   string
	}{
		{
			name: "all services deployed and healthy",
			req: EvaluateStatusRequest{
				StackID:         "app",
				DockerAvailable: true,
				ExpectedServices: []ExpectedServiceStatus{
					{Name: "web", Image: "nginx:1.27.3", Digest: "sha256:aaa"},
					{Name: "db", Image: "postgres:16.6-alpine"},
				},
				Containers: []ContainerStatus{
					{Service: "web", Image: "nginx:1.27.3", Digest: "sha256:aaa", State: "running", Health: "healthy"},
					{Service: "db", Image: "postgres:16.6-alpine", State: "running", Health: "none"},
				},
			},
			wantStatus: "deployed",
		},
		{
			name: "starting when container health is starting",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "running", Health: "starting"}},
			},
			wantStatus: "starting",
		},
		{
			name: "stopped when container exited cleanly with 0",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "exited", ExitCode: 0}},
			},
			wantStatus: "stopped",
		},
		{
			name: "degraded on missing container",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       nil,
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "missing_container",
		},
		{
			name: "degraded on unhealthy container",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "running", Health: "unhealthy"}},
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "unhealthy",
		},
		{
			name: "degraded on restarting state",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "restarting"}},
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "state_restarting",
		},
		{
			name: "degraded on non-zero exit code",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "exited", ExitCode: 137}},
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "exited_nonzero",
		},
		{
			name: "degraded on image drift",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.2", State: "running", Health: "healthy"}},
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "image_drift",
		},
		{
			name: "degraded on digest drift",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3", Digest: "sha256:aaa"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", Digest: "sha256:bbb", State: "running", Health: "healthy"}},
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "digest_drift",
		},
		{
			name: "compose-derived expected services work",
			req: EvaluateStatusRequest{
				StackID:         "app",
				DockerAvailable: true,
				Compose:         "services:\n  api:\n    image: nginx:1.27.3\n",
				Containers:      []ContainerStatus{{Service: "api", Image: "nginx:1.27.3", State: "running"}},
			},
			wantStatus: "deployed",
		},
		{
			name: "no expected services falls back to stopped",
			req: EvaluateStatusRequest{
				StackID:         "app",
				DockerAvailable: true,
			},
			wantStatus: "stopped",
		},
		{
			name: "starting when container state is created",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "created"}},
			},
			wantStatus: "starting",
		},
		{
			name: "degraded on paused state",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "paused"}},
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "state_paused",
		},
		{
			name: "degraded on unexpected state",
			req: EvaluateStatusRequest{
				StackID:          "app",
				DockerAvailable:  true,
				ExpectedServices: []ExpectedServiceStatus{{Name: "web", Image: "nginx:1.27.3"}},
				Containers:       []ContainerStatus{{Service: "web", Image: "nginx:1.27.3", State: "unknown_xyz"}},
			},
			wantStatus:   "degraded",
			wantDegraded: true,
			wantEvent:    "stacks.degraded",
			wantReason:   "unexpected_state",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := EvaluateStatus(tc.req)
			if !res.OK {
				t.Fatalf("expected OK=true, got %+v", res)
			}
			if res.Status != tc.wantStatus || res.Degraded != tc.wantDegraded || res.EmitEvent != tc.wantEvent {
				t.Fatalf("EvaluateStatus() = %+v, want status=%q degraded=%v event=%q", res, tc.wantStatus, tc.wantDegraded, tc.wantEvent)
			}
			if tc.wantReason != "" {
				joined := strings.Join(res.DegradedReasons, ",")
				if !strings.Contains(joined, tc.wantReason) {
					t.Fatalf("expected reason containing %q in %v", tc.wantReason, res.DegradedReasons)
				}
			}
		})
	}
}
