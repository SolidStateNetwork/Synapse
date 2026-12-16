# Development & Verification Environments (`ENVIRONMENTS.md`)

> **Scope:** Documents the supported developer and AI-agent execution environments for **Synapse (`SolidStateNetwork/Synapse`)** alongside GitHub Actions Linux CI:
>
> 1. **Environment A — Termux on Android (`aarch64`) + `proot-distro` Ubuntu (`aarch64`)**
> 2. **Environment B — Desktop Workstation (Windows Antigravity 2.0 / macOS / Desktop Linux)**
> 3. **Environment C — Cloud VM & Linux Container (`cloud-vm` / `container`: Ubuntu 24.04 Cloud Devboxes, Codespaces, Gitpod)**

`playbooks/scripts/init-repo.py` and `.agents/scripts/session-start-lexicon.py` (via `.agents/scripts/runtime_env.py`) automatically classify the active host OS (`windows`, `macos`, `linux`, `posix`) and execution profile (`ci`, `termux`, `cloud-vm`, `container`, or `workstation`, overridable via `SYNAPSE_EXECUTION_ENV`). `ANTIGRAVITY_APP_DATA_DIR` is classified as `cloud-vm` strictly on Linux/POSIX hosts (never on Windows, macOS, MSYS2/MinGW/Cygwin, or WSL, and never when the path has a Windows drive, UNC, backslash, or drive-mount prefix such as `C:/...`), so a local Windows workstation running Antigravity 2.0 always stays `workstation` (`windows`). Workstation-only mutations (such as unprompted remote `main` rebases) are automatically skipped outside `workstation` unless `--allow-workstation-mutations` (`SYNAPSE_ALLOW_WORKSTATION_MUTATIONS=1`) is explicitly passed.

---

## 1. Environment A — Termux (`aarch64`) + `proot-distro` Ubuntu Browser Runner

### 1.1 Golden Rules on Termux

- **Working Copy:** `~/projects/Synapse` in native Termux (`Go 1.27.5`, `Node.js`, `Python 3`, `gh`).
- **Never Install Playwright Browsers Directly in Termux:** Playwright and Chromium binaries **must never** be downloaded or executed natively inside Termux Bionic (`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1` when modifying `package-lock.json`).
- **Isolated `proot-distro` Ubuntu Execution:** All headless browser and `axe-core` accessibility tests execute exclusively inside a `proot-distro` Ubuntu (`aarch64`, glibc) container using a dedicated Git clone at `/root/synapse-browser`, invoked from Termux through `~/bin/synapse-browser` (templated at [`scripts/dev/synapse-browser.sh`](../scripts/dev/synapse-browser.sh)).
- **Coexistence Rule:** Shared `proot-distro` Ubuntu installations may host other isolated project clones under `/root/*` and helpers under `~/bin/*`; never modify unrelated clones, helper scripts, or global Ubuntu packages used by other projects.

### 1.2 One-Time Ubuntu Runner Setup

1. Install and initialize Ubuntu inside Termux (if not already present):
   ```bash
   pkg install proot-distro
   proot-distro install ubuntu
   ```
2. Inside `proot-distro login ubuntu`, ensure `git`, `nodejs` (`>= 20`), `npm`, and ARM64 Chromium shared libraries are available, then install Playwright's ARM64 Chromium cache once:
   ```bash
   apt-get update
   apt-get install -y git curl ca-certificates libnss3 libnspr4 libatk1.0-0t64 \
     libatk-bridge2.0-0t64 libcups2t64 libdrm2 libxkbcommon0 libxcomposite1 \
     libxdamage1 libxfixes3 libxrandr2 libgbm1 libasound2t64 libpango-1.0-0 libcairo2
   ```
3. Install the helper script in Termux outside the repository:
   ```bash
   mkdir -p ~/bin ~/synapse-shots ~/reports
   cp scripts/dev/synapse-browser.sh ~/bin/synapse-browser
   chmod 700 ~/bin/synapse-browser
   ```

