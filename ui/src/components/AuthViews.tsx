import React, { useState } from "react";
import {
  type AuthSessionResponse,
  type PublicUser,
  type TOTPEnrollResponse,
  type TOTPVerifyResponse,
  requestApiV2,
} from "../api";

export interface SetupWizardProps {
  onSuccess: (user: PublicUser, csrfToken: string) => void;
}

export function FirstStartSetupWizard({ onSuccess }: SetupWizardProps): React.ReactElement {
  const [setupToken, setSetupToken] = useState("");
  const [adminUsername, setAdminUsername] = useState("admin");
  const [adminPassword, setAdminPassword] = useState("");
  const [operatorUsername, setOperatorUsername] = useState("");
  const [operatorPassword, setOperatorPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function handleSubmit(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const payload: Record<string, unknown> = {
        setup_token: setupToken.trim(),
        admin_username: adminUsername.trim(),
        admin_password: adminPassword,
      };
      if (operatorUsername.trim() !== "" || operatorPassword !== "") {
        payload.operator_username = operatorUsername.trim();
        payload.operator_password = operatorPassword;
      }
      const res = await requestApiV2<AuthSessionResponse>("/auth/setup", {
        method: "POST",
        body: payload,
      });
      setSetupToken("");
      setAdminPassword("");
      setOperatorPassword("");
      onSuccess(res.user, res.csrf_token);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="syn-auth-wrap">
      <form className="syn-card syn-auth-card" onSubmit={handleSubmit}>
        <div className="syn-brand">
          <span className="syn-dot" />
          <div>
            <h1 className="syn-title">Synapse Core — First-Start Setup</h1>
            <p className="syn-subtitle">
              Bootstrap the initial Argon2id administrator account using your one-time 0600 setup token.
            </p>
          </div>
        </div>
        <hr className="syn-field" />
        {error && <div className="syn-alert syn-alert-err">{error}</div>}
        <div className="syn-field">
          <label className="syn-label" htmlFor="setup-token">
            One-Time Setup Token (.synapse-setup.token)
          </label>
          <input
            id="setup-token"
            className="syn-input syn-mono"
            type="password"
            required
            autoComplete="off"
            value={setupToken}
            onChange={(e) => setSetupToken(e.target.value)}
            placeholder="syn_setup_..."
          />
        </div>
        <div className="syn-field">
          <label className="syn-label" htmlFor="admin-user">
            Admin Username
          </label>
          <input
            id="admin-user"
            className="syn-input"
            type="text"
            required
            value={adminUsername}
            onChange={(e) => setAdminUsername(e.target.value)}
          />
        </div>
        <div className="syn-field">
          <label className="syn-label" htmlFor="admin-pass">
            Admin Password (minimum 12 characters)
          </label>
          <input
            id="admin-pass"
            className="syn-input"
            type="password"
            required
            minLength={12}
            autoComplete="new-password"
            value={adminPassword}
            onChange={(e) => setAdminPassword(e.target.value)}
          />
        </div>
        <div className="syn-field">
          <label className="syn-label" htmlFor="op-user">
            Optional Read-Only Operator Username
          </label>
          <input
            id="op-user"
            className="syn-input"
            type="text"
            value={operatorUsername}
            onChange={(e) => setOperatorUsername(e.target.value)}
            placeholder="operator (optional)"
          />
        </div>
        {operatorUsername.trim() !== "" && (
          <div className="syn-field">
            <label className="syn-label" htmlFor="op-pass">
              Operator Password (minimum 12 characters)
            </label>
            <input
              id="op-pass"
              className="syn-input"
              type="password"
              minLength={12}
              autoComplete="new-password"
              value={operatorPassword}
              onChange={(e) => setOperatorPassword(e.target.value)}
            />
          </div>
        )}
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
          {busy ? "Initializing Vault & Admin..." : "Complete First-Start Setup"}
        </button>
      </form>
    </div>
  );
}

export interface LoginViewProps {
  onSuccess: (user: PublicUser, csrfToken: string) => void;
}

export function LoginView({ onSuccess }: LoginViewProps): React.ReactElement {
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [totpCode, setTotpCode] = useState("");
  const [recoveryCode, setRecoveryCode] = useState("");
  const [useRecovery, setUseRecovery] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function handleSubmit(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const res = await requestApiV2<AuthSessionResponse>("/auth/login", {
        method: "POST",
        body: {
          username: username.trim(),
          password,
          totp_code: useRecovery ? "" : totpCode.trim(),
          recovery_code: useRecovery ? recoveryCode.trim() : "",
        },
      });
      setPassword("");
      setTotpCode("");
      setRecoveryCode("");
      onSuccess(res.user, res.csrf_token);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="syn-auth-wrap">
      <form className="syn-card syn-auth-card" onSubmit={handleSubmit}>
        <div className="syn-brand">
          <span className="syn-dot" />
          <div>
            <h1 className="syn-title">Synapse Core Sign-In</h1>
            <p className="syn-subtitle">Authenticate via /api/v2 (__Host- session + CSRF + optional RFC 6238 TOTP).</p>
          </div>
        </div>
        <hr className="syn-field" />
        {error && <div className="syn-alert syn-alert-err">{error}</div>}
        <div className="syn-field">
          <label className="syn-label" htmlFor="login-user">
            Username
          </label>
          <input
            id="login-user"
            className="syn-input"
            type="text"
            required
            autoComplete="username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
          />
        </div>
        <div className="syn-field">
          <label className="syn-label" htmlFor="login-pass">
            Password
          </label>
          <input
            id="login-pass"
            className="syn-input"
            type="password"
            required
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
        </div>
        {!useRecovery ? (
          <div className="syn-field">
            <label className="syn-label" htmlFor="login-totp">
              6-Digit TOTP Code (if 2FA is enabled)
            </label>
            <input
              id="login-totp"
              className="syn-input syn-mono"
              type="text"
              inputMode="numeric"
              autoComplete="one-time-code"
              value={totpCode}
              onChange={(e) => setTotpCode(e.target.value)}
              placeholder="123456"
            />
          </div>
        ) : (
          <div className="syn-field">
            <label className="syn-label" htmlFor="login-recovery">
              Single-Use Recovery Code
            </label>
            <input
              id="login-recovery"
              className="syn-input syn-mono"
              type="text"
              autoComplete="off"
              value={recoveryCode}
              onChange={(e) => setRecoveryCode(e.target.value)}
              placeholder="XXXX-XXXX-XXXX"
            />
          </div>
        )}
        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy ? "Signing In..." : "Sign In"}
          </button>
          <button
            className="syn-btn"
            type="button"
            onClick={() => setUseRecovery((prev) => !prev)}
          >
            {useRecovery ? "Use TOTP Code" : "Use Recovery Code"}
          </button>
        </div>
      </form>
    </div>
  );
}

