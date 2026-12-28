package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
)

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func serveAxonBinary(arch string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		candidates := []string{
			os.Getenv("SYNAPSE_AXON_BINARY_PATH"),
			fmt.Sprintf("/usr/local/bin/axon-linux-%s", arch),
			fmt.Sprintf("./bin/axon-linux-%s", arch),
			fmt.Sprintf("../../bin/axon-linux-%s", arch),
			"./bin/axon",
			"../../bin/axon",
		}
		for _, candidate := range candidates {
			if candidate == "" {
				continue
			}
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Size() > 0 {
				sum, sumErr := computeFileSHA256(candidate)
				if sumErr == nil && sum != "" {
					w.Header().Set("X-Synapse-SHA256", sum)
				}
				if r.URL.Query().Get("sha256") == "1" {
					if sum == "" {
						http.Error(w, "sha256 unavailable", http.StatusNotFound)
						return
					}
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					_, _ = fmt.Fprintf(w, "%s  axon\n", sum)
					return
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Disposition", "attachment; filename=\"axon\"")
				http.ServeFile(w, r, candidate)
				return
			}
		}
		if r.URL.Query().Get("sha256") == "1" {
			http.Error(w, "local binary checksum unavailable", http.StatusNotFound)
			return
		}
		ghReleaseURL := fmt.Sprintf("https://github.com/SolidStateNetwork/Synapse/releases/latest/download/axon-linux-%s", arch)
		http.Redirect(w, r, ghReleaseURL, http.StatusFound)
	}
}

func handleInstallScript(w http.ResponseWriter, r *http.Request) {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1:8081"
	}
	coreBaseURL := scheme + "://" + host

	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	script := strings.Replace(installScriptTemplate, "@@CORE_URL@@", coreBaseURL, -1)
	_, _ = w.Write([]byte(script))
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{
					"ok":    false,
					"error": fmt.Sprintf("internal gateway panic recovered: %v", rec),
				})
			}
		}()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

const maxSSHKnownHostsBytes = 4 * 1024 * 1024

func resolveAndValidateSSHKnownHosts() (string, error) {
	raw, ok := os.LookupEnv("SYNAPSE_SSH_KNOWN_HOSTS")
	if ok && raw != "" && strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("SYNAPSE_SSH_KNOWN_HOSTS must not be whitespace-only")
	}
	knownPath := strings.TrimSpace(raw)
	if knownPath == "" {
		rawDataDir, dataDirSet := os.LookupEnv("SYNAPSE_DATA_DIR")
		if dataDirSet && rawDataDir != "" && strings.TrimSpace(rawDataDir) == "" {
			return "", fmt.Errorf("SYNAPSE_DATA_DIR must not be whitespace-only")
		}
		dataDir := strings.TrimSpace(rawDataDir)
		if dataDir == "" {
			dataDir = "/var/lib/synapse"
		}
		knownPath = filepath.Join(dataDir, "ssh_known_hosts")
	}
	if !filepath.IsAbs(knownPath) {
		return "", fmt.Errorf("SSH known_hosts path must be absolute")
	}
	for _, r := range knownPath {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' || r == '"' || r == '\'' || r == '%' || r == '\\' || r == ',' {
			return "", fmt.Errorf("invalid characters in SSH known_hosts path")
		}
	}
	linfo, err := os.Lstat(knownPath)
	if err != nil {
		return "", fmt.Errorf("stat SSH known_hosts %s: %w", knownPath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return "", fmt.Errorf("SSH known_hosts %s must be a regular non-symlink file", knownPath)
	}
	if linfo.Size() <= 0 || linfo.Size() > maxSSHKnownHostsBytes {
		return "", fmt.Errorf("SSH known_hosts %s size out of bounds", knownPath)
	}
	f, err := os.Open(knownPath)
	if err != nil {
		return "", fmt.Errorf("open SSH known_hosts %s: %w", knownPath, err)
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) || finfo.Size() <= 0 || finfo.Size() > maxSSHKnownHostsBytes {
		return "", fmt.Errorf("SSH known_hosts %s changed during open", knownPath)
	}
	scanner := bufio.NewScanner(io.LimitReader(f, maxSSHKnownHostsBytes))
	hasEntry := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			hasEntry = true
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read SSH known_hosts %s: %w", knownPath, err)
	}
	if !hasEntry {
		return "", fmt.Errorf("SSH known_hosts %s contains no host key entries", knownPath)
	}
	return knownPath, nil
}

func validateSSHReverseHost(remoteHost string) bool {
	if remoteHost == "" || strings.HasPrefix(remoteHost, "-") {
		return false
	}
	for _, r := range remoteHost {
		if r <= 0x20 || r == 0x7f || r == '"' || r == '\'' || r == '%' || r == '\\' {
			return false
		}
	}
	return true
}

func validateTCPPortString(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	p, err := strconv.Atoi(raw)
	return err == nil && p >= 1 && p <= 65535
}

func isRegularNonSymlinkFile(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&os.ModeSymlink == 0 && st.Mode().IsRegular() && st.Size() > 0
}

// startSelfHealingMuscleTunnel optionally maintains an SSH reverse tunnel when SYNAPSE_SSH_REVERSE_HOST
// is explicitly configured in the environment. Disabled by default so no hardcoded hosts or connections exist.
func startSelfHealingMuscleTunnel(nodeHub *hub.Hub, localTunnelPort int) {
	runSelfHealingMuscleTunnelLoop(nodeHub, localTunnelPort, 0, time.Second)
}

