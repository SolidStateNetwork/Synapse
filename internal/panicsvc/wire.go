// Package panicsvc owns Core SQLite break-glass panic persistence, Vault-backed
// TOTP seed lifecycle, brute-force rate limiting, optional declarative firewall
// coordination, symlink-jailed offline break-glass bundle storage, and fail-isolated
// orchestration against the stateless module.v1 panic engine (ADR-032).
package panicsvc

import "time"

const (
	// ModuleName is the canonical module.v1 identifier for the panic engine.
	ModuleName = "panic"
	// ScopePanic isolates Vault-encrypted panic TOTP seeds.
	ScopePanic = "panic"
	// PurposePanicTOTP isolates HKDF encryption keys for stored panic TOTP seeds.
	PurposePanicTOTP = "module:panic:totp"
	// PurposeBreakGlassKeyPrefix domain-separates per-node 32-byte break-glass bundle keys.
	PurposeBreakGlassKeyPrefix = "module:panic:breakglass:"

	// DefaultNodeID is used when node_id is omitted or empty.
	DefaultNodeID = "global"
	// DefaultProjectID is used when project_id is omitted or empty.
	DefaultProjectID = "default-project"

	// TOTPSecretBytes is the 160-bit CSPRNG seed size generated for break-glass TOTP.
	TOTPSecretBytes = 20
	// AES256KeyBytes is the required raw key size for break-glass bundle sealing and verification.
	AES256KeyBytes = 32
	// TOTPStepSeconds matches RFC 6238 time-step duration in seconds.
	TOTPStepSeconds int64 = 30

	// MaxFailedTOTPAttempts caps failed human TOTP verifications within TOTPRateLimitWindow.
	MaxFailedTOTPAttempts = 5
	// TOTPRateLimitWindow defines the sliding window for TOTP brute-force rate limiting.
	TOTPRateLimitWindow = 300 * time.Second

	// DefaultBreakGlassTTL is used when ExportBreakGlassBundle receives ttl <= 0.
	DefaultBreakGlassTTL = 7 * 24 * time.Hour
	// MinBreakGlassTTL is the shortest permitted offline break-glass bundle validity.
	MinBreakGlassTTL = 5 * time.Minute
	// MaxBreakGlassTTL is the longest permitted offline break-glass bundle validity.
	MaxBreakGlassTTL = 90 * 24 * time.Hour
	// MaxBreakGlassBundleBytes caps on-disk .breakglass.json size inside the symlink jail.
	MaxBreakGlassBundleBytes = 256 << 10

	// DefaultModuleCallTimeout bounds module.v1 RPC requests to modules/panic.
	DefaultModuleCallTimeout = 10 * time.Second

	// BreakGlassBundleFormat identifies sealed local no-core break-glass bundles.
	BreakGlassBundleFormat = "synapse-panic-breakglass-v1"

	// Supported DEFCON levels.
	LevelDEFCON5 = "DEFCON_5"
	LevelDEFCON4 = "DEFCON_4"
	LevelDEFCON3 = "DEFCON_3"
	LevelDEFCON2 = "DEFCON_2"
	LevelDEFCON1 = "DEFCON_1"

	// Recommended declarative firewall profiles aligned with internal/opsguard.
	FirewallProfileWebStandard    = "web_standard"
	FirewallProfileSynapseStealth = "synapse_stealth"
	FirewallProfileCustom         = "custom"

	// Protected break-glass default ports (ADR-002, ADR-018).
	DefaultSSHPort        = 22
	DefaultWireGuardPort  = 51820
	DefaultCoreTunnelPort = 8443

	// Domain event topics emitted to the Core SQLite outbox.
	TopicPanicLevelChanged      = "panic.level.changed"
	TopicPanicLockdownTriggered = "panic.lockdown.triggered"
	TopicPanicDrillCompleted    = "panic.drill.completed"

	// Verification purposes persisted in panic_totp_verifications.
	PurposeVerifyActivate   = "activate_totp"
	PurposeVerifyTransition = "transition"
	PurposeVerifyRotate     = "rotate_totp"

	// Action names persisted in panic_action_log.
	ActionTOTPActivated      = "totp_activated"
	ActionLevelChanged       = "level_changed"
	ActionLockdownTriggered  = "lockdown_triggered"
	ActionLockdownReleased   = "lockdown_released"
	ActionBundleSealed       = "bundle_sealed"
	ActionDrillCompleted     = "drill_completed"
	ActionTransitionRejected = "transition_rejected"

	// Fixed error_class values matching modules/panic and migration 0012 CHECK constraints.
	ErrClassNone                   = ""
	ErrClassInvalidInput           = "invalid_input"
	ErrClassAIActorForbidden       = "ai_actor_forbidden"
	ErrClassTOTPRequired           = "totp_required"
	ErrClassInvalidCode            = "invalid_code"
	ErrClassReplayedCode           = "replayed_code"
	ErrClassRateLimited            = "rate_limited"
	ErrClassTOTPNotConfigured      = "totp_not_configured"
	ErrClassModuleUnavailable      = "module_unavailable"
	ErrClassSecretsUnavailable     = "secrets_unavailable"
	ErrClassProtectedPortViolation = "protected_port_violation"
	ErrClassChecksumMismatch       = "checksum_mismatch"
	ErrClassDecryptFailed          = "decrypt_failed"
	ErrClassBundleExpired          = "bundle_expired"
	ErrClassTOTPFailure            = "totp_failed"
	ErrClassReplayNotBlocked       = "replay_not_blocked"
	ErrClassChainInvalid           = "chain_invalid"
)

