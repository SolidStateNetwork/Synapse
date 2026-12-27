import { checkUptime, installUptimeFixture } from "./uptime.mjs";
// Declarative registry of every embedded UI view the browser check visits.
// A new TabID in ui/src/App.tsx fails views.test.mjs until a view for it is registered here.

export const ALL_ROLES = ["anonymous", "admin", "operator"];

/** TabID (ui/src/App.tsx) -> catalog key of its navigation button label. */
export const TAB_LABELS = {
  modules: "tabs.modules",
  projects: "tabs.projects",
  nodes: "tabs.nodes",
  widgets: "tabs.widgets",
  status: "tabs.status",
  health: "tabs.health",
  alerts: "tabs.alerts",
  logs: "tabs.logs",
  ai: "tabs.ai",
  backups: "tabs.backups",
  panic: "tabs.panic",
  stacks: "tabs.stacks",
  deploy: "tabs.deploy",
  edge: "tabs.edge",
  secops: "tabs.secops",
  automation: "tabs.automation",
  archive: "tabs.archive",
  readiness: "tabs.readiness",
  cockpit: "tabs.cockpit",
  enroll: "tabs.connect_server",
  audit: "tabs.audit_jobs",
  security: "tabs.security_totp",
};

/** Tabs App.tsx renders only for admins; the operator run records them under expectedAbsent. */
export const ADMIN_ONLY_TABS = ["enroll", "audit"];

const BOTH = ["admin", "operator"];
const ADMIN = ["admin"];
const ANON = ["anonymous"];

async function heading(h, key, opts) {
  await h.page.getByRole("heading", { name: h.re(key, opts) }).first().waitFor();
}

async function openDialog(h, trigger) {
  await trigger.click();
  await h.page.getByRole("dialog").waitFor();
}

async function closeDialog(h) {
  await h.page.keyboard.press("Escape");
  await h.page.getByRole("dialog").waitFor({ state: "hidden" });
}

async function statusPage(h, slug, marker) {
  await h.tab("status");
  await h.page.locator("#status-page-select").selectOption(slug);
  await marker();
}

async function snapshot(h) {
  await h.page.getByRole("button", { name: h.re("status.snapshot_button") }).click();
  await h.page.getByText(h.re("status.snapshot_hash", { exact: false })).first().waitFor();
}

export function assertFormOpening({ top, fieldBottom, viewportHeight, focused }) {
  if (top < -1 || top >= viewportHeight || fieldBottom > viewportHeight) {
    throw new Error("Edit form heading and first field must be in the viewport");
  }
  if (!focused) throw new Error("Edit form must focus its first field");
}

async function widgetEditor(h) {
  const form = h.page.getByRole("form", { name: h.re("widgets.form_edit_title") });
  await form.waitFor();
  const id = await form.getAttribute("aria-labelledby");
  // Poll geometry directly: locator actions must not scroll the form on behalf of the application.
  await h.page.waitForFunction((headingId) => {
    const heading = document.getElementById(headingId);
    const region = heading?.closest('[role="region"]');
    const first = region?.querySelector("input");
    if (!heading || !region || !first) return false;
    const top = region.getBoundingClientRect().top;
    return top >= -1 && top < innerHeight && first.getBoundingClientRect().bottom <= innerHeight && document.activeElement === first;
  }, id);
  const metrics = await form.evaluate((element) => ({
    top: element.closest('[role="region"]').getBoundingClientRect().top,
    fieldBottom: element.querySelector("input").getBoundingClientRect().bottom,
    viewportHeight: innerHeight,
    focused: document.activeElement === element.querySelector("input"),
  }));
  assertFormOpening(metrics);
  return form;
}

async function assertEditReturn(h) {
  const opener = h.page.getByRole("button", { name: h.re("widgets.action_edit") }).first();
  await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
  if (!(await opener.evaluate((element) => document.activeElement === element))) {
    throw new Error("Closing the widget editor must return focus to its opener");
  }
}

async function prepareWidgetEdit(h) {
  await h.tab("widgets");
  const opener = h.page.getByRole("button", { name: h.re("widgets.action_edit") }).first();
  await h.page.emulateMedia({ reducedMotion: "reduce" });
  await opener.click();
  await widgetEditor(h);
  await h.page.keyboard.press("Escape");
  await assertEditReturn(h);
  await h.page.emulateMedia({ reducedMotion: "no-preference" });
  await opener.click();
  const form = await widgetEditor(h);
  // A state update must preserve focus on a field other than the opening target.
  const category = form.getByRole("textbox", { name: h.re("widgets.form_category") });
  const original = await category.inputValue();
  await category.fill(`${original}x`);
  if (!(await category.evaluate((element) => document.activeElement === element))) {
    throw new Error("Editing a field must not steal focus back to the title");
  }
  await category.fill(original);
}

async function healthEditor(h) {
  const form = h.page.getByRole("form", { name: h.re("health.form_edit_title") });
  await form.waitFor();
  const id = await form.getAttribute("aria-labelledby");
  await h.page.waitForFunction((headingId) => {
    const heading = document.getElementById(headingId);
    const region = heading?.closest('[role="region"]');
    const first = region?.querySelector("input");
    if (!heading || !region || !first) return false;
    const top = region.getBoundingClientRect().top;
    return top >= -1 && top < innerHeight && first.getBoundingClientRect().bottom <= innerHeight && document.activeElement === first;
  }, id);
  const metrics = await form.evaluate((element) => ({
    top: element.closest('[role="region"]').getBoundingClientRect().top,
    fieldBottom: element.querySelector("input").getBoundingClientRect().bottom,
    viewportHeight: innerHeight,
    focused: document.activeElement === element.querySelector("input"),
  }));
  assertFormOpening(metrics);
  return form;
}

async function assertHealthEditReturn(h) {
  const section = h.page.locator("section[aria-labelledby=health-monitors-heading]");
  const opener = section.getByRole("button", { name: h.re("health.action_edit") }).first();
  await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
  if (!(await opener.evaluate((element) => document.activeElement === element))) {
    throw new Error("Closing the health monitor editor must return focus to its opener");
  }
}

async function prepareHealthEdit(h) {
  await h.tab("health");
  const section = h.page.locator("section[aria-labelledby=health-monitors-heading]");
  const opener = section.getByRole("button", { name: h.re("health.action_edit") }).first();
  await h.page.emulateMedia({ reducedMotion: "reduce" });
  await opener.click();
  await healthEditor(h);
  await h.page.keyboard.press("Escape");
  await assertHealthEditReturn(h);
  await h.page.emulateMedia({ reducedMotion: "no-preference" });
  await opener.click();
  const form = await healthEditor(h);
  const targetInput = form.getByRole("textbox", { name: h.re("health.form_target_edit") });
  await targetInput.fill("http://127.0.0.1:8080/ok");
  if (!(await targetInput.evaluate((element) => document.activeElement === element))) {
    throw new Error("Editing target field must not steal focus back to the display name");
  }
  await targetInput.fill("");
}

async function alertsEditor(h) {
  const form = h.page.getByRole("form", { name: h.re("alerts.rule_form_edit_title") });
  await form.waitFor();
  const id = await form.getAttribute("aria-labelledby");
  await h.page.waitForFunction((headingId) => {
    const heading = document.getElementById(headingId);
    const region = heading?.closest('[role="region"]');
    const first = region?.querySelector("input");
    if (!heading || !region || !first) return false;
    const top = region.getBoundingClientRect().top;
    return top >= -1 && top < innerHeight && first.getBoundingClientRect().bottom <= innerHeight && document.activeElement === first;
  }, id);
  const metrics = await form.evaluate((element) => ({
    top: element.closest('[role="region"]').getBoundingClientRect().top,
    fieldBottom: element.querySelector("input").getBoundingClientRect().bottom,
    viewportHeight: innerHeight,
    focused: document.activeElement === element.querySelector("input"),
  }));
  assertFormOpening(metrics);
  return form;
}

async function assertAlertsEditReturn(h) {
  const section = h.page.locator("section[aria-labelledby=alerts-rules-heading]");
  const opener = section.getByRole("button", { name: h.re("alerts.action_edit") }).first();
  await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
  if (!(await opener.evaluate((element) => document.activeElement === element))) {
    throw new Error("Closing the alert rule editor must return focus to its opener");
  }
}

async function prepareAlertsEdit(h) {
  await h.tab("alerts");
  const section = h.page.locator("section[aria-labelledby=alerts-rules-heading]");
  const opener = section.getByRole("button", { name: h.re("alerts.action_edit") }).first();
  await h.page.emulateMedia({ reducedMotion: "reduce" });
  await opener.click();
  await alertsEditor(h);
  await h.page.keyboard.press("Escape");
  await assertAlertsEditReturn(h);
  await h.page.emulateMedia({ reducedMotion: "no-preference" });
  await opener.click();
  const form = await alertsEditor(h);
  const entityInput = form.getByRole("textbox", { name: h.re("alerts.rule_form_entity") });
  await entityInput.fill("monitor:local-http");
  if (!(await entityInput.evaluate((element) => document.activeElement === element))) {
    throw new Error("Editing entity filter must not steal focus back to the rule display name");
  }
  await entityInput.fill("");
}

async function logsEditor(h) {
  const form = h.page.getByRole("form", { name: h.re("logs.query_form_edit_title") });
  await form.waitFor();
  const id = await form.getAttribute("aria-labelledby");
  await h.page.waitForFunction((headingId) => {
    const heading = document.getElementById(headingId);
    const region = heading?.closest('[role="region"]');
    const first = region?.querySelector("input");
    if (!heading || !region || !first) return false;
    const top = region.getBoundingClientRect().top;
    return top >= -1 && top < innerHeight && first.getBoundingClientRect().bottom <= innerHeight && document.activeElement === first;
  }, id);
  const metrics = await form.evaluate((element) => ({
    top: element.closest('[role="region"]').getBoundingClientRect().top,
    fieldBottom: element.querySelector("input").getBoundingClientRect().bottom,
    viewportHeight: innerHeight,
    focused: document.activeElement === element.querySelector("input"),
  }));
  assertFormOpening(metrics);
  return form;
}

async function assertLogsEditReturn(h) {
  const section = h.page.locator("section[aria-labelledby=logs-queries-heading]");
  const opener = section.getByRole("button", { name: h.re("logs.action_edit") }).first();
  await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
  if (!(await opener.evaluate((element) => document.activeElement === element))) {
    throw new Error("Closing the saved-query editor must return focus to its opener");
  }
}

async function prepareLogsEdit(h) {
  await h.tab("logs");
  const section = h.page.locator("section[aria-labelledby=logs-queries-heading]");
  const opener = section.getByRole("button", { name: h.re("logs.action_edit") }).first();
  await h.page.emulateMedia({ reducedMotion: "reduce" });
  await opener.click();
  await logsEditor(h);
  await h.page.keyboard.press("Escape");
  await assertLogsEditReturn(h);
  await h.page.emulateMedia({ reducedMotion: "no-preference" });
  await opener.click();
  const form = await logsEditor(h);
  const containsInput = form.getByRole("textbox", { name: h.re("logs.query_form_contains") });
  await containsInput.fill("upstream");
  if (!(await containsInput.evaluate((element) => document.activeElement === element))) {
    throw new Error("Editing contains filter must not steal focus back to the saved-query display name");
  }
  await containsInput.fill("");
}

async function aiEditor(h) {
  const form = h.page.getByRole("form", { name: h.re("ai.provider_form_edit_title") });
  await form.waitFor();
  const id = await form.getAttribute("aria-labelledby");
  await h.page.waitForFunction((headingId) => {
    const heading = document.getElementById(headingId);
    const region = heading?.closest('[role="region"]');
    const first = region?.querySelector("input");
    if (!heading || !region || !first) return false;
    const top = region.getBoundingClientRect().top;
    return top >= -1 && top < innerHeight && first.getBoundingClientRect().bottom <= innerHeight && document.activeElement === first;
  }, id);
  const metrics = await form.evaluate((element) => ({
    top: element.closest('[role="region"]').getBoundingClientRect().top,
    fieldBottom: element.querySelector("input").getBoundingClientRect().bottom,
    viewportHeight: innerHeight,
    focused: document.activeElement === element.querySelector("input"),
  }));
  assertFormOpening(metrics);
  return form;
}

async function assertAIEditReturn(h) {
  const section = h.page.locator("section[aria-labelledby=ai-providers-heading]");
  const opener = section.getByRole("button", { name: h.re("ai.action_edit") }).first();
  await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
  if (!(await opener.evaluate((element) => document.activeElement === element))) {
    throw new Error("Closing the AI provider editor must return focus to its opener");
  }
}

