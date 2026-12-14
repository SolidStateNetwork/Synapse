# Mandatory Final Report Template (`REPORT_TEMPLATE.md`)

> **Scope:** Applies to every AI coding agent operating in `SolidStateNetwork/Synapse` (Antigravity, Claude Code, Cursor, Codex, Gemini, Windsurf, GitHub Copilot, and others).  
> **Language Standard:** This specification is written in English per the repository file standard, while **the delivered final report itself MUST be written in German** (matching the chat language standard).

---

## 1. Non-Negotiable Delivery Rules

1. **Always Required (Including `STOP`, Error, or Abort):**
   - Every task must conclude with a final report — **always, even on `STOP`, error, partial completion, or abort**.
   - The project owner must be able to understand what happened without follow-up questions and forward the report directly to an automated review bot.
2. **Last Output Block & Zero Placeholders:**
   - The final report must be the **final output block in the chat**.
   - It must be complete and factual: zero placeholders (`<todo>`, `...`), zero fabricated URLs, commit SHAs, run IDs, or metrics.
   - Mark any value that could not be determined explicitly as `"unbekannt"`.
   - Evaluate README relevance on every run; record affected prose/assets and regenerate only affected outputs. Live `repo:check` is required only for metadata changes or explicit requests; otherwise record `entfällt (<Grund>)`.
   - Report screenshot capture, automated axe checks, and visual inspection separately, each with evidence paths and actual outcome. Missing image capability or a prohibited/unavailable browser environment means `übersprungen (<Umgebung>: <Grund>)`, not a pass; name the outstanding reviewer/environment. Quality requirements remain open until verified.
   - Any gate that cannot run in the active environment (for example Docker or `go test -race` on Termux) must be reported as `"übersprungen (<Umgebung>: <Grund>)"` — **never** as `"bestanden"`.
3. **Dual Persistence (Gitignored Local File + Chat Output):**
   - Save every final report as a UTF-8 Markdown file at:
     `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md`
   - Create `test-results/reports/` if it does not exist. `test-results/` is listed in `.gitignore`; **never** stage or commit report files.
   - On **Termux** (`$PREFIX` under `/data/data/com.termux` or Android environment), additionally copy the saved report file to `~/reports/YYYY-MM-DD-HHMM-<short-name>.md` (creating `~/reports/` if needed).
   - Print the exact saved file path(s) at the very end of the report.

---

## 2. Long-Form Template (Mandatory 9 Sections)

Use the full 9-section structure below for all multi-step, feature, bugfix, CI, security, refactor, or governance tasks:

```markdown
# Abschlussbericht — <Kurztitel>

## 1. Auftrag

<Ein Satz, was verlangt war> — **Status:** `erledigt` | `teilweise erledigt` | `STOPP`

## 2. Was gemacht wurde

- **<Schritt 1>:** <1–3 präzise Sätze zu Umsetzung und Ergebnis.>
- **<Schritt 2>:** <1–3 präzise Sätze zu Umsetzung und Ergebnis.>

## 3. PRs und Commits

| Schritt / Branch | PR-Link                                                   | Blackbox-ID | Merge-Commit-SHA                     | Status                                 |
| :--------------- | :-------------------------------------------------------- | :---------- | :----------------------------------- | :------------------------------------- |
| `<type>/<slug>`  | `<https://github.com/SolidStateNetwork/Synapse/pull/NNN>` | `[BB-XXX]`  | `<40-hex-oder-kurz-sha / unbekannt>` | `gemergt` / `offen` / `keiner (STOPP)` |

## 4. CI

| Workflow / Check  | Kontext (`PR #NNN` / `main`) | Lauf-Link                                                         | Ergebnis                     |
| :---------------- | :--------------------------- | :---------------------------------------------------------------- | :--------------------------- |
| `<Workflow-Name>` | `PR #NNN`                    | `<https://github.com/SolidStateNetwork/Synapse/actions/runs/...>` | `grün` / `rot` / `unbekannt` |
| `<Workflow-Name>` | `main`                       | `<https://github.com/SolidStateNetwork/Synapse/actions/runs/...>` | `grün` / `rot` / `unbekannt` |

## 5. STOPPs und Abweichungen

| Annahme                  | Befund                                             | Vorschlag / Begründung                         |
| :----------------------- | :------------------------------------------------- | :--------------------------------------------- |
| `<Annahme oder "Keine">` | `<Tatsächlicher Befund im Code / in der Umgebung>` | `<Vorschlag bzw. Begründung jeder Abweichung>` |

## 6. Prüfungen

