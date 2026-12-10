#!/usr/bin/env python3
"""
verify-skills-lock.py — Verifies .agents/skills/* against skills-lock.json.

Checks (stdlib only):
1. skills-lock.json exists, has version == 1, and contains unique skill entries.
2. Every locked skill directory exists under .agents/skills/<name>/.
3. No unlocked skill subdirectory exists under .agents/skills/.
4. Every skill directory contains SKILL.md with YAML frontmatter 'name' and 'description'.
5. Every skill directory's SHA-256 tree digest matches 'computedHash' in skills-lock.json:
     sha256 over sorted "<rel_posix_path>\\n<file_sha256_hex>\\n" for all files in the folder.
"""
from __future__ import annotations

import hashlib
import json
import re
import sys
from pathlib import Path

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

REPO_ROOT = Path(__file__).resolve().parents[2]
SKILLS_DIR = REPO_ROOT / ".agents" / "skills"
LOCK_FILE = REPO_ROOT / "skills-lock.json"
HEX40_RE = re.compile(r"^[0-9a-f]{40}$")
HASH_RE = re.compile(r"^sha256:[0-9a-f]{64}$")


def compute_skill_hash(skill_dir: Path) -> str:
    entries: list[tuple[str, str]] = []
    for path in skill_dir.rglob("*"):
        if path.is_file():
            rel_posix = path.relative_to(skill_dir).as_posix()
            file_digest = hashlib.sha256(path.read_bytes()).hexdigest()
            entries.append((rel_posix, file_digest))
    entries.sort(key=lambda item: item[0])
    manifest = "".join(f"{rel}\n{digest}\n" for rel, digest in entries)
    tree_digest = hashlib.sha256(manifest.encode("utf-8")).hexdigest()
    return f"sha256:{tree_digest}"


def parse_frontmatter(skill_md: Path) -> dict[str, str] | None:
    try:
        text = skill_md.read_text(encoding="utf-8").replace("\r\n", "\n")
    except UnicodeDecodeError:
        return None
    if not text.startswith("---\n"):
        return None
    end_idx = text.find("\n---\n", 4)
    if end_idx == -1:
        if text.endswith("\n---"):
            end_idx = len(text) - 4
        else:
            return None
    block = text[4:end_idx]
    fields: dict[str, str] = {}
    current_key: str | None = None
    continuation: list[str] = []

    def flush() -> None:
        nonlocal current_key, continuation
        if current_key is not None and continuation:
            joined = " ".join(part.strip() for part in continuation if part.strip())
            if joined and not fields.get(current_key):
                fields[current_key] = joined
        current_key = None
        continuation = []

    for line in block.splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        if line[0].isspace():
            if current_key is not None:
                continuation.append(line)
            continue
        flush()
        if ":" not in line:
            continue
        key, raw_val = line.split(":", 1)
        key = key.strip()
        val = raw_val.strip()
        if val in ("", ">", ">-", "|", "|-"):
            fields[key] = ""
            current_key = key
        else:
            if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
                val = val[1:-1].strip()
            fields[key] = val
    flush()
    return fields


def main() -> int:
    errors: list[str] = []

    if not LOCK_FILE.is_file():
        print(f"❌ Missing lock file: {LOCK_FILE}", file=sys.stderr)
        return 1
    if not SKILLS_DIR.is_dir():
        print(f"❌ Missing skills directory: {SKILLS_DIR}", file=sys.stderr)
        return 1

    try:
        lock_data = json.loads(LOCK_FILE.read_text(encoding="utf-8"))
    except Exception as exc:
        print(f"❌ Failed to parse skills-lock.json: {exc}", file=sys.stderr)
        return 1

    if not isinstance(lock_data, dict) or lock_data.get("version") != 1:
        errors.append("skills-lock.json must be a JSON object with 'version': 1")

    skills_list = lock_data.get("skills") if isinstance(lock_data, dict) else None
    if not isinstance(skills_list, list) or not skills_list:
        errors.append("skills-lock.json must contain a non-empty 'skills' array")
        skills_list = []

    seen_names: set[str] = set()
    for idx, item in enumerate(skills_list):
        if not isinstance(item, dict):
            errors.append(f"skills[{idx}] is not a JSON object")
            continue
        name = item.get("name")
        if not isinstance(name, str) or not name.strip():
            errors.append(f"skills[{idx}] missing valid 'name'")
            continue
        if name in seen_names:
            errors.append(f"Duplicate skill entry in skills-lock.json: {name}")
            continue
        seen_names.add(name)

        source_type = item.get("sourceType")
        source = item.get("source")
        if source_type == "github":
            if not isinstance(source, str) or "/" not in source:
                errors.append(f"{name}: github skill must have 'source' as 'owner/repo'")
            ref = item.get("ref")
            if not isinstance(ref, str) or not HEX40_RE.match(ref):
                errors.append(f"{name}: github skill must have 40-char lowercase hex 'ref'")
        elif source_type == "local":
            if source != "local":
                errors.append(f"{name}: local skill must have 'source': 'local'")
            if "ref" in item:
                errors.append(f"{name}: local skill must omit 'ref'")
        else:
            errors.append(f"{name}: invalid 'sourceType' ({source_type!r})")

        for req_field in ("skillPath", "license", "computedHash"):
            if not isinstance(item.get(req_field), str) or not item[req_field].strip():
                errors.append(f"{name}: missing non-empty '{req_field}'")

        expected_hash = item.get("computedHash", "")
        if isinstance(expected_hash, str) and not HASH_RE.match(expected_hash):
            errors.append(f"{name}: invalid 'computedHash' format ({expected_hash!r})")

        skill_dir = SKILLS_DIR / name
        if not skill_dir.is_dir():
            errors.append(f"{name}: missing directory .agents/skills/{name}")
            continue

        skill_md = skill_dir / "SKILL.md"
        if not skill_md.is_file():
            errors.append(f"{name}: missing .agents/skills/{name}/SKILL.md")
        else:
            fm = parse_frontmatter(skill_md)
            if fm is None:
                errors.append(f"{name}: SKILL.md missing valid YAML frontmatter (--- ... ---)")
            else:
                if not fm.get("name"):
                    errors.append(f"{name}: SKILL.md frontmatter missing non-empty 'name'")
                if not fm.get("description"):
                    errors.append(f"{name}: SKILL.md frontmatter missing non-empty 'description'")

        actual_hash = compute_skill_hash(skill_dir)
        if actual_hash != expected_hash:
            errors.append(
                f"{name}: hash mismatch (expected {expected_hash}, computed {actual_hash})"
            )

    disk_dirs = {p.name for p in SKILLS_DIR.iterdir() if p.is_dir()}
    unlocked = sorted(disk_dirs - seen_names)
    for extra in unlocked:
        errors.append(f"Unlocked skill folder present without skills-lock.json entry: {extra}")

    if errors:
        print("❌ [SKILLS LOCK VERIFICATION FAILED]", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1

    print(f"✅ [SKILLS LOCK OK] Verified {len(seen_names)} pinned skills and SHA-256 digests.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