async function prepareAIEdit(h) {
  await h.tab("ai");
  const section = h.page.locator("section[aria-labelledby=ai-providers-heading]");
  const opener = section.getByRole("button", { name: h.re("ai.action_edit") }).first();
  await h.page.emulateMedia({ reducedMotion: "reduce" });
  await opener.click();
  await aiEditor(h);
  await h.page.keyboard.press("Escape");
  await assertAIEditReturn(h);
  await h.page.emulateMedia({ reducedMotion: "no-preference" });
  await opener.click();
  const form = await aiEditor(h);
  const urlInput = form.getByRole("textbox", { name: h.re("ai.provider_form_base_url") });
  const original = await urlInput.inputValue();
  await urlInput.fill("https://api.example.com/v1");
  if (!(await urlInput.evaluate((element) => document.activeElement === element))) {
    throw new Error("Editing base URL must not steal focus back to the model field");
  }
  await urlInput.fill(original);
}

async function backupsEditor(h) {
  const form = h.page.getByRole("form", { name: h.re("backups.policy_form_edit_title") });
  await form.waitFor();
  const id = await form.getAttribute("aria-labelledby");
  await h.page.waitForFunction((headingId) => {
    const heading = document.getElementById(headingId);
    const region = heading?.closest('[role="region"]');
    const first = region?.querySelector("input");
    if (!heading || !region || !first) return false;
    const top = region.getBoundingClientRect().top;
    return top >= -1 && top < innerHeight && first.getBoundingClientRect().bottom <= innerHeight && document.activeElement === first;
  }, id);
  const metrics = await form.evaluate((element) => ({
    top: element.closest('[role="region"]').getBoundingClientRect().top,
    fieldBottom: element.querySelector("input").getBoundingClientRect().bottom,
    viewportHeight: innerHeight,
    focused: document.activeElement === element.querySelector("input"),
  }));
  assertFormOpening(metrics);
  return form;
}

async function assertBackupsEditReturn(h) {
  const section = h.page.locator("section[aria-labelledby=backups-policies-heading]");
  const opener = section.getByRole("button", { name: h.re("backups.action_edit") }).last();
  await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
  if (!(await opener.evaluate((element) => document.activeElement === element))) {
    throw new Error("Closing the backup policy editor must return focus to its opener");
  }
}

async function prepareBackupsEdit(h) {
  await h.tab("backups");
  const section = h.page.locator("section[aria-labelledby=backups-policies-heading]");
  // Target the last policy row (pbs-fleet-verify) so conditional PBS fields and clear_pbs_credentials render.
  const opener = section.getByRole("button", { name: h.re("backups.action_edit") }).last();
  await h.page.emulateMedia({ reducedMotion: "reduce" });
  await opener.click();
  await backupsEditor(h);
  await h.page.keyboard.press("Escape");
  await assertBackupsEditReturn(h);
  await h.page.emulateMedia({ reducedMotion: "no-preference" });
  await opener.click();
  const form = await backupsEditor(h);
  const datastoreInput = form.getByRole("textbox", { name: h.re("backups.policy_form_pbs_datastore") });
  const original = await datastoreInput.inputValue();
  await datastoreInput.fill(`${original}-x`);
  if (!(await datastoreInput.evaluate((element) => document.activeElement === element))) {
    throw new Error("Editing PBS datastore must not steal focus back to the display name field");
  }
  await datastoreInput.fill(original);
}

const operationsMarker = (h) => () => h.page.getByText("Backup window overrun", { exact: true }).first().waitFor();
const emptyPageMarker = (h) => () => h.page.getByText(h.re("status.components_empty")).first().waitFor();

