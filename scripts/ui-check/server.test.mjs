// Unit tests for server/bootstrap helpers that do not need a running synapse binary.
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { createApiClient, randomPassword, redact } from "./bootstrap.mjs";
import { binaryName, checkUiDrift, parseListenLine, parseSetupTokenPath } from "./server.mjs";

test("parseListenLine extracts the loopback base URL from the synapse stderr banner", () => {
  const line = "[synapse] Go Core foundation listening on http://127.0.0.1:41235 (data_dir=/tmp/x)\n";
  assert.equal(parseListenLine(line), "http://127.0.0.1:41235");
  assert.equal(parseListenLine("[synapse] starting\n"), null);
});

test("parseSetupTokenPath reads the one-time token location from stderr", () => {
  const text = "[synapse] initial admin setup required; read one-time 0600 token at /tmp/d/.synapse-setup.token\n";
  assert.equal(parseSetupTokenPath(text), "/tmp/d/.synapse-setup.token");
  assert.equal(parseSetupTokenPath("nothing"), null);
});

test("binaryName adds .exe on Windows only", () => {
  assert.equal(binaryName("linux"), "synapse");
  assert.equal(binaryName("darwin"), "synapse");
  assert.equal(binaryName("win32"), "synapse.exe");
});

test("checkUiDrift warns when ui/src is newer than the embedded index.html", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "ui-check-drift-"));
  try {
    fs.mkdirSync(path.join(root, "ui", "src", "components"), { recursive: true });
    fs.mkdirSync(path.join(root, "internal", "ui", "static"), { recursive: true });
    const src = path.join(root, "ui", "src", "components", "A.tsx");
    const index = path.join(root, "internal", "ui", "static", "index.html");
    fs.writeFileSync(src, "x");
    fs.writeFileSync(index, "y");
    const old = new Date("2026-01-01T00:00:00Z");
    const recent = new Date("2026-06-01T00:00:00Z");
    fs.utimesSync(src, old, old);
    fs.utimesSync(index, recent, recent);
    assert.equal(checkUiDrift(root).stale, false);
    fs.utimesSync(src, recent, new Date("2026-07-01T00:00:00Z"));
    const drift = checkUiDrift(root);
    assert.equal(drift.stale, true);
    assert.match(drift.hint, /cd ui && npm ci && npm run build/);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test("randomPassword meets the 12-byte server minimum and never repeats", () => {
  const a = randomPassword();
  const b = randomPassword();
  assert.ok(a.length >= 20 && a.length <= 64);
  assert.notEqual(a, b);
  assert.match(a, /^[A-Za-z0-9_-]+$/);
});

test("redact removes secrets from error text", () => {
  assert.equal(redact("login failed for s3cret-value!", ["s3cret-value"]), "login failed for [redacted]!");
  assert.equal(redact("nothing here", ["", undefined]), "nothing here");
});

test("api client keeps the session cookie and sends CSRF on mutations", async () => {
  const calls = [];
  const fakeFetch = async (url, init) => {
    calls.push({ url, init });
    const first = calls.length === 1;
    return {
      ok: true,
      status: 200,
      headers: { getSetCookie: () => (first ? ["__Host-synapse_session=abc; Path=/; Secure; HttpOnly"] : []) },
      text: async () => JSON.stringify(first ? { ok: true, csrf_token: "tok" } : { ok: true }),
    };
  };
  const api = createApiClient("http://127.0.0.1:1", fakeFetch);
  await api.call("POST", "/api/v2/auth/login", { username: "u", password: "p" });
  await api.call("GET", "/api/v2/widgets");
  await api.call("POST", "/api/v2/widgets", { id: "w" });
  assert.equal(calls[0].init.headers["X-CSRF-Token"], undefined);
  assert.equal(calls[1].init.headers.Cookie, "__Host-synapse_session=abc");
  assert.equal(calls[1].init.headers["X-CSRF-Token"], undefined);
  assert.equal(calls[2].init.headers["X-CSRF-Token"], "tok");
  assert.equal(calls[2].init.headers.Origin, "http://127.0.0.1:1");
});

test("api client errors include status and server message but never the request body", async () => {
  const fakeFetch = async () => ({
    ok: false,
    status: 400,
    headers: { getSetCookie: () => [] },
    text: async () => JSON.stringify({ ok: false, error: "bad input" }),
  });
  const api = createApiClient("http://127.0.0.1:1", fakeFetch);
  await assert.rejects(api.call("POST", "/api/v2/auth/setup", { admin_password: "top-secret-pass" }), (err) => {
    assert.match(err.message, /POST \/api\/v2\/auth\/setup -> 400: bad input/);
    assert.ok(!err.message.includes("top-secret-pass"));
    return true;
  });
});
