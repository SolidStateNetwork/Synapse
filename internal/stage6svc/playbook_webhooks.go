package stage6svc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// RotatePlaybookWebhook generates a CSPRNG secret, stores it in Vault under stage6:playbook-webhooks,
// marks webhook_configured=true in SQLite, and returns the secret once.
func (s *Service) RotatePlaybookWebhook(ctx context.Context, actor, playbookID string) (WebhookRotateResult, error) {
	act := validateActor(actor)
	pbID, err := validateSlugID(playbookID)
	if err != nil {
		return WebhookRotateResult{}, err
	}
	pb, err := s.store.GetPlaybook(ctx, pbID)
	if err != nil {
		return WebhookRotateResult{}, err
	}
	if s.secrets == nil {
		return WebhookRotateResult{}, ErrVaultUnavailable
	}
	secret, err := randomHexToken("syn_"+"pwh_", 24)
	if err != nil {
		return WebhookRotateResult{}, err
	}
	buf := []byte(secret)
	serr := s.secrets.Set(ctx, VaultPurposePlaybookWebhooks, VaultScopeStage6, "webhook:"+pbID, buf)
	clear(buf)
	if serr != nil {
		return WebhookRotateResult{}, ErrVaultUnavailable
	}
	now := s.nowRFC3339()
	if err := s.store.SetPlaybookWebhookConfigured(ctx, pbID, true, now); err != nil {
		return WebhookRotateResult{}, err
	}
	s.appendAudit(ctx, act, "stage6.playbook.webhook_rotate", pbID, "ok", pb.ProjectID, "Rotated webhook secret for "+pbID, nil)
	return WebhookRotateResult{PlaybookID: pbID, Secret: secret, UpdatedAt: now}, nil
}

func containsForbiddenJSONKey(v any, forbidden string) bool {
	switch tv := v.(type) {
	case map[string]any:
		for k, item := range tv {
			if strings.EqualFold(k, forbidden) || containsForbiddenJSONKey(item, forbidden) {
				return true
			}
		}
	case []any:
		for _, item := range tv {
			if containsForbiddenJSONKey(item, forbidden) {
				return true
			}
		}
	}
	return false
}

func normalizeWebhookSigHex(primary, hub string) (string, error) {
	p := strings.TrimSpace(primary)
	h := strings.TrimSpace(hub)
	strip := func(s string) string {
		if strings.HasPrefix(s, "sha256=") {
			return strings.TrimPrefix(s, "sha256=")
		}
		return s
	}
	pHex, hHex := strip(p), strip(h)
	// Reject conflicting dual headers using raw trimmed values so bare "sha256=" cannot bypass.
	if p != "" && h != "" && (pHex != hHex || pHex == "") {
		return "", ErrWebhookUnauthorized
	}
	chosen := pHex
	if chosen == "" {
		chosen = hHex
	}
	if !hex64LowerPattern.MatchString(chosen) {
		return "", ErrWebhookUnauthorized
	}
	return chosen, nil
}

func (s *Service) reserveWebhookReplay(key string, now time.Time) error {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	// Expire entries in amortized O(1) from the ordered head queue using 2*WebhookMaxSkewSeconds TTL.
	for len(s.replayQueue) > 0 && !s.replayQueue[0].expiresAt.After(now) {
		head := s.replayQueue[0]
		s.replayQueue = s.replayQueue[1:]
		if exp, ok := s.replay[head.key]; ok && !exp.After(now) {
			delete(s.replay, head.key)
		}
	}
	if _, seen := s.replay[key]; seen {
		return ErrWebhookReplay
	}
	if len(s.replay) >= MaxWebhookReplayEntries {
		return ErrWebhookReplay
	}
	expiresAt := now.Add(time.Duration(2*WebhookMaxSkewSeconds) * time.Second)
	s.replay[key] = expiresAt
	s.replayQueue = append(s.replayQueue, replayEntry{key: key, expiresAt: expiresAt})
	return nil
}

func (s *Service) releaseWebhookReplay(key string) {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	delete(s.replay, key)
}

// TriggerPlaybookWebhook verifies timestamp skew, Vault secret, and HMAC-SHA256 BEFORE
// parsing JSON for inline webhook_secret (R16), retains replay entries for 2*WebhookMaxSkewSeconds
// without evicting unexpired entries, and releases the reservation if RunPlaybook fails pre-exec.
func (s *Service) TriggerPlaybookWebhook(ctx context.Context, in WebhookTriggerInput) (PlaybookRunView, error) {
	pbID, err := validateSlugID(in.PlaybookID)
	if err != nil {
		return PlaybookRunView{}, err
	}
	tsStr := strings.TrimSpace(in.Timestamp)
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || tsStr == "" {
		return PlaybookRunView{}, ErrWebhookUnauthorized
	}
	now := s.nowUTC()
	skew := now.Unix() - tsUnix
	if skew < -WebhookMaxSkewSeconds || skew > WebhookMaxSkewSeconds {
		return PlaybookRunView{}, ErrWebhookUnauthorized
	}
	sigHex, err := normalizeWebhookSigHex(in.Signature, in.HubSignature)
	if err != nil {
		return PlaybookRunView{}, err
	}
	if s.secrets == nil {
		return PlaybookRunView{}, ErrVaultUnavailable
	}
	secret, err := s.secrets.Get(ctx, VaultPurposePlaybookWebhooks, VaultScopeStage6, "webhook:"+pbID)
	if err != nil || len(secret) == 0 {
		return PlaybookRunView{}, ErrWebhookUnauthorized
	}
	defer clear(secret)

	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(tsStr))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(in.RawBody)
	expectedHex := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expectedHex), []byte(sigHex)) != 1 {
		return PlaybookRunView{}, ErrWebhookUnauthorized
	}

	if len(in.RawBody) > 0 {
		var parsed any
		if jerr := json.Unmarshal(in.RawBody, &parsed); jerr == nil {
			if containsForbiddenJSONKey(parsed, "webhook_secret") {
				return PlaybookRunView{}, ErrInvalidInput
			}
		}
	}

	replaySum := sha256.Sum256([]byte(pbID + "." + tsStr + "." + sigHex))
	replayKey := hex.EncodeToString(replaySum[:])
	if err := s.reserveWebhookReplay(replayKey, now); err != nil {
		return PlaybookRunView{}, err
	}
	run, err := s.RunPlaybook(ctx, "webhook:"+pbID, pbID, "webhook")
	if err != nil {
		s.releaseWebhookReplay(replayKey)
		return PlaybookRunView{}, err
	}
	return run, nil
}