export const VIEWS = [
  {
    id: "setup",
    phase: "pre-setup",
    roles: ANON,
    description: "First-start setup wizard before any admin exists",
    labels: ["setup.title"],
    prepare: async (h) => {
      await h.goto("/");
      await heading(h, "setup.title");
      await h.page.locator("#setup-token").waitFor();
    },
  },
  {
    id: "login",
    phase: "anonymous",
    roles: ANON,
    description: "Signed-out login form (username, password, TOTP)",
    labels: ["login.title"],
    prepare: async (h) => {
      await h.goto("/");
      await heading(h, "login.title");
      await h.page.locator("#login-user").waitFor();
    },
  },
  {
    id: "login-recovery",
    phase: "anonymous",
    roles: ANON,
    description: "Login form switched to recovery-code input",
    labels: ["login.title", "login.use_recovery"],
    prepare: async (h) => {
      await h.goto("/");
      await heading(h, "login.title");
      await h.page.getByRole("button", { name: h.re("login.use_recovery") }).click();
      await h.page.locator("#login-recovery").waitFor();
    },
  },
  {
    id: "login-error",
    phase: "anonymous",
    roles: ANON,
    description: "Login error alert after a wrong password for an unknown user (expected 401)",
    labels: ["login.title", "login.submit"],
    prepare: async (h) => {
      await h.goto("/");
      await heading(h, "login.title");
      await h.page.locator("#login-user").fill("ui-check-unknown-user");
      await h.page.locator("#login-pass").fill(h.throwawaySecret());
      await h.page.getByRole("button", { name: h.re("login.submit") }).click();
      await h.page.locator(".syn-alert-err").first().waitFor();
    },
  },
  {
    id: "modules",
    phase: "session",
    roles: BOTH,
    tab: "modules",
    description: "Module supervisor table (status, contract, circuit, rights; admin actions)",
    labels: ["modules.title"],
    prepare: async (h) => {
      await h.tab("modules");
      await heading(h, "modules.title");
      await h.page.locator(".syn-table tbody tr").first().waitFor();
    },
  },
  {
    id: "projects",
    phase: "session",
    roles: BOTH,
    tab: "projects",
    description: "Project registry table (admin: plus create-project form)",
    labels: ["projects.title"],
    prepare: async (h) => {
      await h.tab("projects");
      await heading(h, "projects.title");
      await h.page.locator(".syn-table tbody tr").first().waitFor();
    },
  },
  {
    id: "projects-rename",
    phase: "session",
    roles: ADMIN,
    tab: "projects",
    seeded: true,
    description: "Inline project rename inputs opened on the first project row",
    labels: ["projects.title", "projects.action_rename", "projects.edit_name_label", "projects.action_cancel"],
    prepare: async (h) => {
      await h.tab("projects");
      await heading(h, "projects.title");
      await h.page.getByRole("button", { name: h.re("projects.action_rename") }).first().click();
      await h.page.getByRole("textbox", { name: h.re("projects.edit_name_label") }).first().waitFor();
    },
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("projects.action_cancel") }).first().click();
    },
  },
  {
    id: "nodes",
    phase: "session",
    roles: BOTH,
    tab: "nodes",
    description: "Read-only node table (empty state: nodes need a real mTLS agent)",
    labels: ["nodes.title"],
    prepare: async (h) => {
      await h.tab("nodes");
      await heading(h, "nodes.title");
    },
  },
  {
    id: "widgets",
    phase: "session",
    roles: BOTH,
    tab: "widgets",
    description: "Widget tiles grouped by category with probe states (admin: plus create form)",
    labels: ["widgets.title"],
    prepare: async (h) => {
      await h.tab("widgets");
      await heading(h, "widgets.title");
      if (h.seeded) await h.page.locator(".syn-widget-tile").first().waitFor();
    },
    facts: async (h) => ({ widgetTiles: await h.page.locator(".syn-widget-tile").count() }),
  },
  {
    id: "widgets-edit",
    phase: "session",
    roles: ADMIN,
    tab: "widgets",
    seeded: true,
    description: "Widget edit form opened from the first tile",
    labels: ["widgets.action_edit", "widgets.form_edit_title", "widgets.form_cancel", "widgets.form_category"],
    prepare: prepareWidgetEdit,
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("widgets.form_cancel") }).first().click();
      await assertEditReturn(h);
    },
  },
  {
    id: "widgets-edit-save",
    phase: "session",
    roles: ADMIN,
    tab: "widgets",
    seeded: true,
    mutates: true,
    description: "Saving an unchanged widget returns focus to the edit opener",
    labels: ["widgets.action_edit", "widgets.form_edit_title", "widgets.form_submit_save"],
    prepare: async (h) => {
      await h.tab("widgets");
      await h.page.getByRole("button", { name: h.re("widgets.action_edit") }).first().click();
      await widgetEditor(h);
    },
    cleanup: async (h) => {
      const response = h.page.waitForResponse((res) => res.request().method() === "PATCH" && res.url().includes("/api/v2/widgets/"));
      await h.page.getByRole("button", { name: h.re("widgets.form_submit_save") }).click();
      if (!(await response).ok()) throw new Error("Saving the widget failed");
      await h.page.getByRole("form", { name: h.re("widgets.form_edit_title") }).waitFor({ state: "hidden" });
      await h.page.waitForLoadState("networkidle");
      await assertEditReturn(h);
    },
  },
  {
    id: "widgets-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "widgets",
    seeded: true,
    description: "Widget delete confirmation dialog (closed with Escape, nothing deleted)",
    labels: ["widgets.action_delete"],
    prepare: async (h) => {
      await h.tab("widgets");
      await openDialog(h, h.page.getByRole("button", { name: h.re("widgets.action_delete") }).first());
    },
    cleanup: closeDialog,
  },
  {
    id: "status-empty",
    phase: "session",
    roles: BOTH,
    tab: "status",
    seeded: true,
    description: "Status page without components or incidents, snapshot preview built",
    labels: ["status.components_empty", "status.snapshot_button", "status.snapshot_hash"],
    prepare: async (h) => {
      await statusPage(h, "customer-portal", emptyPageMarker(h));
      await snapshot(h);
    },
  },
  {
    id: "status",
    phase: "session",
    roles: BOTH,
    tab: "status",
    seeded: true,
    description: "Populated status page (manual/widget/health components, open + resolved incident) with snapshot preview",
    labels: ["status.snapshot_button", "status.snapshot_hash"],
    prepare: async (h) => {
      await statusPage(h, "operations", operationsMarker(h));
      await snapshot(h);
      await checkUptime(h, false);
    },
  },
  {
    id: "status-uptime-fixture",
    phase: "session",
    roles: BOTH,
    tab: "status",
    seeded: true,
    description: "Explicit synthetic response fixture: unknown/down/partial/up uptime and keyboard-opened daily list",
    labels: ["status.uptime_details", "status.uptime_unknown"],
    prepare: async (h) => {
      await statusPage(h, "operations", operationsMarker(h));
      await installUptimeFixture(h);
      await snapshot(h);
      await checkUptime(h, true);
    },
    cleanup: async (h) => h.page.unroute("**/api/v2/status/pages/operations/snapshot"),
  },
  ...[
    ["status-create-page", "status.create_page_title", "status.form_slug"],
    ["status-add-component", "status.add_component_title", "status.form_component_name"],
    ["status-open-incident", "status.open_incident_title", "status.form_incident_title"],
  ].map(([id, title, field]) => ({
    id,
    phase: "session",
    roles: ADMIN,
    tab: "status",
    seeded: true,
    description: "Permanently visible named status form with a labelled first input",
    labels: [title, field],
    prepare: async (h) => {
      await statusPage(h, "operations", operationsMarker(h));
      const form = h.page.getByRole("form", { name: h.re(title) });
      await form.waitFor();
      await form.getByRole("textbox", { name: h.re(field) }).focus();
    },
  })),
  {
    id: "status-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "status",
    seeded: true,
    description: "Status component delete confirmation dialog",
    labels: ["status.action_delete"],
    prepare: async (h) => {
      await statusPage(h, "operations", operationsMarker(h));
      const section = h.page.locator("section[aria-labelledby=status-components-heading]");
      await openDialog(h, section.getByRole("button", { name: h.re("status.action_delete") }).first());
    },
    cleanup: closeDialog,
  },
  {
    id: "status-page-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "status",
    seeded: true,
    description: "Status page delete confirmation dialog",
    labels: ["status.delete_page"],
    prepare: async (h) => {
      await statusPage(h, "operations", operationsMarker(h));
      await openDialog(h, h.page.getByRole("button", { name: h.re("status.delete_page") }));
    },
    cleanup: closeDialog,
  },
  {
    id: "health",
    phase: "session",
    roles: BOTH,
    tab: "health",
    description: "Health shadow monitors, probe samples, incidents, host & container telemetry, and target-free export",
    labels: [
      "health.title",
      "health.monitors_title",
      "health.incidents_title",
      "health.hosts_title",
      "health.export_title",
      "health.action_edit",
      "health.action_delete",
      "health.form_create_title",
      "health.read_only_hint",
    ],
    prepare: async (h) => {
      await h.tab("health");
      await heading(h, "health.title");
      await heading(h, "health.hosts_title");
      if (h.seeded) {
        await h.page.locator("section[aria-labelledby=health-monitors-heading] tbody tr").first().waitFor();
        await h.page.locator("section[aria-labelledby=health-samples-heading] tbody tr").first().waitFor();
        await h.page.locator("section[aria-labelledby=health-incidents-heading] tbody tr").first().waitFor();
        if (h.hostsSeeded !== false) {
          await h.page.locator("section[aria-labelledby=health-hosts-heading] tbody tr td[data-label]").first().waitFor();
          await h.page.locator("section[aria-labelledby=health-hosts-heading] tbody tr").nth(1).waitFor();
        }
      }
    },
    facts: async (h) => {
      const monitorsSection = h.page.locator("section[aria-labelledby=health-monitors-heading]");
      const hostsSection = h.page.locator("section[aria-labelledby=health-hosts-heading]");
      return {
        monitors: await monitorsSection.locator("tbody tr").count(),
        hosts: await hostsSection.locator("tbody tr td[data-label]").count() > 0 ? await hostsSection.locator("tbody tr").count() : 0,
        createForms: await h.page.getByRole("form", { name: h.re("health.form_create_title") }).count(),
        editButtons: await monitorsSection.getByRole("button", { name: h.re("health.action_edit") }).count(),
        deleteButtons: await monitorsSection.getByRole("button", { name: h.re("health.action_delete") }).count(),
        readOnlyHint: await h.page.getByText(h.re("health.read_only_hint")).count(),
      };
    },
  },
  {
    id: "health-host-history",
    phase: "session",
    roles: BOTH,
    tab: "health",
    seeded: true,
    description: "Host metrics history sub-card opened for a seeded node and closed with focus return",
    labels: [
      "health.hosts_title",
      "health.hosts_action_history",
      "health.hosts_history_title",
      "health.hosts_history_close",
    ],
    prepare: async (h) => {
      await h.tab("health");
      const hostsSection = h.page.locator("section[aria-labelledby=health-hosts-heading]");
      await hostsSection.getByText("edge-node-01", { exact: true }).first().waitFor();
      await hostsSection.getByRole("button", { name: h.re("health.hosts_action_history") }).first().click();
      const historySection = h.page.locator("section[aria-labelledby=health-host-history-heading]");
      await historySection.waitFor();
      await historySection.locator("tbody tr td[data-label]").first().waitFor();
    },
    cleanup: async (h) => {
      const historySection = h.page.locator("section[aria-labelledby=health-host-history-heading]");
      await historySection.getByRole("button", { name: h.re("health.hosts_history_close") }).click();
      await historySection.waitFor({ state: "hidden" });
      const hostsSection = h.page.locator("section[aria-labelledby=health-hosts-heading]");
      const opener = hostsSection.getByRole("button", { name: h.re("health.hosts_action_history") }).first();
      await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
      if (!(await opener.evaluate((element) => document.activeElement === element))) {
        throw new Error("Closing host metrics history must return focus to its opener button");
      }
    },
  },
  {
    id: "health-edit",
    phase: "session",
    roles: ADMIN,
    tab: "health",
    seeded: true,
    description: "Health monitor edit form opened from the first monitor row",
    labels: ["health.action_edit", "health.form_edit_title", "health.form_cancel", "health.form_target_edit"],
    prepare: prepareHealthEdit,
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("health.form_cancel") }).first().click();
      await assertHealthEditReturn(h);
    },
  },
  {
    id: "health-edit-save",
    phase: "session",
    roles: ADMIN,
    tab: "health",
    seeded: true,
    mutates: true,
    description: "Saving an unchanged health monitor omits empty target on PATCH and returns focus to opener",
    labels: ["health.action_edit", "health.form_edit_title", "health.form_submit_save"],
    prepare: async (h) => {
      await h.tab("health");
      const section = h.page.locator("section[aria-labelledby=health-monitors-heading]");
      await section.getByRole("button", { name: h.re("health.action_edit") }).first().click();
      await healthEditor(h);
    },
    cleanup: async (h) => {
      const response = h.page.waitForResponse(
        (res) => res.request().method() === "PATCH" && res.url().includes("/api/v2/health/monitors/")
      );
      await h.page.getByRole("button", { name: h.re("health.form_submit_save") }).click();
      const settled = await response;
      const sentBody = JSON.parse(settled.request().postData() || "{}");
      if ("target" in sentBody) {
        throw new Error("PATCH payload must omit empty target to preserve stored target");
      }
      if (!settled.ok()) throw new Error("Saving the health monitor failed");
      await h.page.getByRole("form", { name: h.re("health.form_edit_title") }).waitFor({ state: "hidden" });
      await h.page.waitForLoadState("networkidle");
      await assertHealthEditReturn(h);
    },
  },
  {
    id: "health-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "health",
    seeded: true,
    description: "Health monitor delete confirmation dialog (closed with Escape, nothing deleted)",
    labels: ["health.action_delete"],
    prepare: async (h) => {
      await h.tab("health");
      const section = h.page.locator("section[aria-labelledby=health-monitors-heading]");
      await openDialog(h, section.getByRole("button", { name: h.re("health.action_delete") }).first());
    },
    cleanup: closeDialog,
  },
  {
    id: "alerts",
    phase: "session",
    roles: BOTH,
    tab: "alerts",
    description: "Alerts shadow incidents, rules, silences, write-only Vault channel statuses, deliveries, and morning briefings",
    labels: [
      "alerts.title",
      "alerts.incidents_title",
      "alerts.rules_title",
      "alerts.silences_title",
      "alerts.channels_title",
      "alerts.deliveries_title",
      "alerts.briefings_title",
      "alerts.action_ack",
      "alerts.action_edit",
      "alerts.action_delete",
      "alerts.generate_briefing",
      "alerts.rule_form_create_title",
      "alerts.silence_form_title",
      "alerts.channel_form_title",
      "alerts.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("alerts");
      await heading(h, "alerts.title");
      await heading(h, "alerts.channels_title");
      if (h.seeded && h.alertsSeeded !== false) {
        await h.page.locator("section[aria-labelledby=alerts-rules-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=alerts-silences-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=alerts-briefings-heading] article").first().waitFor();
        if (h.hostsSeeded !== false) {
          await h.page.locator("section[aria-labelledby=alerts-incidents-heading] tbody tr td[data-label]").first().waitFor();
          await h.page.locator("section[aria-labelledby=alerts-deliveries-heading] tbody tr td[data-label]").first().waitFor();
        }
      }
    },
    facts: async (h) => {
      const incidentsSection = h.page.locator("section[aria-labelledby=alerts-incidents-heading]");
      const rulesSection = h.page.locator("section[aria-labelledby=alerts-rules-heading]");
      const silencesSection = h.page.locator("section[aria-labelledby=alerts-silences-heading]");
      const channelsSection = h.page.locator("section[aria-labelledby=alerts-channels-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      return {
        rules: await countRows(rulesSection),
        silences: await countRows(silencesSection),
        incidents: await countRows(incidentsSection),
        ackButtons: await incidentsSection.getByRole("button", { name: h.re("alerts.action_ack") }).count(),
        generateBriefingButtons: await h.page.getByRole("button", { name: h.re("alerts.generate_briefing") }).count(),
        ruleCreateForms: await h.page.getByRole("form", { name: h.re("alerts.rule_form_create_title") }).count(),
        silenceForms: await h.page.getByRole("form", { name: h.re("alerts.silence_form_title") }).count(),
        channelForms: await h.page.getByRole("form", { name: h.re("alerts.channel_form_title") }).count(),
        ruleEditButtons: await rulesSection.getByRole("button", { name: h.re("alerts.action_edit") }).count(),
        ruleDeleteButtons: await rulesSection.getByRole("button", { name: h.re("alerts.action_delete") }).count(),
        silenceDeleteButtons: await silencesSection.getByRole("button", { name: h.re("alerts.action_delete") }).count(),
        channelActionButtons: await channelsSection.getByRole("button").count(),
        operatorHint: await h.page.getByText(h.re("alerts.operator_hint")).count(),
      };
    },
  },
  {
    id: "alerts-edit",
    phase: "session",
    roles: ADMIN,
    tab: "alerts",
    seeded: true,
    description: "Alert rule edit form opened from the first rule row with reduced-motion focus restoration",
    labels: ["alerts.action_edit", "alerts.rule_form_edit_title", "alerts.form_cancel", "alerts.rule_form_entity"],
    prepare: prepareAlertsEdit,
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("alerts.form_cancel") }).first().click();
      await assertAlertsEditReturn(h);
    },
  },
  {
    id: "alerts-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "alerts",
    seeded: true,
    description: "Alert rule delete confirmation dialog (closed with Escape, nothing deleted)",
    labels: ["alerts.action_delete"],
    prepare: async (h) => {
      await h.tab("alerts");
      const section = h.page.locator("section[aria-labelledby=alerts-rules-heading]");
      await openDialog(h, section.getByRole("button", { name: h.re("alerts.action_delete") }).first());
    },
    cleanup: closeDialog,
  },
  {
    id: "logs",
    phase: "session",
    roles: BOTH,
    tab: "logs",
    description: "Logs shadow explorer, secret-scrubbed live workspace query, error-burst check, saved queries, and stream bookmarks",
    labels: [
      "logs.title",
      "logs.explorer_title",
      "logs.burst_title",
      "logs.burst_window_label",
      "logs.queries_title",
      "logs.bookmarks_title",
      "logs.query_submit",
      "logs.burst_submit",
      "logs.burst_detected_badge",
      "logs.summary_redacted",
      "logs.action_load_query",
      "logs.action_jump_bookmark",
      "logs.action_bookmark_ts",
      "logs.action_edit",
      "logs.action_delete",
      "logs.query_form_create_title",
      "logs.bookmark_form_title",
      "logs.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("logs");
      await heading(h, "logs.title");
      await heading(h, "logs.explorer_title");
      await heading(h, "logs.queries_title");
      await heading(h, "logs.bookmarks_title");
      if (h.seeded && h.logsSeeded !== false) {
        const explorerSection = h.page.locator("section[aria-labelledby=logs-explorer-heading]");
        const queriesSection = h.page.locator("section[aria-labelledby=logs-queries-heading]");
        const bookmarksSection = h.page.locator("section[aria-labelledby=logs-bookmarks-heading]");
        await queriesSection.locator("tbody tr td[data-label]").first().waitFor();
        await bookmarksSection.locator("tbody tr td[data-label]").first().waitFor();
        await queriesSection.getByRole("button", { name: h.re("logs.action_load_query") }).first().click();
        await explorerSection.getByRole("button", { name: h.re("logs.query_submit") }).click();
        await explorerSection.locator("tbody tr td[data-label]").first().waitFor();
        await explorerSection.getByText("[REDACTED_SECRET]").first().waitFor();
        // Use a 30-min window so seeded ERROR fixtures never age out of the default 300s window late in the 228-check matrix.
        await explorerSection.getByLabel(h.re("logs.burst_window_label")).fill("1800");
        await explorerSection.getByRole("button", { name: h.re("logs.burst_submit") }).click();
        await explorerSection.getByText(h.re("logs.burst_detected_badge")).first().waitFor();
        const leaked = await h.page.evaluate(
          () =>
            document.body.textContent.includes("syn-demo-token-fixture") ||
            document.body.textContent.includes("syn-demo-fallback-fixture")
        );
        if (leaked) {
          throw new Error("Unredacted synthetic secret token leaked into Logs DOM");
        }
      }
    },
    facts: async (h) => {
      const explorerSection = h.page.locator("section[aria-labelledby=logs-explorer-heading]");
      const queriesSection = h.page.locator("section[aria-labelledby=logs-queries-heading]");
      const bookmarksSection = h.page.locator("section[aria-labelledby=logs-bookmarks-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      const rawSecretLeaks = await h.page.evaluate(() =>
        Number(
          document.body.textContent.includes("syn-demo-token-fixture") ||
            document.body.textContent.includes("syn-demo-fallback-fixture")
        )
      );
      return {
        queries: await countRows(queriesSection),
        bookmarks: await countRows(bookmarksSection),
        scrubbedEntries: await countRows(explorerSection),
        rawSecretLeaks,
        runQueryButtons: await explorerSection.getByRole("button", { name: h.re("logs.query_submit") }).count(),
        evaluateBurstButtons: await explorerSection.getByRole("button", { name: h.re("logs.burst_submit") }).count(),
        loadQueryButtons: await queriesSection.getByRole("button", { name: h.re("logs.action_load_query") }).count(),
        jumpBookmarkButtons: await bookmarksSection.getByRole("button", { name: h.re("logs.action_jump_bookmark") }).count(),
        queryCreateForms: await h.page.getByRole("form", { name: h.re("logs.query_form_create_title") }).count(),
        bookmarkForms: await h.page.getByRole("form", { name: h.re("logs.bookmark_form_title") }).count(),
        queryEditButtons: await queriesSection.getByRole("button", { name: h.re("logs.action_edit") }).count(),
        queryDeleteButtons: await queriesSection.getByRole("button", { name: h.re("logs.action_delete") }).count(),
        bookmarkDeleteButtons: await bookmarksSection.getByRole("button", { name: h.re("logs.action_delete") }).count(),
        bookmarkTimestampButtons: await explorerSection.getByRole("button", { name: h.re("logs.action_bookmark_ts") }).count(),
        operatorHint: await h.page.getByText(h.re("logs.operator_hint")).count(),
      };
    },
  },
  {
    id: "logs-edit",
    phase: "session",
    roles: ADMIN,
    tab: "logs",
    seeded: true,
    description: "Saved log query edit form opened from the first row with reduced-motion focus restoration",
    labels: ["logs.action_edit", "logs.query_form_edit_title", "logs.form_cancel", "logs.query_form_contains"],
    prepare: prepareLogsEdit,
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("logs.form_cancel") }).first().click();
      await assertLogsEditReturn(h);
    },
  },
  {
    id: "logs-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "logs",
    seeded: true,
    description: "Saved log query delete confirmation dialog (closed with Escape, nothing deleted)",
    labels: ["logs.action_delete"],
    prepare: async (h) => {
      await h.tab("logs");
      const section = h.page.locator("section[aria-labelledby=logs-queries-heading]");
      await openDialog(h, section.getByRole("button", { name: h.re("logs.action_delete") }).first());
    },
    cleanup: closeDialog,
  },
  {
    id: "ai",
    phase: "session",
    roles: BOTH,
    tab: "ai",
    description: "Embedded AI chat, providers, budgets, usage log, and admin-only MCP API keys",
    labels: [
      "ai.title",
      "ai.chat_title",
      "ai.providers_title",
      "ai.budgets_title",
      "ai.usage_title",
      "ai.mcp_title",
      "ai.chat_send",
      "ai.chat_new_title_heading",
      "ai.chat_conv_delete",
      "ai.action_edit",
      "ai.action_delete",
      "ai.action_revoke",
      "ai.provider_form_create_title",
      "ai.budget_form_title",
      "ai.mcp_form_title",
      "ai.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("ai");
      await heading(h, "ai.title");
      await heading(h, "ai.chat_title");
      await heading(h, "ai.providers_title");
      await heading(h, "ai.budgets_title");
      await heading(h, "ai.usage_title");
      if (h.seeded && h.aiSeeded !== false) {
        const chatSection = h.page.locator("section[aria-labelledby=ai-chat-heading]");
        const providersSection = h.page.locator("section[aria-labelledby=ai-providers-heading]");
        const budgetsSection = h.page.locator("section[aria-labelledby=ai-budgets-heading]");
        const usageSection = h.page.locator("section[aria-labelledby=ai-usage-heading]");
        await providersSection.locator("tbody tr td[data-label]").first().waitFor();
        await budgetsSection.locator("tbody tr td[data-label]").first().waitFor();
        await usageSection.locator("tbody tr td[data-label]").first().waitFor();
        await chatSection.getByText("[REDACTED_SECRET]").first().waitFor();
        await chatSection.getByText(/synapse_get_project_state/).first().waitFor();
        const leaked = await h.page.evaluate(
          () =>
            document.body.textContent.includes("syn-demo-ai-prompt-fixture") ||
            document.body.textContent.includes("syn-demo-ai-reply-fixture") ||
            /\bsyn_mcp_[0-9a-f]{16,}/i.test(document.body.textContent)
        );
        if (leaked) {
          throw new Error("Unredacted synthetic AI secret or MCP key leaked into DOM");
        }
      }
    },
    facts: async (h) => {
      const chatSection = h.page.locator("section[aria-labelledby=ai-chat-heading]");
      const providersSection = h.page.locator("section[aria-labelledby=ai-providers-heading]");
      const budgetsSection = h.page.locator("section[aria-labelledby=ai-budgets-heading]");
      const usageSection = h.page.locator("section[aria-labelledby=ai-usage-heading]");
      const mcpSection = h.page.locator("section[aria-labelledby=ai-mcp-keys-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      const rawSecretLeaks = await h.page.evaluate(() =>
        Number(
          document.body.textContent.includes("syn-demo-ai-prompt-fixture") ||
            document.body.textContent.includes("syn-demo-ai-reply-fixture") ||
            /\bsyn_mcp_[0-9a-f]{16,}/i.test(document.body.textContent)
        )
      );
      return {
        providers: await countRows(providersSection),
        budgets: await countRows(budgetsSection),
        usageRows: await countRows(usageSection),
        messages: await chatSection.locator("ul.syn-chat-list > li").count(),
        rawSecretLeaks,
        chatSendButtons: await chatSection.getByRole("button", { name: h.re("ai.chat_send") }).count(),
        newConvForms: await chatSection.getByRole("form", { name: h.re("ai.chat_new_title_heading") }).count(),
        convDeleteButtons: await chatSection.getByRole("button", { name: h.re("ai.chat_conv_delete") }).count(),
        providerCreateForms: await providersSection.getByRole("form", { name: h.re("ai.provider_form_create_title") }).count(),
        providerEditButtons: await providersSection.getByRole("button", { name: h.re("ai.action_edit") }).count(),
        providerDeleteButtons: await providersSection.getByRole("button", { name: h.re("ai.action_delete") }).count(),
        budgetForms: await budgetsSection.getByRole("form", { name: h.re("ai.budget_form_title") }).count(),
        budgetDeleteButtons: await budgetsSection.getByRole("button", { name: h.re("ai.action_delete") }).count(),
        mcpKeysSection: await mcpSection.count(),
        mcpKeyRows: (await mcpSection.count()) > 0 ? await countRows(mcpSection) : 0,
        mcpKeyCreateForms: await mcpSection.getByRole("form", { name: h.re("ai.mcp_form_title") }).count(),
        mcpKeyRevokeButtons: await mcpSection.getByRole("button", { name: h.re("ai.action_revoke") }).count(),
        operatorHint: await h.page.getByText(h.re("ai.operator_hint")).count(),
      };
    },
  },
  {
    id: "ai-provider-edit",
    phase: "session",
    roles: ADMIN,
    tab: "ai",
    seeded: true,
    description: "AI provider edit form opened from the first row with reduced-motion focus restoration",
    labels: ["ai.action_edit", "ai.provider_form_edit_title", "ai.provider_form_cancel", "ai.provider_form_base_url"],
    prepare: prepareAIEdit,
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("ai.provider_form_cancel") }).first().click();
      await assertAIEditReturn(h);
    },
  },
  {
    id: "ai-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "ai",
    seeded: true,
    description: "AI provider delete confirmation dialog (closed with Escape, nothing deleted)",
    labels: ["ai.action_delete"],
    prepare: async (h) => {
      await h.tab("ai");
      const section = h.page.locator("section[aria-labelledby=ai-providers-heading]");
      await openDialog(h, section.getByRole("button", { name: h.re("ai.action_delete") }).first());
    },
    cleanup: closeDialog,
  },
  {
    id: "backups",
    phase: "session",
    roles: BOTH,
    tab: "backups",
    description: "Backups shadow orchestration policies, sealed .synbak runs, PBS verification results, and restore drills",
    labels: [
      "backups.title",
      "backups.policies_title",
      "backups.runs_title",
      "backups.pbs_title",
      "backups.drills_title",
      "backups.evaluate_due_button",
      "backups.action_run",
      "backups.action_verify_pbs",
      "backups.action_drill",
      "backups.action_edit",
      "backups.action_delete",
      "backups.policy_form_create_title",
      "backups.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("backups");
      await heading(h, "backups.title");
      await heading(h, "backups.policies_title");
      await heading(h, "backups.runs_title");
      await heading(h, "backups.pbs_title");
      await heading(h, "backups.drills_title");
      if (h.seeded && h.backupsSeeded !== false) {
        await h.page.locator("section[aria-labelledby=backups-policies-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=backups-runs-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=backups-pbs-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=backups-drills-heading] tbody tr td[data-label]").first().waitFor();
        if (await h.hasBackupSecretLeak()) {
          throw new Error("Raw PBS API token or auth ID leaked into Backups DOM");
        }
      }
    },
    facts: async (h) => {
      const policiesSection = h.page.locator("section[aria-labelledby=backups-policies-heading]");
      const runsSection = h.page.locator("section[aria-labelledby=backups-runs-heading]");
      const pbsSection = h.page.locator("section[aria-labelledby=backups-pbs-heading]");
      const drillsSection = h.page.locator("section[aria-labelledby=backups-drills-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      const rawSecretLeaks = Number(await h.hasBackupSecretLeak());
      return {
        policies: await countRows(policiesSection),
        runs: await countRows(runsSection),
        verifyResults: await countRows(pbsSection),
        drills: await countRows(drillsSection),
        rawSecretLeaks,
        evaluateDueButtons: await h.page.getByRole("button", { name: h.re("backups.evaluate_due_button") }).count(),
        policyCreateForms: await policiesSection.getByRole("form", { name: h.re("backups.policy_form_create_title") }).count(),
        policyEditButtons: await policiesSection.getByRole("button", { name: h.re("backups.action_edit") }).count(),
        policyDeleteButtons: await policiesSection.getByRole("button", { name: h.re("backups.action_delete") }).count(),
        runButtons: await policiesSection.getByRole("button", { name: h.re("backups.action_run") }).count(),
        verifyButtons: await policiesSection.getByRole("button", { name: h.re("backups.action_verify_pbs") }).count(),
        drillButtons: await runsSection.getByRole("button", { name: h.re("backups.action_drill") }).count(),
        operatorHint: await h.page.getByText(h.re("backups.operator_hint")).count(),
      };
    },
  },
  {
    id: "backups-edit",
    phase: "session",
    roles: ADMIN,
    tab: "backups",
    seeded: true,
    description: "PBS backup policy edit form opened from the last row with conditional Vault credential fields and reduced-motion focus restoration",
    labels: ["backups.action_edit", "backups.policy_form_edit_title", "backups.policy_form_cancel", "backups.policy_form_pbs_datastore"],
    prepare: prepareBackupsEdit,
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("backups.policy_form_cancel") }).first().click();
      await assertBackupsEditReturn(h);
    },
  },
  {
    id: "backups-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "backups",
    seeded: true,
    description: "Backup policy delete confirmation dialog (closed with Escape, nothing deleted)",
    labels: ["backups.action_delete"],
    prepare: async (h) => {
      await h.tab("backups");
      const section = h.page.locator("section[aria-labelledby=backups-policies-heading]");
      await openDialog(h, section.getByRole("button", { name: h.re("backups.action_delete") }).first());
    },
    cleanup: closeDialog,
  },
  {
    id: "panic",
    phase: "session",
    roles: BOTH,
    tab: "panic",
    description: "Break-glass Panic DEFCON posture, hash-chained ledger, drills, TOTP audit, and admin-only controls",
    labels: [
      "panic.title",
      "panic.states_title",
      "panic.actions_title",
      "panic.drills_title",
      "panic.verifications_title",
      "panic.totp_form_title",
      "panic.totp_enroll_submit",
      "panic.transition_form_title",
      "panic.transition_submit",
      "panic.bundle_export_submit",
      "panic.drill_run_submit",
      "panic.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("panic");
      await heading(h, "panic.title");
      await heading(h, "panic.states_title");
      await heading(h, "panic.actions_title");
      await heading(h, "panic.drills_title");
      await heading(h, "panic.verifications_title");
      if (h.seeded && h.panicSeeded !== false) {
        await h.page.locator("section[aria-labelledby=panic-states-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=panic-actions-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=panic-drills-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=panic-verifications-heading] tbody tr td[data-label]").first().waitFor();
        if (await h.hasPanicSecretLeak()) {
          throw new Error("Seeded break-glass TOTP secret leaked into Panic DOM");
        }
      }
    },
    facts: async (h) => {
      const statesSection = h.page.locator("section[aria-labelledby=panic-states-heading]");
      const actionsSection = h.page.locator("section[aria-labelledby=panic-actions-heading]");
      const drillsSection = h.page.locator("section[aria-labelledby=panic-drills-heading]");
      const verifsSection = h.page.locator("section[aria-labelledby=panic-verifications-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      const rawSecretLeaks = Number(await h.hasPanicSecretLeak());
      return {
        states: await countRows(statesSection),
        actions: await countRows(actionsSection),
        drills: await countRows(drillsSection),
        verifications: await countRows(verifsSection),
        rawSecretLeaks,
        totpEnrollForms: await h.page.getByRole("form", { name: h.re("panic.totp_form_title") }).count(),
        totpEnrollButtons: await h.page.getByRole("button", { name: h.re("panic.totp_enroll_submit") }).count(),
        transitionForms: await h.page.getByRole("form", { name: h.re("panic.transition_form_title") }).count(),
        transitionButtons: await h.page.getByRole("button", { name: h.re("panic.transition_submit") }).count(),
        bundleExportButtons: await h.page.getByRole("button", { name: h.re("panic.bundle_export_submit") }).count(),
        drillRunButtons: await h.page.getByRole("button", { name: h.re("panic.drill_run_submit") }).count(),
        operatorHint: await h.page.getByText(h.re("panic.operator_hint")).count(),
      };
    },
  },
  {
    id: "panic-totp-enroll",
    phase: "session",
    roles: ADMIN,
    tab: "panic",
    mutates: true,
    description: "One-time break-glass TOTP enrollment on drill-enroll-node (dismissed cleanly without activating)",
    labels: ["panic.totp_enroll_submit", "panic.totp_dismiss_button", "panic.totp_once_warning"],
    prepare: async (h) => {
      await h.tab("panic");
      await h.page.locator("#panic-enroll-node").fill("drill-enroll-node");
      await h.page.getByRole("button", { name: h.re("panic.totp_enroll_submit") }).click();
      await h.page.locator("#panic-totp-activate-code").waitFor();
      if (await h.hasPanicSecretLeak()) {
        throw new Error("Seeded global/edge break-glass TOTP secret leaked during enroll view");
      }
    },
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("panic.totp_dismiss_button") }).click();
      await h.page.locator("#panic-totp-activate-code").waitFor({ state: "hidden" });
    },
  },
  {
    id: "panic-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "panic",
    seeded: true,
    description: "DEFCON transition confirmation modal (never displays TOTP code; clears code on Escape)",
    labels: ["panic.transition_submit"],
    prepare: async (h) => {
      await h.tab("panic");
      await h.page.locator("#panic-transition-node").fill("global");
      await h.page.locator("#panic-transition-target").selectOption("DEFCON_3");
      await h.page.locator("#panic-transition-reason").fill("Scheduled perimeter break-glass check");
      await h.page.locator("#panic-transition-totp").fill("123456");
      await openDialog(h, h.page.getByRole("button", { name: h.re("panic.transition_submit") }));
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (dialogText.includes("123456")) {
        throw new Error("ConfirmModal must never display the entered TOTP code");
      }
      if (await h.hasPanicSecretLeak()) {
        throw new Error("Seeded break-glass TOTP secret leaked into panic-confirm DOM");
      }
    },
    cleanup: async (h) => {
      await closeDialog(h);
      const val = await h.page.locator("#panic-transition-totp").inputValue();
      if (val !== "") {
        throw new Error("Closing panic ConfirmModal must clear the TOTP code input");
      }
    },
  },
  {
    id: "stacks",
    phase: "session",
    roles: BOTH,
    tab: "stacks",
    seeded: true,
    description: "Compose Stacks shadow tab with definitions, revisions, deployments, and strict admin/operator RBAC",
    labels: [
      "stacks.title",
      "stacks.defs_title",
      "stacks.revs_title",
      "stacks.deps_title",
      "stacks.action_create_new",
      "stacks.action_edit",
      "stacks.action_delete",
      "stacks.secret_save_submit",
      "stacks.deploy_submit",
      "stacks.webhook_rotate_button",
      "stacks.legacy_submit",
      "stacks.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("stacks");
      await heading(h, "stacks.title");
      await heading(h, "stacks.defs_title");
      await heading(h, "stacks.revs_title", { exact: false });
      await heading(h, "stacks.deps_title", { exact: false });
      if (h.seeded && h.stacksSeeded !== false) {
        await h.page.locator("section[aria-labelledby=stacks-defs-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=stacks-revs-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=stacks-deps-heading] tbody tr td[data-label]").first().waitFor();
        if (await h.hasStacksSecretLeak()) {
          throw new Error("Seeded stack Vault secret or webhook token leaked into Stacks DOM");
        }
      }
    },
    facts: async (h) => {
      const defsSection = h.page.locator("section[aria-labelledby=stacks-defs-heading]");
      const revsSection = h.page.locator("section[aria-labelledby=stacks-revs-heading]");
      const depsSection = h.page.locator("section[aria-labelledby=stacks-deps-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      return {
        definitions: await countRows(defsSection),
        revisions: await countRows(revsSection),
        deployments: await countRows(depsSection),
        rawSecretLeaks: Number(await h.hasStacksSecretLeak()),
        newButtons: await h.page.locator("#stacks-new-btn").count(),
        editButtons: await defsSection.getByRole("button", { name: h.re("stacks.action_edit") }).count(),
        deleteButtons: await defsSection.getByRole("button", { name: h.re("stacks.action_delete") }).count(),
        secretSaveButtons: await h.page.getByRole("button", { name: h.re("stacks.secret_save_submit") }).count(),
        deployButtons: await h.page.getByRole("button", { name: h.re("stacks.deploy_submit") }).count(),
        webhookRotateButtons: await h.page.getByRole("button", { name: h.re("stacks.webhook_rotate_button") }).count(),
        legacyImportButtons: await h.page.getByRole("button", { name: h.re("stacks.legacy_submit") }).count(),
        operatorHint: await h.page.getByText(h.re("stacks.operator_hint")).count(),
      };
    },
  },
  {
    id: "stacks-edit",
    phase: "session",
    roles: ADMIN,
    tab: "stacks",
    seeded: true,
    description: "Stack definition edit form opened from the definitions table (Escape closes cleanly)",
    labels: ["stacks.action_edit", "stacks.form_edit_title"],
    prepare: async (h) => {
      await h.tab("stacks");
      const defsSection = h.page.locator("section[aria-labelledby=stacks-defs-heading]");
      await defsSection.getByRole("button", { name: h.re("stacks.action_edit") }).first().click();
      await h.page.locator("#stacks-form-name").waitFor();
      await heading(h, "stacks.form_edit_title", { exact: false });
      if (await h.hasStacksSecretLeak()) {
        throw new Error("Seeded stack secret leaked into stacks-edit DOM");
      }
    },
    cleanup: async (h) => {
      await h.page.locator("#stacks-form-name").press("Escape");
      await h.page.locator("#stacks-form-name").waitFor({ state: "hidden" });
    },
  },
  {
    id: "stacks-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "stacks",
    seeded: true,
    description: "Remove active stack ConfirmModal for app-proxy (clears approval ID on Escape without leaking)",
    labels: ["stacks.remove_button"],
    prepare: async (h) => {
      await h.tab("stacks");
      await h.page.locator("#stacks-select").selectOption("app-proxy");
      await h.page.locator("#stacks-remove-approval-id").fill("apr-check-remove-01");
      await openDialog(h, h.page.locator("#stacks-remove-btn"));
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (dialogText.includes("apr-check-remove-01")) {
        throw new Error("ConfirmModal must never echo the entered approval ID");
      }
      if (await h.hasStacksSecretLeak()) {
        throw new Error("Seeded stack secret leaked into stacks-confirm DOM");
      }
    },
    cleanup: async (h) => {
      await closeDialog(h);
      try {
        await h.page.waitForFunction(() => document.querySelector("#stacks-remove-approval-id")?.value === "", undefined, { timeout: 2000 });
      } catch {
        throw new Error("Closing stacks ConfirmModal must clear #stacks-remove-approval-id");
      }
    },
  },
  {
    id: "deploy",
    phase: "session",
    roles: BOTH,
    tab: "deploy",
    seeded: true,
    description: "Canary Deploy shadow tab with pipelines, releases, canary checks, rollbacks, and strict admin/operator RBAC",
    labels: [
      "deploy.title",
      "deploy.pipelines_title",
      "deploy.releases_title",
      "deploy.canary_title",
      "deploy.rollbacks_title",
      "deploy.action_create_new",
      "deploy.action_edit",
      "deploy.action_delete",
      "deploy.rollout_submit",
      "deploy.rollback_submit",
      "deploy.topology_sign_button",
      "deploy.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("deploy");
      await heading(h, "deploy.title");
      await heading(h, "deploy.pipelines_title");
      await heading(h, "deploy.releases_title", { exact: false });
      await heading(h, "deploy.canary_title", { exact: false });
      await heading(h, "deploy.rollbacks_title", { exact: false });
      if (h.seeded && h.deploySeeded !== false) {
        const sel = h.page.locator("#deploy-select");
        if ((await sel.inputValue()) !== "core-portal-prod") {
          await sel.selectOption("core-portal-prod");
        }
        await h.page.locator("section[aria-labelledby=deploy-pipelines-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=deploy-releases-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=deploy-canary-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=deploy-rollbacks-heading] tbody tr td[data-label]").first().waitFor();
        const relText = (await h.page.locator("section[aria-labelledby=deploy-releases-heading]").textContent()) ?? "";
        if (!relText.includes("[REDACTED_SECRET]")) {
          throw new Error("Expected [REDACTED_SECRET] in deploy releases summary");
        }
        if (await h.hasDeploySecretLeak()) {
          throw new Error("Seeded deploy secret leaked into Deploy DOM");
        }
      }
    },
    facts: async (h) => {
      const pipeSection = h.page.locator("section[aria-labelledby=deploy-pipelines-heading]");
      const relSection = h.page.locator("section[aria-labelledby=deploy-releases-heading]");
      const chkSection = h.page.locator("section[aria-labelledby=deploy-canary-heading]");
      const rbSection = h.page.locator("section[aria-labelledby=deploy-rollbacks-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      return {
        pipelines: await countRows(pipeSection),
        releases: await countRows(relSection),
        canaryChecks: await countRows(chkSection),
        rollbacks: await countRows(rbSection),
        rawSecretLeaks: Number(await h.hasDeploySecretLeak()),
        newButtons: await h.page.locator("#deploy-new-btn").count(),
        editButtons: await pipeSection.getByRole("button", { name: h.re("deploy.action_edit") }).count(),
        deleteButtons: await pipeSection.getByRole("button", { name: h.re("deploy.action_delete") }).count(),
        rolloutButtons: await h.page.getByRole("button", { name: h.re("deploy.rollout_submit") }).count(),
        rollbackButtons: await h.page.locator("#deploy-rollback-btn").count(),
        topologySignButtons: await h.page.getByRole("button", { name: h.re("deploy.topology_sign_button") }).count(),
        operatorHint: await h.page.getByText(h.re("deploy.operator_hint")).count(),
      };
    },
  },
  {
    id: "deploy-edit",
    phase: "session",
    roles: ADMIN,
    tab: "deploy",
    seeded: true,
    description: "Deploy pipeline edit form opened from the pipelines table (Escape closes cleanly)",
    labels: ["deploy.action_edit", "deploy.form_edit_title"],
    prepare: async (h) => {
      await h.tab("deploy");
      const pipeSection = h.page.locator("section[aria-labelledby=deploy-pipelines-heading]");
      await pipeSection.getByRole("button", { name: h.re("deploy.action_edit") }).first().click();
      await h.page.locator("#deploy-form-name").waitFor();
      await heading(h, "deploy.form_edit_title", { exact: false });
      if (await h.hasDeploySecretLeak()) {
        throw new Error("Seeded deploy secret leaked into deploy-edit DOM");
      }
    },
    cleanup: async (h) => {
      await h.page.locator("#deploy-form-name").press("Escape");
      await h.page.locator("#deploy-form-name").waitFor({ state: "hidden" });
    },
  },
  {
    id: "deploy-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "deploy",
    seeded: true,
    description: "Manual rollback ConfirmModal for core-portal-prod (clears approval ID on Escape without echoing)",
    labels: ["deploy.rollback_submit"],
    prepare: async (h) => {
      await h.tab("deploy");
      await h.page.locator("#deploy-select").selectOption("core-portal-prod");
      await h.page.locator("#deploy-rollback-approval-id").fill("apr-check-rb-01");
      await openDialog(h, h.page.locator("#deploy-rollback-btn"));
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (dialogText.includes("apr-check-rb-01")) {
        throw new Error("ConfirmModal must never echo the entered rollback approval ID");
      }
      if (await h.hasDeploySecretLeak()) {
        throw new Error("Seeded deploy secret leaked into deploy-confirm DOM");
      }
    },
    cleanup: async (h) => {
      await closeDialog(h);
      const val = await h.page.locator("#deploy-rollback-approval-id").inputValue();
      if (val !== "") {
        throw new Error("Closing deploy ConfirmModal must clear #deploy-rollback-approval-id");
      }
    },
  },
  {
    id: "edge",
    phase: "session",
    roles: BOTH,
    tab: "edge",
    seeded: true,
    description: "Edge Control & TLS shadow tab with adapters, routes, DNS records, certificates, and strict admin/operator RBAC",
    labels: [
      "edge.title",
      "edge.adapters_title",
      "edge.routes_title",
      "edge.dns_title",
      "edge.certs_title",
      "edge.adapter_new",
      "edge.adapter_probe",
      "edge.action_edit",
      "edge.action_delete",
      "edge.certs_evaluate",
      "edge.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("edge");
      await heading(h, "edge.title");
      await heading(h, "edge.adapters_title");
      await heading(h, "edge.routes_title");
      await heading(h, "edge.dns_title");
      await heading(h, "edge.certs_title");
      if (h.seeded && h.edgeSeeded !== false) {
        await h.page.locator("section[aria-labelledby=edge-adapters-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=edge-routes-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=edge-dns-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=edge-certs-heading] tbody tr td[data-label]").first().waitFor();
        if (await h.hasEdgeSecretLeak()) {
          throw new Error("Seeded edge adapter token or fake URL leaked into Edge DOM");
        }
      }
    },
    facts: async (h) => {
      const aSec = h.page.locator("section[aria-labelledby=edge-adapters-heading]");
      const rSec = h.page.locator("section[aria-labelledby=edge-routes-heading]");
      const dSec = h.page.locator("section[aria-labelledby=edge-dns-heading]");
      const cSec = h.page.locator("section[aria-labelledby=edge-certs-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      return {
        adapters: await countRows(aSec),
        routes: await countRows(rSec),
        dnsRecords: await countRows(dSec),
        certificates: await countRows(cSec),
        rawSecretLeaks: Number(await h.hasEdgeSecretLeak()),
        newAdapterButtons: await h.page.locator("#edge-adapter-new-btn").count(),
        probeButtons: await aSec.getByRole("button", { name: h.re("edge.adapter_probe") }).count(),
        editButtons: await aSec.getByRole("button", { name: h.re("edge.action_edit") }).count(),
        deleteButtons: await h.page.getByRole("button", { name: h.re("edge.action_delete") }).count(),
        evalCertButtons: await h.page.locator("#edge-cert-eval-btn").count(),
        operatorHint: await h.page.getByText(h.re("edge.operator_hint")).count(),
      };
    },
  },
  {
    id: "edge-edit",
    phase: "session",
    roles: ADMIN,
    tab: "edge",
    seeded: true,
    description: "Edge adapter edit form opened from the adapters table (Escape closes cleanly without exposing Vault URL/token)",
    labels: ["edge.action_edit", "edge.adapter_form_edit_title"],
    prepare: async (h) => {
      await h.tab("edge");
      const aSec = h.page.locator("section[aria-labelledby=edge-adapters-heading]");
      await aSec.getByRole("button", { name: h.re("edge.action_edit") }).first().click();
      await h.page.locator("#edge-adapter-form-name").waitFor();
      await heading(h, "edge.adapter_form_edit_title", { exact: false });
      if (await h.hasEdgeSecretLeak()) {
        throw new Error("Seeded edge adapter token or fake URL leaked into edge-edit DOM");
      }
    },
    cleanup: async (h) => {
      await h.page.locator("#edge-adapter-form-name").press("Escape");
      await h.page.locator("#edge-adapter-form-name").waitFor({ state: "hidden" });
    },
  },
  {
    id: "edge-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "edge",
    seeded: true,
    description: "Edge route delete ConfirmModal (clears #edge-delete-approval-id on Escape without echoing)",
    labels: ["edge.action_delete"],
    prepare: async (h) => {
      await h.tab("edge");
      await h.page.locator("#edge-delete-approval-id").fill("apr-check-edge-01");
      const rSec = h.page.locator("section[aria-labelledby=edge-routes-heading]");
      await openDialog(h, rSec.getByRole("button", { name: h.re("edge.action_delete") }).first());
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (dialogText.includes("apr-check-edge-01")) {
        throw new Error("ConfirmModal must never echo the entered edge delete approval ID");
      }
      if (await h.hasEdgeSecretLeak()) {
        throw new Error("Seeded edge adapter token or fake URL leaked into edge-confirm DOM");
      }
    },
    cleanup: async (h) => {
      await closeDialog(h);
      const val = await h.page.locator("#edge-delete-approval-id").inputValue();
      if (val !== "") {
        throw new Error("Closing edge ConfirmModal must clear #edge-delete-approval-id");
      }
    },
  },
  {
    id: "secops",
    phase: "session",
    roles: BOTH,
    tab: "secops",
    seeded: true,
    description: "Security Operations & Posture shadow tab with posture scores, CrowdSec LAPI targets, FIM baselines, blocklist, findings, and strict admin/operator RBAC",
    labels: [
      "secops.title",
      "secops.scores_title",
      "secops.lapi_title",
      "secops.fim_title",
      "secops.blocklist_title",
      "secops.findings_title",
      "secops.lapi_new",
      "secops.lapi_probe",
      "secops.action_edit",
      "secops.action_delete",
      "secops.fim_evaluate",
      "secops.finding_resolve",
      "secops.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("secops");
      await heading(h, "secops.title");
      await heading(h, "secops.scores_title");
      await heading(h, "secops.lapi_title");
      await heading(h, "secops.fim_title");
      await heading(h, "secops.blocklist_title");
      await heading(h, "secops.findings_title");
      if (h.seeded && h.securitySeeded !== false) {
        await h.page.locator("section[aria-labelledby=secops-scores-heading] article").first().waitFor();
        await h.page.locator("section[aria-labelledby=secops-lapi-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=secops-fim-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=secops-blocklist-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=secops-findings-heading] tbody tr td[data-label]").first().waitFor();
        if (await h.hasSecuritySecretLeak()) {
          throw new Error("Seeded security LAPI token or fake URL leaked into SecOps DOM");
        }
      }
    },
    facts: async (h) => {
      const sSec = h.page.locator("section[aria-labelledby=secops-scores-heading]");
      const lSec = h.page.locator("section[aria-labelledby=secops-lapi-heading]");
      const fSec = h.page.locator("section[aria-labelledby=secops-fim-heading]");
      const bSec = h.page.locator("section[aria-labelledby=secops-blocklist-heading]");
      const nSec = h.page.locator("section[aria-labelledby=secops-findings-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      return {
        scores: await sSec.locator("article").count(),
        lapiTargets: await countRows(lSec),
        fimBaselines: await countRows(fSec),
        blocklist: await countRows(bSec),
        findings: await countRows(nSec),
        rawSecretLeaks: Number(await h.hasSecuritySecretLeak()),
        newLapiButtons: await h.page.locator("#secops-lapi-new-btn").count(),
        probeButtons: await lSec.getByRole("button", { name: h.re("secops.lapi_probe") }).count(),
        editButtons: await lSec.getByRole("button", { name: h.re("secops.action_edit") }).count(),
        deleteButtons: await h.page.getByRole("button", { name: h.re("secops.action_delete") }).count(),
        evalFimButtons: await fSec.getByRole("button", { name: h.re("secops.fim_evaluate") }).count(),
        resolveFindingButtons: await nSec.getByRole("button", { name: h.re("secops.finding_resolve") }).count(),
        operatorHint: await h.page.getByText(h.re("secops.operator_hint")).count(),
      };
    },
  },
  {
    id: "secops-edit",
    phase: "session",
    roles: ADMIN,
    tab: "secops",
    seeded: true,
    description: "SecOps LAPI target edit form opened from the LAPI table (Escape closes cleanly without exposing Vault URL/token)",
    labels: ["secops.action_edit", "secops.lapi_form_edit_title"],
    prepare: async (h) => {
      await h.tab("secops");
      const lSec = h.page.locator("section[aria-labelledby=secops-lapi-heading]");
      await lSec.getByRole("button", { name: h.re("secops.action_edit") }).first().click();
      await h.page.locator("#secops-lapi-form-name").waitFor();
      await heading(h, "secops.lapi_form_edit_title", { exact: false });
      if (await h.hasSecuritySecretLeak()) {
        throw new Error("Seeded security LAPI token or fake URL leaked into secops-edit DOM");
      }
    },
    cleanup: async (h) => {
      await h.page.locator("#secops-lapi-form-name").press("Escape");
      await h.page.locator("#secops-lapi-form-name").waitFor({ state: "hidden" });
    },
  },
  {
    id: "secops-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "secops",
    seeded: true,
    description: "SecOps blocklist entry delete ConfirmModal (clears #secops-delete-approval-id on Escape without echoing)",
    labels: ["secops.action_delete"],
    prepare: async (h) => {
      await h.tab("secops");
      await h.page.locator("#secops-delete-approval-id").fill("apr-check-secops-01");
      const bSec = h.page.locator("section[aria-labelledby=secops-blocklist-heading]");
      await openDialog(h, bSec.getByRole("button", { name: h.re("secops.action_delete") }).first());
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (dialogText.includes("apr-check-secops-01")) {
        throw new Error("ConfirmModal must never echo the entered secops delete approval ID");
      }
      if (await h.hasSecuritySecretLeak()) {
        throw new Error("Seeded security LAPI token or fake URL leaked into secops-confirm DOM");
      }
    },
    cleanup: async (h) => {
      await closeDialog(h);
      const val = await h.page.locator("#secops-delete-approval-id").inputValue();
      if (val !== "") {
        throw new Error("Closing secops ConfirmModal must clear #secops-delete-approval-id");
      }
    },
  },
  {
    id: "automation",
    phase: "session",
    roles: BOTH,
    tab: "automation",
    seeded: true,
    description: "Stage 6 Automation tab with blueprints, playbooks & webhook status, system-update plans, project governance, and strict admin/operator RBAC",
    labels: [
      "stage6.title",
      "stage6.blueprints_title",
      "stage6.playbooks_title",
      "stage6.updates_title",
      "stage6.projects_title",
      "stage6.action_new_playbook",
      "stage6.action_run",
      "stage6.action_rotate_webhook",
      "stage6.action_edit",
      "stage6.action_delete",
      "stage6.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("automation");
      await heading(h, "stage6.title");
      if (h.seeded && h.stage6Seeded !== false) {
        await h.page.locator("#automation-project-select").selectOption("edge-lab");
      }
      await heading(h, "stage6.blueprints_title");
      await heading(h, "stage6.playbooks_title");
      await heading(h, "stage6.updates_title");
      await heading(h, "stage6.projects_title");
      if (h.seeded && h.stage6Seeded !== false) {
        await h.page.locator("section[aria-labelledby=automation-blueprints-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=automation-playbooks-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=automation-updates-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=automation-projects-heading] tbody tr td[data-label]").first().waitFor();
        if (await h.hasStage6SecretLeak()) {
          throw new Error("Seeded Stage 6 webhook secret or fake applier URL leaked into Automation DOM");
        }
      }
    },
    facts: async (h) => {
      const bpSec = h.page.locator("section[aria-labelledby=automation-blueprints-heading]");
      const pbSec = h.page.locator("section[aria-labelledby=automation-playbooks-heading]");
      const updSec = h.page.locator("section[aria-labelledby=automation-updates-heading]");
      const projSec = h.page.locator("section[aria-labelledby=automation-projects-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      return {
        blueprints: await countRows(bpSec),
        playbooks: await countRows(pbSec),
        updatePlans: await countRows(updSec),
        projectRows: await countRows(projSec),
        rawSecretLeaks: Number(await h.hasStage6SecretLeak()),
        newPlaybookButtons: await h.page.locator("#automation-playbook-new-btn").count(),
        runButtons: await pbSec.getByRole("button", { name: h.re("stage6.action_run") }).count(),
        rotateButtons: await pbSec.getByRole("button", { name: h.re("stage6.action_rotate_webhook") }).count(),
        editButtons: await pbSec.getByRole("button", { name: h.re("stage6.action_edit") }).count(),
        deleteButtons: await h.page.getByRole("button", { name: h.re("stage6.action_delete") }).count(),
        operatorHint: await h.page.getByText(h.re("stage6.operator_hint")).count(),
      };
    },
  },
  {
    id: "automation-edit",
    phase: "session",
    roles: ADMIN,
    tab: "automation",
    seeded: true,
    description: "Automation playbook edit form opened from the playbooks table (Escape closes cleanly and restores focus)",
    labels: ["stage6.action_edit", "stage6.pb_form_edit_title"],
    prepare: async (h) => {
      await h.tab("automation");
      await h.page.locator("#automation-project-select").selectOption("edge-lab");
      const pbSec = h.page.locator("section[aria-labelledby=automation-playbooks-heading]");
      await pbSec.getByRole("button", { name: h.re("stage6.action_edit") }).first().click();
      await h.page.locator("#automation-playbook-form-name").waitFor();
      await heading(h, "stage6.pb_form_edit_title", { exact: false });
      if (await h.hasStage6SecretLeak()) {
        throw new Error("Seeded Stage 6 secret leaked into automation-edit DOM");
      }
    },
    cleanup: async (h) => {
      await h.page.locator("#automation-playbook-form-name").press("Escape");
      await h.page.locator("#automation-playbook-form-name").waitFor({ state: "hidden" });
    },
  },
  {
    id: "automation-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "automation",
    seeded: true,
    description: "Automation playbook delete ConfirmModal (clears #automation-delete-approval-id on Escape without echoing)",
    labels: ["stage6.action_delete"],
    prepare: async (h) => {
      await h.tab("automation");
      await h.page.locator("#automation-project-select").selectOption("edge-lab");
      await h.page.locator("#automation-delete-approval-id").fill("apr-check-stage6-01");
      const pbSec = h.page.locator("section[aria-labelledby=automation-playbooks-heading]");
      await openDialog(h, pbSec.getByRole("button", { name: h.re("stage6.action_delete") }).first());
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (dialogText.includes("apr-check-stage6-01")) {
        throw new Error("ConfirmModal must never echo the entered automation delete approval ID");
      }
      if (await h.hasStage6SecretLeak()) {
        throw new Error("Seeded Stage 6 secret leaked into automation-confirm DOM");
      }
    },
    cleanup: async (h) => {
      await closeDialog(h);
      const val = await h.page.locator("#automation-delete-approval-id").inputValue();
      if (val !== "") {
        throw new Error("Closing automation ConfirmModal must clear #automation-delete-approval-id");
      }
    },
  },
  {
    id: "archive",
    phase: "session",
    roles: BOTH,
    tab: "archive",
    seeded: true,
    description: "P8 Archive shadow tab with retention policies, rollups, signed audit snapshots (admin-only export), compliance reports (dual-role export), and strict RBAC",
    labels: [
      "archive.title",
      "archive.policies_title",
      "archive.rollups_title",
      "archive.snapshots_title",
      "archive.reports_title",
      "archive.policy_new",
      "archive.prune_button",
      "archive.action_edit",
      "archive.action_prune",
      "archive.action_verify",
      "archive.action_export_json",
      "archive.action_export_md",
      "archive.action_delete",
      "archive.operator_hint",
    ],
    prepare: async (h) => {
      await h.tab("archive");
      await heading(h, "archive.title");
      await heading(h, "archive.policies_title");
      await heading(h, "archive.rollups_title");
      await heading(h, "archive.snapshots_title");
      await heading(h, "archive.reports_title");
      if (h.seeded && h.archiveSeeded !== false) {
        await h.page.locator("section[aria-labelledby=archive-policies-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=archive-rollups-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=archive-snapshots-heading] tbody tr td[data-label]").first().waitFor();
        await h.page.locator("section[aria-labelledby=archive-reports-heading] tbody tr td[data-label]").first().waitFor();
        if (await h.hasArchiveSecretLeak()) {
          throw new Error("Seeded archive compliance secret leaked into Archive DOM");
        }
      }
    },
    facts: async (h) => {
      const pSec = h.page.locator("section[aria-labelledby=archive-policies-heading]");
      const rSec = h.page.locator("section[aria-labelledby=archive-rollups-heading]");
      const sSec = h.page.locator("section[aria-labelledby=archive-snapshots-heading]");
      const rpSec = h.page.locator("section[aria-labelledby=archive-reports-heading]");
      const countRows = async (section) =>
        (await section.locator("tbody tr td[data-label]").count()) > 0 ? await section.locator("tbody tr").count() : 0;
      const repJson = await rpSec.getByRole("button", { name: h.re("archive.action_export_json") }).count();
      const repMd = await rpSec.getByRole("button", { name: h.re("archive.action_export_md") }).count();
      return {
        policies: await countRows(pSec),
        rollups: await countRows(rSec),
        snapshots: await countRows(sSec),
        reports: await countRows(rpSec),
        rawSecretLeaks: Number(await h.hasArchiveSecretLeak()),
        newPolicyButtons: await h.page.locator("#archive-policy-new-btn").count(),
        pruneButtons:
          (await h.page.getByRole("button", { name: h.re("archive.prune_button") }).count()) +
          (await pSec.getByRole("button", { name: h.re("archive.action_prune") }).count()),
        editButtons: await pSec.getByRole("button", { name: h.re("archive.action_edit") }).count(),
        verifyButtons: await sSec.getByRole("button", { name: h.re("archive.action_verify") }).count(),
        snapshotExportButtons: await sSec.getByRole("button", { name: h.re("archive.action_export_json") }).count(),
        reportExportButtons: repJson + repMd,
        deleteButtons: await h.page.getByRole("button", { name: h.re("archive.action_delete") }).count(),
        operatorHint: await h.page.getByText(h.re("archive.operator_hint")).count(),
      };
    },
  },
  {
    id: "archive-edit",
    phase: "session",
    roles: ADMIN,
    tab: "archive",
    seeded: true,
    description: "Archive retention policy edit form opened with reduced-motion focus and Escape focus return",
    labels: ["archive.action_edit", "archive.policy_form_edit_title"],
    prepare: async (h) => {
      await h.tab("archive");
      const pSec = h.page.locator("section[aria-labelledby=archive-policies-heading]");
      const opener = pSec.getByRole("button", { name: h.re("archive.action_edit") }).first();
      await h.page.emulateMedia({ reducedMotion: "reduce" });
      await opener.click();
      const nameInput = h.page.locator("#archive-policy-form-name");
      await nameInput.waitFor();
      await heading(h, "archive.policy_form_edit_title", { exact: false });
      await h.page.waitForFunction(() => document.activeElement?.id === "archive-policy-form-name");
      await h.page.emulateMedia({ reducedMotion: "no-preference" });
      if (await h.hasArchiveSecretLeak()) {
        throw new Error("Seeded archive compliance secret leaked into archive-edit DOM");
      }
    },
    cleanup: async (h) => {
      await h.page.locator("#archive-policy-form-name").press("Escape");
      await h.page.locator("#archive-policy-form-name").waitFor({ state: "hidden" });
      const pSec = h.page.locator("section[aria-labelledby=archive-policies-heading]");
      const opener = pSec.getByRole("button", { name: h.re("archive.action_edit") }).first();
      await h.page.waitForFunction(() => document.activeElement?.tagName === "BUTTON");
      if (!(await opener.evaluate((element) => document.activeElement === element))) {
        throw new Error("Closing archive policy editor must return focus to its opener");
      }
    },
  },
  {
    id: "archive-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "archive",
    seeded: true,
    description: "Archive policy delete ConfirmModal (closes cleanly on Escape with zero secret echo)",
    labels: ["archive.action_delete"],
    prepare: async (h) => {
      await h.tab("archive");
      const pSec = h.page.locator("section[aria-labelledby=archive-policies-heading]");
      await openDialog(h, pSec.getByRole("button", { name: h.re("archive.action_delete") }).first());
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (/signing_key_b64|syn_archive_seed_/i.test(dialogText)) {
        throw new Error("ConfirmModal must never echo archive signing keys or secrets");
      }
      if (await h.hasArchiveSecretLeak()) {
        throw new Error("Seeded archive compliance secret leaked into archive-confirm DOM");
      }
    },
    cleanup: closeDialog,
  },
  {
    id: "readiness",
    phase: "session",
    roles: BOTH,
    tab: "readiness",
    seeded: true,
    description: "8-track replacement-gate matrix, Core A/B slots and checkpoints, combined history, dual-role exports, and role-gated update controls",
    labels: [
      "readiness.title",
      "readiness.advisory_banner",
      "readiness.operator_hint",
      "readiness.export_json",
      "readiness.export_markdown",
      "readiness.stage_title",
      "readiness.eval_title",
      "readiness.controls_apply_btn",
      "readiness.controls_rollback_btn",
    ],
    prepare: async (h) => {
      await h.tab("readiness");
      await heading(h, "readiness.title");
      await h.page.locator("section[aria-labelledby=readiness-tracks-heading] tbody tr td[data-label]").first().waitFor();
      await h.page.locator("section[aria-labelledby=readiness-slots-heading] tbody tr td[data-label]").first().waitFor();
      await h.page.locator("section[aria-labelledby=readiness-history-heading] tbody tr td[data-label]").first().waitFor();
      if (await h.hasReadinessSecretLeak()) {
        throw new Error("Seeded core-update public key leaked into readiness DOM");
      }
    },
    facts: async (h) => {
      const tracksSec = h.page.locator("section[aria-labelledby=readiness-tracks-heading]");
      const slotsSec = h.page.locator("section[aria-labelledby=readiness-slots-heading]");
      const historySec = h.page.locator("section[aria-labelledby=readiness-history-heading]");
      return {
        tracks: await tracksSec.locator("tbody tr td[data-label]").count() > 0 ? await tracksSec.locator("tbody tr").count() : 0,
        slots: await slotsSec.locator("tbody tr td[data-label]").count() > 0 ? await slotsSec.locator("tbody tr").count() : 0,
        history: await historySec.locator("tbody tr td[data-label]").count() > 0 ? await historySec.locator("tbody tr").count() : 0,
        exportButtons:
          (await h.page.getByRole("button", { name: h.re("readiness.export_json") }).count()) +
          (await h.page.getByRole("button", { name: h.re("readiness.export_markdown") }).count()),
        stageForms: await h.page.getByRole("form", { name: h.re("readiness.stage_title") }).count(),
        evalForms: await h.page.getByRole("form", { name: h.re("readiness.eval_title") }).count(),
        applyButtons: await h.page.getByRole("button", { name: h.re("readiness.controls_apply_btn") }).count(),
        rollbackButtons: await h.page.getByRole("button", { name: h.re("readiness.controls_rollback_btn") }).count(),
        operatorHint: await h.page.getByText(h.re("readiness.operator_hint")).count(),
        advisoryBanner: await h.page.getByRole("note").filter({ hasText: h.re("readiness.advisory_banner") }).count(),
        rawSecretLeaks: (await h.hasReadinessSecretLeak()) ? 1 : 0,
      };
    },
  },
  {
    id: "readiness-stage",
    phase: "session",
    roles: ADMIN,
    tab: "readiness",
    seeded: true,
    description: "Admin Core update Check & Stage form focused on manifest URL input with zero key leaks",
    labels: ["readiness.title", "readiness.stage_title"],
    prepare: async (h) => {
      await h.tab("readiness");
      await heading(h, "readiness.title");
      const form = h.page.getByRole("form", { name: h.re("readiness.stage_title") });
      await form.waitFor();
      await h.page.locator("#readiness-manifest-url").focus();
      if (await h.hasReadinessSecretLeak()) {
        throw new Error("Seeded core-update public key leaked into readiness-stage DOM");
      }
    },
  },
  {
    id: "readiness-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "readiness",
    seeded: true,
    description: "Core update rollback ConfirmModal never echoes entered reason, checkpoint ID, or full SHA-256 digest and clears input on Escape",
    labels: ["readiness.title", "readiness.controls_rollback_btn"],
    prepare: async (h) => {
      await h.tab("readiness");
      await heading(h, "readiness.title");
      const reasonInput = h.page.locator("#readiness-rollback-reason");
      await reasonInput.fill("Planned verification check");
      await openDialog(h, h.page.locator("#readiness-rollback-btn"));
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (/Planned verification check|chk-core-|[0-9a-f]{64}/i.test(dialogText)) {
        throw new Error("Rollback ConfirmModal must never echo entered reason, checkpoint ID, or full 64-hex digest");
      }
      if (await h.hasReadinessSecretLeak()) {
        throw new Error("Seeded core-update public key leaked into readiness-confirm DOM");
      }
    },
    cleanup: async (h) => {
      await closeDialog(h);
      const val = await h.page.locator("#readiness-rollback-reason").inputValue();
      if (val !== "") {
        throw new Error(`Expected #readiness-rollback-reason to clear after Escape, got ${JSON.stringify(val)}`);
      }
    },
  },
  {
    id: "cockpit",
    phase: "session",
    roles: BOTH,
    tab: "cockpit",
    seeded: true,
    description: "Host Cockpit with SVG standard metric charts, services, upgrade plans, LiteLLM gateway checks, and N2 usage exports",
    labels: [
      "cockpit.title",
      "cockpit.boundary_banner",
      "cockpit.operator_hint",
      "cockpit.services_title",
      "cockpit.upgrades_title",
      "cockpit.gateways_title",
      "cockpit.usage_title",
      "cockpit.usage_download_json",
      "cockpit.usage_download_csv",
      "cockpit.usage_persist_btn",
      "cockpit.form_service_title",
      "cockpit.form_upgrade_title",
      "cockpit.form_gateway_title",
      "cockpit.action_reload",
      "cockpit.action_restart",
      "cockpit.action_apply",
      "cockpit.action_probe",
      "cockpit.action_enable",
      "cockpit.action_disable",
      "cockpit.gw_enable_aria",
      "cockpit.gw_disable_aria",
      "cockpit.action_delete",
    ],
    prepare: async (h) => {
      await h.tab("cockpit");
      await heading(h, "cockpit.title");
      await h.page.locator("svg[role=img]").first().waitFor();
      await h.page.locator(`section[aria-label="${h.t("cockpit.services_title")}"] tbody tr td[data-label]`).first().waitFor();
      await h.page.locator(`section[aria-label="${h.t("cockpit.upgrades_title")}"] tbody tr td[data-label]`).first().waitFor();
      await h.page.locator(`section[aria-label="${h.t("cockpit.gateways_title")}"] tbody tr td[data-label]`).first().waitFor();
      await h.page.locator(`section[aria-label="${h.t("cockpit.usage_title")}"] tbody tr td[data-label]`).first().waitFor();
      if (await h.hasCockpitSecretLeak()) {
        throw new Error("Seeded LiteLLM URL or API key leaked into cockpit DOM");
      }
    },
    facts: async (h) => {
      const countRows = async (labelKey) => {
        const sec = h.page.locator(`section[aria-label="${h.t(labelKey)}"]`);
        return (await sec.locator("tbody tr td[data-label]").count()) > 0 ? sec.locator("tbody tr").count() : 0;
      };
      const svcSec = h.page.locator(`section[aria-label="${h.t("cockpit.services_title")}"]`);
      const upgSec = h.page.locator(`section[aria-label="${h.t("cockpit.upgrades_title")}"]`);
      const gwSec = h.page.locator(`section[aria-label="${h.t("cockpit.gateways_title")}"]`);
      const gatewayToggleButtons =
        (await gwSec.getByRole("button", { name: h.re("cockpit.gw_enable_aria") }).count()) +
        (await gwSec.getByRole("button", { name: h.re("cockpit.gw_disable_aria") }).count());
      return {
        svgCharts: await h.page.locator("svg[role=img]").count(),
        services: await countRows("cockpit.services_title"),
        upgrades: await countRows("cockpit.upgrades_title"),
        gateways: await countRows("cockpit.gateways_title"),
        exports: await countRows("cockpit.usage_title"),
        downloadButtons:
          (await h.page.getByRole("button", { name: h.re("cockpit.usage_download_json") }).count()) +
          (await h.page.getByRole("button", { name: h.re("cockpit.usage_download_csv") }).count()),
        persistExportButtons: await h.page.getByRole("button", { name: h.re("cockpit.usage_persist_btn") }).count(),
        serviceForms: await h.page.getByRole("form", { name: h.re("cockpit.form_service_title") }).count(),
        upgradeForms: await h.page.getByRole("form", { name: h.re("cockpit.form_upgrade_title") }).count(),
        gatewayForms: await h.page.getByRole("form", { name: h.re("cockpit.form_gateway_title") }).count(),
        serviceActionButtons:
          (await svcSec.getByRole("button", { name: h.re("cockpit.action_reload") }).count()) +
          (await svcSec.getByRole("button", { name: h.re("cockpit.action_restart") }).count()) +
          (await svcSec.getByRole("button", { name: h.re("cockpit.action_delete") }).count()),
        upgradeActionButtons:
          (await upgSec.getByRole("button", { name: h.re("cockpit.action_apply") }).count()) +
          (await upgSec.getByRole("button", { name: h.re("cockpit.action_delete") }).count()),
        gatewayToggleButtons,
        gatewayActionButtons:
          gatewayToggleButtons +
          (await gwSec.getByRole("button", { name: h.re("cockpit.action_probe") }).count()) +
          (await gwSec.getByRole("button", { name: h.re("cockpit.action_delete") }).count()),
        boundaryBanner: await h.page.getByRole("note").filter({ hasText: h.re("cockpit.boundary_banner") }).count(),
        operatorHint: await h.page.getByText(h.re("cockpit.operator_hint")).count(),
        rawSecretLeaks: (await h.hasCockpitSecretLeak()) ? 1 : 0,
      };
    },
  },
  {
    id: "cockpit-edit",
    phase: "session",
    roles: ADMIN,
    tab: "cockpit",
    seeded: true,
    description: "Admin write-only LiteLLM/Bifrost gateway form focused on display name with password-masked URL and API key fields",
    labels: ["cockpit.title", "cockpit.form_gateway_title", "cockpit.gw_enable_aria", "cockpit.gw_disable_aria"],
    prepare: async (h) => {
      await h.tab("cockpit");
      await heading(h, "cockpit.title");
      const gwSec = h.page.locator(`section[aria-label="${h.t("cockpit.gateways_title")}"]`);
      await gwSec.getByRole("button", { name: h.re("cockpit.gw_disable_aria") }).first().click();
      await gwSec.getByRole("button", { name: h.re("cockpit.gw_enable_aria") }).first().waitFor();
      try {
        if (!(await gwSec.getByRole("button", { name: h.re("cockpit.action_probe") }).first().isDisabled())) {
          throw new Error("Expected Probe button to be disabled after disabling gateway");
        }
      } finally {
        const reenableBtn = gwSec.getByRole("button", { name: h.re("cockpit.gw_enable_aria") }).first();
        if (await reenableBtn.isVisible().catch(() => false)) {
          await reenableBtn.click();
          await gwSec.getByRole("button", { name: h.re("cockpit.gw_disable_aria") }).first().waitFor();
        }
      }
      if (await gwSec.getByRole("button", { name: h.re("cockpit.action_probe") }).first().isDisabled()) {
        throw new Error("Expected Probe button to be re-enabled after enabling gateway");
      }
      const form = h.page.getByRole("form", { name: h.re("cockpit.form_gateway_title") });
      await form.waitFor();
      await h.page.locator("#cockpit-gw-display").focus();
      const urlType = await h.page.locator("#cockpit-gw-url").getAttribute("type");
      const keyType = await h.page.locator("#cockpit-gw-key").getAttribute("type");
      if (urlType !== "password" || keyType !== "password") {
        throw new Error(`Expected write-only gateway fields to be type=password, got url=${urlType}, key=${keyType}`);
      }
      if (await h.hasCockpitSecretLeak()) {
        throw new Error("Seeded LiteLLM URL or API key leaked into cockpit-edit DOM");
      }
    },
  },
  {
    id: "cockpit-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "cockpit",
    seeded: true,
    description: "Cockpit service restart approval confirmation dialog with zero 64-hex digest or secret leaks",
    labels: ["cockpit.title", "cockpit.services_title", "cockpit.action_restart"],
    prepare: async (h) => {
      await h.tab("cockpit");
      await heading(h, "cockpit.title");
      const svcSec = h.page.locator(`section[aria-label="${h.t("cockpit.services_title")}"]`);
      await openDialog(h, svcSec.getByRole("button", { name: h.re("cockpit.action_restart") }).first());
      await h.page.locator("#cockpit-confirm-approval-id").waitFor();
      const dialogText = (await h.page.getByRole("dialog").textContent()) ?? "";
      if (/[0-9a-f]{64}/i.test(dialogText)) {
        throw new Error("Cockpit restart dialog must never echo a full 64-hex digest");
      }
      if (await h.hasCockpitSecretLeak()) {
        throw new Error("Seeded LiteLLM URL or API key leaked into cockpit-confirm DOM");
      }
    },
    cleanup: closeDialog,
  },
  {
    id: "enroll",
    phase: "session",
    roles: ADMIN,
    tab: "enroll",
    description: "Connect-server form (project, tier, one-time token button)",
    labels: ["enroll.title"],
    prepare: async (h) => {
      await h.tab("enroll");
      await heading(h, "enroll.title");
      await h.page.locator("#enroll-open-confirm").waitFor();
    },
  },
  {
    id: "enroll-confirm",
    phase: "session",
    roles: ADMIN,
    tab: "enroll",
    description: "Join-token confirmation dialog (cancelled; issuing needs a core-gateway)",
    labels: ["enroll.title"],
    prepare: async (h) => {
      await h.tab("enroll");
      await heading(h, "enroll.title");
      await openDialog(h, h.page.locator("#enroll-open-confirm"));
    },
    cleanup: closeDialog,
  },
  {
    id: "audit",
    phase: "session",
    roles: ADMIN,
    tab: "audit",
    description: "Audit chain integrity, audit entries and job queue tables",
    labels: ["audit.title", "jobs.title"],
    prepare: async (h) => {
      await h.tab("audit");
      await heading(h, "audit.title");
      await heading(h, "jobs.title");
    },
  },
  {
    id: "security",
    phase: "session",
    roles: BOTH,
    tab: "security",
    description: "2FA / TOTP management card (TOTP disabled)",
    labels: ["totp.title"],
    prepare: async (h) => {
      await h.tab("security");
      await heading(h, "totp.title");
    },
  },
  {
    id: "security-enroll",
    phase: "session",
    roles: BOTH,
    tab: "security",
    mutates: true,
    description: "Pending TOTP enrollment (secret, otpauth URI, confirm-code form)",
    labels: ["totp.title", "totp.enroll_button"],
    prepare: async (h) => {
      await h.tab("security");
      await heading(h, "totp.title");
      await h.page.getByRole("button", { name: h.re("totp.enroll_button") }).click();
      await h.page.locator("#totp-verify-code").waitFor();
    },
  },
];

