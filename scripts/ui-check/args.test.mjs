// Unit tests for the ui-check command-line parser (pure logic, no browser).
import assert from "node:assert/strict";
import test from "node:test";
import { DEFAULTS, UsageError, helpText, parseArgs, viewportHeight } from "./args.mjs";

test("defaults: spawned mode with full matrix", () => {
  const opts = parseArgs([], {});
  assert.equal(opts.url, null);
  assert.equal(opts.binary, null);
  assert.equal(opts.build, true);
  assert.equal(opts.buildUi, false);
  assert.deepEqual(opts.modules, ["echo", "widgets", "status", "health", "alerts", "logs", "ai", "backup", "panic", "stacks", "deploy", "edge", "security", "archive"]);
  assert.deepEqual(opts.widths, [1440, 390]);
  assert.deepEqual(opts.langs, ["de", "en"]);
  assert.deepEqual(opts.roles, ["admin", "operator"]);
  assert.equal(opts.views, null);
  assert.equal(opts.out, null);
  assert.equal(opts.warnOnly, false);
  assert.equal(opts.keepServer, false);
  assert.equal(opts.help, false);
  assert.deepEqual(DEFAULTS.widths, [1440, 390]);
});

test("filters accept space and equals forms", () => {
  const opts = parseArgs(["--views", "widgets,status", "--widths=390", "--langs", "de", "--roles=operator"], {});
  assert.deepEqual(opts.views, ["widgets", "status"]);
  assert.deepEqual(opts.widths, [390]);
  assert.deepEqual(opts.langs, ["de"]);
  assert.deepEqual(opts.roles, ["operator"]);
});

test("boolean flags", () => {
  const opts = parseArgs(["--warn-only", "--keep-server", "--no-build", "--build-ui"], {});
  assert.equal(opts.warnOnly, true);
  assert.equal(opts.keepServer, true);
  assert.equal(opts.build, false);
  assert.equal(opts.buildUi, true);
  assert.equal(parseArgs(["-h"], {}).help, true);
  assert.equal(parseArgs(["--help"], {}).help, true);
});

test("--binary and --out keep their paths", () => {
  const opts = parseArgs(["--binary", "/opt/synapse/bin/synapse", "--out", "out/dir"], {});
  assert.equal(opts.binary, "/opt/synapse/bin/synapse");
  assert.equal(opts.out, "out/dir");
});

test("--modules accepts csv and trims entries", () => {
  assert.deepEqual(parseArgs(["--modules", " echo , widgets "], {}).modules, ["echo", "widgets"]);
});

test("--url mode reads credentials from flags before env", () => {
  const env = {
    SYNAPSE_UI_CHECK_ADMIN_USER: "env-admin",
    SYNAPSE_UI_CHECK_ADMIN_PASSWORD: "env-admin-secret",
    SYNAPSE_UI_CHECK_OPERATOR_USER: "env-op",
    SYNAPSE_UI_CHECK_OPERATOR_PASSWORD: "env-op-secret",
  };
  const fromEnv = parseArgs(["--url", "http://127.0.0.1:8090/"], env);
  assert.equal(fromEnv.url, "http://127.0.0.1:8090");
  assert.deepEqual(fromEnv.admin, { username: "env-admin", password: "env-admin-secret" });
  assert.deepEqual(fromEnv.operator, { username: "env-op", password: "env-op-secret" });

  const fromFlags = parseArgs(
    ["--url", "https://core.example.com", "--admin-user", "a", "--admin-password", "flag-secret"],
    env
  );
  assert.deepEqual(fromFlags.admin, { username: "a", password: "flag-secret" });
});

test("--url mode without credentials leaves roles unauthenticated", () => {
  const opts = parseArgs(["--url", "http://127.0.0.1:9999"], {});
  assert.equal(opts.admin, null);
  assert.equal(opts.operator, null);
});

test("credentials are ignored from env and rejected as flags without --url", () => {
  const opts = parseArgs([], { SYNAPSE_UI_CHECK_ADMIN_USER: "x", SYNAPSE_UI_CHECK_ADMIN_PASSWORD: "y" });
  assert.equal(opts.admin, null);
  assert.throws(() => parseArgs(["--admin-user", "x"], {}), UsageError);
});

test("rejects invalid input with UsageError", () => {
  const bad = [
    ["--unknown"],
    ["--widths"],
    ["--widths", "abc"],
    ["--widths", "100"],
    ["--langs", "fr"],
    ["--roles", "root"],
    ["--url", "ftp://example.com"],
    ["--url", "not a url"],
    ["--views", ""],
    ["--url", "http://127.0.0.1:1", "--binary", "x"],
    ["--url", "http://127.0.0.1:1", "--admin-user", "only-user"],
  ];
  for (const argv of bad) {
    assert.throws(() => parseArgs(argv, {}), UsageError, argv.join(" "));
  }
});

test("viewportHeight follows the 1440x900 / 390x844 convention", () => {
  assert.equal(viewportHeight(1440), 900);
  assert.equal(viewportHeight(1024), 900);
  assert.equal(viewportHeight(390), 844);
});

test("help text documents every flag and the exit codes", () => {
  const help = helpText();
  for (const flag of [
    "--url",
    "--admin-user",
    "--admin-password",
    "--operator-user",
    "--operator-password",
    "--binary",
    "--no-build",
    "--build-ui",
    "--modules",
    "--widths",
    "--langs",
    "--roles",
    "--views",
    "--out",
    "--warn-only",
    "--keep-server",
    "--help",
  ]) {
    assert.ok(help.includes(flag), `help mentions ${flag}`);
  }
  assert.match(help, /Exit codes/);
  assert.match(help, /SYNAPSE_UI_CHECK_ADMIN_PASSWORD/);
});
