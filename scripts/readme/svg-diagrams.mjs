// Vector diagram definitions for README.md and social-preview.svg (Node built-ins only).
import {
  esc,
  FONT_MONO,
  FONT_SANS,
  renderCard,
  renderHeader,
  svgShell,
} from "./svg-primitives.mjs";

export function renderArchitectureSvg({ palette, version }) {
  const width = 1080;
  const height = 520;
  const idPrefix = `arch-${palette.mode}`;
  const body = [
    renderHeader({
      title: "Synapse System Architecture — Control Plane & Outbound Node Mesh",
      subtitle:
        "Active v2.5.1 runtime alongside parallel Strangler Stage 1 Go Core (P2b) over outbound mTLS 1.3 + Yamux",
      badgeText: `v${version} · Core & Muscle`,
      width,
      palette,
    }),
    // Control plane outer boundary
    `  <rect x="248" y="88" width="496" height="404" rx="12" fill="${palette.groupBg}" fill-opacity="0.65" stroke="${palette.groupBorder}" stroke-dasharray="5 4" stroke-width="1.2" />`,
    `  <text x="264" y="109" font-family="${FONT_MONO}" font-size="11" font-weight="700" fill="${palette.textMuted}">CONTROL PLANE HOST (CORE)</text>`,
    // Left column: Operators & MCP Clients
    renderCard({
      x: 28,
      y: 120,
      w: 186,
      h: 152,
      title: "Operators & Browser",
      tag: "HTTPS",
      tone: "info",
      palette,
      lines: [
        "WebUI RBAC sign-in",
        "Topology & Workbench",
        "Same-origin PTY/preview",
        "`admin / operator`",
      ],
    }),
    renderCard({
      x: 28,
      y: 296,
      w: 186,
      h: 152,
      title: "External MCP Clients",
      tag: "JSON-RPC",
      tone: "neutral",
      palette,
      lines: [
        "`POST /api/mcp & Stdio`",
        "42 tools + 6 resources",
        "Scoped SHA-256 keys",
        "`read / execute / admin`",
      ],
    }),
    // Middle column top: core-web & cmd/synapse
    renderCard({
      x: 264,
      y: 122,
      w: 224,
      h: 118,
      title: "apps/core-web",
      tag: ":3000",
      tone: "info",
      palette,
      lines: [
        "Next.js 15 Control Center",
        "42-tool Orchestrator & MCP",
        "Pre-Flight Checkpoints (chk-*)",
      ],
    }),
    renderCard({
      x: 504,
      y: 122,
      w: 224,
      h: 118,
      title: "cmd/synapse",
      tag: "127.0.0.1:8090",
      tone: "accent",
      palette,
      lines: [
        "Go Core + embedded React 19 UI",
        "`/api/v2/* · zero-inline CSP`",
        "module.v1 process supervisor",
      ],
    }),
    // Middle column center: core-gateway
    renderCard({
      x: 264,
      y: 258,
      w: 464,
      h: 108,
      title: "apps/core-gateway — mTLS 1.3 Hub & PKI",
      tag: ":8081 / :8082 / :8443",
      tone: "accent",
      palette,
      lines: [
        "Public enrollment :8081 (/install.sh, single-use CSR join token)",
        "Internal Control/RPC 127.0.0.1:8082 (SYNAPSE_INTERNAL_TOKEN)",
        "mTLS 1.3 hub :8443/tcp · ECDSA P-256 CA, CRL.json & Yamux streams",
      ],
    }),
    // Middle column bottom: Storage, Vault & Audit
    renderCard({
      x: 264,
      y: 384,
      w: 464,
      h: 92,
      title: "Persistence, Outbox & Audit Chain",
      tag: "SQLite WAL + AES-GCM",
      tone: "neutral",
      palette,
      lines: [
        "SQLite WAL store + durable event outbox/jobs (ADR-020) · 4-doc Vault",
        "AES-256-GCM secrets (HKDF & PBKDF2) · SHA-256 hash-chained audit",
      ],
    }),
    // Right column: Managed Linux Nodes
    renderCard({
      x: 824,
      y: 136,
      w: 228,
      h: 312,
      title: "agents/axon (Muscle)",
      tag: "0 Inbound Ports",
      tone: "success",
      palette,
      lines: [
        "Static Go binary (amd64/arm64)",
        "Outbound mTLS 1.3 (X25519/P-256)",
        "Auto X.509 cert renewal",
        "Yamux virtual streams:",
        "`1. Heartbeat & procfs alerts`",
        "`2. Stateful & ephemeral PTY`",
        "`3. Symlink-jailed FS RPC`",
        "`4. Local service preview`",
        "Self-Lockout Guard (TIER_1..3)",
      ],
    }),
    // Connectors
    `  <line x1="214" y1="176" x2="260" y2="176" stroke="${palette.connector}" stroke-width="1.6" marker-end="url(#${idPrefix}-arrow)" />`,
    `  <line x1="214" y1="356" x2="236" y2="356" stroke="${palette.connector}" stroke-width="1.6" />`,
    `  <line x1="236" y1="356" x2="236" y2="204" stroke="${palette.connector}" stroke-width="1.6" />`,
    `  <line x1="236" y1="204" x2="260" y2="204" stroke="${palette.connector}" stroke-width="1.6" marker-end="url(#${idPrefix}-arrow)" />`,
    `  <line x1="376" y1="240" x2="376" y2="254" stroke="${palette.accent}" stroke-width="1.6" marker-end="url(#${idPrefix}-arrow-accent)" />`,
    `  <line x1="616" y1="240" x2="616" y2="254" stroke="${palette.accent}" stroke-width="1.6" marker-end="url(#${idPrefix}-arrow-accent)" />`,
    `  <line x1="376" y1="366" x2="376" y2="380" stroke="${palette.connector}" stroke-width="1.6" marker-end="url(#${idPrefix}-arrow)" />`,
    `  <line x1="616" y1="366" x2="616" y2="380" stroke="${palette.accent}" stroke-width="1.6" marker-end="url(#${idPrefix}-arrow-accent)" />`,
    // Outbound mTLS arrow from axon (right) to core-gateway (middle) across dedicated 96px corridor (728..824)
    `  <line x1="824" y1="312" x2="732" y2="312" stroke="${palette.success}" stroke-width="2.2" marker-end="url(#${idPrefix}-arrow-success)" />`,
    `  <text x="778" y="298" text-anchor="middle" font-family="${FONT_MONO}" font-size="10.5" font-weight="700" fill="${palette.successText}">mTLS 1.3</text>`,
    `  <text x="778" y="330" text-anchor="middle" font-family="${FONT_MONO}" font-size="10.5" fill="${palette.textSecondary}">:8443</text>`,
  ].join("\n");

  return svgShell({
    width,
    height,
    title: "Synapse System Architecture",
    desc: "Control plane components (apps/core-web on port 3000, cmd/synapse Go Core on 127.0.0.1:8090, apps/core-gateway on 8081, 127.0.0.1:8082, and 8443, SQLite/Vault/Audit) and outbound mTLS 1.3 + Yamux axon node agents.",
    palette,
    idPrefix,
    body,
  });
}

