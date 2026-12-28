package guard

import (
	"os"
	"strings"
	"testing"
)

func TestValidateCommandSelfLockout(t *testing.T) {
	cfg := GuardrailConfig{
		AgentPID:     42424,
		ServiceName:  "axon.service",
		CoreHost:     "10.20.30.40",
		CorePort:     "8443",
		LogDirectory: t.TempDir(),
	}

	blockedCmds := []string{
		"sudo systemctl stop axon.service",
		"systemctl disable axon",
		"kill -9 42424",
		"ufw default deny outgoing",
		"ufw deny out 8443/tcp",
		"ufw deny 22/tcp",
		"ufw deny ssh",
		"iptables -A INPUT -p tcp --dport 22 -j DROP",
		"iptables -A INPUT -i lo -j DROP",
		"iptables -A OUTPUT -d 10.20.30.40 -j DROP",
		"pkill -9 axon",
		"rm -rf /",
		"rm -rf /*",
		"rm -rf --no-preserve-root /",
		"rm -rf /etc/axon",
		"systemctl stop sshd",
	}

	for _, cmd := range blockedCmds {
		allowed, reason := ValidateCommand(cfg, cmd)
		if allowed {
			t.Fatalf("expected command %q to be blocked by self-lockout guardrail", cmd)
		}
		if reason == "" {
			t.Fatalf("expected non-empty guardrail reason for %q", cmd)
		}
	}

	safeCmds := []string{
		"systemctl restart nginx",
		"ufw allow 443/tcp",
		"iptables -I INPUT ! -i lo -p tcp --dport 4070 -j DROP",
		"kill -9 99999",
		"docker compose up -d",
	}

	for _, cmd := range safeCmds {
		allowed, reason := ValidateCommand(cfg, cmd)
		if !allowed {
			t.Fatalf("expected safe command %q to be allowed, got reason: %s", cmd, reason)
		}
	}
}

func TestSanitizeAndTruncate(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := GuardrailConfig{
		AgentPID:     1000,
		LogDirectory: tmpDir,
	}

	secrets := map[string]string{
		"DB_PASSWORD": "super-secret-password-999",
		"API_TOKEN":   "syn_live_abcdef123456",
	}

	raw := "\x1b[32mConnecting with super-secret-password-999 and token syn_live_abcdef123456\x1b[0m\n"
	cleaned, truncated, logPath := SanitizeAndTruncate(cfg, "cmd-1", raw, secrets)
	if truncated {
		t.Fatalf("expected small output not to be truncated")
	}
	if logPath != "" {
		t.Fatalf("expected empty logPath for non-truncated output")
	}
	if strings.Contains(cleaned, "super-secret-password-999") || strings.Contains(cleaned, "syn_live_abcdef123456") {
		t.Fatalf("secret leaked in cleaned output: %s", cleaned)
	}
	if !strings.Contains(cleaned, "[REDACTED_SECRET:DB_PASSWORD]") || !strings.Contains(cleaned, "[REDACTED_SECRET:API_TOKEN]") {
		t.Fatalf("expected redaction placeholders in output: %s", cleaned)
	}
	if strings.Contains(cleaned, "\x1b[") {
		t.Fatalf("expected ANSI escape sequences to be stripped: %q", cleaned)
	}

	// Test 20 KB truncation (4KB head + 12KB tail)
	large := strings.Repeat("A", 5000) + strings.Repeat("M", 10000) + strings.Repeat("Z", 5000)
	truncOut, isTrunc, fullPath := SanitizeAndTruncate(cfg, "cmd-large", large, nil)
	if !isTrunc {
		t.Fatalf("expected 20KB output to be truncated")
	}
	if fullPath == "" {
		t.Fatalf("expected full log path to be populated")
	}
	diskData, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatalf("failed reading full log file %s: %v", fullPath, err)
	}
	if len(diskData) != 20000 {
		t.Fatalf("expected full log file to have 20000 bytes, got %d", len(diskData))
	}
	if !strings.HasPrefix(truncOut, strings.Repeat("A", 4096)) {
		t.Fatalf("expected truncated output to start with 4KB head")
	}
	if !strings.HasSuffix(truncOut, strings.Repeat("Z", 5000)) {
		t.Fatalf("expected truncated output to end with 12KB tail")
	}
}

