// Command-line parsing for scripts/ui-check/run.mjs (pure, unit-tested in args.test.mjs).

export const DEFAULTS = Object.freeze({
  modules: ["echo", "widgets", "status", "health", "alerts", "logs", "ai", "backup", "panic", "stacks", "deploy", "edge", "security", "archive"],
  widths: [1440, 390],
  langs: ["de", "en"],
  roles: ["admin", "operator"],
});

export const SUPPORTED_LANGS = ["de", "en"];
export const SUPPORTED_ROLES = ["admin", "operator"];

export class UsageError extends Error {}

const VALUE_FLAGS = new Set([
  "--url",
  "--admin-user",
  "--admin-password",
  "--operator-user",
  "--operator-password",
  "--binary",
  "--modules",
  "--widths",
  "--langs",
  "--roles",
  "--views",
  "--out",
]);
const BOOL_FLAGS = new Set(["--no-build", "--build-ui", "--warn-only", "--keep-server", "--help", "-h"]);
const CREDENTIAL_FLAGS = ["--admin-user", "--admin-password", "--operator-user", "--operator-password"];

/** Viewport height convention: 1440x900 desktop, 390x844 compact. */
export function viewportHeight(width) {
  return width >= 768 ? 900 : 844;
}

function csv(flag, raw) {
  const items = String(raw)
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
  if (items.length === 0) throw new UsageError(`${flag} needs at least one value`);
  return items;
}

function subset(flag, raw, allowed) {
  const items = csv(flag, raw);
  for (const item of items) {
    if (!allowed.includes(item)) throw new UsageError(`${flag}: unsupported value "${item}" (allowed: ${allowed.join(", ")})`);
  }
  return [...new Set(items)];
}

function widths(raw) {
  return csv("--widths", raw).map((item) => {
    const n = Number(item);
    if (!Number.isInteger(n) || n < 240 || n > 3840) throw new UsageError(`--widths: "${item}" is not an integer between 240 and 3840`);
    return n;
  });
}

function baseUrl(raw) {
  let parsed;
  try {
    parsed = new URL(raw);
  } catch {
    throw new UsageError(`--url: "${raw}" is not a valid URL`);
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") throw new UsageError("--url must use http:// or https://");
  return parsed.origin + parsed.pathname.replace(/\/+$/, "");
}

function credentials(user, password, label) {
  if (!user && !password) return null;
  if (!user || !password) throw new UsageError(`${label}: user and password must be provided together`);
  return { username: user, password };
}

/** Parses argv (without node/script) plus environment variables into run options. */
export function parseArgs(argv, env = process.env) {
  const raw = {};
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    const eq = arg.indexOf("=");
    const name = arg.startsWith("--") && eq > 0 ? arg.slice(0, eq) : arg;
    if (BOOL_FLAGS.has(name)) {
      if (eq > 0) throw new UsageError(`${name} does not take a value`);
      raw[name] = true;
    } else if (VALUE_FLAGS.has(name)) {
      let value;
      if (eq > 0) value = arg.slice(eq + 1);
      else {
        value = argv[i + 1];
        i += 1;
      }
      if (value === undefined || (eq < 0 && value.startsWith("--"))) throw new UsageError(`${name} needs a value`);
      raw[name] = value;
    } else {
      throw new UsageError(`unknown argument "${arg}" (see --help)`);
    }
  }

  const url = raw["--url"] !== undefined ? baseUrl(raw["--url"]) : null;
  if (!url) {
    const used = CREDENTIAL_FLAGS.filter((f) => raw[f] !== undefined);
    if (used.length) throw new UsageError(`${used.join(", ")} only apply together with --url`);
  } else if (raw["--binary"] !== undefined || raw["--modules"] !== undefined) {
    throw new UsageError("--binary/--modules cannot be combined with --url (the instance is not started by this script)");
  }

  const pick = (flag, envName) => raw[flag] ?? (url ? env[envName] : undefined);
  return {
    url,
    admin: url ? credentials(pick("--admin-user", "SYNAPSE_UI_CHECK_ADMIN_USER"), pick("--admin-password", "SYNAPSE_UI_CHECK_ADMIN_PASSWORD"), "admin") : null,
    operator: url
      ? credentials(pick("--operator-user", "SYNAPSE_UI_CHECK_OPERATOR_USER"), pick("--operator-password", "SYNAPSE_UI_CHECK_OPERATOR_PASSWORD"), "operator")
      : null,
    binary: raw["--binary"] ?? null,
    build: !raw["--no-build"],
    buildUi: Boolean(raw["--build-ui"]),
    modules: raw["--modules"] !== undefined ? csv("--modules", raw["--modules"]) : [...DEFAULTS.modules],
    widths: raw["--widths"] !== undefined ? widths(raw["--widths"]) : [...DEFAULTS.widths],
    langs: raw["--langs"] !== undefined ? subset("--langs", raw["--langs"], SUPPORTED_LANGS) : [...DEFAULTS.langs],
    roles: raw["--roles"] !== undefined ? subset("--roles", raw["--roles"], SUPPORTED_ROLES) : [...DEFAULTS.roles],
    views: raw["--views"] !== undefined ? csv("--views", raw["--views"]) : null,
    out: raw["--out"] ?? null,
    warnOnly: Boolean(raw["--warn-only"]),
    keepServer: Boolean(raw["--keep-server"]),
    help: Boolean(raw["--help"] || raw["-h"]),
  };
}