export function renderSecurityModelSvg({ palette }) {
  const width = 1080;
  const height = 446;
  const idPrefix = `sec-${palette.mode}`;
  const body = [
    renderHeader({
      title: "Security, RBAC & Isolated module.v1 Supervisor Model",
      subtitle:
        "Defense-in-depth across authenticated operator sessions, deterministic node tiers, and isolated child processes",
      badgeText: "Zero-Trust Guardrails",
      width,
      palette,
    }),
    renderCard({
      x: 28,
      y: 96,
      w: 326,
      h: 324,
      title: "1. Identity, Sessions & RBAC",
      tag: "ADR-022 / P1c",
      tone: "info",
      palette,
      lines: [
        "Default-on auth with one-time 0600",
        ".synapse-setup.token console bootstrap",
        "Argon2id passwords + Vault RFC 6238 TOTP",
        "8 single-use recovery codes + rate limit",
        "`__Host-synapse_session + X-CSRF-Token`",
        "Roles:",
        "• admin — full config, mutations & tokens",
        "• operator — strictly read-only GET/HEAD",
        "MCP keys (syn_mcp_*): read | execute | admin",
        "Optional HMAC-SHA256 300s replay guard",
      ],
    }),
    renderCard({
      x: 377,
      y: 96,
      w: 326,
      h: 324,
      title: "2. Node Autonomy & Guardrails",
      tag: "ADR-002",
      tone: "accent",
      palette,
      lines: [
        "Enforced in Core Interceptor & axon binary:",
        "• TIER_3_SUPERVISED — reads immediate;",
        "  every mutation pauses for approval",
        "• TIER_2_WORKSPACE_JAIL (Default) —",
        "  recursive symlink check in project dir",
        "• TIER_1_UNLEASHED — full host admin under",
        "  deterministic Self-Lockout Guardrail",
        "Blocks stopping axon/sshd or tunnel drop",
        "Automatic Pre-Flight Checkpoints (chk-*)",
        "Secrets scrubbed ([REDACTED_SECRET:KEY])",
      ],
    }),
    renderCard({
      x: 726,
      y: 96,
      w: 326,
      h: 324,
      title: "3. module.v1 Supervisor",
      tag: "P2b / Section 8",
      tone: "success",
      palette,
      lines: [
        "Separate OS child processes (modules/echo)",
        "Local 0600 Unix domain socket transport",
        "Master, internal & join tokens scrubbed",
        "Per-spawn 256-bit SYNAPSE_MODULE_TOKEN",
        "/manifest (N / N-1) & /healthz probes",
        "Allowlisted rights (vault:subkey:<module>)",
        "Domain-separated HKDF-SHA256 subkeys",
        "Cross-module right request -> instant kill",
        "Per-call timeout, circuit breaker & backoff",
        "Crash quarantine + hash-chained audit",
      ],
    }),
  ].join("\n");

  return svgShell({
    width,
    height,
    title: "Synapse Security, RBAC, and module.v1 Isolation Model",
    desc: "Three-layer security architecture covering RBAC admin/operator sessions with CSRF and TOTP, TIER_1 to TIER_3 node autonomy guardrails, and isolated module.v1 child-process supervision.",
    palette,
    idPrefix,
    body,
  });
}

