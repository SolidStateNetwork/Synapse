# Agent Skills Directory & Pinning Specification

This directory contains all coding-agent skills used in `SolidStateNetwork/Synapse`:

- **28 audited third-party skills** copied unmodified from pinned upstream Git commits (attributed in [`THIRD_PARTY_NOTICES.md`](./THIRD_PARTY_NOTICES.md)).
- **10 repository-local Synapse skills** (`blackbox-entry`, `synapse-goldfish`, `synapse-module-contract`, `synapse-orchestrator`, `synapse-readme`, `synapse-release`, `axon-safe-update`, `panic-runbook`, `synapse-ui`, `synapse-text`).

> **Rule Precedence:** Repository rules in [`.agents/rules/`](../rules/) (rendered to `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, and `.github/copilot-instructions.md`) **always override** conflicting instructions in any skill. No skill may commit or push directly to `main`, merge locally into `main`, or bypass `.githooks/pre-commit` (`--no-verify`).

## `skills-lock.json` Format & Hash Definition

All subdirectories in `.agents/skills/` are locked in [`../../skills-lock.json`](../../skills-lock.json) and verified in CI by `python .agents/scripts/verify-skills-lock.py`:

```json
{
  "version": 1,
  "description": "Deterministic skill inventory and SHA-256 directory digest lock for .agents/skills/*",
  "skills": [
    {
      "name": "<folder name in .agents/skills/>",
      "source": "<owner/repo or 'local'>",
      "sourceType": "<'github' or 'local'>",
      "ref": "<40-char git commit SHA (omitted for 'local')>",
      "skillPath": "<relative path in upstream repo or '.agents/skills/<name>'>",
      "license": "<SPDX identifier or license note>",
      "computedHash": "sha256:<64-char lowercase hex>"
    }
  ]
}
```

### `computedHash` Formula

For a skill folder `.agents/skills/<name>/`:

1. Enumerate every regular file inside the folder recursively.
2. Convert each file's path relative to `.agents/skills/<name>/` to forward-slash POSIX notation (`/`), and sort paths lexicographically by UTF-8 code points.
3. For each file in sorted order, compute `file_sha256 = sha256(raw_file_bytes).hexdigest()` and append `<rel_posix_path>\n<file_sha256>\n` (UTF-8, LF `\n`).
4. `computedHash` is `"sha256:" + sha256(concatenated_manifest_bytes).hexdigest()`.

## Adding or Updating a Third-Party Skill

1. Clone the upstream repository into an unversioned scratch directory with LF line endings (`git clone -c core.autocrlf=false --filter=blob:none ...`) and check out an immutable commit SHA.
2. **Mandatory Security & Clean-Room Audit:** Read `SKILL.md` and all bundled files/scripts. Reject the skill if it exfiltrates data, downloads/executes remote shell payloads, reads secrets or home directories, alters global Git config/hooks, pushes/merges to `main` unprompted, depends on missing `../` sibling files outside its folder, or contains sample tokens/paths that trigger `.githooks/pre-commit`, `verify-lexicon-completeness.py`, or CI secret scans. Never edit third-party skill files in place to work around guardrails.
3. Update [`THIRD_PARTY_NOTICES.md`](./THIRD_PARTY_NOTICES.md) and [`../../skills-lock.json`](../../skills-lock.json), then run `python .agents/scripts/verify-skills-lock.py` and `python playbooks/scripts/verify-lexicon-completeness.py`.
