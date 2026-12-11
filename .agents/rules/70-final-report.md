## Final report (mandatory)

- On every run, check `README.md` against the `synapse-readme` skill — covering prose, Mermaid diagrams, social-preview SVG (`npm run readme:svgs`), and product screenshots (`npm run readme:shots`) — and run `cd apps/core-web && npm run repo:check` locally, recording both results in the final report.
- Emit a complete German final report as the last chat output on every task — **always, even on STOP or failure** — following [`docs/REPORT_TEMPLATE.md`](./docs/REPORT_TEMPLATE.md) (zero placeholders or invented values; mark unknowns `"unbekannt"`).
- Save every report to `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` (gitignored, never committed; on Termux also copy to `~/reports/`) and print the saved path at the end.
