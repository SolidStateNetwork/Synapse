package panicmod

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// BreakGlassBundleFormat identifies sealed local no-core break-glass bundles.
	BreakGlassBundleFormat = "synapse-panic-breakglass-v1"
	// AES256KeyBytes is the required raw AES-256 key size in bytes.
	AES256KeyBytes = 32
	// GCMNonceBytes is the standard 96-bit AES-GCM nonce size.
	GCMNonceBytes = 12
	// OfflineChainGenesis is the initial prev_hash for SHA-256 offline action chains.
	OfflineChainGenesis = "GENESIS"

	minGCMTagBytes    = 16
	defaultDrillActor = "breakglass-operator"
	drillActionSource = "breakglass_drill"
	drillAISource     = "ai_orchestrator"
	drillAIActor      = "ai:autonomous-drill"
	drillEvalAction   = "evaluate_transition"

	// Fixed error_class values returned by POST /v1/verify-breakglass-drill.
	DrillErrNone                   = ""
	DrillErrInvalidInput           = "invalid_input"
	DrillErrChecksumMismatch       = "checksum_mismatch"
	DrillErrDecryptFailed          = "decrypt_failed"
	DrillErrBundleExpired          = "bundle_expired"
	DrillErrTOTPFailed             = "totp_failed"
	DrillErrReplayNotBlocked       = "replay_not_blocked"
	DrillErrProtectedPortViolation = "protected_port_violation"
	DrillErrChainInvalid           = "chain_invalid"
)

// BreakGlassPayload is the encrypted plaintext inside a sealed break-glass bundle.
type BreakGlassPayload struct {
	NodeID            string `json:"node_id"`
	TOTPSecretBase32  string `json:"totp_secret_base32"`
	SSHPort           int    `json:"ssh_port"`
	WireGuardPort     int    `json:"wireguard_port"`
	CoreTunnelPort    int    `json:"core_tunnel_port"`
	CandidateAppPorts []int  `json:"candidate_app_ports"`
	LastAcceptedStep  int64  `json:"last_accepted_step"`
}

// SealBreakGlassBundleRequest is the JSON body for POST /v1/seal-breakglass-bundle.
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

// SealedBreakGlassBundle holds an AES-256-GCM encrypted bundle without raw keys or seeds.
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

// SealBreakGlassBundleResponse is returned by POST /v1/seal-breakglass-bundle.
type SealBreakGlassBundleResponse struct {
	OK bool `json:"ok"`
	SealedBreakGlassBundle
}

// VerifyBreakGlassDrillRequest is the JSON body for POST /v1/verify-breakglass-drill.
type VerifyBreakGlassDrillRequest struct {
	Bundle                   SealedBreakGlassBundle `json:"bundle"`
	KeyBase64                string                 `json:"key_base64"`
	ExpectedCiphertextSHA256 string                 `json:"expected_ciphertext_sha256"`
	DrillNow                 string                 `json:"drill_now,omitempty"`
	Actor                    string                 `json:"actor,omitempty"`
	ExtraShieldPorts         []int                  `json:"extra_shield_ports,omitempty"`
}

// VerifyBreakGlassDrillResponse reports sanitized offline drill results without secrets.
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

// OfflineActionEntry records one secret-free action in the SHA-256 offline action log.
type OfflineActionEntry struct {
	Seq         int    `json:"seq"`
	Timestamp   string `json:"timestamp"`
	NodeID      string `json:"node_id"`
	Actor       string `json:"actor"`
	Source      string `json:"source"`
	Action      string `json:"action"`
	TargetLevel string `json:"target_level"`
	Allowed     bool   `json:"allowed"`
	ErrorClass  string `json:"error_class"`
	PrevHash    string `json:"prev_hash"`
	EntryHash   string `json:"entry_hash"`
}

func (e *Engine) handleSealBreakGlassBundle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, DrillErrInvalidInput, "method not allowed")
		return
	}
	var req SealBreakGlassBundleRequest
	if msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, msg)
		return
	}
	bundle, err := e.SealBreakGlassBundle(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, SealBreakGlassBundleResponse{OK: true, SealedBreakGlassBundle: bundle})
}

