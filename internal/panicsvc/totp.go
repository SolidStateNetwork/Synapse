package panicsvc

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var base32NoPadding = base32.StdEncoding.WithPadding(base32.NoPadding)

func activeTOTPKey(nodeID string) string  { return "active:" + nodeID }
func pendingTOTPKey(nodeID string) string { return "pending:" + nodeID }

func (s *Service) checkTOTPRateLimit(ctx context.Context, nodeID string) (bool, error) {
	since := stamp(s.clock().UTC().Add(-TOTPRateLimitWindow))
	failed, err := s.store.CountFailedPanicTOTPSince(ctx, nodeID, since)
	if err != nil {
		return false, err
	}
	return failed >= MaxFailedTOTPAttempts, nil
}

func (s *Service) loadCurrentStateOrDefault(ctx context.Context, nodeID string) (store.PanicStateRecord, error) {
	rec, err := s.store.GetPanicState(ctx, nodeID)
	if errors.Is(err, store.ErrNotFound) {
		return store.DefaultPanicStateRecord(nodeID), nil
	}
	return rec, err
}

func mapTOTPError(errClass string) error {
	switch errClass {
	case ErrClassAIActorForbidden:
		return ErrAIActorForbidden
	case ErrClassTOTPRequired:
		return ErrTOTPRequired
	case ErrClassReplayedCode:
		return ErrTOTPReplayedCode
	case ErrClassInvalidCode:
		return ErrTOTPInvalidCode
	case ErrClassRateLimited:
		return ErrTOTPRateLimited
	case ErrClassTOTPNotConfigured:
		return ErrTOTPNotConfigured
	case ErrClassProtectedPortViolation:
		return ErrProtectedPortViolation
	default:
		return ErrInvalidInput
	}
}

func buildOTPAuthURI(nodeID, secretBase32 string) string {
	label := url.PathEscape("Synapse:" + nodeID)
	q := url.Values{}
	q.Set("secret", secretBase32)
	q.Set("issuer", "Synapse")
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return fmt.Sprintf("otpauth://totp/%s?%s", label, q.Encode())
}

// EnrollTOTP generates a 160-bit CSPRNG Base32 (NoPadding) seed and stores it under pending:<nodeID>.
// If active:<nodeID> already exists, a valid currentCode verified against the active seed via
// POST /v1/verify-totp is strictly required before staging rotation.
func (s *Service) EnrollTOTP(ctx context.Context, actor, source, nodeID, currentCode string) (TOTPEnrollment, error) {
	cleanNode, err := NormalizeNodeID(nodeID)
	if err != nil {
		return TOTPEnrollment{}, err
	}
	cleanActor, cleanSource, err := normalizeActorSource(actor, source)
	if err != nil {
		return TOTPEnrollment{}, err
	}
	if IsAIOrMCPActor(cleanActor, cleanSource) {
		s.auditAction(ctx, cleanActor, "panic.totp.enroll", cleanNode, "denied", "Blocked AI/MCP TOTP enrollment attempt", map[string]any{
			"node_id":     cleanNode,
			"error_class": ErrClassAIActorForbidden,
		})
		return TOTPEnrollment{}, ErrAIActorForbidden
	}
	if cleanActor == "" {
		return TOTPEnrollment{}, ErrInvalidInput
	}
	if isNilInterface(s.secrets) {
		return TOTPEnrollment{}, ErrSecretsUnavailable
	}

	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()

	activeSeed, getErr := s.secrets.Get(ctx, PurposePanicTOTP, ScopePanic, activeTOTPKey(cleanNode))
	switch {
	case errors.Is(getErr, store.ErrNotFound):
		// Initial enrollment: no active seed yet.
	case getErr != nil:
		return TOTPEnrollment{}, ErrSecretsUnavailable
	default:
		defer clear(activeSeed)
		if err := s.verifyActiveSeedForRotationLocked(ctx, cleanNode, cleanActor, cleanSource, currentCode, activeSeed); err != nil {
			return TOTPEnrollment{}, err
		}
	}

	rawSeed := make([]byte, TOTPSecretBytes)
	if _, err := rand.Read(rawSeed); err != nil {
		return TOTPEnrollment{}, err
	}
	defer clear(rawSeed)

	secretBase32 := base32NoPadding.EncodeToString(rawSeed)
	seedBytes := []byte(secretBase32)
	defer clear(seedBytes)

	if err := s.secrets.Set(ctx, PurposePanicTOTP, ScopePanic, pendingTOTPKey(cleanNode), seedBytes); err != nil {
		return TOTPEnrollment{}, ErrSecretsUnavailable
	}

	s.auditAction(ctx, cleanActor, "panic.totp.enrolled", cleanNode, "ok", "Staged pending break-glass TOTP enrollment", map[string]any{
		"node_id": cleanNode,
	})
	return TOTPEnrollment{
		NodeID:       cleanNode,
		SecretBase32: secretBase32,
		OTPAuthURI:   buildOTPAuthURI(cleanNode, secretBase32),
	}, nil
}

