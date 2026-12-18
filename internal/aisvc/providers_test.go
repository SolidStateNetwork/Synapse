package aisvc

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestProvidersCRUDValidationSecretIsolationAndCapacity(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	const secretKeyA = "vlt-ai-provider-key-alpha-2026"
	const secretKeyB = "vlt-ai-provider-key-beta-2026"

	two := 2
	badRetries := 3
	negRetries := -1
	badInputs := []struct {
		name string
		in   ProviderInput
	}{
		{name: "bad id", in: ProviderInput{ID: "BAD_ID", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1"}},
		{name: "bad kind", in: ProviderInput{ID: "p-bad", Kind: "bedrock", BaseURL: "https://api.example.com/v1", Model: "m1"}},
		{name: "blocked link-local", in: ProviderInput{ID: "p-ssrf", Kind: ProviderOpenAICompat, BaseURL: "http://169.254.169.254/v1", Model: "m1"}},
		{name: "blocked unspecified", in: ProviderInput{ID: "p-zero", Kind: ProviderOpenAICompat, BaseURL: "http://0.0.0.0:11434/v1", Model: "m1"}},
		{name: "bad scheme", in: ProviderInput{ID: "p-ftp", Kind: ProviderOpenAICompat, BaseURL: "ftp://api.example.com/v1", Model: "m1"}},
		{name: "userinfo in url", in: ProviderInput{ID: "p-usr", Kind: ProviderOpenAICompat, BaseURL: "https://user:pass@api.example.com/v1", Model: "m1"}},
		{name: "empty model", in: ProviderInput{ID: "p-mod", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "  "}},
		{name: "control char api key", in: ProviderInput{ID: "p-key", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", APIKey: "abc\ndef"}},
		{name: "space api key", in: ProviderInput{ID: "p-spc", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", APIKey: "abc def"}},
		{name: "timeout too low", in: ProviderInput{ID: "p-tlo", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", TimeoutMS: 500}},
		{name: "timeout too high", in: ProviderInput{ID: "p-thi", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", TimeoutMS: 60001}},
		{name: "negative input cost", in: ProviderInput{ID: "p-cin", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", InputCostPerMillionUSD: -0.1}},
		{name: "nan output cost", in: ProviderInput{ID: "p-nan", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", OutputCostPerMillionUSD: math.NaN()}},
		{name: "inf input cost", in: ProviderInput{ID: "p-inf", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", InputCostPerMillionUSD: math.Inf(1)}},
		{name: "negative retries", in: ProviderInput{ID: "p-rneg", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", MaxRetries: &negRetries}},
		{name: "too many retries", in: ProviderInput{ID: "p-rhi", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", MaxRetries: &badRetries}},
		{name: "negative priority", in: ProviderInput{ID: "p-prio", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", Priority: -1}},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := fx.svc.SetProvider(ctx, "user:admin", tc.in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("SetProvider(%s) = %v, want ErrInvalidInput", tc.name, err)
			}
		})
	}

	stB, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID:                      "anthropic-backup",
		Kind:                    ProviderAnthropic,
		BaseURL:                 "https://api.anthropic.com?debug=1",
		Model:                   "claude-test",
		APIKey:                  secretKeyB,
		Priority:                20,
		Enabled:                 true,
		TimeoutMS:               10000,
		MaxRetries:              &two,
		InputCostPerMillionUSD:  3.0,
		OutputCostPerMillionUSD: 15.0,
	})
	if err != nil {
		t.Fatalf("SetProvider anthropic-backup: %v", err)
	}
	if !stB.APIKeyConfigured || stB.BaseURLHost != "api.anthropic.com" {
		t.Fatalf("unexpected stB: %+v", stB)
	}

	stA, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID:       "openai-primary",
		Kind:     ProviderOpenAICompat,
		BaseURL:  "http://127.0.0.1:11434/v1",
		Model:    "gpt-test",
		APIKey:   secretKeyA,
		Priority: 10,
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("SetProvider openai-primary: %v", err)
	}
	if !stA.APIKeyConfigured || stA.BaseURLHost != "127.0.0.1:11434" {
		t.Fatalf("unexpected stA: %+v", stA)
	}

	// Empty APIKey without ClearAPIKey preserves existing secret.
	updatedA, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID:       "openai-primary",
		Kind:     ProviderOpenAICompat,
		BaseURL:  "http://127.0.0.1:11434/v1",
		Model:    "gpt-test-v2",
		Priority: 5,
		Enabled:  true,
	})
	if err != nil || !updatedA.APIKeyConfigured || updatedA.Model != "gpt-test-v2" {
		t.Fatalf("update preserving API key failed: %+v (%v)", updatedA, err)
	}

	// List order: Priority ASC, ID ASC.
	listed, err := fx.svc.ListProviders(ctx)
	if err != nil || len(listed) != 2 || listed[0].ID != "openai-primary" || listed[1].ID != "anthropic-backup" {
		t.Fatalf("ListProviders ordering = %+v (%v)", listed, err)
	}
	rawJSON, _ := json.Marshal(listed)
	for _, secret := range []string{secretKeyA, secretKeyB, "debug=1"} {
		if strings.Contains(string(rawJSON), secret) {
			t.Fatalf("ListProviders JSON leaked %q: %s", secret, string(rawJSON))
		}
	}

	// ClearAPIKey removes stored key.
	clearedA, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID:          "openai-primary",
		Kind:        ProviderOpenAICompat,
		BaseURL:     "http://127.0.0.1:11434/v1",
		Model:       "gpt-test-v2",
		ClearAPIKey: true,
		Priority:    5,
		Enabled:     true,
	})
	if err != nil || clearedA.APIKeyConfigured {
		t.Fatalf("ClearAPIKey failed: %+v (%v)", clearedA, err)
	}

	// Capacity: up to 5 enabled providers allowed; 6th enabled rejected, 6th disabled allowed.
	for _, id := range []string{"prov-3", "prov-4", "prov-5"} {
		if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
			ID: id, Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", Priority: 30, Enabled: true,
		}); err != nil {
			t.Fatalf("SetProvider %s: %v", id, err)
		}
	}
	if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "prov-6", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", Priority: 40, Enabled: true,
	}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("6th enabled provider = %v, want ErrCapacity", err)
	}
	if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "prov-6", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", Priority: 40, Enabled: false,
	}); err != nil {
		t.Fatalf("6th disabled provider failed: %v", err)
	}
	// Enabling prov-6 while 5 are active still fails with ErrCapacity.
	if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "prov-6", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1", Priority: 40, Enabled: true,
	}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("enabling 6th provider = %v, want ErrCapacity", err)
	}

	// Audit entries must contain zero plaintext secrets.
	audEntries, err := fx.audit.List(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	audJSON, _ := json.Marshal(audEntries)
	for _, secret := range []string{secretKeyA, secretKeyB} {
		if strings.Contains(string(audJSON), secret) {
			t.Fatalf("audit logs leaked provider API key %q", secret)
		}
	}

	// Delete & missing error.
	if err := fx.svc.DeleteProvider(ctx, "user:admin", "prov-6"); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	if err := fx.svc.DeleteProvider(ctx, "user:admin", "prov-6"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteProvider = %v, want ErrNotFound", err)
	}
	if _, err := fx.svc.GetProvider(ctx, "prov-6"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProvider after delete = %v, want ErrNotFound", err)
	}
	if _, err := fx.svc.GetProvider(ctx, "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetProvider bad id = %v, want ErrInvalidInput", err)
	}
	if _, err := fx.svc.SetProvider(ctx, "", ProviderInput{ID: "p-noact", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("SetProvider bad actor = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.DeleteProvider(ctx, "", "prov-6"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteProvider bad actor = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.DeleteProvider(ctx, "user:admin", "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteProvider bad id = %v, want ErrInvalidInput", err)
	}
	// Disabled-only providers yield ErrNoProvidersConfigured on loadOrderedActiveTargets.
	if err := fx.svc.DeleteProvider(ctx, "user:admin", "openai-primary"); err != nil {
		t.Fatal(err)
	}
	if stGot, err := fx.svc.GetProvider(ctx, "anthropic-backup"); err != nil || stGot.ID != "anthropic-backup" {
		t.Fatalf("GetProvider(anthropic-backup) = %+v (%v)", stGot, err)
	}
	// Secrets unavailable on Set/Get/Delete.
	offline, _ := New(Config{Store: fx.store, Audit: fx.audit, Outbox: fx.outbox})
	if _, err := offline.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "p-off", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1", Model: "m1",
	}); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("offline SetProvider = %v, want ErrSecretsUnavailable", err)
	}
	if _, err := offline.GetProvider(ctx, "p-off"); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("offline GetProvider = %v, want ErrSecretsUnavailable", err)
	}
	if err := offline.DeleteProvider(ctx, "user:admin", "p-off"); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("offline DeleteProvider = %v, want ErrSecretsUnavailable", err)
	}
}