/**
 * Expands the registry into planned (view, role) captures and records what is skipped and why.
 * opts: { views: string[]|null, roles: string[], mode: "spawned"|"url", haveCreds: {admin, operator} }
 */
export function planViews(views, { views: only, roles, mode, haveCreds }) {
  if (only) {
    const known = new Set(views.map((v) => v.id));
    const unknown = only.filter((id) => !known.has(id));
    if (unknown.length) throw new Error(`unknown view id(s): ${unknown.join(", ")} (known: ${[...known].join(", ")})`);
  }
  const planned = [];
  const skipped = [];
  for (const view of views) {
    if (only && !only.includes(view.id)) continue;
    for (const role of view.roles) {
      if (role !== "anonymous" && !roles.includes(role)) continue;
      const skip = (reason) => skipped.push({ id: view.id, role, reason });
      if (mode === "url" && view.phase === "pre-setup") skip("--url: the instance is already set up");
      else if (mode === "url" && view.seeded) skip("--url: needs the fixtures seeded by a spawned run");
      else if (mode === "url" && view.mutates) skip("--url: view mutates server state");
      else if (role !== "anonymous" && !haveCreds[role]) skip(`no ${role} credentials for --url`);
      else planned.push({ view, role });
    }
  }
  return { planned, skipped };
}
