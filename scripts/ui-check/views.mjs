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
    labels: ["widgets.action_edit", "widgets.form_edit_title", "widgets.form_cancel"],
    prepare: async (h) => {
      await h.tab("widgets");
      await h.page.getByRole("button", { name: h.re("widgets.action_edit") }).first().click();
      await heading(h, "widgets.form_edit_title");
    },
    cleanup: async (h) => {
      await h.page.getByRole("button", { name: h.re("widgets.form_cancel") }).first().click();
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
    },
  },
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
