package gatewayembed

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ValidateInternalToken checks that raw meets the R15 minimum length, upper bound,
// and printable non-whitespace ASCII requirements.
func ValidateInternalToken(raw, sourceLabel string) (string, error) {
	if len(raw) < MinInternalTokenLength {
		return "", fmt.Errorf("gatewayembed: invalid internal token from %s: length must be at least %d bytes", sourceLabel, MinInternalTokenLength)
	}
	if len(raw) > MaxTokenBytes {
		return "", fmt.Errorf("gatewayembed: invalid internal token from %s: length exceeds %d bytes", sourceLabel, MaxTokenBytes)
	}
	if !isPrintableNoWS(raw) {
		return "", fmt.Errorf("gatewayembed: invalid internal token from %s: must be printable non-whitespace ASCII", sourceLabel)
	}
	if isForeignTokenPrefix(raw) {
		return "", fmt.Errorf("gatewayembed: invalid internal token from %s: reserved token prefix rejected", sourceLabel)
	}
	return raw, nil
}

// ResolveOrCreateInternalToken resolves SYNAPSE_INTERNAL_TOKEN from the environment
// (failing closed on invalid/whitespace values) or loads/creates the 0600
// .synapse-internal.token file inside dataDir via os.OpenRoot.
func ResolveOrCreateInternalToken(dataDir string) (string, error) {
	if rawEnv, set := os.LookupEnv(InternalTokenEnvVar); set {
		if rawEnv != "" {
			return ValidateInternalToken(rawEnv, InternalTokenEnvVar)
		}
	}
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return "", errors.New("gatewayembed: dataDir is required to resolve internal token file")
	}
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return "", fmt.Errorf("gatewayembed: create dataDir: %w", err)
	}
	dirInfo, err := os.Lstat(cleanDir)
	if err != nil {
		return "", fmt.Errorf("gatewayembed: stat dataDir: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return "", errors.New("gatewayembed: dataDir must be a non-symlink directory")
	}
	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		return "", fmt.Errorf("gatewayembed: open dataDir root: %w", err)
	}
	defer root.Close()

	if tok, ok, err := readExistingTokenFile(root); err != nil {
		return "", err
	} else if ok {
		return tok, nil
	}

	buf := make([]byte, 48)
	defer clear(buf)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("gatewayembed: generate random internal token: %w", err)
	}
	generated := base64.RawURLEncoding.EncodeToString(buf)

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("gatewayembed: generate temp token suffix: %w", err)
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		return "", fmt.Errorf("gatewayembed: stat dataDir root: %w", err)
	}
	curDirInfo, err := os.Lstat(cleanDir)
	if err != nil || curDirInfo.Mode()&os.ModeSymlink != 0 || !curDirInfo.IsDir() || !os.SameFile(dirInfo, rootInfo) || !os.SameFile(curDirInfo, rootInfo) {
		return "", errors.New("gatewayembed: dataDir identity changed")
	}

	tmpName := InternalTokenFilename + ".tmp." + hex.EncodeToString(suffix[:])
	f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("gatewayembed: create temp internal token file: %w", err)
	}
	defer func() { _ = root.Remove(tmpName) }()

	_, writeErr := f.WriteString(generated + "\n")
	syncErr := f.Sync()
	chmodErr := f.Chmod(0o600)
	tmpStat, statErr := f.Stat()
	closeErr := f.Close()
	if writeErr != nil {
		return "", fmt.Errorf("gatewayembed: write internal token file: %w", writeErr)
	}
	if syncErr != nil {
		return "", fmt.Errorf("gatewayembed: sync internal token file: %w", syncErr)
	}
	if chmodErr != nil {
		return "", fmt.Errorf("gatewayembed: chmod internal token file: %w", chmodErr)
	}
	if statErr != nil {
		return "", fmt.Errorf("gatewayembed: stat temp internal token file: %w", statErr)
	}
	if !tmpStat.Mode().IsRegular() || tmpStat.Mode().Perm()&0o077 != 0 {
		return "", errors.New("gatewayembed: temp internal token file must be regular 0600")
	}
	if closeErr != nil {
		return "", fmt.Errorf("gatewayembed: close internal token file: %w", closeErr)
	}

	tmpLstat, err := root.Lstat(tmpName)
	if err != nil || tmpLstat.Mode()&os.ModeSymlink != 0 || !tmpLstat.Mode().IsRegular() || !os.SameFile(tmpStat, tmpLstat) {
		return "", errors.New("gatewayembed: temp internal token file identity changed")
	}

	// Publish atomically and exclusively via root.Link (never os.Rename, which overwrites a concurrent winner).
	if err := root.Link(tmpName, InternalTokenFilename); err != nil {
		if errors.Is(err, os.ErrExist) {
			tok, ok, readErr := readExistingTokenFile(root)
			if readErr != nil {
				return "", readErr
			}
			if !ok {
				return "", errors.New("gatewayembed: concurrent internal token file disappeared")
			}
			return tok, nil
		}
		return "", fmt.Errorf("gatewayembed: publish internal token file: %w", err)
	}
	if dirFD, err := root.Open("."); err == nil {
		_ = dirFD.Sync()
		_ = dirFD.Close()
	}
	return generated, nil
}

