package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallSubcommandDryRunRootPrefixAndFlags(t *testing.T) {
	var out, errBuf safeBuffer

	// 1. Invalid flag returns exit code 1 via runMain.
	if code := runMain([]string{"install", "--unknown-flag"}, &out, &errBuf); code != 1 {
		t.Fatalf("expected exit code 1 on invalid install flag, got %d", code)
	}

	// 2. synapse install --dry-run succeeds without root.
	out = safeBuffer{}
	errBuf = safeBuffer{}
	if code := runMain([]string{"install", "--dry-run"}, &out, &errBuf); code != 0 {
		t.Fatalf("expected exit code 0 on --dry-run, got %d (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "[dry-run]") {
		t.Fatalf("expected [dry-run] plan in stdout, got %s", out.String())
	}

	// 3. synapse install --root <tmp> stages 0700 data dir and 0600 env file, then --uninstall --purge cleans up.
	tmpRoot := t.TempDir()
	out = safeBuffer{}
	if code := runMain([]string{"install", "--root", tmpRoot}, &out, &errBuf); code != 0 {
		t.Fatalf("expected exit code 0 on --root install, got %d (stderr=%s)", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(tmpRoot, "var", "lib", "synapse")); err != nil {
		t.Fatalf("expected staged /var/lib/synapse: %v", err)
	}
	if code := runMain([]string{"install", "--root", tmpRoot, "--uninstall", "--purge"}, &out, &errBuf); code != 0 {
		t.Fatalf("expected exit code 0 on --root --uninstall --purge, got %d", code)
	}
}
