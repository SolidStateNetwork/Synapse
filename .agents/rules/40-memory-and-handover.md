## 5. Project Memory, Handover & Blackbox Convention

- **Same-PR Memory Maintenance:** Every pull request that modifies architecture, features, governance, or roadmap status must update [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md) and [`memory/MILESTONES.md`](./memory/MILESTONES.md) (when applicable) and record a new `[BB-XXX]` entry in [`memory/BLACKBOX.md`](./memory/BLACKBOX.md).
- **Blackbox Ordering ("Append-Only, Newest First"):**
  - `memory/BLACKBOX.md` is **append-only** in the sense that historical entries are never rewritten or deleted in place.
  - Entries are ordered **newest first (prepended at the top of the Chronological Engineering Log)** so `.agents/scripts/session-start-lexicon.py` continues to surface the top of the file accurately.
  - Next identifier = highest existing `[BB-XXX]` number `+ 1`.
- **650-Line Cap & Archive Rotation:** `memory/BLACKBOX.md` must stay at or below **`650` lines** (enforced by `playbooks/scripts/verify-lexicon-completeness.py`). Whenever a new entry would push the file past `650` lines, move the oldest log entries — never the file header, entry template, or ADR table — into `memory/archive/BLACKBOX-BB-001-to-BB-0NN.md` and update the archive reference at the top of `memory/BLACKBOX.md`.
