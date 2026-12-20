package panicmod

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// Supported DEFCON levels.
	LevelDEFCON5 = "DEFCON_5"
	LevelDEFCON4 = "DEFCON_4"
	LevelDEFCON3 = "DEFCON_3"
	LevelDEFCON2 = "DEFCON_2"
	LevelDEFCON1 = "DEFCON_1"

	// Recommended declarative firewall profiles aligned with internal/opsguard.
	FirewallProfileWebStandard    = "web_standard"
	FirewallProfileSynapseStealth = "synapse_stealth"

	// Protected break-glass default ports (ADR-002, ADR-018).
	DefaultSSHPort        = 22
	DefaultWireGuardPort  = 51820
	DefaultCoreTunnelPort = 8443

	// MaxPortListEntries bounds candidate_app_ports and extra_shield_ports lists.
	MaxPortListEntries = 512
	maxReasonBytes     = 280

	// Planned domain event topics emitted by Core on validated transitions.
	TopicPanicLevelChanged      = "panic.level.changed"
	TopicPanicLockdownTriggered = "panic.lockdown.triggered"

	// Fixed error_class values returned by POST /v1/evaluate-transition.
	TransitionErrNone                   = ""
	TransitionErrInvalidInput           = "invalid_input"
	TransitionErrAIActorForbidden       = "ai_actor_forbidden"
	TransitionErrTOTPRequired           = "totp_required"
	TransitionErrInvalidCode            = "invalid_code"
	TransitionErrReplayedCode           = "replayed_code"
	TransitionErrProtectedPortViolation = "protected_port_violation"
)

var (
	defcon3InternalPorts = []int{3000, 4050, 4070, 4085, 4090, 5432, 6379, 8080}
	defconStealthPorts   = []int{80, 443, 3000, 4050, 4070, 4085, 4090, 5432, 6379, 8080}
)

// EvaluateTransitionRequest is the JSON body accepted by POST /v1/evaluate-transition.
type EvaluateTransitionRequest struct {
	NodeID            string `json:"node_id,omitempty"`
	CurrentLevel      string `json:"current_level,omitempty"`
	TargetLevel       string `json:"target_level"`
	Reason            string `json:"reason"`
	Actor             string `json:"actor"`
	Source            string `json:"source,omitempty"`
	Now               string `json:"now,omitempty"`
	SecretBase32      string `json:"secret_base32"`
	TOTPCode          string `json:"totp_code"`
	LastAcceptedStep  int64  `json:"last_accepted_step,omitempty"`
	SSHPort           int    `json:"ssh_port,omitempty"`
	WireGuardPort     int    `json:"wireguard_port,omitempty"`
	CoreTunnelPort    int    `json:"core_tunnel_port,omitempty"`
	CandidateAppPorts []int  `json:"candidate_app_ports,omitempty"`
	ExtraShieldPorts  []int  `json:"extra_shield_ports,omitempty"`
}

// EvaluateTransitionResponse returns the validated transition posture without echoing secrets or codes.
type EvaluateTransitionResponse struct {
	OK                         bool     `json:"ok"`
	Allowed                    bool     `json:"allowed"`
	PreviousLevel              string   `json:"previous_level"`
	TargetLevel                string   `json:"target_level"`
	LockdownActive             bool     `json:"lockdown_active"`
	RecommendedFirewallProfile string   `json:"recommended_firewall_profile"`
	PauseNonessentialJobs      bool     `json:"pause_nonessential_jobs"`
	FreezeAIMutations          bool     `json:"freeze_ai_mutations"`
	ShieldPorts                []int    `json:"shield_ports"`
	ProtectedPorts             []int    `json:"protected_ports"`
	LoopbackPreserved          bool     `json:"loopback_preserved"`
	MatchedStep                int64    `json:"matched_step"`
	EvaluatedAt                string   `json:"evaluated_at"`
	EmittedTopics              []string `json:"emitted_topics"`
	ErrorClass                 string   `json:"error_class"`
}

func (e *Engine) handleEvaluateTransition(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, TransitionErrInvalidInput, "method not allowed")
		return
	}
	var req EvaluateTransitionRequest
	if msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, TransitionErrInvalidInput, msg)
		return
	}
	writeJSON(w, http.StatusOK, e.EvaluateTransition(req))
}

// EvaluateTransition validates a DEFCON transition using the current UTC wall clock.
func EvaluateTransition(req EvaluateTransitionRequest) EvaluateTransitionResponse {
	return evaluateTransitionWithClock(req, nil)
}

