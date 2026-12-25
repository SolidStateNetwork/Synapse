package stage6svc

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCreateCustomCartridgeMultiProjectScrubAndCleanRoom(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	const otherSecret = "OtherProjSuperSecret42"
	if err := h.secrets.Set(ctx, VaultPurposeProjectSecrets, "proj-other", "DB_PASS", []byte(otherSecret)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SetProjectVisibility(ctx, "admin", "proj-other", "private"); err != nil {
		t.Fatal(err)
	}

	info, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{
		ID:      "multi-scrub-rule",
		Content: "# Rule\nsecret=" + otherSecret + "\n",
	})
	if err != nil {
		t.Fatalf("CreateCustomCartridge failed: %v", err)
	}
	if strings.Contains(info.Content, otherSecret) {
		t.Fatalf("expected secret from non-default project scrubbed, got %q", info.Content)
	}

	// Switching any project to public enforces Clean-Room Guard on global custom cartridges.
	if _, err := h.svc.SetProjectVisibility(ctx, "admin", "proj-other", "public"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{
		ID:      "dirty-public-rule",
		Content: "# Rule\nserver at 10.1.2.3\n",
	}); !errors.Is(err, ErrCleanRoomViolation) {
		t.Fatalf("expected ErrCleanRoomViolation when governed project is public, got %v", err)
	}
}
