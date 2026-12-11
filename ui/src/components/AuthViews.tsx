import React, { useState } from "react";
import {
  type AuthSessionResponse,
  type PublicUser,
  type TOTPEnrollResponse,
  type TOTPVerifyResponse,
  requestApiV2,
} from "../api";
import { type TranslationKey, useI18n } from "../i18n";
import { LanguageSwitcher } from "../i18n/LanguageSwitcher";

export interface SetupWizardProps {
  onSuccess: (user: PublicUser, csrfToken: string) => void;
}

export function FirstStartSetupWizard({ onSuccess }: SetupWizardProps): React.ReactElement {
  const { t, localizeError } = useI18n();
  const [setupToken, setSetupToken] = useState("");
  const [adminUsername, setAdminUsername] = useState("admin");
  const [adminPassword, setAdminPassword] = useState("");
  const [operatorUsername, setOperatorUsername] = useState("");
  const [operatorPassword, setOperatorPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [rawError, setRawError] = useState<unknown>(null);

  async function handleSubmit(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setBusy(true);
    setRawError(null);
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
      setRawError(err);
    } finally {
      setBusy(false);
    }
  }

  const errorMessage = rawError !== null ? localizeError(rawError) : null;

  return (
    <div className="syn-auth-wrap">
      <form className="syn-card syn-auth-card" onSubmit={handleSubmit}>
        <div className="syn-auth-head">
          <div className="syn-brand">
            <span className="syn-dot" />
            <div>
              <h1 className="syn-title">{t("setup.title")}</h1>
              <p className="syn-subtitle">{t("setup.subtitle")}</p>
            </div>
          </div>
          <LanguageSwitcher />
        </div>
        <hr className="syn-field" />
        {errorMessage ? <div className="syn-alert syn-alert-err">{errorMessage}</div> : null}
        <div className="syn-field">
          <label className="syn-label" htmlFor="setup-token">
            {t("setup.token_label")}
          </label>
          <input
            id="setup-token"
            className="syn-input syn-mono"
            type="password"
            required
            autoComplete="off"
            value={setupToken}
            onChange={(e) => setSetupToken(e.target.value)}
            placeholder={t("setup.token_placeholder")}
          />
        </div>
        <div className="syn-field">
          <label className="syn-label" htmlFor="admin-user">
            {t("setup.admin_user_label")}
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
            {t("setup.admin_pass_label")}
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
            {t("setup.operator_user_label")}
          </label>
          <input
            id="op-user"
            className="syn-input"
            type="text"
            value={operatorUsername}
            onChange={(e) => setOperatorUsername(e.target.value)}
            placeholder={t("setup.operator_user_placeholder")}
          />
        </div>
        {operatorUsername.trim() !== "" ? (
          <div className="syn-field">
            <label className="syn-label" htmlFor="op-pass">
              {t("setup.operator_pass_label")}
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
        ) : null}
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
          {busy ? t("setup.submitting") : t("setup.submit")}
        </button>
      </form>
    </div>
  );
}

export interface LoginViewProps {
  onSuccess: (user: PublicUser, csrfToken: string) => void;
}

export function LoginView({ onSuccess }: LoginViewProps): React.ReactElement {
  const { t, localizeError } = useI18n();
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [totpCode, setTotpCode] = useState("");
  const [recoveryCode, setRecoveryCode] = useState("");
  const [useRecovery, setUseRecovery] = useState(false);
  const [busy, setBusy] = useState(false);
  const [rawError, setRawError] = useState<unknown>(null);

  async function handleSubmit(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setBusy(true);
    setRawError(null);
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
      setRawError(err);
    } finally {
      setBusy(false);
    }
  }

  const errorMessage = rawError !== null ? localizeError(rawError) : null;

  return (
    <div className="syn-auth-wrap">
      <form className="syn-card syn-auth-card" onSubmit={handleSubmit}>
        <div className="syn-auth-head">
          <div className="syn-brand">
            <span className="syn-dot" />
            <div>
              <h1 className="syn-title">{t("login.title")}</h1>
              <p className="syn-subtitle">{t("login.subtitle")}</p>
            </div>
          </div>
          <LanguageSwitcher />
        </div>
        <hr className="syn-field" />
        {errorMessage ? <div className="syn-alert syn-alert-err">{errorMessage}</div> : null}
        <div className="syn-field">
          <label className="syn-label" htmlFor="login-user">
            {t("login.username_label")}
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
            {t("login.password_label")}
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
              {t("login.totp_label")}
            </label>
            <input
              id="login-totp"
              className="syn-input syn-mono"
              type="text"
              inputMode="numeric"
              autoComplete="one-time-code"
              value={totpCode}
              onChange={(e) => setTotpCode(e.target.value)}
              placeholder={t("login.totp_placeholder")}
            />
          </div>
        ) : (
          <div className="syn-field">
            <label className="syn-label" htmlFor="login-recovery">
              {t("login.recovery_label")}
            </label>
            <input
              id="login-recovery"
              className="syn-input syn-mono"
              type="text"
              autoComplete="off"
              value={recoveryCode}
              onChange={(e) => setRecoveryCode(e.target.value)}
              placeholder={t("login.recovery_placeholder")}
            />
          </div>
        )}
        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy ? t("login.submitting") : t("login.submit")}
          </button>
          <button
            className="syn-btn"
            type="button"
            onClick={() => setUseRecovery((prev) => !prev)}
          >
            {useRecovery ? t("login.use_totp") : t("login.use_recovery")}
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

