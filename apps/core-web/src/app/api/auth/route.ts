import { NextRequest, NextResponse } from "next/server";
import {
  attachSessionCookie,
  clearSessionCookie,
  constantTimeEqual,
  createSessionForRole,
  ensureFirstStartSetupToken,
  extractRequestSessionToken,
  hashPassword,
  isInitialSetupRequired,
  loadAuthConfig,
  MIN_ADMIN_PASSWORD_LENGTH,
  saveAuthConfig,
  verifyAndConsumeSetupToken,
  verifyLogin,
  verifySessionToken,
} from "@/lib/auth";
import { safeParseRequestJson } from "@/lib/runtimeResolver";

export async function GET(req: NextRequest) {
  const cfg = loadAuthConfig();
  const setupRequired = isInitialSetupRequired(cfg);
  if (setupRequired) {
    ensureFirstStartSetupToken();
  }
  const sess = verifySessionToken(extractRequestSessionToken(req));

  return NextResponse.json({
    enabled: true,
    setup_required: setupRequired,
    has_admin_password: Boolean(cfg.admin_password_hash),
    has_operator_password: Boolean(cfg.operator_password_hash),
    has_totp_pin: Boolean(cfg.totp_pin),
    authenticated: sess.valid,
    role: sess.valid ? sess.role : null,
    active_sessions_count:
      sess.valid && sess.role === "admin" ? cfg.sessions.length : undefined,
    updated_at: sess.valid ? cfg.updated_at : undefined,
  });
}

export async function POST(req: NextRequest) {
  try {
    const body = await safeParseRequestJson(req);
    const action = String(body.action || "");
    const cfg = loadAuthConfig();
    const setupRequired = isInitialSetupRequired(cfg);

    if (action === "login" || action === "unlock") {
      const providedPin = body.pin ?? body.totp_pin;
      const res = verifyLogin(
        String(body.password || ""),
        providedPin ? String(providedPin) : undefined
      );
      if (!res.ok || !res.session) {
        return NextResponse.json(
          { ok: false, error: res.error || "Authentication failed" },
          { status: 401 }
        );
      }
      const response = NextResponse.json({
        ok: true,
        role: res.role,
        session: res.session,
      });
      attachSessionCookie(response, res.session, req);
      return response;
    }

    if (action === "setup") {
      if (!setupRequired) {
        return NextResponse.json(
          { ok: false, error: "Initial admin setup is already completed." },
          { status: 403 }
        );
      }
      const adminPassword = String(body.admin_password || "").trim();
      if (adminPassword.length < MIN_ADMIN_PASSWORD_LENGTH) {
        return NextResponse.json(
          {
            ok: false,
            error: `Admin password must be at least ${MIN_ADMIN_PASSWORD_LENGTH} characters.`,
          },
          { status: 400 }
        );
      }
      const setupToken = String(
        body.setup_token || req.headers.get("x-synapse-setup-token") || ""
      ).trim();
      if (!verifyAndConsumeSetupToken(setupToken)) {
        return NextResponse.json(
          {
            ok: false,
            error:
              "Invalid or missing one-time setup token. Check the Core WebUI server console log.",
          },
          { status: 401 }
        );
      }

      const operatorPassword = String(body.operator_password || "").trim();
      const totpPin = String(body.totp_pin || "").trim();
      cfg.admin_password_hash = hashPassword(adminPassword);
      if (operatorPassword) {
        cfg.operator_password_hash = hashPassword(operatorPassword);
      }
      if (body.totp_pin !== undefined) {
        cfg.totp_pin = totpPin;
      }
      cfg.enabled = true;
      const session = createSessionForRole("admin");
      cfg.sessions = [session];
      saveAuthConfig(cfg);

      const response = NextResponse.json({
        ok: true,
        enabled: true,
        setup_required: false,
        role: "admin",
        has_admin_password: true,
        has_operator_password: Boolean(cfg.operator_password_hash),
        has_totp_pin: Boolean(cfg.totp_pin),
        session,
      });
      attachSessionCookie(response, session, req);
      return response;
    }

    if (action === "configure") {
      const adminPassword = String(body.admin_password || "").trim();
      const operatorPassword = String(body.operator_password || "").trim();
      const totpPin = String(body.totp_pin || "").trim();

      if (body.enabled === false) {
        return NextResponse.json(
          {
            ok: false,
            error:
              "Disabling authentication is not permitted. Synapse enforces authenticated access at all times.",
          },
          { status: 400 }
        );
      }

      if (setupRequired) {
        if (adminPassword.length < MIN_ADMIN_PASSWORD_LENGTH) {
          return NextResponse.json(
            {
              ok: false,
              error: `Admin password must be at least ${MIN_ADMIN_PASSWORD_LENGTH} characters.`,
            },
            { status: 400 }
          );
        }
        const setupToken = String(
          body.setup_token || req.headers.get("x-synapse-setup-token") || ""
        ).trim();
        if (!verifyAndConsumeSetupToken(setupToken)) {
          return NextResponse.json(
            {
              ok: false,
              error:
                "Initial admin setup requires the one-time setup token printed to the server log.",
            },
            { status: 401 }
          );
        }
      } else {
        const sess = verifySessionToken(extractRequestSessionToken(req));
        if (!sess.valid) {
          return NextResponse.json(
            { ok: false, error: "Authentication required to modify auth settings." },
            { status: 401 }
          );
        }
        if (sess.role !== "admin") {
          return NextResponse.json(
            { ok: false, error: "Forbidden: administrator session required." },
            { status: 403 }
          );
        }
        if (adminPassword && adminPassword.length < MIN_ADMIN_PASSWORD_LENGTH) {
          return NextResponse.json(
            {
              ok: false,
              error: `Admin password must be at least ${MIN_ADMIN_PASSWORD_LENGTH} characters.`,
            },
            { status: 400 }
          );
        }
      }

      if (adminPassword) {
        cfg.admin_password_hash = hashPassword(adminPassword);
      }
      if (operatorPassword) {
        cfg.operator_password_hash = hashPassword(operatorPassword);
      } else if (body.clear_operator_password) {
        cfg.operator_password_hash = "";
      }
      if (body.totp_pin !== undefined) {
        cfg.totp_pin = totpPin;
      }
      cfg.enabled = true;
      const session = createSessionForRole("admin");
      cfg.sessions = [session, ...(cfg.sessions || []).slice(0, 19)];
      saveAuthConfig(cfg);

      const response = NextResponse.json({
        ok: true,
        enabled: true,
        setup_required: false,
        has_admin_password: Boolean(cfg.admin_password_hash),
        has_operator_password: Boolean(cfg.operator_password_hash),
        has_totp_pin: Boolean(cfg.totp_pin),
        session,
      });
      attachSessionCookie(response, session, req);
      return response;
    }

    if (action === "logout") {
      const token =
        String(body.token || "").trim() || extractRequestSessionToken(req);
      if (token) {
        cfg.sessions = cfg.sessions.filter(
          (s) => !constantTimeEqual(s.token, token)
        );
        saveAuthConfig(cfg);
      }
      const response = NextResponse.json({ ok: true });
      clearSessionCookie(response);
      return response;
    }

    return NextResponse.json(
      { ok: false, error: `Unknown auth action: ${action}` },
      { status: 400 }
    );
  } catch (err) {
    return NextResponse.json(
      {
        ok: false,
        error: err instanceof Error ? err.message : "Auth API error",
      },
      { status: 500 }
    );
  }
}
