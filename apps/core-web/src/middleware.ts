import { NextRequest, NextResponse } from "next/server";
import {
  constantTimeEqual,
  extractRequestSessionToken,
  isInitialSetupRequired,
  verifySessionToken,
} from "@/lib/auth";
import { FRONT_DOOR_ENV_VAR, verifyFrontDoorRequest } from "@/lib/frontDoorTrust";

export const runtime = "nodejs";

export const config = {
  matcher: ["/api/:path*"],
};

function hasMcpApiKeyCandidate(req: NextRequest): boolean {
  const authHeader = (req.headers.get("authorization") || "").trim();
  if (authHeader.toLowerCase().startsWith("bearer ")) {
    const token = authHeader.slice(7).trim();
    if (token && !token.startsWith("syn_sess_")) {
      return true;
    }
  }
  const apiKeyHeader = (
    req.headers.get("x-synapse-api-key") ||
    req.headers.get("x-api-key") ||
    ""
  ).trim();
  return apiKeyHeader.length > 0;
}

function extractMetricsTokenCandidate(req: NextRequest): string {
  const authHeader = (req.headers.get("authorization") || "").trim();
  if (authHeader.toLowerCase().startsWith("bearer ")) {
    const bearer = authHeader.slice(7).trim();
    if (bearer && !bearer.startsWith("syn_sess_")) {
      return bearer;
    }
  }
  return (
    req.headers.get("x-synapse-metrics-token") ||
    req.nextUrl.searchParams.get("token") ||
    ""
  ).trim();
}

export async function middleware(req: NextRequest): Promise<NextResponse> {
  const pathname = req.nextUrl.pathname;

  // 1. Public liveness healthcheck
  if (pathname === "/api/health" || pathname === "/api/healthz") {
    return NextResponse.next();
  }

  // 2. Authentication & first-boot setup endpoint (configure enforces admin session inside route.ts)
  if (pathname === "/api/auth") {
    return NextResponse.next();
  }

  const frontDoorEnabled = process.env[FRONT_DOOR_ENV_VAR] === "1";
  const sess = frontDoorEnabled
    ? verifyFrontDoorRequest(req)
    : verifySessionToken(extractRequestSessionToken(req));

  if (frontDoorEnabled && !sess.valid) {
    return NextResponse.json(
      { ok: false, error: "Unauthorized: valid Front-Door signature required." },
      { status: 401 }
    );
  }

  // 3. R19: /api/debug is accessible ONLY with an active admin session AND SYNAPSE_DEBUG=1; otherwise 404
  if (pathname === "/api/debug" || pathname.startsWith("/api/debug/")) {
    if (process.env.SYNAPSE_DEBUG !== "1" || !sess.valid || sess.role !== "admin") {
      return NextResponse.json({ ok: false, error: "Not found" }, { status: 404 });
    }
    return NextResponse.next();
  }

  // 4. R24: /api/metrics is disabled (404) by default when SYNAPSE_METRICS_TOKEN is unset
  if (pathname === "/api/metrics" || pathname.startsWith("/api/metrics/")) {
    const expectedMetricsToken = (process.env.SYNAPSE_METRICS_TOKEN || "").trim();
    if (!expectedMetricsToken) {
      return NextResponse.json({ ok: false, error: "Not found" }, { status: 404 });
    }
    const candidate = extractMetricsTokenCandidate(req);
    const hasBearerMatch = constantTimeEqual(expectedMetricsToken, candidate);
    const hasAdminSession = sess.valid && sess.role === "admin";
    if (!hasBearerMatch && !hasAdminSession) {
      return NextResponse.json(
        { ok: false, error: "Unauthorized metrics scrape" },
        { status: 401 }
      );
    }
    return NextResponse.next();
  }

  // 5. /api/mcp accepts either a valid WebUI session or a Bearer/header MCP API key (verified in route.ts)
  if (pathname === "/api/mcp" || pathname.startsWith("/api/mcp/")) {
    if (sess.valid) {
      if (
        sess.role === "operator" &&
        req.method !== "GET" &&
        req.method !== "HEAD" &&
        !hasMcpApiKeyCandidate(req)
      ) {
        // Allow POST JSON-RPC read-only tool calls through to route.ts where operator role maps strictly to ["read"] scope
        return NextResponse.next();
      }
      return NextResponse.next();
    }
    if (hasMcpApiKeyCandidate(req)) {
      return NextResponse.next();
    }
    return NextResponse.json(
      {
        jsonrpc: "2.0",
        id: null,
        error: {
          code: -32001,
          message:
            "Unauthorized: valid WebUI session or Synapse MCP API Key required.",
        },
      },
      { status: 401 }
    );
  }

  // 6. /api/playbooks/webhook accepts authenticated WebUI sessions or HMAC-signed POST deliveries (verified in route.ts)
  if (
    pathname === "/api/playbooks/webhook" ||
    pathname.startsWith("/api/playbooks/webhook/")
  ) {
    if (sess.valid) {
      if (req.method !== "GET" && req.method !== "HEAD" && sess.role !== "admin") {
        return NextResponse.json(
          { ok: false, error: "Forbidden: administrator session required." },
          { status: 403 }
        );
      }
      return NextResponse.next();
    }
    const hasWebhookSig = Boolean(
      (
        req.headers.get("x-synapse-signature") ||
        req.headers.get("x-hub-signature-256") ||
        ""
      ).trim()
    );
    if (req.method === "POST" && hasWebhookSig) {
      return NextResponse.next();
    }
    return NextResponse.json(
      { ok: false, error: "Authentication or HMAC webhook signature required." },
      { status: 401 }
    );
  }

  // 7. All remaining /api/* routes require a valid, non-expired WebUI session
  if (!sess.valid) {
    return NextResponse.json(
      {
        ok: false,
        error: "Authentication required.",
        setup_required: isInitialSetupRequired(),
      },
      { status: 401 }
    );
  }

  if (sess.role === "operator" && req.method !== "GET" && req.method !== "HEAD") {
    return NextResponse.json(
      { ok: false, error: "Forbidden: operator role has read-only access." },
      { status: 403 }
    );
  }

  return NextResponse.next();
}
