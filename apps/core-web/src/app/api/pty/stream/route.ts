import { NextRequest, NextResponse } from "next/server";
import {
  extractRequestSessionToken,
  verifySessionToken,
} from "@/lib/auth";
import { resolveGatewayEndpointUrl } from "@/lib/gatewayClient";
import { buildGatewayInternalHeaders } from "@/lib/internalToken";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  const sess = verifySessionToken(extractRequestSessionToken(req));
  if (!sess.valid) {
    return NextResponse.json(
      { ok: false, error: "Authentication required" },
      { status: 401 }
    );
  }
  const upstreamUrl = resolveGatewayEndpointUrl(
    `/api/v1/pty/stream${req.nextUrl.search}`
  );
  try {
    const upstream = await fetch(upstreamUrl, {
      method: "GET",
      headers: buildGatewayInternalHeaders({ Accept: "text/event-stream" }),
      signal: req.signal,
    });
    if (!upstream.ok || !upstream.body) {
      const errText = await upstream.text().catch(() => "Gateway stream error");
      return NextResponse.json(
        { ok: false, error: errText },
        { status: upstream.status || 502 }
      );
    }
    return new Response(upstream.body, {
      status: 200,
      headers: {
        "Content-Type": "text/event-stream; charset=utf-8",
        "Cache-Control": "no-cache, no-transform",
        Connection: "keep-alive",
        "X-Accel-Buffering": "no",
      },
    });
  } catch (err) {
    return NextResponse.json(
      {
        ok: false,
        error: err instanceof Error ? err.message : "Gateway stream unreachable",
      },
      { status: 502 }
    );
  }
}

export async function POST(req: NextRequest) {
  const sess = verifySessionToken(extractRequestSessionToken(req));
  if (!sess.valid) {
    return NextResponse.json(
      { ok: false, error: "Authentication required" },
      { status: 401 }
    );
  }
  if (sess.role !== "admin") {
    return NextResponse.json(
      { ok: false, error: "Forbidden: administrator session required for interactive PTY input." },
      { status: 403 }
    );
  }
  const upstreamUrl = resolveGatewayEndpointUrl(
    `/api/v1/pty/stream${req.nextUrl.search}`
  );
  const rawBody = await req.text();
  try {
    const upstream = await fetch(upstreamUrl, {
      method: "POST",
      headers: buildGatewayInternalHeaders({
        "Content-Type": "application/json",
      }),
      body: rawBody,
      signal: req.signal,
    });
    const text = await upstream.text();
    return new Response(text, {
      status: upstream.status,
      headers: {
        "Content-Type":
          upstream.headers.get("content-type") || "application/json",
      },
    });
  } catch (err) {
    return NextResponse.json(
      {
        ok: false,
        error: err instanceof Error ? err.message : "Gateway PTY input failed",
      },
      { status: 502 }
    );
  }
}