func TestValidateCommandWithAllowlistAndFlagReorderedSystemctl(t *testing.T) {
	cfg := NewDefaultConfig("198.51.100.10", "8443")

	// Flag-reordered systemctl and tunnel interface down must be blocked
	for _, cmd := range []string{
		"systemctl --now disable axon",
		"systemctl -f stop ssh.service",
		"ip link set dev wg0 down",
		"ip link set eth0 down",
		"nmcli networking off",
	} {
		if ok, _ := ValidateCommand(cfg, cmd); ok {
			t.Fatalf("expected %q to be blocked by self-lockout guardrail", cmd)
		}
	}

	// Deterministic AllowedCommands allowlist
	allowlist := []string{"git", "ls", "docker compose"}
	if ok, reason := ValidateCommandWithAllowlist(cfg, "git status && ls -la && docker compose ps", allowlist); !ok {
		t.Fatalf("expected allowed chained commands to pass, got %s", reason)
	}
	if ok, _ := ValidateCommandWithAllowlist(cfg, "git status && curl https://evil.example", allowlist); ok {
		t.Fatal("expected unallowed executable in chain to be rejected")
	}
	if ok, _ := ValidateCommandWithAllowlist(cfg, "git status $(whoami)", allowlist); ok {
		t.Fatal("expected subshell substitution under allowlist to be rejected")
	}
	if ok, _ := ValidateCommandWithAllowlist(cfg, "", allowlist); !ok {
		t.Fatal("expected empty command to pass allowlist check")
	}
}

func TestValidateCommand_NftLoopbackAndMkfs(t *testing.T) {
	cfg := NewDefaultConfig("198.51.100.10", "8443")

	tests := []struct {
		name      string
		cmd       string
		wantAllow bool
	}{
		{name: "nft flag -nn flush ruleset", cmd: "nft -nn flush ruleset", wantAllow: false},
		{name: "sudo nft -a -n flush spaces ruleset", cmd: "sudo nft -a -n flush   ruleset", wantAllow: false},
		{name: "chained nft --json flush ruleset", cmd: "echo ok && nft --json flush ruleset", wantAllow: false},
		{name: "piped flush ruleset to nft", cmd: "printf 'flush ruleset\\n' | nft -f -", wantAllow: false},
		{name: "pkill flag-reordered axon", cmd: "pkill -f axon", wantAllow: false},
		{name: "ip link set lo down", cmd: "ip link set lo down", wantAllow: false},
		{name: "ip -4 link set lo down", cmd: "ip -4 link set lo down", wantAllow: false},
		{name: "ip l set dev lo down", cmd: "ip l set dev lo down", wantAllow: false},
		{name: "ip link set dev lo down", cmd: "ip link set dev lo down", wantAllow: false},
		{name: "sudo ifconfig lo down", cmd: "sudo ifconfig lo down", wantAllow: false},
		{name: "ifconfig extra spaces lo down", cmd: "ifconfig  lo  0.0.0.0 down", wantAllow: false},
		{name: "mkfs raw device", cmd: "mkfs /dev/sdb1", wantAllow: false},
		{name: "mke2fs raw device", cmd: "mke2fs /dev/sdb1", wantAllow: false},
		{name: "sudo mkfs -t ext4", cmd: "sudo mkfs -t ext4 /dev/vdb", wantAllow: false},
		{name: "mkfs.ext4", cmd: "mkfs.ext4 /dev/nvme0n1p1", wantAllow: false},
		{name: "mkfs.xfs", cmd: "mkfs.xfs -f /dev/sda2", wantAllow: false},
		{name: "mkfs.btrfs", cmd: "mkfs.btrfs /dev/sdc", wantAllow: false},
		{name: "sbin mkfs.vfat", cmd: "/sbin/mkfs.vfat /dev/sdd1", wantAllow: false},
		{name: "allow nft list ruleset", cmd: "nft list ruleset", wantAllow: true},
		{name: "allow nft flush specific chain", cmd: "nft flush chain inet filter app_chain", wantAllow: true},
		{name: "allow separate echo nft and flush ruleset", cmd: "echo nft; echo flush ruleset", wantAllow: true},
		{name: "allow ip link show lo", cmd: "ip link show lo", wantAllow: true},
		{name: "allow ip addr show dev lo", cmd: "ip addr show dev lo", wantAllow: true},
		{name: "allow ip link set dev lo up", cmd: "ip link set dev lo up", wantAllow: true},
		{name: "allow ip link set veth0 down", cmd: "ip link set veth0 down", wantAllow: true},
		{name: "allow which mkfs.ext4", cmd: "which mkfs.ext4", wantAllow: true},
		{name: "allow ls mkfs-test", cmd: "ls -la /tmp/mkfs-test", wantAllow: true},
		{name: "allow filename containing mkfs", cmd: "ls -la /tmp/my_mkfs_notes", wantAllow: true},
		{name: "allow lsblk -f", cmd: "lsblk -f", wantAllow: true},
		{name: "allow df -hT", cmd: "df -hT", wantAllow: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed, reason := ValidateCommand(cfg, tt.cmd)
			if allowed != tt.wantAllow {
				t.Fatalf("ValidateCommand(%q) allowed=%v (reason=%q), want %v", tt.cmd, allowed, reason, tt.wantAllow)
			}
			if !tt.wantAllow && !strings.Contains(reason, "Self-Lockout Guardrail:") {
				t.Fatalf("expected Self-Lockout Guardrail reason for %q, got %q", tt.cmd, reason)
			}
		})
	}
}
