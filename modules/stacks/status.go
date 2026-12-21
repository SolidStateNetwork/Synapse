package stacks

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// ExpectedServiceStatus describes the desired state of a single service.
type ExpectedServiceStatus struct {
	Name   string `json:"name"`
	Image  string `json:"image,omitempty"`
	Digest string `json:"digest,omitempty"`
}

// ContainerStatus describes observed runtime state for a single container.
type ContainerStatus struct {
	Service      string `json:"service"`
	ContainerID  string `json:"container_id,omitempty"`
	Image        string `json:"image,omitempty"`
	Digest       string `json:"digest,omitempty"`
	State        string `json:"state"`
	Health       string `json:"health,omitempty"`
	ExitCode     int    `json:"exit_code,omitempty"`
	RestartCount int    `json:"restart_count,omitempty"`
}

// EvaluateStatusRequest is the payload for POST /v1/evaluate-status.
type EvaluateStatusRequest struct {
	StackID          string                  `json:"stack_id,omitempty"`
	DockerAvailable  bool                    `json:"docker_available"`
	Compose          string                  `json:"compose,omitempty"`
	ExpectedServices []ExpectedServiceStatus `json:"expected_services,omitempty"`
	Containers       []ContainerStatus       `json:"containers,omitempty"`
}

// ServiceStatusEvaluation captures the computed health state of a single service.
type ServiceStatusEvaluation struct {
	Service string   `json:"service"`
	Status  string   `json:"status"`
	State   string   `json:"state,omitempty"`
	Health  string   `json:"health,omitempty"`
	Reasons []string `json:"reasons"`
}

// EvaluateStatusResponse is returned by POST /v1/evaluate-status.
type EvaluateStatusResponse struct {
	OK              bool                      `json:"ok"`
	StackID         string                    `json:"stack_id,omitempty"`
	Status          string                    `json:"status"`
	Reason          string                    `json:"reason,omitempty"`
	Degraded        bool                      `json:"degraded"`
	EmitEvent       string                    `json:"emit_event,omitempty"`
	DegradedReasons []string                  `json:"degraded_reasons"`
	Services        []ServiceStatusEvaluation `json:"services"`
}

func (e *Engine) handleEvaluateStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req EvaluateStatusRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, EvaluateStatus(req))
}

// EvaluateStatus classifies overall stack and per-service container health.
func EvaluateStatus(req EvaluateStatusRequest) EvaluateStatusResponse {
	resp := EvaluateStatusResponse{
		OK:              true,
		StackID:         strings.TrimSpace(req.StackID),
		DegradedReasons: []string{},
		Services:        []ServiceStatusEvaluation{},
	}
	if !req.DockerAvailable {
		resp.Status = "disabled"
		resp.Reason = "docker_engine_unavailable"
		return resp
	}

	expected := collectExpectedServices(req)
	if len(expected) == 0 {
		resp.Status = "stopped"
		return resp
	}

	observed := make(map[string]ContainerStatus, len(req.Containers))
	for _, c := range req.Containers {
		observed[strings.TrimSpace(c.Service)] = c
	}

	names := make([]string, 0, len(expected))
	for k := range expected {
		names = append(names, k)
	}
	sort.Strings(names)

	anyDegraded := false
	anyStarting := false
	anyStopped := false
	for _, name := range names {
		eval := evaluateSingleService(expected[name], observed)
		resp.Services = append(resp.Services, eval)
		switch eval.Status {
		case "degraded":
			anyDegraded = true
			for _, reason := range eval.Reasons {
				resp.DegradedReasons = append(resp.DegradedReasons, fmt.Sprintf("%s:%s", name, reason))
			}
		case "starting":
			anyStarting = true
		case "stopped":
			anyStopped = true
		}
	}

	switch {
	case anyDegraded:
		resp.Status = "degraded"
		resp.Degraded = true
		resp.EmitEvent = "stacks.degraded"
	case anyStarting:
		resp.Status = "starting"
	case anyStopped:
		resp.Status = "stopped"
	default:
		resp.Status = "deployed"
	}
	return resp
}

func collectExpectedServices(req EvaluateStatusRequest) map[string]ExpectedServiceStatus {
	out := make(map[string]ExpectedServiceStatus, len(req.ExpectedServices))
	for _, svc := range req.ExpectedServices {
		name := strings.TrimSpace(svc.Name)
		if name != "" {
			out[name] = ExpectedServiceStatus{
				Name:   name,
				Image:  strings.TrimSpace(svc.Image),
				Digest: strings.TrimSpace(svc.Digest),
			}
		}
	}
	if len(out) == 0 && strings.TrimSpace(req.Compose) != "" {
		if spec, _, err := ParseComposeSpec(req.Compose); err == nil && spec != nil {
			for name, svc := range spec.Services {
				out[name] = ExpectedServiceStatus{Name: name, Image: strings.TrimSpace(svc.Image)}
			}
		}
	}
	return out
}

func evaluateSingleService(exp ExpectedServiceStatus, observed map[string]ContainerStatus) ServiceStatusEvaluation {
	eval := ServiceStatusEvaluation{
		Service: exp.Name,
		Status:  "deployed",
		Reasons: []string{},
	}
	cont, exists := observed[exp.Name]
	if !exists {
		eval.Status = "degraded"
		eval.Reasons = append(eval.Reasons, "missing_container")
		return eval
	}
	state := strings.ToLower(strings.TrimSpace(cont.State))
	health := strings.ToLower(strings.TrimSpace(cont.Health))
	eval.State = state
	eval.Health = health

	if exp.Image != "" && cont.Image != "" && strings.TrimSpace(cont.Image) != exp.Image {
		eval.Reasons = append(eval.Reasons, "image_drift")
	}
	if exp.Digest != "" && cont.Digest != "" && strings.TrimSpace(cont.Digest) != exp.Digest {
		eval.Reasons = append(eval.Reasons, "digest_drift")
	}

	switch state {
	case "running":
		switch health {
		case "unhealthy":
			eval.Reasons = append(eval.Reasons, "unhealthy")
		case "starting":
			if len(eval.Reasons) == 0 {
				eval.Status = "starting"
			}
		}
	case "created", "starting":
		if len(eval.Reasons) == 0 {
			eval.Status = "starting"
		}
	case "exited":
		if cont.ExitCode != 0 {
			eval.Reasons = append(eval.Reasons, "exited_nonzero")
		} else if len(eval.Reasons) == 0 {
			eval.Status = "stopped"
		}
	case "restarting", "dead", "paused":
		eval.Reasons = append(eval.Reasons, "state_"+state)
	default:
		eval.Reasons = append(eval.Reasons, "unexpected_state")
	}

	if len(eval.Reasons) > 0 {
		eval.Status = "degraded"
	}
	return eval
}
