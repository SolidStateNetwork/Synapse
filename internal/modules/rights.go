package modules

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

// ErrPermissionDenied indicates a module attempted an operation outside its Section 8 granted rights.
var ErrPermissionDenied = errors.New("modules: operation denied by module.v1 Section 8 capability policy")

var scrubbedEnvPrefixes = []string{
	"SYNAPSE_MASTER_KEY=",
	"SYNAPSE_OLD_MASTER_KEY=",
	"SYNAPSE_INTERNAL_TOKEN=",
	"SYNAPSE_WEBHOOK_SECRET=",
	"SYNAPSE_METRICS_TOKEN=",
	"SYNAPSE_JOIN_TOKEN=",
	modulecontract.ModuleTokenEnvVar + "=",
	modulecontract.ModuleVaultSubkeyEnvVar + "=",
}

// ScrubChildEnv strips Core master keys and internal control-plane secrets from a child module environment.
func ScrubChildEnv(parentEnv []string) []string {
	out := make([]string, 0, len(parentEnv))
	for _, kv := range parentEnv {
		blocked := false
		for _, prefix := range scrubbedEnvPrefixes {
			if strings.HasPrefix(kv, prefix) {
				blocked = true
				break
			}
		}
		if !blocked {
			out = append(out, kv)
		}
	}
	return out
}

// HasVaultSubkeyRight reports whether rights includes "vault:subkey:<moduleName>".
func HasVaultSubkeyRight(moduleName string, rights []string) bool {
	target := modulecontract.VaultSubkeyRightPrefix + strings.TrimSpace(moduleName)
	for _, r := range rights {
		if strings.TrimSpace(r) == target {
			return true
		}
	}
	return false
}

// ScopedVault restricts a module exclusively to its own HKDF-SHA256 subkeys and SQLite vault scope (Section 8).
type ScopedVault struct {
	vault         *vault.Vault
	moduleName    string
	vaultPermitted bool
}

// NewScopedVault wraps v so moduleName can access only "module:<moduleName>:*" subkeys when granted.
func NewScopedVault(v *vault.Vault, moduleName string, grantedRights []string) (*ScopedVault, error) {
	cleanName := strings.TrimSpace(moduleName)
	if v == nil || cleanName == "" {
		return nil, errors.New("modules: vault and moduleName are required")
	}
	return &ScopedVault{
		vault:          v,
		moduleName:     cleanName,
		vaultPermitted: HasVaultSubkeyRight(cleanName, grantedRights),
	}, nil
}

// DeriveSubkey derives a 32-byte HKDF-SHA256 subkey strictly domain-separated under "module:<name>:<slot>".
func (sv *ScopedVault) DeriveSubkey(slot string) ([]byte, error) {
	if !sv.vaultPermitted {
		return nil, fmt.Errorf("%w: module %q lacks %s%s", ErrPermissionDenied, sv.moduleName, modulecontract.VaultSubkeyRightPrefix, sv.moduleName)
	}
	cleanSlot := strings.TrimSpace(slot)
	if cleanSlot == "" {
		cleanSlot = "default"
	}
	if strings.ContainsAny(cleanSlot, ":/\\") {
		return nil, fmt.Errorf("%w: invalid subkey slot %q", ErrPermissionDenied, slot)
	}
	return sv.vault.DeriveSubkey("module:" + sv.moduleName + ":" + cleanSlot)
}

func (sv *ScopedVault) scopeAndPurpose() (string, string, error) {
	if !sv.vaultPermitted {
		return "", "", fmt.Errorf("%w: module %q lacks vault subkey capability", ErrPermissionDenied, sv.moduleName)
	}
	return "module:" + sv.moduleName, "module:" + sv.moduleName + ":kv", nil
}

// Set encrypts and stores a secret strictly inside the module's own Vault scope and purpose.
func (sv *ScopedVault) Set(ctx context.Context, key string, plaintext []byte) error {
	scope, purpose, err := sv.scopeAndPurpose()
	if err != nil {
		return err
	}
	return sv.vault.Set(ctx, purpose, scope, key, plaintext)
}

// Get reads and decrypts a secret strictly from the module's own Vault scope and purpose.
func (sv *ScopedVault) Get(ctx context.Context, key string) ([]byte, error) {
	scope, purpose, err := sv.scopeAndPurpose()
	if err != nil {
		return nil, err
	}
	return sv.vault.Get(ctx, purpose, scope, key)
}

// Delete deletes a secret strictly within the module's own Vault scope.
func (sv *ScopedVault) Delete(ctx context.Context, key string) error {
	scope, _, err := sv.scopeAndPurpose()
	if err != nil {
		return err
	}
	return sv.vault.Delete(ctx, scope, key)
}

// ListKeys lists secret keys strictly within the module's own Vault scope.
func (sv *ScopedVault) ListKeys(ctx context.Context) ([]string, error) {
	scope, _, err := sv.scopeAndPurpose()
	if err != nil {
		return nil, err
	}
	return sv.vault.ListKeys(ctx, scope)
}
