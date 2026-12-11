package install

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
)

// Runner abstracts privilege checks, user lookups, chown, and OS command execution for rootless testing.
type Runner interface {
	EUID() int
	LookPath(file string) (string, error)
	UserExists(username string) bool
	LookupUIDGID(username string) (uid int, gid int, err error)
	Chown(path string, uid, gid int) error
	SystemdActive() bool
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// OSRunner implements Runner against the live operating system.
type OSRunner struct{}

// EUID returns the effective user ID of the current process.
func (OSRunner) EUID() int { return os.Geteuid() }

// LookPath searches PATH for an executable binary.
func (OSRunner) LookPath(file string) (string, error) { return exec.LookPath(file) }

// UserExists reports whether username exists in the system user database.
func (OSRunner) UserExists(username string) bool {
	_, err := user.Lookup(username)
	return err == nil
}

// LookupUIDGID resolves numeric UID and GID for username.
func (OSRunner) LookupUIDGID(username string) (int, int, error) {
	u, err := user.Lookup(username)
	if err != nil {
		return 0, 0, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return 0, 0, err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return 0, 0, err
	}
	return uid, gid, nil
}

// Chown changes numeric ownership of path.
func (OSRunner) Chown(path string, uid, gid int) error { return os.Chown(path, uid, gid) }

// SystemdActive reports whether /run/systemd/system exists on the current host.
func (OSRunner) SystemdActive() bool {
	info, err := os.Stat("/run/systemd/system")
	return err == nil && info.IsDir()
}

// Run executes an external command and returns combined stdout/stderr output.
func (OSRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// RenderSystemdUnit renders the hardened synapse.service systemd unit (ADR-025).
func RenderSystemdUnit(binaryPath string) string {
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		bin = DefaultBinaryPath
	}
	return fmt.Sprintf(`[Unit]
Description=Synapse Single-Binary Infrastructure Control Plane
Documentation=https://github.com/SolidStateNetwork/Synapse
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=synapse
Group=synapse
WorkingDirectory=/var/lib/synapse
EnvironmentFile=-/etc/synapse/synapse.env
ExecStart=%s
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/var/lib/synapse

[Install]
WantedBy=multi-user.target
`, bin)
}

// RenderDefaultEnvFile renders non-secret default runtime settings for /etc/synapse/synapse.env.
func RenderDefaultEnvFile(listenAddr string) string {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		addr = DefaultListenAddr
	}
	return fmt.Sprintf(`# Synapse Core runtime configuration (non-secret; Vault master key is auto-managed in /var/lib/synapse)
SYNAPSE_DATA_DIR=/var/lib/synapse
SYNAPSE_CORE_HTTP_ADDR=%s
SYNAPSE_ENABLED_MODULES=echo
`, addr)
}
