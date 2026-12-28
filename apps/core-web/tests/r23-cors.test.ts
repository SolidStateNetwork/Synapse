import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { after, before, describe, it } from "node:test";

const APP_ROOT = path.resolve(import.meta.dirname, "..");
const SRC_ROOT = path.join(APP_ROOT, "src");
const TARGET_MODULES = [
  "src/lib/self-healing.ts",
  "src/lib/self-healing/serviceMeshAndBuilder.ts",
  "src/lib/v070-studio.ts",
];
const WILDCARD_CORS_RE = /Access-Control-Allow-Origin["'`]?\s*[,:]\s*["'`]?\s*\*/i;
const ANY_CORS_ORIGIN_RE = /Access-Control-Allow-Origin/i;

function walkTsFiles(dirAbs: string): string[] {
  const results: string[] = [];
  for (const entry of fs.readdirSync(dirAbs, { withFileTypes: true })) {
    const full = path.join(dirAbs, entry.name);
    if (entry.isDirectory()) {
      results.push(...walkTsFiles(full));
    } else if (entry.name.endsWith(".ts") || entry.name.endsWith(".tsx")) {
      results.push(full);
    }
  }
  return results.sort();
}

describe("R23 wildcard CORS header removal", () => {
  const capturedCommands: string[] = [];
  let tempVaultDir = "";
  let mockServer: http.Server | null = null;
  let prevVaultDir: string | undefined;
  let prevMasterKey: string | undefined;
  let prevGatewayUrl: string | undefined;

  before(async () => {
    prevVaultDir = process.env.SYNAPSE_VAULT_DIR;
    prevMasterKey = process.env.SYNAPSE_MASTER_KEY;
    prevGatewayUrl = process.env.CORE_GATEWAY_URL;

    tempVaultDir = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-r23-cors-"));
    process.env.SYNAPSE_VAULT_DIR = tempVaultDir;
    process.env.SYNAPSE_MASTER_KEY = "test-master-key-for-r23-cors-unit-test";

    mockServer = http.createServer((req, res) => {
      let body = "";
      req.on("data", (chunk: Buffer) => {
        body += chunk.toString("utf8");
      });
      req.on("end", () => {
        if (req.url === "/api/v1/rpc/pty" && req.method === "POST") {
          const parsed = JSON.parse(body || "{}") as { command?: string };
          if (typeof parsed.command === "string") {
            capturedCommands.push(parsed.command);
          }
          res.writeHead(200, { "Content-Type": "application/json" });
          res.end(
            JSON.stringify({
              ok: true,
              exit_code: 0,
              output: "",
            })
          );
          return;
        }
        res.writeHead(404, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ ok: false, error: "not found" }));
      });
    });

    await new Promise<void>((resolve) => {
      mockServer?.listen(0, "127.0.0.1", () => resolve());
    });
    const addr = mockServer.address();
    if (!addr || typeof addr === "string") {
      throw new Error("Expected TCP address for mock gateway server");
    }
    process.env.CORE_GATEWAY_URL = `http://127.0.0.1:${addr.port}`;
  });

  after(async () => {
    if (mockServer) {
      await new Promise<void>((resolve) => mockServer?.close(() => resolve()));
    }
    if (tempVaultDir) {
      fs.rmSync(tempVaultDir, { recursive: true, force: true });
    }
    if (prevVaultDir === undefined) delete process.env.SYNAPSE_VAULT_DIR;
    else process.env.SYNAPSE_VAULT_DIR = prevVaultDir;
    if (prevMasterKey === undefined) delete process.env.SYNAPSE_MASTER_KEY;
    else process.env.SYNAPSE_MASTER_KEY = prevMasterKey;
    if (prevGatewayUrl === undefined) delete process.env.CORE_GATEWAY_URL;
    else process.env.CORE_GATEWAY_URL = prevGatewayUrl;
  });

  it("removes wildcard Access-Control-Allow-Origin from source modules while keeping core headers", () => {
    for (const relPath of TARGET_MODULES) {
      const content = fs.readFileSync(path.join(APP_ROOT, relPath), "utf8");
      assert.equal(
        WILDCARD_CORS_RE.test(content),
        false,
        `${relPath} must not emit wildcard Access-Control-Allow-Origin`
      );
      assert.equal(
        ANY_CORS_ORIGIN_RE.test(content),
        false,
        `${relPath} must not emit Access-Control-Allow-Origin`
      );
      assert.ok(
        content.includes('self.send_header("Content-Type", "application/json")'),
        `${relPath} must keep Content-Type header`
      );
      assert.ok(
        content.includes('self.send_header("Content-Length", str(len(body)))'),
        `${relPath} must keep Content-Length header`
      );
    }

    for (const absFile of walkTsFiles(SRC_ROOT)) {
      const content = fs.readFileSync(absFile, "utf8");
      const rel = path.relative(APP_ROOT, absFile).split(path.sep).join("/");
      assert.equal(
        WILDCARD_CORS_RE.test(content),
        false,
        `${rel} must not contain wildcard Access-Control-Allow-Origin`
      );
    }
  });

  it("generates Python demo microservice templates without Access-Control-Allow-Origin headers", async () => {
    const { executeAutonomousSelfHeal, deployCustomServiceOnMuscle } =
      await import("../src/lib/self-healing.ts");
    const { loadServiceCodeFromMuscle } = await import("../src/lib/v070-studio.ts");

    capturedCommands.length = 0;
    await executeAutonomousSelfHeal({
      projectId: "r23-test-project",
      nodeId: "r23-node",
      serviceId: "r23-heal-4065",
      serviceName: "R23 Heal Probe",
      port: 4065,
      trigger: "quick_restart",
      simulateCrash: false,
    });
    assert.equal(capturedCommands.length, 1, "expected self-heal PTY command capture");
    const healScript = capturedCommands[0];
    assert.ok(healScript.includes("BaseHTTPRequestHandler"));
    assert.ok(healScript.includes('self.send_header("Content-Type", "application/json")'));
    assert.equal(ANY_CORS_ORIGIN_RE.test(healScript), false);

    capturedCommands.length = 0;
    await deployCustomServiceOnMuscle({
      projectId: "r23-test-project",
      nodeId: "r23-node",
      name: "R23 Custom Probe",
      port: 4096,
      category: "backend",
      runtime: "python_http",
      autoHeal: true,
    });
    assert.equal(capturedCommands.length, 1, "expected custom-service PTY command capture");
    const customScript = capturedCommands[0];
    assert.ok(customScript.includes("BaseHTTPRequestHandler"));
    assert.ok(customScript.includes('self.send_header("Content-Type", "application/json")'));
    assert.equal(ANY_CORS_ORIGIN_RE.test(customScript), false);

    const studioSnapshot = await loadServiceCodeFromMuscle({
      projectId: "r23-test-project",
      nodeId: "r23-node",
      serviceId: "r23-studio-4097",
      port: 4097,
    });
    assert.ok(studioSnapshot.code.includes("BaseHTTPRequestHandler"));
    assert.ok(studioSnapshot.code.includes('self.send_header("Content-Type", "application/json")'));
    assert.equal(ANY_CORS_ORIGIN_RE.test(studioSnapshot.code), false);
  });
});
