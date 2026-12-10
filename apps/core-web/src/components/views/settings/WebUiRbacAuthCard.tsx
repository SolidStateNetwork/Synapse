"use client";

import React from "react";
import { Lock } from "lucide-react";
import { safeFetchJson } from "@/lib/safeFetch";

export interface WebUiRbacAuthCardProps {
  settingsAuthEnabled: boolean;
  setSettingsAuthEnabled: (val: boolean) => void;
  settingsAdminPwd: string;
  setSettingsAdminPwd: (val: string) => void;
  settingsOperatorPwd: string;
  setSettingsOperatorPwd: (val: string) => void;
  settingsTotpPin: string;
  setSettingsTotpPin: (val: string) => void;
  settingsAuthNotice: string | null;
  setSettingsAuthNotice: (val: string | null) => void;
}

export function WebUiRbacAuthCard({
  setSettingsAuthEnabled,
  settingsAdminPwd,
  setSettingsAdminPwd,
  settingsOperatorPwd,
  setSettingsOperatorPwd,
  settingsTotpPin,
  setSettingsTotpPin,
  settingsAuthNotice,
  setSettingsAuthNotice,
}: WebUiRbacAuthCardProps) {
  return (
    <div className="rounded-xl border border-nb-gray-800/90 bg-nb-gray-940 p-6 space-y-4">
      <div className="flex items-start justify-between gap-3">
        <div className="flex items-start gap-2.5">
          <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-emerald-500/40 bg-emerald-950/60 text-emerald-400">
            <Lock className="h-4 w-4" />
          </span>
          <div>
            <h2 className="text-base font-semibold text-white">
              WebUI Login &amp; Rollen (RBAC)
            </h2>
            <p className="text-xs text-nb-gray-400">
              Authentifizierung ist standardmäßig aktiv (12h Session-TTL).
              Rotiere hier Admin-Passwort, Nur-Lesen-Operator-Passwort und
              optionale 2FA-PIN.
            </p>
          </div>
        </div>
        <span className="rounded-full border border-emerald-500/40 bg-emerald-950/60 px-2.5 py-0.5 font-mono text-[10px] font-semibold text-emerald-300">
          AKTIV
        </span>
      </div>

      {settingsAuthNotice && (
        <div className="rounded-lg border border-emerald-500/40 bg-emerald-950/70 px-3 py-2 text-xs text-emerald-300">
          {settingsAuthNotice}
        </div>
      )}

      <div className="space-y-3 text-xs">
        <div>
          <label className="block text-nb-gray-300 mb-1">
            Neues Admin-Passwort (mind. 8 Zeichen, Vollzugriff)
          </label>
          <input
            type="password"
            value={settingsAdminPwd}
            onChange={(e) => setSettingsAdminPwd(e.target.value)}
            placeholder="Leer lassen, um bestehendes Admin-Passwort zu behalten..."
            className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
          />
        </div>
        <div>
          <label className="block text-nb-gray-300 mb-1">
            Operator-Passwort (Nur-Lesen / Read-Only)
          </label>
          <input
            type="password"
            value={settingsOperatorPwd}
            onChange={(e) => setSettingsOperatorPwd(e.target.value)}
            placeholder="Operator-Passwort (Nur-Lesen)..."
            className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
          />
        </div>
        <div>
          <label className="block text-nb-gray-300 mb-1">
            Optionaler 2FA-PIN (z.B. 2408)
          </label>
          <input
            type="text"
            value={settingsTotpPin}
            onChange={(e) => setSettingsTotpPin(e.target.value)}
            placeholder="Optionaler 2FA-PIN..."
            className="w-full rounded-lg border border-nb-gray-800 bg-nb-gray-920 px-3 py-2 font-mono text-xs text-white"
          />
        </div>
        <div className="flex flex-wrap gap-2 pt-1">
          <button
            type="button"
            onClick={async () => {
              const payload: Record<string, unknown> = {
                action: "configure",
                enabled: true,
                operator_password: settingsOperatorPwd,
                totp_pin: settingsTotpPin,
              };
              if (settingsAdminPwd.trim()) {
                payload.admin_password = settingsAdminPwd.trim();
              }
              const r = await safeFetchJson("/api/auth", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify(payload),
              });
              const d = await r.json();
              if (d.ok) {
                setSettingsAuthEnabled(true);
                setSettingsAdminPwd("");
                setSettingsAuthNotice("🔒 WebUI Zugangsdaten aktualisiert");
              } else {
                setSettingsAuthNotice(
                  d.error || "Aktualisierung fehlgeschlagen"
                );
              }
              setTimeout(() => setSettingsAuthNotice(null), 3500);
            }}
            className="rounded-lg bg-emerald-600 px-4 py-2 text-xs font-semibold text-white hover:bg-emerald-500 transition"
          >
            Zugangsdaten speichern
          </button>
        </div>
      </div>
    </div>
  );
}
