const PLACEHOLDER_HTTPS_ORIGIN = "https://<your-core-domain>";

const INTERNAL_HOSTNAMES = new Set([
  "",
  "localhost",
  "127.0.0.1",
  "0.0.0.0",
  "::1",
  "[::1]",
  "core-gateway",
  "synapse-core",
  "synapse-core-gateway",
]);

function sanitizeShellTokenArg(value: string): string {
  return value.trim().replace(/[^a-zA-Z0-9._-]/g, "");
}

/**
 * Normalizes any Core URL candidate to a public `https://` enrollment origin.
 * Internal loopback or container hostnames resolve to `https://<your-core-domain>`,
 * and plain `http://` schemes are upgraded to `https://` while stripping internal
 * gateway ports (`8081`, `8082`, `80`).
 */
export function normalizeEnrollmentHttpsOrigin(rawUrl?: string): string {
  const candidate = String(
    rawUrl ||
      process.env.SYNAPSE_PUBLIC_URL ||
      process.env.NEXT_PUBLIC_GATEWAY_URL ||
      ""
  ).trim();
  if (!candidate || candidate.includes("<your-core-domain>")) {
    return PLACEHOLDER_HTTPS_ORIGIN;
  }

  const withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(candidate)
    ? candidate
    : `https://${candidate}`;

  try {
    const parsed = new URL(withScheme);
    const hostLower = parsed.hostname.toLowerCase();
    if (INTERNAL_HOSTNAMES.has(hostLower)) {
      return PLACEHOLDER_HTTPS_ORIGIN;
    }
    const cleanPort =
      parsed.port &&
      parsed.port !== "443" &&
      parsed.port !== "80" &&
      parsed.port !== "8081" &&
      parsed.port !== "8082"
        ? `:${parsed.port}`
        : "";
    return `https://${parsed.hostname}${cleanPort}`;
  } catch {
    return PLACEHOLDER_HTTPS_ORIGIN;
  }
}

export interface EnrollmentCommandOptions {
  gatewayUrl?: string;
  tier?: string;
  nodeId?: string;
}

/**
 * Generates an `https://`-only Axon installation snippet that prompts silently
 * for `SYNAPSE_JOIN_TOKEN` so the token never appears in CLI arguments or shell history.
 */
export function buildNodeInstallCommand(
  opts: EnrollmentCommandOptions = {}
): string {
  const origin = normalizeEnrollmentHttpsOrigin(opts.gatewayUrl);
  const tier =
    sanitizeShellTokenArg(opts.tier || "TIER_2_WORKSPACE_JAIL") ||
    "TIER_2_WORKSPACE_JAIL";
  const cleanNode = opts.nodeId ? sanitizeShellTokenArg(opts.nodeId) : "";
  const nodeArg = cleanNode ? ` --node-id ${cleanNode}` : "";
  return [
    `read -r -s -p "Join token: " SYNAPSE_JOIN_TOKEN; echo`,
    `curl -fsSL ${origin}/install.sh -o install-axon.sh`,
    `sudo SYNAPSE_JOIN_TOKEN="$SYNAPSE_JOIN_TOKEN" sh install-axon.sh --core ${origin} --tier ${tier}${nodeArg}`,
    `unset SYNAPSE_JOIN_TOKEN`,
  ].join("\n");
}

/**
 * Generates an `https://`-only `axon switch` snippet passing `SYNAPSE_JOIN_TOKEN`
 * via environment variable without exposing the token on the command line or in shell history.
 */
export function buildNodeSwitchCommand(
  opts: EnrollmentCommandOptions = {}
): string {
  const origin = normalizeEnrollmentHttpsOrigin(opts.gatewayUrl);
  const tier =
    sanitizeShellTokenArg(opts.tier || "TIER_2_WORKSPACE_JAIL") ||
    "TIER_2_WORKSPACE_JAIL";
  const cleanNode = opts.nodeId ? sanitizeShellTokenArg(opts.nodeId) : "";
  const nodeArg = cleanNode ? ` --node-id ${cleanNode}` : "";
  return [
    `read -r -s -p "Join token: " SYNAPSE_JOIN_TOKEN; echo`,
    `sudo SYNAPSE_JOIN_TOKEN="$SYNAPSE_JOIN_TOKEN" axon switch --core ${origin} --tier ${tier}${nodeArg} --restart`,
    `unset SYNAPSE_JOIN_TOKEN`,
  ].join("\n");
}
