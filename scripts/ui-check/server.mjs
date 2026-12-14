// Build, start and stop the synapse binary for a spawned ui-check run; embedded UI drift warning.
import { spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";

export class StartupError extends Error {}

export function binaryName(platform = process.platform) {
  return platform === "win32" ? "synapse.exe" : "synapse";
}

export function parseListenLine(text) {
  const m = /listening on (https?:\/\/(?:127\.0\.0\.1|\[::1\]|localhost):\d+)/.exec(text);
  return m ? m[1] : null;
}

export function parseSetupTokenPath(text) {
  const m = /read one-time 0600 token at (\S+)/.exec(text);
  return m ? m[1] : null;
}

function run(cmd, args, opts) {
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, args, { stdio: ["ignore", "pipe", "pipe"], ...opts });
    let output = "";
    child.stdout.on("data", (d) => (output += d));
    child.stderr.on("data", (d) => (output += d));
    child.on("error", reject);
    child.on("close", (code) => (code === 0 ? resolve(output) : reject(new StartupError(`${cmd} ${args.join(" ")} exited ${code}\n${output.slice(-2000)}`))));
  });
}

/** CGO_ENABLED=0 go build -o <outDir>/synapse ./cmd/synapse (binary lands outside the repository). */
export async function buildBinary(repoRoot, outDir) {
  const out = path.join(outDir, binaryName());
  await run("go", ["build", "-o", out, "./cmd/synapse"], { cwd: repoRoot, env: { ...process.env, CGO_ENABLED: "0" } });
  return out;
}

function newestMtime(dir) {
  let newest = 0;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, entry.name);
    if (entry.isDirectory()) newest = Math.max(newest, newestMtime(p));
    else newest = Math.max(newest, fs.statSync(p).mtimeMs);
  }
  return newest;
}

/** Warns (never builds) when ui/src was modified after internal/ui/static/index.html was generated. */
export function checkUiDrift(repoRoot) {
  const srcDir = path.join(repoRoot, "ui", "src");
  const index = path.join(repoRoot, "internal", "ui", "static", "index.html");
  if (!fs.existsSync(srcDir) || !fs.existsSync(index)) {
    return { stale: true, hint: "internal/ui/static/index.html or ui/src missing; run: cd ui && npm ci && npm run build" };
  }
  const stale = newestMtime(srcDir) > fs.statSync(index).mtimeMs + 1000;
  return {
    stale,
    hint: stale ? "ui/src is newer than internal/ui/static; the binary embeds the old UI. Rebuild with: cd ui && npm ci && npm run build" : "",
  };
}

export async function buildUi(repoRoot) {
  const npm = process.platform === "win32" ? "npm.cmd" : "npm";
  const cwd = path.join(repoRoot, "ui");
  await run(npm, ["ci"], { cwd, shell: process.platform === "win32" });
  await run(npm, ["run", "build"], { cwd, shell: process.platform === "win32" });
}

export function stopChild(child, timeoutMs = 5000) {
  return new Promise((resolve) => {
    if (!child || child.exitCode !== null || child.signalCode !== null) return resolve();
    const timer = setTimeout(() => {
      child.kill("SIGKILL");
    }, timeoutMs);
    child.once("exit", () => {
      clearTimeout(timer);
      resolve();
    });
    child.kill("SIGTERM");
  });
}

/** Starts synapse on 127.0.0.1:0 and resolves once the listen banner reports the bound port. */
export function startServer({ binary, dataDir, modules, timeoutMs = 20000 }) {
  return new Promise((resolve, reject) => {
    // An empty SYNAPSE_ENABLED_MODULES keeps the explicit --modules flag authoritative.
    const env = { ...process.env, SYNAPSE_ENABLED_MODULES: "", SYNAPSE_CORE_HTTP_ADDR: "" };
    const child = spawn(binary, ["--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", modules.join(",")], {
      env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stderr = "";
    let settled = false;
    const fail = (msg) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      void stopChild(child).then(() => reject(new StartupError(`${msg}\n--- synapse stderr (tail) ---\n${stderr.slice(-2000)}`)));
    };
    const timer = setTimeout(() => fail(`synapse did not report "listening on" within ${timeoutMs} ms`), timeoutMs);
    child.stdout.on("data", () => {});
    child.stderr.on("data", (d) => {
      stderr += d;
      const base = parseListenLine(stderr);
      if (base && !settled) {
        settled = true;
        clearTimeout(timer);
        resolve({
          base,
          child,
          setupTokenPath: parseSetupTokenPath(stderr) ?? path.join(dataDir, ".synapse-setup.token"),
          stderrTail: () => stderr.slice(-2000),
          stop: () => stopChild(child),
        });
      }
    });
    child.on("error", (err) => fail(`cannot start ${binary}: ${err.message}`));
    child.on("exit", (code, signal) => fail(`synapse exited early (code ${code}, signal ${signal})`));
  });
}