### 1.3 How `~/bin/synapse-browser` Works

1. **Global Cross-Repository Workstation Lock (`~/.cache/termux-proot-browser.lock`):**
   - Multiple AI agents operating concurrently across repositories on the same Android/Termux device can otherwise exceed Android's 32-child-process ceiling (`PhantomProcessKiller` / `lmkd`) or collide on `127.0.0.1` ports when launching `proot-distro` + headless Chromium simultaneously.
   - Before entering `proot-distro`, `~/bin/synapse-browser` coordinates with all repositories on the workstation via a single shared lock file `${TERMUX_BROWSER_LOCK:-$HOME/.cache/termux-proot-browser.lock}` (`TERMUX_BROWSER_LOCK_TIMEOUT`, default `900` seconds, timeout exit code `75`), logging a wait notice to `stderr` if another browser run holds the lock and invoking `exec flock -w "$LOCK_TIMEOUT" -E 75 -o "$LOCK_FILE" proot-distro login ubuntu --bind "$HOME:/termux-home" -- ...` (`-o` closes the lock file descriptor inside child processes so background descendants cannot inherit the lock while `flock` holds it until `proot-distro` terminates).
2. **Exact `HEAD` Commit & Clean Branch Sync (`git fetch` + `checkout -f -B`):**
   - Resolves `HEAD_SHA` and the current branch name from `~/projects/Synapse` in Termux (printing an explicit warning when `git status --porcelain` is dirty, because only committed `HEAD` state is synced into `/root/synapse-browser`).
   - Inside Ubuntu, fetches `HEAD_SHA` from `~/projects/Synapse` into `/root/synapse-browser`, runs `git checkout -f -B "$branch" FETCH_HEAD`, and cleans untracked leftovers (`git clean -fdx` while preserving `node_modules` and matching `.next` build stamps) so aborted runs never leave dirty files behind.
3. **Slim `proot` Chromium Profile & Loopback Port Guard (`apps/core-web/playwright.config.ts`):**
   - Detects `proot` outside CI via `isProotBrowser = !process.env.CI && (process.env.PROOT_BROWSER === "1" || existsSync("/termux-home"))`.
   - Appends `--disable-gpu`, `--no-zygote`, `--renderer-process-limit=1`, `--disable-extensions`, `--disable-background-networking`, and `--mute-audio` exclusively when `isProotBrowser` is active (reducing Chromium from ~10 subprocesses to 2–3 under `proot`; `--single-process` is intentionally forbidden because it segfaults modern Chromium).
   - Enforces `reuseExistingServer: !process.env.CI && !isProotBrowser` (`false` in `proot` and CI) and configurable E2E port binding (`SYNAPSE_E2E_PORT` or `E2E_PORT`, default `3100`) so Playwright inside `proot` never attaches to an unrelated project's server on `127.0.0.1`.
4. **SHA-256 Lockfile Stamp (Zero Redundant `npm ci`):**
   - Computes the `SHA-256` digest of `/root/synapse-browser/apps/core-web/package-lock.json` and compares it against `/root/synapse-browser/.git/synapse-core-web-lock.sha256` (stored inside `.git/`, outside tracked repository files).
   - Runs `npm ci` (and `npx playwright install chromium`) **only** when the lockfile digest changed or `node_modules/` is missing; otherwise logs `package-lock.json unchanged (<hash>); skipping npm ci.`
5. **Argument, Command & Exit-Code Passthrough:**
   - `~/bin/synapse-browser smoke` (or `cd apps/core-web && npm run e2e:smoke`) runs `tests/e2e/smoke.spec.ts`.
   - `~/bin/synapse-browser e2e` (or `cd apps/core-web && npm run e2e`) runs the full Playwright + `axe` WCAG 2.1 AA suite.
   - Extra flags (for example `~/bin/synapse-browser e2e --grep login`) or direct Ubuntu commands inside the locked workspace (for example `~/bin/synapse-browser node -e 'console.log("OK")'`) pass straight through and propagate the exact exit status back to Termux.
