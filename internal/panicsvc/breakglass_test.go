package panicsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBreakGlassExportDrillAndSymlinkJail(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	sec := newMemSecrets()

	var forceSealFail, forceDrillFail, forceDrillBadResp bool
	caller := newHealthyCaller(func(_ context.Context, _, path string, in, out any) error {
		switch path {
		case "/v1/verify-totp":
			resp := out.(*TOTPVerifyResponse)
			resp.OK = true
			resp.Verified = true
			resp.MatchedStep = clk.Now().Unix() / TOTPStepSeconds
			resp.CheckedAt = stamp(clk.Now())
			return nil
		case "/v1/seal-breakglass-bundle":
			if forceSealFail {
				return errors.New("seal down")
			}
			req := in.(SealBreakGlassBundleRequest)
			resp := out.(*SealBreakGlassBundleResponse)
			if forceDrillBadResp {
				resp.OK = false
				return nil
			}
			resp.OK = true
			resp.SealedBreakGlassBundle = SealedBreakGlassBundle{
				Format:           BreakGlassBundleFormat,
				NodeID:           req.NodeID,
				KeyID:            req.KeyID,
				IssuedAt:         req.IssuedAt,
				ExpiresAt:        req.ExpiresAt,
				NonceBase64:      "AAAAAAAAAAAAAAAA",
				CiphertextBase64: "BBBBBBBBBBBBBBBBBBBBBB==",
				CiphertextSHA256: strings.Repeat("c", 64),
			}
			return nil
		case "/v1/verify-breakglass-drill":
			if forceDrillFail {
				return errors.New("drill down")
			}
			req := in.(VerifyBreakGlassDrillRequest)
			resp := out.(*VerifyBreakGlassDrillResponse)
			resp.OK = true
			resp.Verified = true
			resp.NodeID = req.Bundle.NodeID
			resp.EvaluatedAt = stamp(clk.Now())
			resp.DecryptOK = true
			resp.AIBlocked = true
			resp.LockdownVerified = true
			resp.ProtectedPortsPreserved = true
			resp.ReplayBlocked = true
			resp.ReleaseVerified = true
			resp.ActionChainValid = true
			resp.ActionCount = 4
			resp.FinalChainHash = strings.Repeat("d", 64)
			return nil
		default:
			return errors.New("unexpected path " + path)
		}
	})

	svc, st, _, _ := newTestService(t, caller, sec, nil, clk)

	// Check breakglassKeyID stays <= 64 chars even for 64-char nodeID.
	longID := strings.Repeat("a", 64)
	if kid := breakglassKeyID(longID); len(kid) > 64 || strings.Contains(kid, ":") {
		t.Fatalf("unexpected long breakglassKeyID: %q (len=%d)", kid, len(kid))
	}

	// R3 AI/MCP blocked on export & drill.
	if _, err := svc.ExportBreakGlassBundle(ctx, "ai:bot", "ai", "node-b", 0); !errors.Is(err, ErrAIActorForbidden) {
		t.Fatalf("AI ExportBreakGlassBundle = %v", err)
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "mcp:bot", "mcp", "node-b"); !errors.Is(err, ErrAIActorForbidden) {
		t.Fatalf("MCP RunBreakGlassDrill = %v", err)
	}

	// TTL validation.
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", time.Second); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("short TTL = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 100*24*time.Hour); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long TTL = %v, want ErrInvalidInput", err)
	}

	// Z5 module unavailable.
	caller.status = "stopped"
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline export = %v", err)
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "node-b"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline drill = %v", err)
	}
	caller.status = "healthy"

	// Missing active TOTP seed fails with ErrTOTPNotConfigured.
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrTOTPNotConfigured) {
		t.Fatalf("export without active totp = %v", err)
	}

	// Enroll & activate TOTP.
	enr, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-b", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-b", totpCodeAt(t, enr.SecretBase32, clk.Now())); err != nil {
		t.Fatal(err)
	}

	// Subkey derivation error.
	sec.keyErr = errors.New("hkdf fail")
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("subkey fail export = %v", err)
	}
	sec.keyErr = nil

	// Wrong subkey length rejected.
	origKey := sec.key
	sec.key = []byte("short")
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("short subkey export = %v", err)
	}
	sec.key = origKey

	// Seal RPC errors.
	forceSealFail = true
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("seal fail export = %v", err)
	}
	forceSealFail = false
	forceDrillBadResp = true
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("seal ok=false export = %v", err)
	}
	forceDrillBadResp = false

	// RunBreakGlassDrill auto-seals when bundle is absent on disk, persists drill, and emits event.
	rec, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "node-b")
	if err != nil || !rec.Verified || rec.ActionCount != 4 {
		t.Fatalf("auto-seal drill = %+v (%v)", rec, err)
	}
	bundlePath := filepath.Join(svc.dataDir, "panic", "node-b.breakglass.json")
	info, err := os.Lstat(bundlePath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 bundle at %s, info=%v err=%v", bundlePath, info, err)
	}
	dirInfo, err := os.Lstat(filepath.Dir(bundlePath))
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 panic dir, info=%v err=%v", dirInfo, err)
	}

	var drillEvents int
	_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicPanicDrillCompleted).Scan(&drillEvents)
	if drillEvents != 1 {
		t.Fatalf("expected 1 panic.drill.completed event, got %d", drillEvents)
	}

	// Drill RPC fail.
	forceDrillFail = true
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "node-b"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("drill rpc fail = %v", err)
	}
	forceDrillFail = false

	// Jail symlink tests.
	target := filepath.Join(t.TempDir(), "escape.json")
	if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(bundlePath)
	if err := os.Symlink(target, bundlePath); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "node-b"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink bundle read = %v, want ErrPathViolation", err)
	}
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink bundle write = %v, want ErrPathViolation", err)
	}
	_ = os.Remove(bundlePath)

	// Invalid JSON bundle rejected on read.
	if err := os.WriteFile(bundlePath, []byte(`{"unknown":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "node-b"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid json bundle = %v, want ErrInvalidInput", err)
	}
	// Oversized bundle rejected on read.
	if err := os.WriteFile(bundlePath, make([]byte, MaxBreakGlassBundleBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "node-b"); !errors.Is(err, ErrBundleTooLarge) {
		t.Fatalf("oversized bundle = %v, want ErrBundleTooLarge", err)
	}

	// Symlinked panic directory rejected.
	_ = os.RemoveAll(filepath.Dir(bundlePath))
	if err := os.Symlink(t.TempDir(), filepath.Dir(bundlePath)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "node-b", 0); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink panic dir write = %v, want ErrPathViolation", err)
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "node-b"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink panic dir read = %v, want ErrPathViolation", err)
	}

	// Symlinked DataDir rejected.
	realDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	origDir := svc.dataDir
	svc.dataDir = linkDir
	if _, err := svc.writeJailedBreakGlassBundle("node-b", SealedBreakGlassBundle{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink dataDir write = %v, want ErrPathViolation", err)
	}
	if _, _, err := svc.readJailedBreakGlassBundle("node-b"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink dataDir read = %v, want ErrPathViolation", err)
	}
	svc.dataDir = origDir
}