export function renderCiReleaseFlowSvg({ palette }) {
  const width = 1080;
  const height = 360;
  const idPrefix = `ci-${palette.mode}`;
  const steps = [
    {
      title: "1. Feature Branch",
      tag: "Git",
      tone: "neutral",
      lines: ["`<type>/<slug>`", "1 branch / 1 PR rule", "Local pre-commit gate"],
    },
    {
      title: "2. Pull Request",
      tag: "CI Gate",
      tone: "info",
      lines: ["2 required checks:", "`ci.yml` (>=90% cov)", "`release.yml` dry-run"],
    },
    {
      title: "3. Merge & main CI",
      tag: "--merge",
      tone: "accent",
      lines: ["Merge commit only", "Auto branch cleanup", "Verified green `main`"],
    },
    {
      title: "4. Release Tag",
      tag: "Owner Only",
      tone: "danger",
      lines: ["Explicit `vX.Y.Z` tag", "Version parity across", "Go, WebUI & MCP"],
    },
    {
      title: "5. Multi-Arch Publish",
      tag: "release.yml",
      tone: "success",
      lines: ["Static Go binaries", "`SHA256SUMS.txt`", "GHCR + provenance/SBOM"],
    },
  ];
  const cardW = 188;
  const gap = 21;
  const startX = 28;

  const cardsSvg = steps
    .map((s, idx) => {
      const x = startX + idx * (cardW + gap);
      const card = renderCard({
        x,
        y: 102,
        w: cardW,
        h: 150,
        title: s.title,
        tag: s.tag,
        tone: s.tone,
        palette,
        lines: s.lines,
      });
      if (idx === steps.length - 1) return card;
      const x1 = x + cardW + 2;
      const x2 = x + cardW + gap - 4;
      return `${card}\n  <line x1="${x1}" y1="177" x2="${x2}" y2="177" stroke="${palette.connector}" stroke-width="1.8" marker-end="url(#${idPrefix}-arrow)" />`;
    })
    .join("\n");

  const footer = renderCard({
    x: 28,
    y: 266,
    w: 1024,
    h: 68,
    title: "Continuous Verification & Supply-Chain Attestations",
    tag: "Playwright + Axe + OCI",
    tone: "info",
    palette,
    lines: [
      "Post-verify `E2E` job runs Playwright + WCAG 2.1 AA `axe` ratchets · PRs export OCI archives checked by `verify-oci-attestations.py` without pushing to GHCR.",
    ],
  });

  return svgShell({
    width,
    height,
    title: "Synapse CI and Release Pipeline",
    desc: "Stepwise CI and release flow from feature branch to pull request with 2 required checks, merge commit, green main verification, owner-signed vX.Y.Z tag, and attested multi-arch binary and GHCR publishing.",
    palette,
    idPrefix,
    body: [
      renderHeader({
        title: "CI Verification & Attested Multi-Arch Release Flow",
        subtitle:
          "Single-PR merge-commit workflow with dry-run OCI attestation checks on every PR and tag-gated publishing",
        badgeText: "ci.yml + release.yml",
        width,
        palette,
      }),
      cardsSvg,
      footer,
    ].join("\n"),
  });
}