// EvaluateTransition validates a DEFCON transition using the engine clock.
func (e *Engine) EvaluateTransition(req EvaluateTransitionRequest) EvaluateTransitionResponse {
	return evaluateTransitionWithClock(req, e.clock)
}

func evaluateTransitionWithClock(req EvaluateTransitionRequest, clock func() time.Time) EvaluateTransitionResponse {
	if len(req.Actor) > maxActorBytes || hasControlOrInvalidUTF8(req.Actor) ||
		len(req.Source) > maxSourceBytes || hasControlOrInvalidUTF8(req.Source) ||
		len(req.Reason) > maxReasonBytes || hasControlOrInvalidUTF8(req.Reason) {
		return deniedTransition("", req.TargetLevel, "", nil, TransitionErrInvalidInput)
	}

	nowUTC, err := resolveNowWithClock(req.Now, clock)
	if err != nil || nowUTC.Unix() < TOTPStepSeconds || req.LastAcceptedStep < -1 {
		return deniedTransition("", req.TargetLevel, "", nil, TransitionErrInvalidInput)
	}
	evaluatedAt := nowUTC.UTC().Format(time.RFC3339Nano)

	currentLevel := strings.TrimSpace(req.CurrentLevel)
	if currentLevel == "" {
		currentLevel = LevelDEFCON5
	}
	targetLevel := strings.TrimSpace(req.TargetLevel)

	// R3: reject autonomous AI/MCP actors before checking empty TOTP or secrets.
	if isAIOrMCPActor(req.Actor, req.Source) {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, nil, TransitionErrAIActorForbidden)
	}

	if strings.TrimSpace(req.Actor) == "" || strings.TrimSpace(req.Reason) == "" {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, nil, TransitionErrInvalidInput)
	}
	if req.NodeID != "" && !isValidSlugID(req.NodeID) {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, nil, TransitionErrInvalidInput)
	}
	if !isValidDefconLevel(currentLevel) || !isValidDefconLevel(targetLevel) {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, nil, TransitionErrInvalidInput)
	}

	protectedPorts, protectedSet, ok := resolveProtectedPorts(req.SSHPort, req.WireGuardPort, req.CoreTunnelPort)
	if !ok {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, nil, TransitionErrInvalidInput)
	}
	if !validatePortList(req.CandidateAppPorts) || !validatePortList(req.ExtraShieldPorts) {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, protectedPorts, TransitionErrInvalidInput)
	}

	// Every transition (including release back to DEFCON_5) requires a human TOTP code.
	if strings.TrimSpace(req.TOTPCode) == "" {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, protectedPorts, TransitionErrTOTPRequired)
	}

	totpResp := verifyTOTPWithClock(TOTPVerifyRequest{
		SecretBase32:     req.SecretBase32,
		Code:             req.TOTPCode,
		Now:              nowUTC.Format(time.RFC3339Nano),
		LastAcceptedStep: req.LastAcceptedStep,
		Actor:            req.Actor,
		Source:           req.Source,
	}, clock)
	if !totpResp.Verified {
		return deniedTransition(currentLevel, targetLevel, evaluatedAt, protectedPorts, totpResp.ErrorClass)
	}

	// Explicitly attempting to shield any protected break-glass port fails closed.
	for _, p := range req.ExtraShieldPorts {
		if protectedSet[p] {
			return deniedTransition(currentLevel, targetLevel, evaluatedAt, protectedPorts, TransitionErrProtectedPortViolation)
		}
	}

	lockdown, profile, pauseJobs, freezeAI, shieldPorts, topics := planDefconPosture(
		targetLevel,
		protectedSet,
		req.CandidateAppPorts,
		req.ExtraShieldPorts,
	)

	return EvaluateTransitionResponse{
		OK:                         true,
		Allowed:                    true,
		PreviousLevel:              currentLevel,
		TargetLevel:                targetLevel,
		LockdownActive:             lockdown,
		RecommendedFirewallProfile: profile,
		PauseNonessentialJobs:      pauseJobs,
		FreezeAIMutations:          freezeAI,
		ShieldPorts:                shieldPorts,
		ProtectedPorts:             protectedPorts,
		LoopbackPreserved:          true,
		MatchedStep:                totpResp.MatchedStep,
		EvaluatedAt:                totpResp.CheckedAt,
		EmittedTopics:              topics,
		ErrorClass:                 TransitionErrNone,
	}
}