func runSelfHealingMuscleTunnelLoop(nodeHub *hub.Hub, localTunnelPort int, maxCycles int, tickUnit time.Duration) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("[core-gateway] recovered panic in reverse tunnel supervisor: %v\n", r)
		}
	}()
	if os.Getenv("SYNAPSE_AUTO_SSH_TUNNEL") == "0" {
		return
	}
	remoteHost := strings.TrimSpace(os.Getenv("SYNAPSE_SSH_REVERSE_HOST"))
	if remoteHost == "" {
		return
	}
	if !validateSSHReverseHost(remoteHost) {
		fmt.Println("[core-gateway] refusing reverse SSH tunnel: invalid SYNAPSE_SSH_REVERSE_HOST")
		return
	}
	if _, err := resolveAndValidateSSHKnownHosts(); err != nil {
		fmt.Printf("[core-gateway] refusing reverse SSH tunnel (R20): %v\n", err)
		return
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return
	}
	var sshKeyPath string
	if rawKey, keySet := os.LookupEnv("SYNAPSE_SSH_KEY_PATH"); keySet && rawKey != "" {
		cand := strings.TrimSpace(rawKey)
		if cand == "" || strings.HasPrefix(cand, "-") || !validateSSHReverseHost(cand) || !isRegularNonSymlinkFile(cand) {
			fmt.Println("[core-gateway] refusing reverse SSH tunnel: invalid SYNAPSE_SSH_KEY_PATH")
			return
		}
		sshKeyPath = cand
	} else {
		for _, cand := range []string{
			filepath.Join(homeDir, ".ssh", "synapse_vps_ed25519"),
			filepath.Join(homeDir, ".ssh", "id_ed25519"),
		} {
			if isRegularNonSymlinkFile(cand) {
				sshKeyPath = cand
				break
			}
		}
	}
	if sshKeyPath == "" {
		return
	}

	defaultRemoteTunnel := "8443"
	defaultRemoteHTTP := "8081"
	if runtime.GOOS != "windows" {
		defaultRemoteTunnel = "9443"
		defaultRemoteHTTP = "9081"
	}
	remoteTunnelPort := getEnv("SYNAPSE_REMOTE_TUNNEL_PORT", defaultRemoteTunnel)
	remoteHTTPPort := getEnv("SYNAPSE_REMOTE_HTTP_PORT", defaultRemoteHTTP)
	if !validateTCPPortString(remoteTunnelPort) || !validateTCPPortString(remoteHTTPPort) {
		fmt.Println("[core-gateway] refusing reverse SSH tunnel: invalid remote port")
		return
	}

	var activeCmd *exec.Cmd
	var lastSpawn time.Time

	time.Sleep(2 * tickUnit)
	for cycle := 0; maxCycles <= 0 || cycle < maxCycles; cycle++ {
		nodes := nodeHub.ListNodes()
		hasOnline := false
		for _, n := range nodes {
			if n.Online {
				hasOnline = true
				break
			}
		}

		if hasOnline {
			time.Sleep(6 * tickUnit)
			continue
		}

		if activeCmd != nil && activeCmd.Process != nil && time.Since(lastSpawn) < 12*tickUnit {
			time.Sleep(2 * tickUnit)
			continue
		}

		if activeCmd != nil && activeCmd.Process != nil {
			_ = activeCmd.Process.Kill()
			_, _ = activeCmd.Process.Wait()
			activeCmd = nil
		}

		knownHostsPath, khErr := resolveAndValidateSSHKnownHosts()
		if khErr != nil {
			fmt.Printf("[core-gateway] aborting reverse SSH spawn (R20): %v\n", khErr)
			return
		}

		cleanScript := fmt.Sprintf("fuser -k %s/tcp %s/tcp 2>/dev/null || true", remoteTunnelPort, remoteHTTPPort)
		cleanCmd := exec.Command(
			"ssh",
			"-i", sshKeyPath,
			"-o", "IdentitiesOnly=yes",
			"-o", "StrictHostKeyChecking=yes",
			"-o", "UserKnownHostsFile="+knownHostsPath,
			"-o", "GlobalKnownHostsFile=/dev/null",
			"-o", "UpdateHostKeys=no",
			"-o", "VerifyHostKeyDNS=no",
			"-o", "BatchMode=yes",
			"-o", "ConnectTimeout=5",
			"--",
			remoteHost,
			cleanScript,
		)
		_ = cleanCmd.Run()

		tunnelCmd := exec.Command(
			"ssh",
			"-i", sshKeyPath,
			"-o", "IdentitiesOnly=yes",
			"-o", "StrictHostKeyChecking=yes",
			"-o", "UserKnownHostsFile="+knownHostsPath,
			"-o", "GlobalKnownHostsFile=/dev/null",
			"-o", "UpdateHostKeys=no",
			"-o", "VerifyHostKeyDNS=no",
			"-o", "BatchMode=yes",
			"-o", "ConnectTimeout=6",
			"-o", "ServerAliveInterval=10",
			"-o", "ServerAliveCountMax=2",
			"-o", "ExitOnForwardFailure=yes",
			"-N",
			"-R", fmt.Sprintf("%s:127.0.0.1:%d", remoteTunnelPort, localTunnelPort),
			"-R", fmt.Sprintf("%s:127.0.0.1:8081", remoteHTTPPort),
			"--",
			remoteHost,
		)
		if err := tunnelCmd.Start(); err == nil {
			activeCmd = tunnelCmd
			lastSpawn = time.Now()
			nodeHub.RecordEvent("mtls", remoteHost, fmt.Sprintf("Self-healing reverse tunnel spawned (%s -> 127.0.0.1:%d)", remoteTunnelPort, localTunnelPort), 0, nil)
			go func(c *exec.Cmd) {
				_ = c.Wait()
			}(tunnelCmd)
		}

		time.Sleep(4 * tickUnit)
	}
}