6. **Dual Screenshot Locations (`390 px` & `1440 px`):**
   - Suites write viewport screenshots (`390x844` and `1440x900`) strictly to `/root/synapse-browser/test-results/shots/` (gitignored).
   - After each Playwright run, `synapse-browser` copies all generated screenshots out to `~/synapse-shots/` in Termux (outside the repository) for quick mobile inspection.
7. **Product Screenshots (`npm run readme:shots` / `scripts/readme/capture-screenshots.mjs`):**
   - On Termux, `readme:shots` acquires the same global workstation `flock` (`~/.cache/termux-proot-browser.lock`, exit `75` on timeout), syncs the working tree into an isolated `/root/synapse-readme-shots` Ubuntu directory (leaving `/root/synapse-browser` untouched), runs slim headless Chromium, and copies only `docs/readme/shots/*.png` back.
   - `docs/readme/shots/` is the **only** directory for committed product screenshots; `test-results/shots/` remains gitignored for E2E and PR verification captures.
8. **Embedded UI Browser Check (`scripts/ui-check/run.mjs`, documented, not yet executed on Termux):**
   - Run it through the `node` mode, whose working directory is `apps/core-web` of the Ubuntu clone (committed `HEAD` only): `~/bin/synapse-browser node ../../scripts/ui-check/run.mjs [flags]`.
   - The script builds `synapse` with Go only if Go is installed inside `proot`; otherwise build a Linux binary on the Termux host (`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o ~/synapse-ui-check/synapse ./cmd/synapse`) and pass `--binary /termux-home/synapse-ui-check/synapse`.
   - Results stay in the Ubuntu clone under `test-results/ui-check/` unless `--out /termux-home/synapse-ui-check/<name>` writes them into the Termux home through the `/termux-home` bind mount (the `~/synapse-shots/` copy step only runs for the `e2e`/`smoke` modes).

### 1.4 Known Termux Platform Boundaries

The following checks cannot execute natively on Android/Termux (`android/arm64`) and **must always be reported as `"übersprungen (Termux: <Grund>)"` — never as `"bestanden"` — and verified green in GitHub Actions CI**:

- **Docker & Docker Compose (`containers/`, `docker-compose.yml`, `P1c-G13`):** No Docker daemon on unrooted Android/Termux.
- **Go Race Detector (`go test -race`):** Go's ThreadSanitizer runtime is unsupported on `android/arm64` (run `go test -cover` locally and verify `-race` in Linux CI).
- **GNU `\b` in POSIX ERE `git grep -iE`:** Android Bionic `regcomp()` rejects the non-standard GNU `\b` word-boundary escape in `git grep -iE` (`exit 128`); full `npm test` runs cleanly under glibc (`proot-distro` Ubuntu and Linux CI).

---

## 2. Environment B — Desktop Workstation (Windows Antigravity 2.0 / macOS / Desktop Linux)

### 2.1 Direct Playwright Setup

On Windows (Antigravity 2.0), macOS, or desktop Linux, Playwright runs directly inside `apps/core-web` without a container wrapper:

```powershell
cd apps/core-web
npm ci
npx playwright install chromium
```

### 2.2 Running Smoke & Full E2E Suites

The Node wrapper [`apps/core-web/tests/e2e/run-e2e.mjs`](../apps/core-web/tests/e2e/run-e2e.mjs) automatically detects whether it is running inside Termux or on a standard desktop/Cloud VM/CI host:

- **On Termux:** delegates to `~/bin/synapse-browser`.
- **On Windows / Desktop / Cloud VM / GitHub Actions CI:** invokes local `playwright test` directly.

```powershell
cd apps/core-web
npm run e2e:smoke
npm run e2e
```