export function renderStranglerMigrationSvg({ palette }) {
  const width = 1080;
  const height = 350;
  const idPrefix = `mig-${palette.mode}`;
  const stages = [
    {
      title: "P2a — Foundation",
      tag: "DONE",
      tone: "success",
      lines: [
        "`cmd/synapse` loopback",
        "SQLite WAL (`ADR-020`)",
        "HKDF Vault & SHA-256 Audit",
        "Argon2id + TOTP (`ADR-022`)",
      ],
    },
    {
      title: "P2b — Operable Core",
      tag: "DONE",
      tone: "success",
      lines: [
        "`module.v1` supervisor",
        "Reference `modules/echo`",
        "SQLite outbox & job queue",
        "Embedded React 19 SPA (`ui/`)",
      ],
    },
    {
      title: "P2c — Stage 1 Cut-Over",
      tag: "NEXT",
      tone: "accent",
      lines: [
        "Go Core front-door proxy",
        "Shared session/CSRF + TLS",
        "`projects` & `tokens` in Go",
        "`.deb`/`.rpm` & <5m VM test",
      ],
    },
    {
      title: "P3–P7 — Stages 2–6",
      tag: "ROADMAP",
      tone: "neutral",
      lines: [
        "Shadow -> active modules",
        "42-tool Go MCP in `P5`",
        "Break-glass `panic` in `P6`",
        "Retire Next.js in `P7`",
      ],
    },
  ];
  const cardW = 241;
  const gap = 20;
  const cards = stages
    .map((s, idx) => {
      const x = 28 + idx * (cardW + gap);
      const c = renderCard({
        x,
        y: 104,
        w: cardW,
        h: 146,
        title: s.title,
        tag: s.tag,
        tone: s.tone,
        palette,
        lines: s.lines,
      });
      if (idx === stages.length - 1) return c;
      return `${c}\n  <line x1="${x + cardW + 2}" y1="177" x2="${x + cardW + gap - 4}" y2="177" stroke="${palette.connector}" stroke-width="1.8" marker-end="url(#${idPrefix}-arrow)" />`;
    })
    .join("\n");

  const invariant = renderCard({
    x: 28,
    y: 266,
    w: 1024,
    h: 60,
    title: "Strangler Runtime Invariant (docs/ROADMAP.md)",
    tag: "Replacement Gate",
    tone: "info",
    palette,
    lines: [
      "Active v2.5.1 services (`apps/core-web` + `apps/core-gateway`) operate without disruption while routes and modules port stepwise behind parallel verification.",
    ],
  });

  return svgShell({
    width,
    height,
    title: "Synapse Strangler Migration Roadmap",
    desc: "Stepwise TypeScript-to-Go migration across completed slices P2a and P2b, upcoming front-door cut-over P2c, and module phases P3 through P7.",
    palette,
    idPrefix,
    body: [
      renderHeader({
        title: "Strangler Architecture Migration (Next.js -> Single-Binary Go Core)",
        subtitle:
          "Derived from docs/ROADMAP.md: parallel Go Core slices (P2a/P2b) ahead of front-door cut-over (P2c–P7)",
        badgeText: "ADR-007..023",
        width,
        palette,
      }),
      cards,
      invariant,
    ].join("\n"),
  });
}