export function TOTPManagementCard({
  user,
  csrfToken,
  onRefreshAuth,
}: TOTPCardProps): React.ReactElement {
  const { t, localizeError } = useI18n();
  const [pendingSecret, setPendingSecret] = useState<string | null>(null);
  const [otpauthURI, setOtpauthURI] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [disablePassword, setDisablePassword] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [noticeKey, setNoticeKey] = useState<TranslationKey | null>(null);
  const [rawError, setRawError] = useState<unknown>(null);

  async function handleEnroll(): Promise<void> {
    setRawError(null);
    setNoticeKey(null);
    try {
      const res = await requestApiV2<TOTPEnrollResponse>("/auth/totp/enroll", {
        method: "POST",
        csrfToken,
        body: {},
      });
      setPendingSecret(res.secret);
      setOtpauthURI(res.otpauth_uri);
    } catch (err) {
      setRawError(err);
    }
  }

  async function handleActivate(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setRawError(null);
    try {
      const res = await requestApiV2<TOTPVerifyResponse>("/auth/totp/verify", {
        method: "POST",
        csrfToken,
        body: { code: code.trim() },
      });
      setRecoveryCodes(res.recovery_codes);
      setPendingSecret(null);
      setCode("");
      setNoticeKey("totp.notice_enabled");
      await onRefreshAuth();
    } catch (err) {
      setRawError(err);
    }
  }

  async function handleDisable(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setRawError(null);
    try {
      await requestApiV2<{ ok: boolean }>("/auth/totp/disable", {
        method: "POST",
        csrfToken,
        body: { password: disablePassword, code: code.trim() },
      });
      setDisablePassword("");
      setCode("");
      setRecoveryCodes(null);
      setNoticeKey("totp.notice_disabled");
      await onRefreshAuth();
    } catch (err) {
      setRawError(err);
    }
  }

  const errorMessage = rawError !== null ? localizeError(rawError) : null;

  return (
    <div className="syn-card">
      <div className="syn-section-head">
        <h2 className="syn-title">{t("totp.title")}</h2>
        <span className={user.totp_enabled ? "syn-badge syn-badge-ok" : "syn-badge"}>
          {user.totp_enabled ? t("totp.badge_active") : t("totp.badge_disabled")}
        </span>
      </div>
      {errorMessage ? <div className="syn-alert syn-alert-err">{errorMessage}</div> : null}
      {noticeKey ? <div className="syn-alert syn-alert-ok">{t(noticeKey)}</div> : null}
      {recoveryCodes ? (
        <div className="syn-alert">
          <strong>{t("totp.recovery_codes_heading")}</strong>
          <div className="syn-mono">{recoveryCodes.join(" · ")}</div>
        </div>
      ) : null}
      {!user.totp_enabled && !pendingSecret ? (
        <button className="syn-btn syn-btn-primary" type="button" onClick={handleEnroll}>
          {t("totp.enroll_button")}
        </button>
      ) : null}
      {!user.totp_enabled && pendingSecret ? (
        <form onSubmit={handleActivate}>
          <div className="syn-alert">
            <div>
              {t("totp.base32_secret")} <span className="syn-mono">{pendingSecret}</span>
            </div>
            {otpauthURI ? <div className="syn-mono">{otpauthURI}</div> : null}
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="totp-verify-code">
              {t("totp.confirm_code_label")}
            </label>
            <input
              id="totp-verify-code"
              className="syn-input syn-mono"
              type="text"
              required
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
          </div>
          <button className="syn-btn syn-btn-primary" type="submit">
            {t("totp.activate_button")}
          </button>
        </form>
      ) : null}
      {user.totp_enabled ? (
        <form onSubmit={handleDisable}>
          <div className="syn-field">
            <label className="syn-label" htmlFor="totp-dis-pw">
              {t("totp.current_password_label")}
            </label>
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
            <label className="syn-label" htmlFor="totp-dis-code">
              {t("totp.code_label")}
            </label>
            <input
              id="totp-dis-code"
              className="syn-input syn-mono"
              type="text"
              required
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
          </div>
          <button className="syn-btn" type="submit">
            {t("totp.disable_button")}
          </button>
        </form>
      ) : null}
    </div>
  );
}
