# Ronto harness roadmap

Local-first coding agent harness in Go. The goal is higher task reliability and lower token overhead on local models than heavier multi-package harnesses, achieved through deterministic harness code rather than model fine-tuning.

## Phase 1: Constraints audit and KV-cache hygiene

Status: Done.

- Remove obsolete web UI instructions from `internal/prompts/` and `internal/tools/schemas.go` (side-panel `.html`/`.svg` previews, `<quote>`/`<user_note>` tags, `write_plan.preview` iframe schema, and stale panel names).
- Eliminate duplicated rules across `system.md`, `system_execute.md`, and `tool_*.md` so every token in the system prefix carries distinct signal.
- Keep prompt prefix invariants covered by unit tests (stable day head, identical system prompt and tool schemas across plan/execute mode switches, no dead UI instructions).

## Phase 2: Local web search and fetch

Status: Done.

- Added a `searxng` provider in `internal/search/` (local JSON endpoint configured under `~/.ronto`, no API key required), keeping `exa` as an optional provider.
- Added a `web_fetch` tool in `internal/tools/` with pure-stdlib HTML-to-text extraction, strict character budgets, binary rejection, and JS-shell detection.
- Registered `web_fetch` in `internal/tools/schemas.go`, `internal/perms/`, `internal/agent/`, `internal/tui/`, and `internal/prompts/tool_web_fetch.md`.

## Phase 3: Deterministic gates and TUI workflows

Status: Done.

- Per-turn rewind (`/undo`): pre-edit file snapshots stored under `~/.ronto/sessions/<id>.files/undo` (nothing written into the project folder), with `POST /api/sessions/{id}/undo` and TUI `/undo` command.
- Post-edit verification gate: automatic read-only syntax diagnostics attached to `write` and `edit` results for Go, JSON, shell, Python (`-B`), and JS files.
- Composer `@file` fuzzy completion (`internal/tui/mentions.go`) and automatic MCP HTTP session-expiry reconnect (`internal/mcp/manager.go`).

## Phase 4: Local Meta-Harness evaluation loop

Status: Done.

- Separate evaluation runner (`internal/eval`, `cmd/ronto-eval`, built via `make build-eval` and kept out of the main `./ronto` binary) with 8 real coding, debugging, refactoring, JSON migration, concurrency, and shell tasks graded purely by deterministic checks.
- Records JSONL traces (`~/.ronto/eval/<run-id>.jsonl`) per task and trial with all-pass rate, pooled criterion pass rate, tool calls, diagnostics caught, repeat warnings, KV-cache hit rate, and compact transcript steps.
- Includes `ronto-eval compare <base.jsonl> <cand.jsonl>` for side-by-side harness iteration without subjective judges.

## Phase 5: Lightweight type checks, JS browser bridge, and published benchmarks

Status: Done.

- Extended post-edit diagnostics (`internal/tools/diag.go`) with bounded read-only `go vet` package type checks for Go modules and `tsc --noEmit` file checks for TypeScript projects.
- Added optional local headless browser bridge support to `web_fetch` (`search.fetch_bridge` / `RONTO_FETCH_BRIDGE`) with explicit `render: true` mode and automatic fallback on JS-only HTML shells.
- Published reproducible head-to-head local benchmark data (Ronto vs OpenCode) in `BENCHMARK.md`.