func (e *Engine) handleVerifyBreakGlassDrill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, DrillErrInvalidInput, "method not allowed")
		return
	}
	var req VerifyBreakGlassDrillRequest
	if msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, msg)
		return
	}
	writeJSON(w, http.StatusOK, e.VerifyBreakGlassDrill(req))
}

// SealBreakGlassBundle encrypts a local break-glass payload with AES-256-GCM and bound metadata AAD.
func (e *Engine) SealBreakGlassBundle(req SealBreakGlassBundleRequest) (SealedBreakGlassBundle, error) {
	return SealBreakGlassBundle(req)
}

// SealBreakGlassBundle encrypts a local break-glass payload with AES-256-GCM and bound metadata AAD.
func SealBreakGlassBundle(req SealBreakGlassBundleRequest) (SealedBreakGlassBundle, error) {
	expiresAt, err := validateBundleWindow(req.NodeID, req.KeyID, req.IssuedAt, req.ExpiresAt)
	if err != nil || expiresAt.IsZero() {
		return SealedBreakGlassBundle{}, errors.New("invalid bundle metadata")
	}
	rawKey, err := decodeStrictBase64Exact(req.KeyBase64, AES256KeyBytes)
	if err != nil {
		return SealedBreakGlassBundle{}, errors.New("invalid bundle encryption key")
	}
	defer clear(rawKey)

	secretBytes, err := decodeTOTPSecret(req.TOTPSecretBase32)
	if err != nil {
		return SealedBreakGlassBundle{}, errors.New("invalid totp secret")
	}
	defer clear(secretBytes)

	_, protectedSet, ok := resolveProtectedPorts(req.SSHPort, req.WireGuardPort, req.CoreTunnelPort)
	if req.LastAcceptedStep < 0 || !ok || !validatePortList(req.CandidateAppPorts) {
		return SealedBreakGlassBundle{}, errors.New("invalid port or step configuration")
	}
	sshPort, wgPort, tunnelPort := normalizeDefaultPorts(req.SSHPort, req.WireGuardPort, req.CoreTunnelPort)

	plaintext, err := json.Marshal(BreakGlassPayload{
		NodeID:            req.NodeID,
		TOTPSecretBase32:  req.TOTPSecretBase32,
		SSHPort:           sshPort,
		WireGuardPort:     wgPort,
		CoreTunnelPort:    tunnelPort,
		CandidateAppPorts: stripProtectedPorts(req.CandidateAppPorts, protectedSet),
		LastAcceptedStep:  req.LastAcceptedStep,
	})
	if err != nil {
		return SealedBreakGlassBundle{}, errors.New("failed to encode break-glass payload")
	}
	defer clear(plaintext)

	gcm, err := newAESGCM(rawKey)
	if err != nil {
		return SealedBreakGlassBundle{}, errors.New("failed to initialize AEAD")
	}
	nonce := make([]byte, GCMNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return SealedBreakGlassBundle{}, errors.New("failed to generate nonce")
	}
	aad := formatBreakGlassAAD(req.NodeID, req.KeyID, req.IssuedAt, req.ExpiresAt)
	ciphertext := gcm.Seal(nil, nonce, plaintext, aad)
	digest := sha256.Sum256(ciphertext)

	return SealedBreakGlassBundle{
		Format:           BreakGlassBundleFormat,
		NodeID:           req.NodeID,
		KeyID:            req.KeyID,
		IssuedAt:         req.IssuedAt,
		ExpiresAt:        req.ExpiresAt,
		NonceBase64:      base64.StdEncoding.EncodeToString(nonce),
		CiphertextBase64: base64.StdEncoding.EncodeToString(ciphertext),
		CiphertextSHA256: hex.EncodeToString(digest[:]),
	}, nil
}

// OpenBreakGlassBundle checks the digest in constant time before decrypting and validating payload fields.
func OpenBreakGlassBundle(bundle SealedBreakGlassBundle, keyBase64, expectedCiphertextSHA256 string, now time.Time) (BreakGlassPayload, error) {
	payload, errClass := openBreakGlassBundleClassified(bundle, keyBase64, expectedCiphertextSHA256, now)
	if errClass != DrillErrNone {
		return BreakGlassPayload{}, errors.New(errClass)
	}
	return payload, nil
}

