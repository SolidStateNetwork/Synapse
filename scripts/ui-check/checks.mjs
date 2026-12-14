// Per-view checks: axe-core WCAG 2.1 AA, horizontal overflow, text clipping heuristics and console errors.

export const AXE_TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"];
/** Widths at or below this value are "compact": any horizontally scrolling container is a failure there. */
export const COMPACT_MAX_WIDTH = 480;
const OFF_VIEWPORT_CAP = 10;

export function truncate(text, max = 200) {
  const s = String(text ?? "");
  return s.length <= max ? s : `${s.slice(0, max - 1)}…`;
}

/**
 * Runs inside the page (page.evaluate). Must stay self-contained: no closures over module scope.
 * Returns raw measurements; evaluateLayout() turns them into findings.
 */
export function measureLayout(opts) {
  const max = (opts && opts.maxItems) || 10;
  const maxWords = (opts && opts.maxWords) || 8000;
  const vw = window.innerWidth;
  const doc = document.documentElement;
  const cut = (s, n) => {
    const t = String(s || "").replace(/\s+/g, " ").trim();
    return t.length > n ? `${t.slice(0, n - 1)}…` : t;
  };
  const part = (el) => {
    let s = el.tagName.toLowerCase();
    if (el.id) return `${s}#${el.id}`;
    const cls = [...el.classList].slice(0, 3);
    if (cls.length) s += `.${cls.join(".")}`;
    return s;
  };
  const selector = (el) => {
    const parts = [];
    for (let cur = el; cur && cur !== document.body && parts.length < 4; cur = cur.parentElement) {
      parts.unshift(part(cur));
      if (cur.id) break;
    }
    return parts.join(" > ");
  };
  const clipsX = (cs) => cs.overflowX !== "visible";
  const insideClipper = (el) => {
    for (let p = el.parentElement; p && p !== document.body && p !== doc; p = p.parentElement) {
      if (clipsX(getComputedStyle(p))) return true;
    }
    return false;
  };
  const visuallyHidden = (cs, r) =>
    (cs.position === "absolute" && r.width <= 1 && r.height <= 1) ||
    cs.clip === "rect(0px, 0px, 0px, 0px)" ||
    cs.clipPath === "inset(50%)";
  const hasOwnText = (el) => [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim() !== "");

  const offViewport = [];
  const scrollContainers = [];
  const textClips = [];
  for (const el of document.body.querySelectorAll("*")) {
    const cs = getComputedStyle(el);
    if (cs.display === "none" || cs.visibility === "hidden") continue;
    const r = el.getBoundingClientRect();
    if (r.width === 0 || r.height === 0 || visuallyHidden(cs, r)) continue;
    if (cs.position !== "fixed" && (r.right > vw + 1 || r.left < -1) && !insideClipper(el)) {
      offViewport.push({ selector: selector(el), overflowPx: Math.round(Math.max(r.right - vw, -r.left)), text: cut(el.textContent, 60) });
    }
    if ((cs.overflowX === "auto" || cs.overflowX === "scroll") && el.scrollWidth > el.clientWidth + 1) {
      scrollContainers.push({
        selector: selector(el),
        scrollWidth: el.scrollWidth,
        clientWidth: el.clientWidth,
        allowScroll: el.closest("[data-allow-scroll]") !== null,
      });
    }
    if (hasOwnText(el) && el.scrollWidth > el.clientWidth + 1) {
      if (cs.textOverflow === "ellipsis") textClips.push({ selector: selector(el), text: cut(el.textContent, 80), kind: "ellipsis" });
      else if (cs.overflowX === "hidden" || cs.overflowX === "clip") textClips.push({ selector: selector(el), text: cut(el.textContent, 80), kind: "clipped" });
    }
  }

  // Mid-word breaks: a single word whose glyph boxes land on more than one line. Normal break points
  // (whitespace, hyphens, slashes, dashes) separate words; tokens > 30 chars (hashes, tokens, URLs) are skipped.
  const midWordBreaks = [];
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  const range = document.createRange();
  let words = 0;
  for (let node = walker.nextNode(); node && words < maxWords && midWordBreaks.length < max; node = walker.nextNode()) {
    const parent = node.parentElement;
    if (!parent || parent.closest("script,style,noscript,option")) continue;
    const pcs = getComputedStyle(parent);
    if (pcs.display === "none" || pcs.visibility === "hidden") continue;
    const pr = parent.getBoundingClientRect();
    if (pr.width <= 1 || pr.height <= 1 || visuallyHidden(pcs, pr) || parent.closest("[aria-hidden=true]")) continue;
    for (const m of node.textContent.matchAll(/[^\s\-/\u2010-\u2015\u200b·]+/g)) {
      words += 1;
      if (m[0].length < 2 || m[0].length > 30) continue;
      range.setStart(node, m.index);
      range.setEnd(node, m.index + m[0].length);
      const rects = [...range.getClientRects()].filter((q) => q.width > 0).sort((a, b) => a.top - b.top);
      // A new line starts when a glyph box begins below the middle of the previous one.
      const wraps = rects.some((q, i) => i > 0 && q.top >= rects[i - 1].top + rects[i - 1].height / 2);
      if (wraps) {
        midWordBreaks.push({ selector: selector(parent), word: m[0] });
        break;
      }
    }
  }

  offViewport.sort((a, b) => b.overflowPx - a.overflowPx);
  return {
    innerWidth: vw,
    scrollWidth: doc.scrollWidth,
    offViewport: offViewport.slice(0, max),
    offViewportTotal: offViewport.length,
    scrollContainers: scrollContainers.slice(0, max),
    textClips: textClips.slice(0, max),
    midWordBreaks,
  };
}