func planDefconPosture(
	targetLevel string,
	protectedSet map[int]bool,
	candidateAppPorts []int,
	extraShieldPorts []int,
) (bool, string, bool, bool, []int, []string) {
	switch targetLevel {
	case LevelDEFCON5, LevelDEFCON4:
		return false, FirewallProfileWebStandard, false, false, []int{}, []string{TopicPanicLevelChanged}
	case LevelDEFCON3:
		ports := buildShieldPorts(defcon3InternalPorts, candidateAppPorts, extraShieldPorts, protectedSet, true)
		return true, FirewallProfileWebStandard, false, false, ports, []string{TopicPanicLevelChanged, TopicPanicLockdownTriggered}
	case LevelDEFCON2:
		ports := buildShieldPorts(defconStealthPorts, candidateAppPorts, extraShieldPorts, protectedSet, false)
		return true, FirewallProfileSynapseStealth, false, true, ports, []string{TopicPanicLevelChanged, TopicPanicLockdownTriggered}
	default: // LevelDEFCON1
		ports := buildShieldPorts(defconStealthPorts, candidateAppPorts, extraShieldPorts, protectedSet, false)
		return true, FirewallProfileSynapseStealth, true, true, ports, []string{TopicPanicLevelChanged, TopicPanicLockdownTriggered}
	}
}

func buildShieldPorts(
	defaults []int,
	candidateAppPorts []int,
	extraShieldPorts []int,
	protectedSet map[int]bool,
	skipWebPorts bool,
) []int {
	seen := make(map[int]bool, len(defaults)+len(candidateAppPorts)+len(extraShieldPorts))
	for _, p := range defaults {
		if !protectedSet[p] {
			seen[p] = true
		}
	}
	for _, p := range candidateAppPorts {
		if skipWebPorts && (p == 80 || p == 443) {
			continue
		}
		if !protectedSet[p] {
			seen[p] = true
		}
	}
	for _, p := range extraShieldPorts {
		if !protectedSet[p] {
			seen[p] = true
		}
	}
	out := make([]int, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func resolveProtectedPorts(sshPort, wgPort, tunnelPort int) ([]int, map[int]bool, bool) {
	if sshPort < 0 || sshPort > 65535 || wgPort < 0 || wgPort > 65535 || tunnelPort < 0 || tunnelPort > 65535 {
		return nil, nil, false
	}
	if sshPort == 0 {
		sshPort = DefaultSSHPort
	}
	if wgPort == 0 {
		wgPort = DefaultWireGuardPort
	}
	if tunnelPort == 0 {
		tunnelPort = DefaultCoreTunnelPort
	}
	set := map[int]bool{
		sshPort:    true,
		wgPort:     true,
		tunnelPort: true,
	}
	sorted := make([]int, 0, len(set))
	for p := range set {
		sorted = append(sorted, p)
	}
	slices.Sort(sorted)
	return sorted, set, true
}

func validatePortList(ports []int) bool {
	if len(ports) > MaxPortListEntries {
		return false
	}
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return false
		}
	}
	return true
}

func isValidDefconLevel(level string) bool {
	switch level {
	case LevelDEFCON5, LevelDEFCON4, LevelDEFCON3, LevelDEFCON2, LevelDEFCON1:
		return true
	default:
		return false
	}
}

func deniedTransition(prev, target, evaluatedAt string, protected []int, errClass string) EvaluateTransitionResponse {
	if protected == nil {
		protected = []int{}
	}
	return EvaluateTransitionResponse{
		OK:                         true,
		Allowed:                    false,
		PreviousLevel:              prev,
		TargetLevel:                target,
		RecommendedFirewallProfile: FirewallProfileWebStandard,
		ShieldPorts:                []int{},
		ProtectedPorts:             protected,
		LoopbackPreserved:          true,
		EvaluatedAt:                evaluatedAt,
		EmittedTopics:              []string{},
		ErrorClass:                 errClass,
	}
}

func normalizeDefaultPorts(sshPort, wgPort, tunnelPort int) (int, int, int) {
	if sshPort == 0 {
		sshPort = DefaultSSHPort
	}
	if wgPort == 0 {
		wgPort = DefaultWireGuardPort
	}
	if tunnelPort == 0 {
		tunnelPort = DefaultCoreTunnelPort
	}
	return sshPort, wgPort, tunnelPort
}

func stripProtectedPorts(ports []int, protectedSet map[int]bool) []int {
	seen := make(map[int]bool, len(ports))
	for _, p := range ports {
		if !protectedSet[p] {
			seen[p] = true
		}
	}
	out := make([]int, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func portsPreserved(protected, shielded []int, sshPort, wgPort, tunnelPort int) bool {
	s, w, c := normalizeDefaultPorts(sshPort, wgPort, tunnelPort)
	for _, reqPort := range []int{s, w, c} {
		if !slices.Contains(protected, reqPort) || slices.Contains(shielded, reqPort) {
			return false
		}
	}
	return true
}
