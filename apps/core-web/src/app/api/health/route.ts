import { NextResponse } from "next/server";
import { SYNAPSE_VERSION } from "@/lib/version";

export const dynamic = "force-dynamic";

export async function GET() {
  return NextResponse.json({
    status: "ok",
    service: "synapse-core-web",
    version: SYNAPSE_VERSION,
  });
}