func openBreakGlassBundleClassified(bundle SealedBreakGlassBundle, keyBase64, expectedCiphertextSHA256 string, now time.Time) (BreakGlassPayload, string) {
	if bundle.Format != BreakGlassBundleFormat {
		return BreakGlassPayload{}, DrillErrInvalidInput
	}
	expiresAt, err := validateBundleWindow(bundle.NodeID, bundle.KeyID, bundle.IssuedAt, bundle.ExpiresAt)
	if err != nil {
		return BreakGlassPayload{}, DrillErrInvalidInput
	}
	rawKey, err := decodeStrictBase64Exact(keyBase64, AES256KeyBytes)
	if err != nil {
		return BreakGlassPayload{}, DrillErrInvalidInput
	}
	defer clear(rawKey)

	nonce, err := decodeStrictBase64Exact(bundle.NonceBase64, GCMNonceBytes)
	if err != nil || bundle.CiphertextBase64 == "" || strings.TrimSpace(bundle.CiphertextBase64) != bundle.CiphertextBase64 {
		return BreakGlassPayload{}, DrillErrInvalidInput
	}
	ciphertext, err := base64.StdEncoding.Strict().DecodeString(bundle.CiphertextBase64)
	if err != nil || len(ciphertext) < minGCMTagBytes {
		return BreakGlassPayload{}, DrillErrInvalidInput
	}
	expectedSum, err1 := decodeSHA256Hex(expectedCiphertextSHA256)
	bundleSum, err2 := decodeSHA256Hex(bundle.CiphertextSHA256)
	if err1 != nil || err2 != nil {
		return BreakGlassPayload{}, DrillErrInvalidInput
	}

	// Constant-time checksum verification runs strictly before expiry or decryption.
	actualSum := sha256.Sum256(ciphertext)
	if subtle.ConstantTimeCompare(actualSum[:], expectedSum) != 1 ||
		subtle.ConstantTimeCompare(actualSum[:], bundleSum) != 1 {
		return BreakGlassPayload{}, DrillErrChecksumMismatch
	}
	if !now.IsZero() && now.UTC().After(expiresAt) {
		return BreakGlassPayload{}, DrillErrBundleExpired
	}

	gcm, err := newAESGCM(rawKey)
	if err != nil {
		return BreakGlassPayload{}, DrillErrDecryptFailed
	}
	aad := formatBreakGlassAAD(bundle.NodeID, bundle.KeyID, bundle.IssuedAt, bundle.ExpiresAt)
	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return BreakGlassPayload{}, DrillErrDecryptFailed
	}
	defer clear(plaintext)

	var payload BreakGlassPayload
	dec := json.NewDecoder(bytes.NewReader(plaintext))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return BreakGlassPayload{}, DrillErrDecryptFailed
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) || payload.NodeID != bundle.NodeID || payload.LastAcceptedStep < 0 {
		return BreakGlassPayload{}, DrillErrDecryptFailed
	}
	if _, _, ok := resolveProtectedPorts(payload.SSHPort, payload.WireGuardPort, payload.CoreTunnelPort); !ok ||
		!validatePortList(payload.CandidateAppPorts) {
		return BreakGlassPayload{}, DrillErrDecryptFailed
	}
	secretBytes, err := decodeTOTPSecret(payload.TOTPSecretBase32)
	if err != nil {
		return BreakGlassPayload{}, DrillErrDecryptFailed
	}
	clear(secretBytes)
	return payload, DrillErrNone
}

// VerifyBreakGlassDrill runs a complete in-memory no-core break-glass drill using the current UTC clock.
func VerifyBreakGlassDrill(req VerifyBreakGlassDrillRequest) VerifyBreakGlassDrillResponse {
	return verifyBreakGlassDrillWithClock(req, nil)
}

// VerifyBreakGlassDrill runs a complete in-memory no-core break-glass drill using the engine clock.
func (e *Engine) VerifyBreakGlassDrill(req VerifyBreakGlassDrillRequest) VerifyBreakGlassDrillResponse {
	return verifyBreakGlassDrillWithClock(req, e.clock)
}