/** Turns raw measureLayout() output into overflow findings, text warnings and fail/warn reasons. */
export function evaluateLayout(raw, { width }) {
  const documentOverflowPx = Math.max(0, Math.round(raw.scrollWidth - raw.innerWidth));
  const offViewport = (raw.offViewport || []).slice(0, OFF_VIEWPORT_CAP);
  const offViewportTotal = raw.offViewportTotal ?? offViewport.length;
  const scrollContainers = (raw.scrollContainers || [])
    .filter((c) => !c.allowScroll)
    .map((c) => ({ selector: c.selector, scrollWidth: c.scrollWidth, clientWidth: c.clientWidth, overflowPx: c.scrollWidth - c.clientWidth }));
  const textWarnings = [
    ...(raw.textClips || []).map((c) => ({ kind: "clipped", selector: c.selector, text: c.text, detail: c.kind })),
    ...(raw.midWordBreaks || []).map((b) => ({ kind: "mid-word", selector: b.selector, text: b.word })),
  ];

  const failReasons = [];
  const warnReasons = [];
  if (documentOverflowPx > 1) failReasons.push(`document overflow ${documentOverflowPx}px`);
  if (offViewportTotal > 0) failReasons.push(`${offViewportTotal} element(s) beyond the viewport`);
  if (scrollContainers.length > 0) {
    const msg = `${scrollContainers.length} horizontally scrolling container(s)`;
    (width <= COMPACT_MAX_WIDTH ? failReasons : warnReasons).push(msg);
  }
  if (textWarnings.length > 0) warnReasons.push(`${textWarnings.length} text warning(s)`);
  return {
    overflow: { documentOverflowPx, offViewport, offViewportTotal, scrollContainers },
    textWarnings,
    failReasons,
    warnReasons,
  };
}

export function summarizeAxe(results) {
  const violations = (results.violations || []).map((v) => ({
    id: v.id,
    impact: v.impact ?? null,
    help: v.help ?? "",
    helpUrl: v.helpUrl ?? "",
    nodes: v.nodes.length,
    targets: v.nodes.slice(0, 3).map((n) => ({
      selector: truncate([].concat(n.target ?? []).join(" "), 200),
      html: truncate(n.html ?? "", 200),
    })),
  }));
  return { violations, nodes: violations.reduce((sum, v) => sum + v.nodes, 0) };
}

export async function runAxe(page, AxeBuilder) {
  const results = await new AxeBuilder({ page }).withTags(AXE_TAGS).analyze();
  return { ...summarizeAxe(results), engine: results.testEngine?.version ?? null };
}

function isApiUrl(url) {
  try {
    return new URL(url).pathname.startsWith("/api/");
  } catch {
    return false;
  }
}

/**
 * Expected HTTP failures, each with the reason it is not a defect. Everything else >= 400 is a finding.
 * - 401 on /api/ while signed out: the SPA probes its session and the login-error view submits a wrong
 *   password on purpose; both answer 401 by design (ADR-022 session model).
 */
export function isExpectedHttpFailure({ url, status }, { phase }) {
  if (status === 401 && phase !== "session" && isApiUrl(url)) return "401 on /api/ while signed out (session probe or deliberate wrong password)";
  return null;
}

/** Chromium mirrors every >= 400 response as a console error; drop the ones covered by isExpectedHttpFailure. */
export function isExpectedConsoleError(text, { phase }) {
  const m = /Failed to load resource: the server responded with a status of (\d{3})/.exec(text);
  return Boolean(m && Number(m[1]) === 401 && phase !== "session");
}

/** Attaches console/pageerror/request listeners; drain() returns and resets everything since the last drain. */
export function createConsoleCollector(page, getPhase) {
  let errors = [];
  let failedRequests = [];
  let expected = [];
  page.on("console", (msg) => {
    if (msg.type() !== "error") return;
    const text = msg.text();
    if (isExpectedConsoleError(text, { phase: getPhase() })) expected.push({ type: "console", text: truncate(text) });
    else errors.push({ type: "console", text: truncate(text) });
  });
  page.on("pageerror", (err) => errors.push({ type: "pageerror", text: truncate(err?.message || String(err)) }));
  page.on("requestfailed", (req) => {
    failedRequests.push({ url: req.url(), method: req.method(), status: null, error: req.failure()?.errorText ?? "failed" });
  });
  page.on("response", (res) => {
    if (res.status() < 400) return;
    const entry = { url: res.url(), method: res.request().method(), status: res.status() };
    const reason = isExpectedHttpFailure(entry, { phase: getPhase() });
    if (reason) expected.push({ ...entry, reason });
    else failedRequests.push(entry);
  });
  return {
    drain() {
      const out = { errors, failedRequests, expected };
      errors = [];
      failedRequests = [];
      expected = [];
      return out;
    },
  };
}

/** Maps all findings of one view capture to pass | warn | fail plus human-readable reasons. */
export function classifyRow({ axe, layout, console: consoleRes, langOk, error }) {
  if (error) return { status: "fail", reasons: [`view error: ${truncate(error, 300)}`] };
  const reasons = [];
  for (const v of axe.violations) reasons.push(`axe: ${v.id} (${v.nodes})`);
  reasons.push(...layout.failReasons);
  const nErr = consoleRes.errors.length;
  const nReq = consoleRes.failedRequests.length;
  if (nErr || nReq) reasons.push(`${nErr} console error(s), ${nReq} failed request(s)`);
  if (langOk === false) reasons.push("document lang does not match the selected UI language");
  if (reasons.length) return { status: "fail", reasons: [...reasons, ...layout.warnReasons] };
  if (layout.warnReasons.length) return { status: "warn", reasons: [...layout.warnReasons] };
  return { status: "pass", reasons: [] };
}