func readExistingTokenFile(root *os.Root) (string, bool, error) {
	info, err := root.Lstat(InternalTokenFilename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("gatewayembed: lstat internal token file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", false, errors.New("gatewayembed: internal token file must be a regular non-symlink file")
	}
	f, err := root.Open(InternalTokenFilename)
	if err != nil {
		return "", false, fmt.Errorf("gatewayembed: open internal token file: %w", err)
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(info, st) {
		return "", false, errors.New("gatewayembed: internal token file changed to non-regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxTokenBytes+2))
	defer clear(raw)
	if err != nil {
		return "", false, fmt.Errorf("gatewayembed: read internal token file: %w", err)
	}
	trimmed := strings.TrimRight(string(raw), "\r\n")
	tok, err := ValidateInternalToken(trimmed, InternalTokenFilename)
	if err != nil {
		return "", false, err
	}
	_ = f.Chmod(0o600)
	stAfter, err := f.Stat()
	if err != nil || !stAfter.Mode().IsRegular() || stAfter.Mode().Perm()&0o077 != 0 {
		return "", false, errors.New("gatewayembed: internal token file must be strictly 0600")
	}
	return tok, true, nil
}

func validatePKIPaths(dataDir string) error {
	cleanDir := strings.TrimSpace(dataDir)
	dirInfo, err := os.Lstat(cleanDir)
	if err != nil {
		return fmt.Errorf("gatewayembed: lstat dataDir: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return errors.New("gatewayembed: dataDir must be a non-symlink directory")
	}
	pkiDir := filepath.Join(cleanDir, "pki")
	if info, err := os.Lstat(pkiDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("gatewayembed: pki directory must not be a symlink or regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gatewayembed: lstat pki dir: %w", err)
	}

	regularFiles := []string{
		filepath.Join(pkiDir, "ca.crt"),
		filepath.Join(pkiDir, "ca.key"),
		filepath.Join(pkiDir, "CRL.json"),
		filepath.Join(cleanDir, "CRL.json"),
	}
	for _, p := range regularFiles {
		info, err := os.Lstat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("gatewayembed: lstat pki file: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("gatewayembed: pki/CRL file must be a regular non-symlink file")
		}
	}
	return nil
}

func isForeignTokenPrefix(tok string) bool {
	for _, prefix := range []string{"syn_sess_", "syn_mcp_", "syn_join_", "syn_setup_"} {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

func constantTimeTokenEqual(expected, candidate string) bool {
	if expected == "" || candidate == "" {
		return false
	}
	if len(expected) > MaxTokenBytes || len(candidate) > MaxTokenBytes {
		return false
	}
	expHash := sha256.Sum256([]byte(expected))
	candHash := sha256.Sum256([]byte(candidate))
	hashMatch := subtle.ConstantTimeCompare(expHash[:], candHash[:])
	lenMatch := subtle.ConstantTimeEq(int32(len(expected)), int32(len(candidate)))
	return (hashMatch & lenMatch) == 1
}

func extractHeaderOrBearerToken(r *http.Request, headerName string) string {
	if headerName != "" {
		if v := strings.TrimSpace(r.Header.Get(headerName)); v != "" {
			return v
		}
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) > 7 && strings.EqualFold(authHdr[:7], "Bearer ") {
		return strings.TrimSpace(authHdr[7:])
	}
	return ""
}

func requireInternalAuth(expectedToken string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		candidate := extractHeaderOrBearerToken(r, internalTokenHeader)
		if isForeignTokenPrefix(candidate) || !constantTimeTokenEqual(expectedToken, candidate) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":    false,
				"error": "unauthorized",
			})
			return
		}
		next(w, r)
	}
}
