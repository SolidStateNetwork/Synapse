package panicsvc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func breakglassKeyID(nodeID string) string {
	if len(nodeID) <= 50 {
		return "bgk-" + nodeID
	}
	sum := sha256.Sum256([]byte(nodeID))
	return "bgk-" + nodeID[:40] + "-" + hex.EncodeToString(sum[:])[:12]
}

func (s *Service) deriveBreakGlassKey(nodeID string) ([]byte, error) {
	if isNilInterface(s.subkeys) {
		return nil, ErrSecretsUnavailable
	}
	key, err := s.subkeys.DeriveSubkey(PurposeBreakGlassKeyPrefix + nodeID)
	if err != nil {
		return nil, ErrSecretsUnavailable
	}
	if len(key) != AES256KeyBytes {
		clear(key)
		return nil, ErrSecretsUnavailable
	}
	return key, nil
}

// ExportBreakGlassBundle seals the active TOTP seed and protected ports via modules/panic
// and writes the 0600 JSON bundle inside the symlink-jailed 0700 <DataDir>/panic directory.
func (s *Service) ExportBreakGlassBundle(
	ctx context.Context,
	actor, source, nodeID string,
	ttl time.Duration,
) (SealedBreakGlassBundle, error) {
	cleanNode, err := NormalizeNodeID(nodeID)
	if err != nil {
		return SealedBreakGlassBundle{}, err
	}
	cleanActor, cleanSource, err := normalizeActorSource(actor, source)
	if err != nil {
		return SealedBreakGlassBundle{}, err
	}
	if IsAIOrMCPActor(cleanActor, cleanSource) {
		s.auditAction(ctx, cleanActor, "panic.bundle_export_denied", cleanNode, "denied", "Blocked AI/MCP break-glass export attempt", map[string]any{
			"node_id":     cleanNode,
			"error_class": ErrClassAIActorForbidden,
		})
		return SealedBreakGlassBundle{}, ErrAIActorForbidden
	}
	if cleanActor == "" {
		return SealedBreakGlassBundle{}, ErrInvalidInput
	}
	if ttl == 0 {
		ttl = DefaultBreakGlassTTL
	}
	if ttl < MinBreakGlassTTL || ttl > MaxBreakGlassTTL {
		return SealedBreakGlassBundle{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return SealedBreakGlassBundle{}, ErrModuleUnavailable
	}
	if isNilInterface(s.secrets) {
		return SealedBreakGlassBundle{}, ErrSecretsUnavailable
	}

	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()

	bundle, err := s.exportBreakGlassBundleLocked(ctx, cleanActor, cleanSource, cleanNode, ttl)
	if err != nil {
		return SealedBreakGlassBundle{}, err
	}
	return bundle, nil
}

func (s *Service) exportBreakGlassBundleLocked(
	ctx context.Context,
	actor, source, nodeID string,
	ttl time.Duration,
) (SealedBreakGlassBundle, error) {
	seed, getErr := s.secrets.Get(ctx, PurposePanicTOTP, ScopePanic, activeTOTPKey(nodeID))
	if errors.Is(getErr, store.ErrNotFound) {
		return SealedBreakGlassBundle{}, ErrTOTPNotConfigured
	}
	if getErr != nil {
		return SealedBreakGlassBundle{}, ErrSecretsUnavailable
	}
	defer clear(seed)

	rawKey, err := s.deriveBreakGlassKey(nodeID)
	if err != nil {
		return SealedBreakGlassBundle{}, err
	}
	defer clear(rawKey)

	curState, err := s.loadCurrentStateOrDefault(ctx, nodeID)
	if err != nil {
		return SealedBreakGlassBundle{}, err
	}

	now := s.clock().UTC()
	issuedAt := stamp(now)
	expiresAt := stamp(now.Add(ttl))
	keyID := breakglassKeyID(nodeID)

	var resp SealBreakGlassBundleResponse
	if callErr := s.caller.CallJSONWithTimeout(
		ctx,
		ModuleName,
		http.MethodPost,
		"/v1/seal-breakglass-bundle",
		SealBreakGlassBundleRequest{
			NodeID:           nodeID,
			KeyID:            keyID,
			IssuedAt:         issuedAt,
			ExpiresAt:        expiresAt,
			KeyBase64:        base64.StdEncoding.EncodeToString(rawKey),
			TOTPSecretBase32: string(seed),
			SSHPort:          firstPositive(curState.SSHPort, DefaultSSHPort),
			WireGuardPort:    firstPositive(curState.WireGuardPort, DefaultWireGuardPort),
			CoreTunnelPort:   firstPositive(curState.CoreTunnelPort, DefaultCoreTunnelPort),
			LastAcceptedStep: curState.LastAcceptedStep,
		},
		&resp,
		s.callTimeout,
	); callErr != nil {
		return SealedBreakGlassBundle{}, ErrModuleUnavailable
	}
	if !resp.OK || resp.Format == "" || resp.CiphertextSHA256 == "" {
		return SealedBreakGlassBundle{}, ErrModuleUnavailable
	}

	bundle := resp.SealedBreakGlassBundle
	if _, err := s.writeJailedBreakGlassBundle(nodeID, bundle); err != nil {
		return SealedBreakGlassBundle{}, err
	}

	_, _ = s.store.AppendPanicAction(ctx, store.PanicActionInput{
		NodeID:        nodeID,
		Actor:         actor,
		Source:        source,
		Action:        ActionBundleSealed,
		PreviousLevel: curState.CurrentLevel,
		TargetLevel:   curState.CurrentLevel,
		Reason:        "Sealed offline break-glass bundle",
		CheckpointID:  curState.PreLockdownCheckpointID,
		CreatedAt:     issuedAt,
	})
	s.auditAction(ctx, actor, "panic.bundle_sealed", nodeID, "ok", "Sealed offline break-glass bundle", map[string]any{
		"node_id":           nodeID,
		"bundle_id":         bundle.KeyID,
		"ciphertext_sha256": bundle.CiphertextSHA256,
		"expires_at":        bundle.ExpiresAt,
	})
	return bundle, nil
}

// RunBreakGlassDrill verifies the jailed offline break-glass bundle (sealing a fresh one if absent)
// via POST /v1/verify-breakglass-drill, persists panic_drills, appends panic_action_log + audit,
// and emits panic.drill.completed.
func (s *Service) RunBreakGlassDrill(ctx context.Context, actor, source, nodeID string) (store.PanicDrillRecord, error) {
	cleanNode, err := NormalizeNodeID(nodeID)
	if err != nil {
		return store.PanicDrillRecord{}, err
	}
	cleanActor, cleanSource, err := normalizeActorSource(actor, source)
	if err != nil {
		return store.PanicDrillRecord{}, err
	}
	if IsAIOrMCPActor(cleanActor, cleanSource) {
		s.auditAction(ctx, cleanActor, "panic.drill_denied", cleanNode, "denied", "Blocked AI/MCP break-glass drill attempt", map[string]any{
			"node_id":     cleanNode,
			"error_class": ErrClassAIActorForbidden,
		})
		return store.PanicDrillRecord{}, ErrAIActorForbidden
	}
	if cleanActor == "" {
		return store.PanicDrillRecord{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return store.PanicDrillRecord{}, ErrModuleUnavailable
	}
	if isNilInterface(s.secrets) || isNilInterface(s.subkeys) {
		return store.PanicDrillRecord{}, ErrSecretsUnavailable
	}

	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()

	bundle, found, err := s.readJailedBreakGlassBundle(cleanNode)
	if err != nil {
		return store.PanicDrillRecord{}, err
	}
	if !found {
		bundle, err = s.exportBreakGlassBundleLocked(ctx, cleanActor, cleanSource, cleanNode, DefaultBreakGlassTTL)
		if err != nil {
			return store.PanicDrillRecord{}, err
		}
	}

	rawKey, err := s.deriveBreakGlassKey(cleanNode)
	if err != nil {
		return store.PanicDrillRecord{}, err
	}
	defer clear(rawKey)

	drillNow := stamp(s.clock().UTC())
	var resp VerifyBreakGlassDrillResponse
	if callErr := s.caller.CallJSONWithTimeout(
		ctx,
		ModuleName,
		http.MethodPost,
		"/v1/verify-breakglass-drill",
		VerifyBreakGlassDrillRequest{
			Bundle:                   bundle,
			KeyBase64:                base64.StdEncoding.EncodeToString(rawKey),
			ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
			DrillNow:                 drillNow,
			Actor:                    cleanActor,
		},
		&resp,
		s.callTimeout,
	); callErr != nil {
		return store.PanicDrillRecord{}, ErrModuleUnavailable
	}

	drillID, err := generateID("drl")
	if err != nil {
		return store.PanicDrillRecord{}, err
	}
	checkedAt := resp.EvaluatedAt
	if checkedAt == "" {
		checkedAt = drillNow
	}
	rec := store.PanicDrillRecord{
		ID:                      drillID,
		NodeID:                  cleanNode,
		KeyID:                   bundle.KeyID,
		Actor:                   cleanActor,
		Verified:                resp.Verified,
		DecryptOK:               resp.DecryptOK,
		AIBlocked:               resp.AIBlocked,
		LockdownVerified:        resp.LockdownVerified,
		ProtectedPortsPreserved: resp.ProtectedPortsPreserved,
		ReplayBlocked:           resp.ReplayBlocked,
		ReleaseVerified:         resp.ReleaseVerified,
		ActionChainValid:        resp.ActionChainValid,
		ActionCount:             resp.ActionCount,
		FinalChainHash:          resp.FinalChainHash,
		ErrorClass:              resp.ErrorClass,
		CheckedAt:               checkedAt,
	}
	if err := s.store.InsertPanicDrill(ctx, rec); err != nil {
		return store.PanicDrillRecord{}, err
	}

	curState, _ := s.loadCurrentStateOrDefault(ctx, cleanNode)
	_, _ = s.store.AppendPanicAction(ctx, store.PanicActionInput{
		NodeID:        cleanNode,
		Actor:         cleanActor,
		Source:        cleanSource,
		Action:        ActionDrillCompleted,
		PreviousLevel: curState.CurrentLevel,
		TargetLevel:   curState.CurrentLevel,
		Reason:        fmt.Sprintf("verified=%t", rec.Verified),
		CheckpointID:  curState.PreLockdownCheckpointID,
		CreatedAt:     checkedAt,
	})
	status := "ok"
	if !rec.Verified {
		status = "failed"
	}
	s.auditAction(ctx, cleanActor, "panic.drill_completed", cleanNode, status, fmt.Sprintf("Completed break-glass drill %s (verified=%t)", drillID, rec.Verified), map[string]any{
		"node_id":     cleanNode,
		"drill_id":    drillID,
		"verified":    rec.Verified,
		"error_class": rec.ErrorClass,
	})
	s.publishEvent(ctx, TopicPanicDrillCompleted, "panic:drill:"+drillID, map[string]any{
		"drill_id":     drillID,
		"node_id":      cleanNode,
		"verified":     rec.Verified,
		"action_count": rec.ActionCount,
		"error_class":  rec.ErrorClass,
		"checked_at":   checkedAt,
	})
	return rec, nil
}