func verifyBreakGlassDrillWithClock(req VerifyBreakGlassDrillRequest, clock func() time.Time) VerifyBreakGlassDrillResponse {
	drillNow, err := resolveNowWithClock(req.DrillNow, clock)
	if err != nil || drillNow.Unix() < TOTPStepSeconds {
		return drillFail("", "", DrillErrInvalidInput)
	}
	evaluatedAt := drillNow.UTC().Format(time.RFC3339Nano)
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = defaultDrillActor
	}
	if len(actor) > maxActorBytes || hasControlOrInvalidUTF8(actor) || isAIOrMCPActor(actor, "") || !validatePortList(req.ExtraShieldPorts) {
		return drillFail("", evaluatedAt, DrillErrInvalidInput)
	}

	payload, errClass := openBreakGlassBundleClassified(req.Bundle, req.KeyBase64, req.ExpectedCiphertextSHA256, drillNow)
	if errClass != DrillErrNone {
		return drillFail("", evaluatedAt, errClass)
	}
	secretBytes, _ := decodeTOTPSecret(payload.TOTPSecretBase32)
	defer clear(secretBytes)

	protectedPorts, _, _ := resolveProtectedPorts(payload.SSHPort, payload.WireGuardPort, payload.CoreTunnelPort)
	resp := VerifyBreakGlassDrillResponse{OK: true, NodeID: payload.NodeID, EvaluatedAt: evaluatedAt, DecryptOK: true, ProtectedPorts: protectedPorts}
	var chain []OfflineActionEntry
	aiResp, chain := runDrillStep(chain, evaluatedAt, payload, drillAIActor, drillAISource, LevelDEFCON5, LevelDEFCON1, "offline drill ai block check", "", payload.LastAcceptedStep, nil)
	resp.AIBlocked = !aiResp.Allowed && aiResp.ErrorClass == TransitionErrAIActorForbidden
	if !resp.AIBlocked {
		resp.ErrorClass = DrillErrInvalidInput
		return resp
	}

	code1 := computeTOTPCode(secretBytes, drillNow.Unix()/TOTPStepSeconds)
	lockdownResp, chain := runDrillStep(chain, evaluatedAt, payload, actor, drillActionSource, LevelDEFCON5, LevelDEFCON1, "offline drill escalation", code1, payload.LastAcceptedStep, req.ExtraShieldPorts)
	if !lockdownResp.Allowed {
		if lockdownResp.ErrorClass == TransitionErrProtectedPortViolation {
			resp.ErrorClass = DrillErrProtectedPortViolation
			return resp
		}
		resp.ErrorClass = DrillErrTOTPFailed
		return resp
	}
	resp.LockdownVerified = lockdownResp.LockdownActive && lockdownResp.LoopbackPreserved
	resp.ProtectedPortsPreserved = portsPreserved(lockdownResp.ProtectedPorts, lockdownResp.ShieldPorts, payload.SSHPort, payload.WireGuardPort, payload.CoreTunnelPort)
	if !resp.LockdownVerified || !resp.ProtectedPortsPreserved {
		resp.ErrorClass = DrillErrProtectedPortViolation
		return resp
	}

	replayResp, chain := runDrillStep(chain, evaluatedAt, payload, actor, drillActionSource, LevelDEFCON1, LevelDEFCON5, "offline drill replay check", code1, lockdownResp.MatchedStep, nil)
	resp.ReplayBlocked = !replayResp.Allowed && replayResp.ErrorClass == TransitionErrReplayedCode
	if !resp.ReplayBlocked {
		resp.ErrorClass = DrillErrReplayNotBlocked
		return resp
	}

	releaseTime := drillNow.Add(time.Duration(TOTPStepSeconds) * time.Second).UTC()
	releaseAt := releaseTime.Format(time.RFC3339Nano)
	code2 := computeTOTPCode(secretBytes, releaseTime.Unix()/TOTPStepSeconds)
	releaseResp, chain := runDrillStep(chain, releaseAt, payload, actor, drillActionSource, LevelDEFCON1, LevelDEFCON5, "offline drill release", code2, lockdownResp.MatchedStep, nil)
	resp.ReleaseVerified = releaseResp.Allowed && !releaseResp.LockdownActive && len(releaseResp.ShieldPorts) == 0
	if !resp.ReleaseVerified {
		resp.ErrorClass = DrillErrTOTPFailed
		return resp
	}

	finalHash, chainOK := VerifyOfflineActionChain(chain)
	resp.ActionCount, resp.ActionChainValid, resp.FinalChainHash = len(chain), chainOK, finalHash
	if !chainOK {
		resp.ErrorClass = DrillErrChainInvalid
		return resp
	}
	resp.Verified = true
	return resp
}

