package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !sameOriginOrAbsent(r) {
		writeError(w, http.StatusForbidden, "cross-origin setup blocked")
		return
	}
	var body struct {
		SetupToken       string `json:"setup_token"`
		Username         string `json:"username"`
		AdminUsername    string `json:"admin_username"`
		Password         string `json:"password"`
		AdminPassword    string `json:"admin_password"`
		OperatorUsername string `json:"operator_username"`
		OperatorPassword string `json:"operator_password"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	adminUser := strings.TrimSpace(body.AdminUsername)
	if adminUser == "" {
		adminUser = strings.TrimSpace(body.Username)
	}
	adminPass := body.AdminPassword
	if adminPass == "" {
		adminPass = body.Password
	}

	res, err := s.deps.Auth.SetupInitialAdmin(r.Context(), auth.SetupRequest{
		SetupToken:       body.SetupToken,
		AdminUsername:    adminUser,
		AdminPassword:    adminPass,
		OperatorUsername: body.OperatorUsername,
		OperatorPassword: body.OperatorPassword,
		IPAddress:        clientIPFromRequest(r),
		UserAgent:        r.UserAgent(),
	})
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrSetupTokenMissing):
			writeError(w, http.StatusUnauthorized, err.Error())
		case errors.Is(err, auth.ErrSetupForbidden):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, auth.ErrWeakPassword), errors.Is(err, auth.ErrInvalidUsername):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "setup failed")
		}
		return
	}

	http.SetCookie(w, auth.BuildSessionCookie(res.RawSessionToken, s.deps.Auth.SessionTTL()))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"user":       res.User,
		"csrf_token": res.CSRFToken,
		"expires_at": res.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !sameOriginOrAbsent(r) {
		writeError(w, http.StatusForbidden, "cross-origin login blocked")
		return
	}
	var body struct {
		Username     string `json:"username"`
		Password     string `json:"password"`
		TOTPCode     string `json:"totp_code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	res, err := s.deps.Auth.Login(r.Context(), auth.LoginRequest{
		Username:     body.Username,
		Password:     body.Password,
		TOTPCode:     body.TOTPCode,
		RecoveryCode: body.RecoveryCode,
		IPAddress:    clientIPFromRequest(r),
		UserAgent:    r.UserAgent(),
	})
	if err != nil {
		var rlErr *auth.RateLimitError
		switch {
		case errors.As(err, &rlErr):
			w.Header().Set("Retry-After", strconv.Itoa(rlErr.RetryAfterSec))
			writeError(w, http.StatusTooManyRequests, rlErr.Error())
		case errors.Is(err, auth.ErrSetupRequired):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, auth.ErrTOTPRequired), errors.Is(err, auth.ErrInvalidCredentials):
			writeError(w, http.StatusUnauthorized, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "login failed")
		}
		return
	}

	http.SetCookie(w, auth.BuildSessionCookie(res.RawSessionToken, s.deps.Auth.SessionTTL()))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"user":       res.User,
		"csrf_token": res.CSRFToken,
		"expires_at": res.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := s.deps.Auth.Logout(r.Context(), sess); err != nil {
		writeError(w, http.StatusInternalServerError, "logout failed")
		return
	}
	http.SetCookie(w, auth.BuildClearSessionCookie())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"user":       sess.User,
		"csrf_token": sess.CSRFToken,
		"expires_at": sess.Session.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleAuthTOTP(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, forcedAction string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Action       string `json:"action"`
		Code         string `json:"code"`
		Password     string `json:"password"`
		RecoveryCode string `json:"recovery_code"`
	}
	if forcedAction != "enroll" || (r.ContentLength > 0) {
		if err := decodeJSONBody(r, &body); err != nil && forcedAction != "enroll" {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
	}
	action := strings.ToLower(strings.TrimSpace(forcedAction))
	if action == "" {
		action = strings.ToLower(strings.TrimSpace(body.Action))
	}

	switch action {
	case "enroll":
		enrollment, err := s.deps.Auth.EnrollTOTP(r.Context(), sess)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "totp enrollment failed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"secret":      enrollment.Secret,
			"otpauth_uri": enrollment.OTPAuthURI,
		})
	case "verify", "activate":
		codes, err := s.deps.Auth.ActivateTOTP(r.Context(), sess, body.Code)
		if err != nil {
			if errors.Is(err, auth.ErrTOTPNotPending) {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"recovery_codes": codes,
		})
	case "disable":
		if err := s.deps.Auth.DisableTOTP(r.Context(), sess, body.Password, body.Code, body.RecoveryCode); err != nil {
			if errors.Is(err, auth.ErrTOTPNotEnabled) {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeError(w, http.StatusBadRequest, "unsupported totp action (expected enroll, verify, or disable)")
	}
}

func (s *Server) handleAuthCreateUser(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	created, err := s.deps.Auth.CreateUser(r.Context(), sess, body.Username, body.Password, body.Role)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrConflict):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, auth.ErrInvalidUsername), errors.Is(err, auth.ErrInvalidRole), errors.Is(err, auth.ErrWeakPassword):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "failed to create user")
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":   true,
		"user": created,
	})
}