- **Test Data Isolation & Teardown:** Each Playwright run provisions a unique temporary `SYNAPSE_DATA_DIR` under the OS temp directory (`synapse-e2e-data-<uuid>`), resets state deterministically between specs, and deletes the entire temporary directory in `global-teardown.ts`.
- **Screenshots:** E2E verification captures stay exclusively under `test-results/shots/` (ignored by `.gitignore`, never committed); committed dark-theme UI verification screenshots for `docs/DEVELOPMENT.md` are generated via `cd apps/core-web && npm run readme:shots` into `docs/readme/shots/`.
- **Embedded UI Browser Check:** On Linux, macOS, Windows, Cloud VM, and CI run `node scripts/ui-check/run.mjs` (or `cd ui && npm run ui:check`) from the repository root after `cd apps/core-web && npm ci && npx playwright install chromium`; it needs Go for the default build (or `--binary <path>`, `synapse.exe` on Windows) and sets `--no-sandbox` when `SYNAPSE_CHROMIUM_NO_SANDBOX=1`. Output lands in `test-results/ui-check/` ([`scripts/ui-check/README.md`](../scripts/ui-check/README.md)).

---

## 3. Environment C — Cloud VM & Linux Container (`cloud-vm` / `container`)

Cloud development environments (such as Ubuntu 24.04 cloud devboxes, Antigravity remote sandboxes with Linux `ANTIGRAVITY_APP_DATA_DIR`, GitHub Codespaces `CODESPACES=true`, Gitpod `GITPOD_WORKSPACE_ID`, and Docker containers `/.dockerenv`) execute Linux `x86_64` or `aarch64` glibc toolchains natively without `proot-distro`.

### 3.1 Non-Destructive Bootstrap (`.agents/environment.json` & Lifecycle Hooks)

- **Repository Bootstrap:** [`.agents/environment.json`](../.agents/environment.json) runs exclusively `git config core.hooksPath .githooks` inside the repository clone (zero network downloads, zero background daemons, and zero `--global` host mutations).
- **Portable Lifecycle & Pre-Commit Hooks:** [`.agents/hooks.json`](../.agents/hooks.json) invokes [`.agents/scripts/run-lexicon-hook.sh`](../.agents/scripts/run-lexicon-hook.sh) safely whether the host sets `CWD` to the repository root or `.agents/`. Both `.githooks/pre-commit` and `.agents/scripts/run-lexicon-hook.sh` probe `python3 -B -c "import sys" >/dev/null 2>&1` before choosing `python3`, falling back cleanly to `python -B` when Windows' inactive `WindowsApps\python3.exe` Microsoft Store stub is on `PATH` (and `run-lexicon-hook.sh` emits `{}` with `exit 0` if no working Python interpreter is present). Both `SessionStart` (`< 4 KB`) and `Stop` hooks auto-detect modern (`hook_event_name`) and legacy (`injectSteps` / `terminationReason`) JSON schemas on `stdin`.

### 3.2 Toolchain Alignment (`python3`, `gh`, Go `1.27.5`, Node 22 & Playwright)

1. **`python3` vs `python`:**
   - Ubuntu 24.04 cloud images and minimal Debian/Ubuntu containers frequently provide `/usr/bin/python3` without `/usr/bin/python` (`python-is-python3` omitted), whereas Windows workstations often provide `python` alongside a non-functional Microsoft Store `python3.exe` alias.
   - Prefer `python3` on Linux/Cloud VMs/Termux (`python3 playbooks/scripts/verify-lexicon-completeness.py`, `python3 .agents/scripts/render-agent-files.py --check`, `python3 .agents/scripts/verify-skills-lock.py`, `python3 -m unittest discover -s .agents/scripts -p 'test_*.py' -v`), falling back to `python` on Windows.
2. **`gh` CLI OAuth & `workflow` Token Scope:**
   - Authenticate via `gh auth login` (or environment-injected `GH_TOKEN` / `GITHUB_TOKEN`) and verify with `gh auth status`. `playbooks/scripts/init-repo.py` checks `gh auth status` directly and never scrapes home-directory vaults or external drives.
   - Before modifying `.github/workflows/*.yml`, confirm `gh auth status` includes the `workflow` scope (`gh auth refresh -h github.com -s workflow` when using interactive OAuth).