// AppendOfflineAction appends one entry to a SHA-256 hash-chained offline action log.
func AppendOfflineAction(chain []OfflineActionEntry, entry OfflineActionEntry) []OfflineActionEntry {
	prev := OfflineChainGenesis
	if len(chain) > 0 {
		prev = chain[len(chain)-1].EntryHash
	}
	entry.Seq, entry.PrevHash = len(chain)+1, prev
	entry.EntryHash = hashOfflineAction(entry)
	return append(chain, entry)
}

// VerifyOfflineActionChain validates sequential indices, GENESIS linkage, and SHA-256 hashes.
func VerifyOfflineActionChain(entries []OfflineActionEntry) (string, bool) {
	if len(entries) == 0 {
		return "", false
	}
	expectedPrev := OfflineChainGenesis
	for i, e := range entries {
		if e.Seq != i+1 || subtle.ConstantTimeCompare([]byte(e.PrevHash), []byte(expectedPrev)) != 1 {
			return "", false
		}
		if subtle.ConstantTimeCompare([]byte(e.EntryHash), []byte(hashOfflineAction(e))) != 1 {
			return "", false
		}
		expectedPrev = e.EntryHash
	}
	return expectedPrev, true
}

func runDrillStep(
	chain []OfflineActionEntry, ts string, payload BreakGlassPayload,
	actor, source, fromLevel, toLevel, reason, totpCode string, lastStep int64, extraPorts []int,
) (EvaluateTransitionResponse, []OfflineActionEntry) {
	r := evaluateTransitionWithClock(EvaluateTransitionRequest{
		NodeID: payload.NodeID, CurrentLevel: fromLevel, TargetLevel: toLevel,
		Reason: reason, Actor: actor, Source: source, Now: ts,
		SecretBase32: payload.TOTPSecretBase32, TOTPCode: totpCode, LastAcceptedStep: lastStep,
		SSHPort: payload.SSHPort, WireGuardPort: payload.WireGuardPort, CoreTunnelPort: payload.CoreTunnelPort,
		CandidateAppPorts: payload.CandidateAppPorts, ExtraShieldPorts: extraPorts,
	}, nil)
	chain = AppendOfflineAction(chain, OfflineActionEntry{
		Timestamp: ts, NodeID: payload.NodeID, Actor: actor, Source: source,
		Action: drillEvalAction, TargetLevel: r.TargetLevel, Allowed: r.Allowed, ErrorClass: r.ErrorClass,
	})
	return r, chain
}

func drillFail(nodeID, evaluatedAt, errClass string) VerifyBreakGlassDrillResponse {
	return VerifyBreakGlassDrillResponse{OK: true, NodeID: nodeID, EvaluatedAt: evaluatedAt, ProtectedPorts: []int{}, ErrorClass: errClass}
}

func hashOfflineAction(e OfflineActionEntry) string {
	canon := strings.Join([]string{
		strconv.Itoa(e.Seq), e.Timestamp, e.NodeID, e.Actor, e.Source,
		e.Action, e.TargetLevel, strconv.FormatBool(e.Allowed), e.ErrorClass, e.PrevHash,
	}, "|")
	sum := sha256.Sum256([]byte(canon))
	return hex.EncodeToString(sum[:])
}

func validateBundleWindow(nodeID, keyID, issuedRaw, expiresRaw string) (time.Time, error) {
	if !isValidSlugID(nodeID) || !isValidSlugID(keyID) {
		return time.Time{}, errors.New("invalid node_id or key_id")
	}
	issuedAt, err := parseStrictUTCRFC3339(issuedRaw)
	if err != nil {
		return time.Time{}, err
	}
	expiresAt, err := parseStrictUTCRFC3339(expiresRaw)
	if err != nil || !expiresAt.After(issuedAt) {
		return time.Time{}, errors.New("invalid expires_at")
	}
	return expiresAt, nil
}

func newAESGCM(rawKey []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func formatBreakGlassAAD(nodeID, keyID, issuedAt, expiresAt string) []byte {
	return []byte(BreakGlassBundleFormat + "|" + nodeID + "|" + keyID + "|" + issuedAt + "|" + expiresAt)
}