export function helpText() {
  return `Embedded UI browser check (screenshots + WCAG 2.1 AA axe + overflow + console) for the Synapse Go Core UI.

Usage:
  node scripts/ui-check/run.mjs [flags]        (from the repository root)
  cd ui && npm run ui:check -- [flags]

Default: builds ./cmd/synapse into a temp dir (CGO_ENABLED=0), starts it on 127.0.0.1:0 with a temp
--data-dir, completes first-start setup (random per-run passwords), seeds fixtures over /api/v2 and checks
every registered view (scripts/ui-check/views.mjs) for each width x language x role.

Flags:
  --url <base>                 Check an already running instance (no build, start, setup or seed).
  --admin-user <name>          Admin login for --url (env SYNAPSE_UI_CHECK_ADMIN_USER).
  --admin-password <secret>    Admin password for --url (env SYNAPSE_UI_CHECK_ADMIN_PASSWORD).
  --operator-user <name>       Optional operator login for --url (env SYNAPSE_UI_CHECK_OPERATOR_USER).
  --operator-password <secret> Optional operator password (env SYNAPSE_UI_CHECK_OPERATOR_PASSWORD).
  --binary <path>              Use a prebuilt synapse binary instead of building one.
  --no-build                   Skip the Go build; uses --binary or ./synapse in the repository root.
  --build-ui                   Run "cd ui && npm ci && npm run build" first (default: only warn on drift).
  --modules <csv>              Modules to enable (default ${DEFAULTS.modules.join(",")}).
  --widths <csv>               Viewport widths in px (default ${DEFAULTS.widths.join(",")}; heights 900 / 844).
  --langs <csv>                UI languages (default ${DEFAULTS.langs.join(",")}).
  --roles <csv>                Signed-in roles (default ${DEFAULTS.roles.join(",")}); signed-out views always run.
  --views <csv>                Only these view ids (see scripts/ui-check/views.mjs).
  --out <dir>                  Output directory (default test-results/ui-check/<UTC-timestamp>/).
  --warn-only                  Report findings but exit 0 (collecting findings only, never a pass).
  --keep-server                Leave the spawned server and temp dir running for debugging.
  --help, -h                   Show this help.

Output: <out>/result.json, <out>/summary.md, <out>/shots/<view>-<role>-<width>-<lang>.png, copied to
test-results/ui-check/latest.{json,md}.

Exit codes:
  0  every view is clean (warnings allowed), or --warn-only was given
  1  findings: axe violations, overflow, console/page errors, failed role checks
  2  usage, build, start, setup or seed failure
`;
}