func (s *Service) verifyActiveSeedForRotationLocked(
	ctx context.Context,
	nodeID, actor, source, currentCode string,
	activeSeed []byte,
) error {
	nowStr := stamp(s.clock().UTC())
	if !s.ModuleAvailable(ctx) {
		return ErrModuleUnavailable
	}
	limited, err := s.checkTOTPRateLimit(ctx, nodeID)
	if err != nil {
		return err
	}
	if limited {
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID: nodeID, Actor: actor, Source: source, Purpose: PurposeVerifyRotate,
			Verified: false, ErrorClass: ErrClassRateLimited, CheckedAt: nowStr,
		})
		s.auditAction(ctx, actor, "panic.totp.rotate_denied", nodeID, "denied", "TOTP rotation rate-limited", map[string]any{
			"node_id":     nodeID,
			"error_class": ErrClassRateLimited,
		})
		return ErrTOTPRateLimited
	}
	cleanCode := strings.TrimSpace(currentCode)
	if cleanCode == "" {
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID: nodeID, Actor: actor, Source: source, Purpose: PurposeVerifyRotate,
			Verified: false, ErrorClass: ErrClassTOTPRequired, CheckedAt: nowStr,
		})
		return ErrTOTPRequired
	}

	curState, err := s.loadCurrentStateOrDefault(ctx, nodeID)
	if err != nil {
		return err
	}
	var resp TOTPVerifyResponse
	if callErr := s.caller.CallJSONWithTimeout(
		ctx,
		ModuleName,
		http.MethodPost,
		"/v1/verify-totp",
		TOTPVerifyRequest{
			SecretBase32:     string(activeSeed),
			Code:             cleanCode,
			Now:              nowStr,
			LastAcceptedStep: curState.LastAcceptedStep,
			Actor:            actor,
			Source:           source,
		},
		&resp,
		s.callTimeout,
	); callErr != nil {
		return ErrModuleUnavailable
	}
	checkedAt := resp.CheckedAt
	if checkedAt == "" {
		checkedAt = nowStr
	}
	if !resp.Verified {
		errClass := resp.ErrorClass
		if errClass == "" {
			errClass = ErrClassInvalidCode
		}
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID: nodeID, Actor: actor, Source: source, Purpose: PurposeVerifyRotate,
			Verified: false, ErrorClass: errClass, CheckedAt: checkedAt,
		})
		s.auditAction(ctx, actor, "panic.totp.rotate_denied", nodeID, "denied", "Rejected break-glass TOTP rotation verification", map[string]any{
			"node_id":     nodeID,
			"error_class": errClass,
		})
		return mapTOTPError(errClass)
	}
	if err := s.store.RecordPanicTOTPRotationVerificationTx(
		ctx,
		nodeID,
		actor,
		checkedAt,
		store.PanicTOTPVerificationRecord{
			NodeID:      nodeID,
			Actor:       actor,
			Source:      source,
			Purpose:     PurposeVerifyRotate,
			Verified:    true,
			MatchedStep: resp.MatchedStep,
			CheckedAt:   checkedAt,
		},
	); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return ErrTOTPReplayedCode
		}
		return err
	}
	return nil
}