// TOTPVerifyRequest mirrors modules/panic TOTPVerifyRequest wire JSON 1:1.
type TOTPVerifyRequest struct {
	SecretBase32     string `json:"secret_base32"`
	Code             string `json:"code"`
	Now              string `json:"now,omitempty"`
	LastAcceptedStep int64  `json:"last_accepted_step,omitempty"`
	Actor            string `json:"actor,omitempty"`
	Source           string `json:"source,omitempty"`
}

// TOTPVerifyResponse mirrors modules/panic TOTPVerifyResponse wire JSON 1:1.
type TOTPVerifyResponse struct {
	OK          bool   `json:"ok"`
	Verified    bool   `json:"verified"`
	MatchedStep int64  `json:"matched_step"`
	CheckedAt   string `json:"checked_at"`
	ErrorClass  string `json:"error_class"`
}

// EvaluateTransitionRequest mirrors modules/panic EvaluateTransitionRequest wire JSON 1:1.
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

// EvaluateTransitionResponse mirrors modules/panic EvaluateTransitionResponse wire JSON 1:1.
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

// SealBreakGlassBundleRequest mirrors modules/panic SealBreakGlassBundleRequest wire JSON 1:1.
type SealBreakGlassBundleRequest struct {
	NodeID            string `json:"node_id"`
	KeyID             string `json:"key_id"`
	IssuedAt          string `json:"issued_at"`
	ExpiresAt         string `json:"expires_at"`
	KeyBase64         string `json:"key_base64"`
	TOTPSecretBase32  string `json:"totp_secret_base32"`
	SSHPort           int    `json:"ssh_port,omitempty"`
	WireGuardPort     int    `json:"wireguard_port,omitempty"`
	CoreTunnelPort    int    `json:"core_tunnel_port,omitempty"`
	CandidateAppPorts []int  `json:"candidate_app_ports,omitempty"`
	LastAcceptedStep  int64  `json:"last_accepted_step,omitempty"`
}

// SealedBreakGlassBundle mirrors modules/panic SealedBreakGlassBundle wire JSON 1:1.
type SealedBreakGlassBundle struct {
	Format           string `json:"format"`
	NodeID           string `json:"node_id"`
	KeyID            string `json:"key_id"`
	IssuedAt         string `json:"issued_at"`
	ExpiresAt        string `json:"expires_at"`
	NonceBase64      string `json:"nonce_base64"`
	CiphertextBase64 string `json:"ciphertext_base64"`
	CiphertextSHA256 string `json:"ciphertext_sha256"`
}

// SealBreakGlassBundleResponse mirrors modules/panic SealBreakGlassBundleResponse wire JSON 1:1.
type SealBreakGlassBundleResponse struct {
	OK bool `json:"ok"`
	SealedBreakGlassBundle
}

// VerifyBreakGlassDrillRequest mirrors modules/panic VerifyBreakGlassDrillRequest wire JSON 1:1.
type VerifyBreakGlassDrillRequest struct {
	Bundle                   SealedBreakGlassBundle `json:"bundle"`
	KeyBase64                string                 `json:"key_base64"`
	ExpectedCiphertextSHA256 string                 `json:"expected_ciphertext_sha256"`
	DrillNow                 string                 `json:"drill_now,omitempty"`
	Actor                    string                 `json:"actor,omitempty"`
	ExtraShieldPorts         []int                  `json:"extra_shield_ports,omitempty"`
}

// VerifyBreakGlassDrillResponse mirrors modules/panic VerifyBreakGlassDrillResponse wire JSON 1:1.
type VerifyBreakGlassDrillResponse struct {
	OK                      bool   `json:"ok"`
	Verified                bool   `json:"verified"`
	NodeID                  string `json:"node_id"`
	EvaluatedAt             string `json:"evaluated_at"`
	DecryptOK               bool   `json:"decrypt_ok"`
	AIBlocked               bool   `json:"ai_blocked"`
	LockdownVerified        bool   `json:"lockdown_verified"`
	ProtectedPortsPreserved bool   `json:"protected_ports_preserved"`
	ReplayBlocked           bool   `json:"replay_blocked"`
	ReleaseVerified         bool   `json:"release_verified"`
	ActionChainValid        bool   `json:"action_chain_valid"`
	ProtectedPorts          []int  `json:"protected_ports"`
	ActionCount             int    `json:"action_count"`
	FinalChainHash          string `json:"final_chain_hash"`
	ErrorClass              string `json:"error_class"`
}

// TOTPEnrollment returns the newly staged Base32 TOTP seed exactly once during enrollment.
type TOTPEnrollment struct {
	NodeID       string `json:"node_id"`
	SecretBase32 string `json:"secret_base32"`
	OTPAuthURI   string `json:"otpauth_uri"`
}

// TransitionInput defines caller parameters for a human-verified DEFCON level transition.
type TransitionInput struct {
	ProjectID         string `json:"project_id,omitempty"`
	NodeID            string `json:"node_id,omitempty"`
	TargetLevel       string `json:"target_level"`
	Reason            string `json:"reason"`
	Actor             string `json:"actor"`
	Source            string `json:"source,omitempty"`
	TOTPCode          string `json:"totp_code"`
	SSHPort           int    `json:"ssh_port,omitempty"`
	WireGuardPort     int    `json:"wireguard_port,omitempty"`
	CoreTunnelPort    int    `json:"core_tunnel_port,omitempty"`
	CandidateAppPorts []int  `json:"candidate_app_ports,omitempty"`
	ExtraShieldPorts  []int  `json:"extra_shield_ports,omitempty"`
}