function wrapDescriptionLines(text, maxChars) {
  const words = text.trim().split(/\s+/);
  const lines = [];
  let cur = "";
  for (const word of words) {
    if (!cur) {
      cur = word;
    } else if (cur.length + 1 + word.length <= maxChars) {
      cur += ` ${word}`;
    } else {
      lines.push(cur);
      cur = word;
    }
  }
  if (cur) lines.push(cur);
  return lines;
}

export function renderSocialPreviewSvg({ palette, version, description }) {
  const width = 1280;
  const height = 640;
  const idPrefix = "social-dark";
  const wrapped = wrapDescriptionLines(description, 68);
  const pills = [
    { label: "Outbound mTLS 1.3 + Yamux", tone: "success" },
    { label: "42-Tool MCP Server", tone: "info" },
    { label: "Supervised Go Core (module.v1)", tone: "accent" },
    { label: "SQLite WAL + AES-256-GCM Vault", tone: "neutral" },
  ];

  const descSvg = wrapped
    .map(
      (line, idx) =>
        `  <text x="88" y="${308 + idx * 42}" font-family="${FONT_SANS}" font-size="27" fill="${palette.textPrimary}">${esc(line)}</text>`
    )
    .join("\n");

  let cursorX = 88;
  const pillsSvg = pills
    .map((p) => {
      const w = Math.round(p.label.length * 8.4 + 28);
      const stroke =
        p.tone === "success"
          ? palette.successStroke
          : p.tone === "info"
            ? palette.infoStroke
            : p.tone === "accent"
              ? palette.accentStroke
              : palette.cardBorder;
      const fill =
        p.tone === "success"
          ? palette.successFill
          : p.tone === "info"
            ? palette.infoFill
            : p.tone === "accent"
              ? palette.accentFill
              : palette.cardAltBg;
      const opacity = p.tone === "info" ? palette.infoFillOpacity : "0.9";
      const textFill =
        p.tone === "success"
          ? palette.successText
          : p.tone === "info"
            ? palette.infoText
            : p.tone === "accent"
              ? palette.accentText
              : palette.textPrimary;
      const svg = [
        `  <rect x="${cursorX}" y="476" width="${w}" height="42" rx="21" fill="${fill}" fill-opacity="${opacity}" stroke="${stroke}" stroke-width="1.5" />`,
        `  <text x="${cursorX + w / 2}" y="502" text-anchor="middle" font-family="${FONT_MONO}" font-size="13.5" font-weight="600" fill="${textFill}">${esc(p.label)}</text>`,
      ].join("\n");
      cursorX += w + 14;
      return svg;
    })
    .join("\n");

  const body = [
    `  <rect x="44" y="44" width="${width - 88}" height="${height - 88}" rx="22" fill="${palette.voidBg}" fill-opacity="0.55" stroke="${palette.cardBorder}" stroke-width="1.5" />`,
    `  <rect x="88" y="96" width="12" height="76" rx="6" fill="${palette.accent}" />`,
    `  <text x="118" y="156" font-family="${FONT_SANS}" font-size="68" font-weight="800" fill="${palette.textStrong}">Synapse</text>`,
    `  <rect x="424" y="112" width="122" height="42" rx="21" fill="${palette.accentFill}" stroke="${palette.accentStroke}" stroke-width="1.5" />`,
    `  <text x="485" y="139" text-anchor="middle" font-family="${FONT_MONO}" font-size="20" font-weight="700" fill="${palette.accentText}">v${esc(version)}</text>`,
    `  <text x="88" y="226" font-family="${FONT_MONO}" font-size="18" font-weight="600" fill="${palette.accent}">SolidStateNetwork/Synapse</text>`,
    `  <line x1="88" y1="252" x2="${width - 88}" y2="252" stroke="${palette.frameBorder}" stroke-width="1.5" />`,
    descSvg,
    pillsSvg,
  ].join("\n");

  return svgShell({
    width,
    height,
    title: `Synapse v${version} — Social Preview`,
    desc: description,
    palette,
    idPrefix,
    body,
  });
}
