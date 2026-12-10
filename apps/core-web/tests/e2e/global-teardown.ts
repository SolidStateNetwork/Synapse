import fs from "node:fs";

export default async function globalTeardown(): Promise<void> {
  const dir = process.env.SYNAPSE_E2E_DATA_DIR || "";
  if (dir && dir.includes("synapse-e2e-data-") && fs.existsSync(dir)) {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}
