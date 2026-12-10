"use client";

import React, { useState } from "react";
import { KeyRound, Lock, ShieldCheck } from "lucide-react";
import { useI18n } from "@/lib/i18n";
import { safeFetchJson } from "@/lib/safeFetch";

export interface AuthGateOverlayProps {
  authReady: boolean;
  setupRequired: boolean;
  hasTotp: boolean;
  onAuthenticated: () => Promise<void>;
}

export default function AuthGateOverlay({
  authReady,
  setupRequired,
  hasTotp,
  onAuthenticated,
}: AuthGateOverlayProps) {
  const { locale } = useI18n();
  const isDe = locale === "de";

  const [setupToken, setSetupToken] = useState("");
  const [adminPassword, setAdminPassword] = useState("");
  const [operatorPassword, setOperatorPassword] = useState("");
  const [totpPin, setTotpPin] = useState("");
  const [loginPassword, setLoginPassword] = useState("");
  const [loginPin, setLoginPin] = useState("");
  const [busy, setBusy] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  if (!authReady) {
    return (
      <div className="dark flex h-screen w-screen items-center justify-center bg-nb-gray-950 text-nb-gray-200">
        <div className="flex items-center gap-3 rounded-xl border border-nb-gray-800 bg-nb-gray-940 px-5 py-3.5 text-xs font-mono">
          <span className="h-2.5 w-2.5 rounded-full bg-netbird animate-pulse" />
          <span>
            {isDe
              ? "Prüfe Synapse Control-Center Sitzung…"
              : "Verifying Synapse Control Center session…"}
          </span>
        </div>
      </div>
    );
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setErrorMsg(null);
    try {
      const payload = setupRequired
        ? {
            action: "setup",
            setup_token: setupToken.trim(),
            admin_password: adminPassword,
            operator_password: operatorPassword,
            totp_pin: totpPin.trim(),
          }
        : {
            action: "login",
            password: loginPassword,
            pin: loginPin.trim(),
          };
      const res = await safeFetchJson<{ ok?: boolean; error?: string }>(
        "/api/auth",
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(payload),
        }
      );
      const data = await res.json();
      if (!res.ok || !data?.ok) {
        setErrorMsg(
          data?.error ||
            (isDe ? "Anmeldung fehlgeschlagen." : "Authentication failed.")
        );
        return;
      }
      setSetupToken("");
      setAdminPassword("");
      setOperatorPassword("");
      setLoginPassword("");
      setLoginPin("");
      await onAuthenticated();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="dark flex h-screen w-screen items-center justify-center bg-nb-gray-950 p-4 text-nb-gray-100">
      <div className="w-full max-w-md rounded-2xl border border-nb-gray-800 bg-nb-gray-940 p-6 shadow-2xl space-y-5">
        <div className="flex items-start gap-3 border-b border-nb-gray-850 pb-4">
          <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-netbird-500/40 bg-netbird-950 text-netbird">
            {setupRequired ? (
              <KeyRound className="h-5 w-5" />
            ) : (
              <Lock className="h-5 w-5" />
            )}
          </span>
          <div>
            <h1 className="text-base font-semibold text-white">
              {setupRequired
                ? isDe
                  ? "Synapse Erststart-Einrichtung"
                  : "Synapse First-Start Admin Setup"
                : isDe
                ? "Synapse Control Center Anmeldung"
                : "Synapse Control Center Sign-In"}
            </h1>
            <p className="mt-1 text-xs text-nb-gray-400">
              {setupRequired
                ? isDe
                  ? "Gib das einmalige Setup-Token aus den Server-Logs (.synapse-setup.token) ein und lege dein Admin-Passwort fest."
                  : "Enter the one-time setup token printed to the server logs (.synapse-setup.token) and set your administrator password."
                : isDe
                ? "Authentifizierung ist standardmäßig aktiv. Melde dich mit deinem Admin- oder Operator-Passwort an."
                : "Authentication is enabled by default. Sign in with your Admin or Read-Only Operator password."}
            </p>
          </div>
        </div>

        {errorMsg && (
          <div className="rounded-lg border border-red-500/40 bg-red-950/60 px-3.5 py-2.5 text-xs text-red-200">
            {errorMsg}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-3.5 text-xs">
          {setupRequired ? (
            <>
              <div>
                <label className="mb-1 block font-medium text-nb-gray-300">
                  {isDe
                    ? "Einmaliges Setup-Token (aus Konsole / Container-Log)"
                    : "One-Time Setup Token (from console / container log)"}
                </label>
                <input
                  type="password"
                  required
                  autoFocus
                  value={setupToken}
                  onChange={(e) => setSetupToken(e.target.value)}
                  placeholder="syn_setup_..."
                  className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-netbird"
                />
              </div>
              <div>
                <label className="mb-1 block font-medium text-nb-gray-300">
                  {isDe
                    ? "Admin-Passwort (mind. 8 Zeichen)"
                    : "Admin Password (min. 8 characters)"}
                </label>
                <input
                  type="password"
                  required
                  minLength={8}
                  value={adminPassword}
                  onChange={(e) => setAdminPassword(e.target.value)}
                  placeholder="••••••••••••"
                  className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
                />
              </div>
              <div>
                <label className="mb-1 block font-medium text-nb-gray-300">
                  {isDe
                    ? "Operator-Passwort (optional, Nur-Lesen)"
                    : "Operator Password (optional, Read-Only)"}
                </label>
                <input
                  type="password"
                  value={operatorPassword}
                  onChange={(e) => setOperatorPassword(e.target.value)}
                  placeholder={isDe ? "Optional…" : "Optional…"}
                  className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
                />
              </div>
              <div>
                <label className="mb-1 block font-medium text-nb-gray-300">
                  {isDe ? "2FA-PIN (optional)" : "2FA PIN (optional)"}
                </label>
                <input
                  type="password"
                  value={totpPin}
                  onChange={(e) => setTotpPin(e.target.value)}
                  placeholder={isDe ? "Optional…" : "Optional…"}
                  className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
                />
              </div>
            </>
          ) : (
            <>
              <div>
                <label className="mb-1 block font-medium text-nb-gray-300">
                  {isDe ? "Passwort" : "Password"}
                </label>
                <input
                  type="password"
                  required
                  autoFocus
                  value={loginPassword}
                  onChange={(e) => setLoginPassword(e.target.value)}
                  placeholder="••••••••••••"
                  className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
                />
              </div>
              {hasTotp && (
                <div>
                  <label className="mb-1 block font-medium text-nb-gray-300">
                    {isDe ? "2FA-PIN" : "2FA PIN"}
                  </label>
                  <input
                    type="password"
                    required
                    value={loginPin}
                    onChange={(e) => setLoginPin(e.target.value)}
                    placeholder="••••"
                    className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
                  />
                </div>
              )}
            </>
          )}

          <button
            type="submit"
            disabled={busy}
            className="flex w-full items-center justify-center gap-2 rounded-lg bg-netbird px-4 py-2.5 text-xs font-semibold text-white hover:bg-netbird-500 disabled:opacity-50 transition"
          >
            <ShieldCheck className="h-4 w-4" />
            <span>
              {busy
                ? isDe
                  ? "Wird geprüft…"
                  : "Verifying…"
                : setupRequired
                ? isDe
                  ? "Admin einrichten & anmelden"
                  : "Complete Setup & Sign In"
                : isDe
                ? "Anmelden"
                : "Sign In"}
            </span>
          </button>
        </form>
      </div>
    </div>
  );
}