| Gate                  | Befehl / Bereich                                                                                                                                                | Ergebnis                                                      |
| :-------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------- | :------------------------------------------------------------ |
| Format                | `gofmt -l`, `npm run format:check`                                                                                                                              | `bestanden` / `rot` / `übersprungen (<Umgebung>: <Grund>)`    |
| Linter                | `go vet ./...`, `npm run lint`                                                                                                                                  | `bestanden` / `rot` / `übersprungen (<Umgebung>: <Grund>)`    |
| Lexikon & Clean-Room  | `verify-lexicon-completeness.py`, `render-agent-files.py --check`, `verify-skills-lock.py`                                                                      | `bestanden` / `rot`                                           |
| Unit & Typen          | `npm test`, `npx tsc --noEmit`                                                                                                                                  | `bestanden (<X/X>)` / `rot`                                   |
| Go Coverage           | `verify-go-coverage.sh` (`>= 90%`)                                                                                                                              | `bestanden` / `übersprungen (<Umgebung>: <Grund>)`            |
| Build & UI-Drift      | `npm run build`, 4-Plattform-`cmd/synapse`, `ui/`-Drift-Check                                                                                                   | `bestanden` / `rot`                                           |
| Smoke / E2E           | `cmd/synapse /healthz`, `npm run e2e:smoke`, `npm run e2e`                                                                                                      | `bestanden` / `übersprungen (<Umgebung>: <Grund>)`            |
| Screenshot-Aufnahme | Geänderte UI-Ansichten bei `1440` und `390` px; Artefaktpfade | `bestanden` / `übersprungen (<Umgebung>: <Grund>)` / `entfällt (keine UI-Änderung)` |
| Automatisierte Browser-/axe-Prüfung | WCAG 2.1 AA (`wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`); Summary-Pfad | Tatsächliches Ergebnis oder `übersprungen (<Umgebung>: <Grund>)` / `entfällt` |
| Visuelle Sichtprüfung | Tatsächlich betrachtete Bilder, Prüfer, Befunde; kein Rückschluss aus axe | `bestanden` / `übersprungen (<Umgebung>: <Grund>; Nachprüfung: <Prüfer/Umgebung>)` / `entfällt` |
| README-Check          | Relevanzbewertung nach `synapse-readme`; betroffene Texte/Assets und tatsächlich ausgeführte Prüfungen benennen | `aktualisiert: ja (<Grund>)` / `aktualisiert: nein (<Grund>)` |
| GitHub-Settings-Check | `cd apps/core-web && npm run repo:check` (nur lokal, bei Metadatenänderung oder explizitem Auftrag)                                                                                                            | `bestanden` / `rot (<Abweichung>)` / `übersprungen (<Grund>)` / `entfällt (<Grund>)` |

## 7. Tabus und Budgets

- **Tabu-Pfade:** <Bestätigung, dass Vault/Krypto, Auth/Sessions, PKI/mTLS/Installer, Audit-Kette, `release.yml`, `LICENSE`, Branch Protection, `ADR-020`–`ADR-023` und Fremd-Skills unverändert blieben — oder genaue Angabe einer Verletzung.>
- **Budgets:** <Dateigrößen (`< 500` Go, `< 600` TS/TSX), Paketdisziplin, Coverage (`>= 90%`), Ratchets.>

## 8. Offene Punkte und nächster Schritt

- <Offene Punkte oder `"Keine offenen Punkte."`>
- **Nächster Schritt:** <Empfohlene nächste Aktion.>

## 9. Geänderte Dateien

- `<pfad/zur/datei-1>` — <Kurzbeschreibung>
- `<pfad/zur/datei-2>` — <Kurzbeschreibung>

**Gespeicherter Bericht:** `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` _(Termux-Kopie: `~/reports/YYYY-MM-DD-HHMM-<short-name>.md`)_
```

---

## 3. Short-Form Template (Small Single-Change or Read-Only Tasks)

For small, self-contained tasks (for example single-question inspections or trivial one-file documentation tweaks), include **Sections 1, 2, 3, and 8** plus the **saved file path** at the end:

```markdown
# Abschlussbericht (Kurzform) — <Kurztitel>

## 1. Auftrag

<Ein Satz, was verlangt war> — **Status:** `erledigt` | `teilweise erledigt` | `STOPP`

## 2. Was gemacht wurde

- <1–3 Sätze zu Durchführung und Ergebnis.>

## 3. PRs und Commits

- **PR / Commit:** `<PR-Link oder "kein PR (reine Analyse)">` · **Blackbox:** `<[BB-XXX] oder "entfällt">` · **Merge-SHA:** `<SHA oder "entfällt">` · **Status:** `<Status>`
- **README-Check (Relevanz, betroffene Texte/Assets, tatsächlich ausgeführte Prüfungen):** `<aktualisiert: ja (<Grund>) | aktualisiert: nein (<Grund>)>`
- **GitHub-Settings-Check (`npm run repo:check`):** `<bestanden | rot (<Abweichung>) | übersprungen (<Grund>) | entfällt (<Grund>)>`

## 8. Offene Punkte und nächster Schritt

- <Offene Punkte und nächster Schritt.>

**Gespeicherter Bericht:** `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` _(Termux-Kopie: `~/reports/YYYY-MM-DD-HHMM-<short-name>.md`)_
```