3. **Go Toolchain Alignment (`go 1.27.5` in `go.mod` & `GOTOOLCHAIN`):**
   - All four Go modules (`go.mod`, `proto/go.mod`, `apps/core-gateway/go.mod`, `agents/axon/go.mod`) require `go 1.27.5` (`ADR-019`).
   - Run `go version` first. If the Cloud VM ships an older system Go binary with `GOTOOLCHAIN=local`, export `GOTOOLCHAIN=auto` (when outbound Go module/toolchain downloads are allowed) or prepend a preinstalled Go `1.27.5` `bin/` directory to `PATH`. Never downgrade `go.mod`; if sandbox network policy prevents running `1.27.5` locally, report affected local Go gates as `"übersprungen (Cloud-VM: <Grund>)"` and verify them green in GitHub Actions CI.
4. **Node.js 22 & Direct Playwright / Chromium Execution:**
   - Use Node.js `22.x` (`node -v`). Install dependencies and Chromium directly without `synapse-browser`:
     ```bash
     cd apps/core-web
     npm ci
     npx playwright install --with-deps chromium
     npm run e2e:smoke
     npm run e2e
     ```
   - For the embedded Go-Core UI verification matrix (`node scripts/ui-check/run.mjs`), set `SYNAPSE_CHROMIUM_NO_SANDBOX=1` when running inside an unprivileged container or Cloud VM sandbox that restricts Chromium user namespaces.
5. **Feature-Branch, Single-PR & Report Discipline:**
   - Cloud VM agents follow the exact same Git and reporting rules as desktop workstations: confirm `gh pr list` shows `0` open PRs, branch `<type>/<slug>` from up-to-date `origin/main`, never commit or push directly to `main`, never use `--no-verify`, merge via `gh pr merge --merge --delete-branch` only after green required checks, verify the resulting `main` CI run turns green, and save the German final report under `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md`.

---

## 4. Package Build & `< 5 min` Fresh-VM Verification (`ADR-025`)

Package generation (`scripts/packaging/build-packages.sh` via pinned `nfpm@v2.49.1`) and `synapse install` host verification split across environments as follows:

| Check                                                                                                                       | Termux (`aarch64`) + `proot-distro` Ubuntu                                                       | Desktop Workstation & Cloud VM                                                        | GitHub Actions CI (`ci.yml` `Fresh-VM`)     |
| :-------------------------------------------------------------------------------------------------------------------------- | :----------------------------------------------------------------------------------------------- | :------------------------------------------------------------------------------------ | :------------------------------------------ |
| `go test ./internal/install ./cmd/synapse` (`--dry-run`, `--root <tmp>`, fake runner)                                       | **Mandatory locally** (runs without `root` or `systemd`)                                         | **Mandatory locally**                                                                 | **Mandatory (`-race -cover`)**              |
| `shellcheck -S warning` & `bash -n` / `sh -n` on `.agents/scripts/*.sh`, `.githooks/*`, `scripts/**/*.sh` & `packaging/**`  | **Mandatory locally** (in Termux or `proot-distro` Ubuntu)                                       | **Mandatory locally** (where `shellcheck` is installed; authoritative on Linux/CI)    | **Mandatory (`verify` job)**                |
| `bash scripts/packaging/build-packages.sh` (`.deb` & `.rpm` into gitignored `dist/packages/`)                               | Runs when `go run ...nfpm@v2.49.1` succeeds; otherwise report `"übersprungen (Termux: <Grund>)"` | Runs locally on Linux / Cloud VM / WSL                                                | **Mandatory (`Fresh-VM` job)**              |
| `dpkg -i`, `sudo synapse install`, `systemd` unit start, `< 300 s` `/api/v2` setup timer, `ldd` & Fedora container `rpm -i` | **Skip (`"übersprungen (Termux: kein systemd/kein Docker-Daemon)"`)**                            | Disposable VM or throwaway container **only** (never install onto the developer host) | **Authoritative CI proof (`Fresh-VM` job)** |