export interface TOTPCardProps {
  user: PublicUser;
  csrfToken: string;
  onRefreshAuth: () => Promise<void>;
}

export function TOTPManagementCard({ user, csrfToken, onRefreshAuth }: TOTPCardProps): React.ReactElement {
  const [pendingSecret, setPendingSecret] = useState<string | null>(null);
  const [otpauthURI, setOtpauthURI] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [disablePassword, setDisablePassword] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  async function handleEnroll(): Promise<void> {
    setError(null);
    setNotice(null);
    try {
      const res = await requestApiV2<TOTPEnrollResponse>("/auth/totp/enroll", {
        method: "POST",
        csrfToken,
        body: {},
      });
      setPendingSecret(res.secret);
      setOtpauthURI(res.otpauth_uri);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function handleActivate(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setError(null);
    try {
      const res = await requestApiV2<TOTPVerifyResponse>("/auth/totp/verify", {
        method: "POST",
        csrfToken,
        body: { code: code.trim() },
      });
      setRecoveryCodes(res.recovery_codes);
      setPendingSecret(null);
      setCode("");
      setNotice("RFC 6238 TOTP enabled. Save your 8 single-use recovery codes offline.");
      await onRefreshAuth();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function handleDisable(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setError(null);
    try {
      await requestApiV2<{ ok: boolean }>("/auth/totp/disable", {
        method: "POST",
        csrfToken,
        body: { password: disablePassword, code: code.trim() },
      });
      setDisablePassword("");
      setCode("");
      setRecoveryCodes(null);
      setNotice("TOTP two-factor authentication disabled.");
      await onRefreshAuth();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  return (
    <div className="syn-card">
      <div className="syn-section-head">
        <h2 className="syn-title">Vault-Encrypted TOTP Two-Factor Security</h2>
        <span className={user.totp_enabled ? "syn-badge syn-badge-ok" : "syn-badge"}>
          {user.totp_enabled ? "TOTP Active" : "TOTP Disabled"}
        </span>
      </div>
      {error && <div className="syn-alert syn-alert-err">{error}</div>}
      {notice && <div className="syn-alert syn-alert-ok">{notice}</div>}
      {recoveryCodes && (
        <div className="syn-alert">
          <strong>Single-Use Recovery Codes:</strong>
          <div className="syn-mono">{recoveryCodes.join(" · ")}</div>
        </div>
      )}
      {!user.totp_enabled && !pendingSecret && (
        <button className="syn-btn syn-btn-primary" type="button" onClick={handleEnroll}>
          Enroll RFC 6238 TOTP
        </button>
      )}
      {!user.totp_enabled && pendingSecret && (
        <form onSubmit={handleActivate}>
          <div className="syn-alert">
            <div>Base32 Secret: <span className="syn-mono">{pendingSecret}</span></div>
            {otpauthURI && <div className="syn-mono">{otpauthURI}</div>}
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="totp-verify-code">Confirm 6-Digit Code</label>
            <input
              id="totp-verify-code"
              className="syn-input syn-mono"
              type="text"
              required
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
          </div>
          <button className="syn-btn syn-btn-primary" type="submit">Activate TOTP</button>
        </form>
      )}
      {user.totp_enabled && (
        <form onSubmit={handleDisable}>
          <div className="syn-field">
            <label className="syn-label" htmlFor="totp-dis-pw">Current Password</label>
            <input
              id="totp-dis-pw"
              className="syn-input"
              type="password"
              required
              value={disablePassword}
              onChange={(e) => setDisablePassword(e.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="totp-dis-code">6-Digit TOTP Code</label>
            <input
              id="totp-dis-code"
              className="syn-input syn-mono"
              type="text"
              required
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
          </div>
          <button className="syn-btn" type="submit">Disable TOTP</button>
        </form>
      )}
    </div>
  );
}
