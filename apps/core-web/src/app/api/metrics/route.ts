import { NextResponse } from "next/server";
import {
  constantTimeEqual,
  extractRequestSessionToken,
  verifySessionToken,
} from "@/lib/auth";
import {
  buildCoreMetricsSummary,
  buildCorePrometheusMetrics,
} from "@/lib/vault/v250Enterprise";

export async function GET(req: Request) {
  const expectedToken = (process.env.SYNAPSE_METRICS_TOKEN || "").trim();
  if (!expectedToken) {
    return NextResponse.json(
      { ok: false, error: "Not found" },
      { status: 404 }
    );
  }

  const url = new URL(req.url);
  const authHdr = (req.headers.get("authorization") || "").trim();
  let candidate = "";
  if (authHdr.toLowerCase().startsWith("bearer ")) {
    const bearer = authHdr.slice(7).trim();
    if (!bearer.startsWith("syn_sess_")) {
      candidate = bearer;
    }
  }
  if (!candidate) {
    candidate = (
      req.headers.get("x-synapse-metrics-token") ||
      url.searchParams.get("token") ||
      ""
    ).trim();
  }

  const hasValidMetricsToken = constantTimeEqual(expectedToken, candidate);
  const sess = verifySessionToken(extractRequestSessionToken(req));
  const hasAdminSession = Boolean(sess.valid && sess.role === "admin");

  if (!hasValidMetricsToken && !hasAdminSession) {
    return NextResponse.json(
      {
        ok: false,
        error: "Unauthorized metrics scrape: missing or invalid Bearer token",
      },
      { status: 401 }
    );
  }

  const projectId = url.searchParams.get("project_id") || "default-project";
  const format = url.searchParams.get("format") || "";
  const accept = req.headers.get("accept") || "";

  if (format === "json" || accept.includes("application/json")) {
    return NextResponse.json({
      ok: true,
      ...buildCoreMetricsSummary(projectId),
    });
  }

  const text = buildCorePrometheusMetrics(projectId);
  return new Response(text, {
    status: 200,
    headers: {
      "Content-Type": "text/plain; version=0.0.4; charset=utf-8",
      "Cache-Control": "no-store",
    },
  });
}
