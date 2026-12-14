## 1. Strict Single-Repository Isolation, Language & Read-First
- **Strict Single-Repository Isolation:** Operate 100% inside `CWD` (`SolidStateNetwork/Synapse`); never read, modify, or run commands in `../` sibling directories or external hosts unless explicitly instructed.
- **Language Standard:** Chat and final reports to the user in **German**; write 100% of repo files, code, comments, docs, commits, and PR bodies in **English** (except i18n dictionaries / end-user UI copy per `synapse-text`).
- **Read First:** Follow the scoped [canonical read-first inventory](./.agents/rules/reference/inventory.md) (maintained in `.agents/governance.json`); distinguish running-runtime sources from target/rebuild sources and read only task-relevant sections.
