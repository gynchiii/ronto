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

Status: Planned.

- Post-edit verification gate: optional lightweight syntax/type check (`go vet`, `tsc --noEmit`, or configured command) attached to `edit`/`write` feedback or checked before turn completion.
- Per-turn rewind (`/undo`): lightweight pre-turn snapshot of modified files stored under `~/.ronto` (nothing written into the project folder).
- Composer `@file` fuzzy completion and automatic MCP client reconnect in `internal/mcp/client.go`.

## Phase 4: Local Meta-Harness evaluation loop

Status: Planned.

- Separate evaluation runner (`internal/eval` / `cmd/ronto-eval`, kept out of the main `./ronto` binary) with 8 to 12 real coding, refactoring, and debugging tasks graded by deterministic checks (tests, exit codes, diffs).
- Record full JSONL traces per run (tool calls, repeat warnings, parse errors, token fill, cache reuse, pass/fail per criterion) against local models.
- Promote harness changes only when measured pass rate improves or token/latency cost drops without regressions.
