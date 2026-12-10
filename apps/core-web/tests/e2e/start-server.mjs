#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const appRoot = path.resolve(__dirname, "../..");
const port = process.env.SYNAPSE_E2E_PORT || "3100";
const standaloneServer = path.join(appRoot, ".next", "standalone", "server.js");

if (!fs.existsSync(standaloneServer)) {
  const npmCmd = process.platform === "win32" ? "npm.cmd" : "npm";
  const buildRes = spawnSync(npmCmd, ["run", "build"], {
    cwd: appRoot,
    stdio: "inherit",
    shell: process.platform === "win32",
    env: {
      ...process.env,
      NEXT_TELEMETRY_DISABLED: "1",
    },
  });
  if ((buildRes.status ?? 1) !== 0) {
    process.exit(buildRes.status ?? 1);
  }
}

const child = spawn(process.execPath, [standaloneServer], {
  cwd: appRoot,
  stdio: "inherit",
  env: {
    ...process.env,
    PORT: port,
    HOSTNAME: "127.0.0.1",
    NEXT_TELEMETRY_DISABLED: "1",
  },
});

for (const sig of ["SIGINT", "SIGTERM"]) {
  process.on(sig, () => {
    child.kill(sig);
  });
}

child.on("exit", (code) => {
  process.exit(code ?? 0);
});
