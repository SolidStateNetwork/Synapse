package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	InternalTokenEnvVar    = "SYNAPSE_INTERNAL_TOKEN"
	InternalTokenFilename  = ".synapse-internal.token"
	MinInternalTokenLength = 32
)

func validateInternalToken(raw, sourceLabel string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < MinInternalTokenLength {
		return "", fmt.Errorf(
			"invalid internal token from %s: length must be at least %d characters (got %d)",
			sourceLabel,
			MinInternalTokenLength,
			len(trimmed),
		)
	}
	return trimmed, nil
}

func resolveInternalToken(dataDir string) (string, error) {
	if rawEnv := strings.TrimSpace(os.Getenv(InternalTokenEnvVar)); rawEnv != "" {
		return validateInternalToken(rawEnv, InternalTokenEnvVar)
	}
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("dataDir is required to resolve internal token file")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("mkdir dataDir %s: %w", dataDir, err)
	}

	tokenPath := filepath.Join(dataDir, InternalTokenFilename)
	if rawBytes, err := os.ReadFile(tokenPath); err == nil {
		tok, valErr := validateInternalToken(string(rawBytes), tokenPath)
		if valErr != nil {
			return "", valErr
		}
		_ = os.Chmod(tokenPath, 0o600)
		return tok, nil
	}

	buf := make([]byte, 48)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random internal token: %w", err)
	}
	generated := base64.RawURLEncoding.EncodeToString(buf)

	f, err := os.OpenFile(tokenPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			racedBytes, readErr := os.ReadFile(tokenPath)
			if readErr != nil {
				return "", fmt.Errorf("read existing internal token %s: %w", tokenPath, readErr)
			}
			return validateInternalToken(string(racedBytes), tokenPath)
		}
		return "", fmt.Errorf("create internal token %s: %w", tokenPath, err)
	}
	_, writeErr := f.WriteString(generated + "\n")
	closeErr := f.Close()
	if writeErr != nil {
		return "", fmt.Errorf("write internal token %s: %w", tokenPath, writeErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("close internal token %s: %w", tokenPath, closeErr)
	}
	_ = os.Chmod(tokenPath, 0o600)
	log.Printf("[core-gateway] generated internal control-plane token at %s (mode 0600)", tokenPath)
	return generated, nil
}

func constantTimeTokenEqual(expected, candidate string) bool {
	if expected == "" || candidate == "" {
		return false
	}
	expHash := sha256.Sum256([]byte(expected))
	candHash := sha256.Sum256([]byte(candidate))
	hashMatch := subtle.ConstantTimeCompare(expHash[:], candHash[:])
	lenMatch := subtle.ConstantTimeEq(int32(len(expected)), int32(len(candidate)))
	return (hashMatch & lenMatch) == 1
}

func extractBearerOrHeaderToken(r *http.Request, headerName string) string {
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
		candidate := extractBearerOrHeaderToken(r, "X-Synapse-Internal-Token")
		if !constantTimeTokenEqual(expectedToken, candidate) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":    false,
				"error": "unauthorized: valid internal control-plane token required",
			})
			return
		}
		next(w, r)
	}
}