// ActivateTOTP verifies code against pending:<nodeID>, promotes it to active:<nodeID>,
// deletes pending:<nodeID>, and atomically records activation in SQLite and audit logs.
func (s *Service) ActivateTOTP(ctx context.Context, actor, source, nodeID, code string) (store.PanicStateRecord, error) {
	cleanNode, err := NormalizeNodeID(nodeID)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	cleanActor, cleanSource, err := normalizeActorSource(actor, source)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	nowStr := stamp(s.clock().UTC())
	if IsAIOrMCPActor(cleanActor, cleanSource) {
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID: cleanNode, Actor: cleanActor, Source: cleanSource, Purpose: PurposeVerifyActivate,
			Verified: false, ErrorClass: ErrClassAIActorForbidden, CheckedAt: nowStr,
		})
		s.auditAction(ctx, cleanActor, "panic.totp.activate_denied", cleanNode, "denied", "Blocked AI/MCP TOTP activation attempt", map[string]any{
			"node_id":     cleanNode,
			"error_class": ErrClassAIActorForbidden,
		})
		return store.PanicStateRecord{}, ErrAIActorForbidden
	}
	if cleanActor == "" {
		return store.PanicStateRecord{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return store.PanicStateRecord{}, ErrModuleUnavailable
	}
	if isNilInterface(s.secrets) {
		return store.PanicStateRecord{}, ErrSecretsUnavailable
	}

	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()

	limited, err := s.checkTOTPRateLimit(ctx, cleanNode)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	if limited {
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID: cleanNode, Actor: cleanActor, Source: cleanSource, Purpose: PurposeVerifyActivate,
			Verified: false, ErrorClass: ErrClassRateLimited, CheckedAt: nowStr,
		})
		s.auditAction(ctx, cleanActor, "panic.totp.activate_denied", cleanNode, "denied", "TOTP activation rate-limited", map[string]any{
			"node_id":     cleanNode,
			"error_class": ErrClassRateLimited,
		})
		return store.PanicStateRecord{}, ErrTOTPRateLimited
	}

	pendingSeed, getErr := s.secrets.Get(ctx, PurposePanicTOTP, ScopePanic, pendingTOTPKey(cleanNode))
	if errors.Is(getErr, store.ErrNotFound) {
		return store.PanicStateRecord{}, ErrTOTPPendingNotFound
	}
	if getErr != nil {
		return store.PanicStateRecord{}, ErrSecretsUnavailable
	}
	defer clear(pendingSeed)

	cleanCode := strings.TrimSpace(code)
	if cleanCode == "" {
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID: cleanNode, Actor: cleanActor, Source: cleanSource, Purpose: PurposeVerifyActivate,
			Verified: false, ErrorClass: ErrClassTOTPRequired, CheckedAt: nowStr,
		})
		return store.PanicStateRecord{}, ErrTOTPRequired
	}

	curState, err := s.loadCurrentStateOrDefault(ctx, cleanNode)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	var resp TOTPVerifyResponse
	if callErr := s.caller.CallJSONWithTimeout(
		ctx,
		ModuleName,
		http.MethodPost,
		"/v1/verify-totp",
		TOTPVerifyRequest{
			SecretBase32:     string(pendingSeed),
			Code:             cleanCode,
			Now:              nowStr,
			LastAcceptedStep: curState.LastAcceptedStep,
			Actor:            cleanActor,
			Source:           cleanSource,
		},
		&resp,
		s.callTimeout,
	); callErr != nil {
		return store.PanicStateRecord{}, ErrModuleUnavailable
	}
	checkedAt := resp.CheckedAt
	if checkedAt == "" {
		checkedAt = nowStr
	}
	if !resp.Verified {
		errClass := resp.ErrorClass
		if errClass == "" {
			errClass = ErrClassInvalidCode
		}
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID: cleanNode, Actor: cleanActor, Source: cleanSource, Purpose: PurposeVerifyActivate,
			Verified: false, ErrorClass: errClass, CheckedAt: checkedAt,
		})
		s.auditAction(ctx, cleanActor, "panic.totp.activate_denied", cleanNode, "denied", "Rejected break-glass TOTP activation code", map[string]any{
			"node_id":     cleanNode,
			"error_class": errClass,
		})
		return store.PanicStateRecord{}, mapTOTPError(errClass)
	}

	if err := s.secrets.Set(ctx, PurposePanicTOTP, ScopePanic, activeTOTPKey(cleanNode), pendingSeed); err != nil {
		return store.PanicStateRecord{}, ErrSecretsUnavailable
	}
	_ = s.secrets.Delete(ctx, ScopePanic, pendingTOTPKey(cleanNode))

	nextState := curState
	nextState.NodeID = cleanNode
	nextState.TOTPConfigured = true
	nextState.LastAcceptedStep = resp.MatchedStep
	nextState.UpdatedBy = cleanActor
	nextState.UpdatedAt = checkedAt

	if _, err := s.store.CommitPanicTransitionTx(ctx, store.CommitPanicTransitionInput{
		State: nextState,
		Verification: store.PanicTOTPVerificationRecord{
			NodeID:      cleanNode,
			Actor:       cleanActor,
			Source:      cleanSource,
			Purpose:     PurposeVerifyActivate,
			Verified:    true,
			MatchedStep: resp.MatchedStep,
			CheckedAt:   checkedAt,
		},
		Action: store.PanicActionInput{
			NodeID:        cleanNode,
			Actor:         cleanActor,
			Source:        cleanSource,
			Action:        ActionTOTPActivated,
			PreviousLevel: curState.CurrentLevel,
			TargetLevel:   curState.CurrentLevel,
			Reason:        "Activated break-glass TOTP",
			CheckpointID:  curState.PreLockdownCheckpointID,
			CreatedAt:     checkedAt,
		},
	}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return store.PanicStateRecord{}, ErrTOTPReplayedCode
		}
		return store.PanicStateRecord{}, err
	}

	s.auditAction(ctx, cleanActor, "panic.totp.activated", cleanNode, "ok", "Activated break-glass TOTP", map[string]any{
		"node_id": cleanNode,
	})
	return nextState, nil
}
