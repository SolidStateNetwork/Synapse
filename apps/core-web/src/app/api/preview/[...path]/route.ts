import { NextRequest, NextResponse } from "next/server";
import {
  extractRequestSessionToken,
  verifySessionToken,
} from "@/lib/auth";
import { resolveGatewayEndpointUrl } from "@/lib/gatewayClient";
import { buildGatewayInternalHeaders } from "@/lib/internalToken";

export const dynamic = "force-dynamic";

async function proxyLivePreview(
  req: NextRequest,
  context: { params: Promise<{ path: string[] }> }
): Promise<Response> {
  const sess = verifySessionToken(extractRequestSessionToken(req));
  if (!sess.valid) {
    return NextResponse.json(
      { ok: false, error: "Authentication required" },
      { status: 401 }
    );
  }
  if (
    sess.role !== "admin" &&
    req.method !== "GET" &&
    req.method !== "HEAD"
  ) {
    return NextResponse.json(
      { ok: false, error: "Forbidden: operator role has read-only access." },
      { status: 403 }
    );
  }

  const { path: segments } = await context.params;
  const encodedSegments = (segments || [])
    .map((seg) => encodeURIComponent(seg))
    .join("/");
  const upstreamUrl = resolveGatewayEndpointUrl(
    `/preview/${encodedSegments}${req.nextUrl.search}`
  );

  try {
    const forwardHeaders: Record<string, string> = {};
    const accept = req.headers.get("accept");
    const contentType = req.headers.get("content-type");
    if (accept) forwardHeaders["Accept"] = accept;
    if (contentType) forwardHeaders["Content-Type"] = contentType;

    const init: RequestInit = {
      method: req.method,
      headers: buildGatewayInternalHeaders(forwardHeaders),
      signal: req.signal,
    };
    if (req.method !== "GET" && req.method !== "HEAD") {
      init.body = await req.arrayBuffer();
    }

    const upstream = await fetch(upstreamUrl, init);
    const outHeaders = new Headers();
    const ct = upstream.headers.get("content-type");
    if (ct) outHeaders.set("Content-Type", ct);
    outHeaders.set("Cache-Control", "no-store");

    return new Response(upstream.body, {
      status: upstream.status,
      headers: outHeaders,
    });
  } catch (err) {
    return NextResponse.json(
      {
        ok: false,
        error:
          err instanceof Error ? err.message : "Live-Preview tunnel unreachable",
      },
      { status: 502 }
    );
  }
}

export async function GET(
  req: NextRequest,
  ctx: { params: Promise<{ path: string[] }> }
) {
  return proxyLivePreview(req, ctx);
}

export async function POST(
  req: NextRequest,
  ctx: { params: Promise<{ path: string[] }> }
) {
  return proxyLivePreview(req, ctx);
}

export async function PUT(
  req: NextRequest,
  ctx: { params: Promise<{ path: string[] }> }
) {
  return proxyLivePreview(req, ctx);
}

export async function DELETE(
  req: NextRequest,
  ctx: { params: Promise<{ path: string[] }> }
) {
  return proxyLivePreview(req, ctx);
}
