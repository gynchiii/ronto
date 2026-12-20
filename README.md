# Ronto

A terminal-first local coding agent that talks to a model server you host. One
static Go binary with a zero-framework TrueColor TUI and a local background
daemon. The transcript, the tools and the state stay on your machine.

<p align="center">
  <img alt="Empty session screen with the Ronto emblem and centered composer" src="docs/screenshots/tui-home.png" width="49%">
  <img alt="Active conversation in the Ronto TUI" src="docs/screenshots/tui-chat.png" width="49%">
</p>

<p align="center">
  <img alt="Centered command palette modal over a dimmed backdrop" src="docs/screenshots/tui-commands.png" width="49%">
  <img alt="Live theme preview modal in the Ronto TUI" src="docs/screenshots/tui-themes.png" width="49%">
</p>

## Run

You need a reachable model server: a `llama-server`, a llama.cpp router,
[Basalt](https://github.com/jesdga95/basalt), or anything that speaks the OpenAI
chat or responses API.

```sh
make build
./ronto
```

Running `ronto` opens the terminal UI in the current folder. If no local daemon
is listening yet, `ronto` starts one in the background automatically on
`127.0.0.1:7331` and writes its logs to `~/.ronto/log/`.

```
ronto [flags] [folder]             Open the TUI (default folder: current directory)
ronto serve [flags]                Run the local daemon in the foreground
ronto service install [flags]      Write and load the launchd or systemd unit
ronto service uninstall            Unload and remove the OS unit
ronto service status               Report unit presence, run state, URL
ronto update [--check]             Check for and install the latest release
ronto version                      Print version, commit, Go version
```

Flags:

```
--home dir           State directory, default ~/.ronto (or $RONTO_HOME)
--session id         Open a specific session id in the TUI
--listen host:port   Bind address for ronto serve or service install
```

On first launch against a fresh state directory, `ronto` opens onto the home
screen and guides you through `/agent` and `/project` directly inside the
terminal. A session is scoped to one project folder and tool calls cannot leave
it. Every write and every command asks for permission until you switch to
`allowlist` or `full`.

Configuration, the allowlist, sessions, themes and logs live under `~/.ronto`.
Nothing is written into a project folder.

## Features

- **Terminal-first UI.** Built directly on raw ANSI and `golang.org/x/term` with
  no TUI framework dependencies. Supports markdown rendering (fenced code blocks,
  GFM tables, headings, lists and diffs), mouse wheel and drag text selection,
  extended keyboard bindings (`Shift+Enter`, `Ctrl+V` clipboard image paste,
  drag-and-drop files), pinned permission/question docks, interactive queued
  prompt cards, inline `/` command and `@file` fuzzy autocomplete popups, 9
  built-in TrueColor themes plus custom JSON themes under `~/.ronto/themes/`,
  and optional custom ASCII art in `~/.ronto/tui-banner.txt`. See
  [`docs/tui.md`](docs/tui.md).
- **Global and project rules.** `AGENTS.md` at a project's root loads into the
  system prompt; an optional `~/.ronto/AGENTS.md` loads ahead of it for every
  project.
- **Agents.** Any number of named agents, one selected at a time, managed
  directly via `/agent`. Each carries its own address, key, protocol
  (`llamacpp`, `chat`, `responses`, `basalt`), model, reasoning effort, sampling,
  context and instructions. Picking a model loads nothing until a message needs
  it.
- **Plan and execute.** Switch between Execute and Plan modes with `Shift+Tab`
  or `/mode`. Plan mode runs no tool that writes a file, then submits a plan card
  for approval. Both modes send the same prompt head and tool list so approving a
  plan preserves the model server's KV cache.
- **Tools.** `read`, `grep`, `write`, `edit`, `bash`, `todo_write`,
  `ask_user_question`, `web_search` (local `searxng` or `exa`), `web_fetch`
  (stdlib HTML-to-text reader with bounded character budgets), `subagent`,
  `send_message`, `remember`, `schedule`, `processes`, `read_image`, plus
  `write_plan` and `exit_plan_mode`. `write` and `edit` attach fast read-only
  syntax diagnostics for Go, JSON, shell, Python and JS files automatically.
- **Permissions.** Pending calls stay pinned above the composer so you can scroll
  through code and diffs before deciding: Allow once, Allow always or Deny (with
  an optional reason back to the model). Always on a shell command saves its
  prefix to the project's allowlist, while shell operators still prompt.
- **Delegation.** `subagent` starts a subagent run on a named agent and reports
  back to its launcher; `send_message` reaches it. Track todos, subagents and
  background shells in the tabbed activity drawer (`Ctrl+T`).
- **MCP tools.** Configure `stdio` and `http` MCP servers in `~/.ronto/mcp.json`
  or interactively through `/mcp` (add, edit, toggle, probe and delete). Each
  server starts on the first turn that needs it.
- **Context, steering and rewind.** Live context meter beside the composer with
  automatic compaction past the threshold, manual `/compact`, and per-turn
  `/undo` file snapshots stored under `~/.ronto`. Sending a message while a turn
  is running queues a steer card you can reorder, edit, force-send or drop.
- **Git and diff viewer.** Inspect working tree status and colourised diffs
  inside the terminal with `Ctrl+G` or `/diff`.
- **Memory and routines.** Notes in `~/.ronto/memory.md` start every new
  conversation, and scheduled routines run prompts on a daily, weekday, weekly or
  one-shot cadence while the daemon is active.

Full keybindings, slash commands, agent and MCP editors, and theme customisation
are documented in [`docs/tui.md`](docs/tui.md). Local model benchmark results
(Ronto vs OpenCode) are recorded in [`BENCHMARK.md`](BENCHMARK.md).

## Build from source

Needs Go 1.24. No Node or frontend toolchain required.

```sh
make build   # builds the static ./ronto binary
make check   # runs gofmt, go vet and go test -race ./...
```

## Credits

Ronto is a terminal-first hard fork of
[quecto-harness](https://github.com/jesdga95/quecto-harness) by
[Jesus Gulfo (`@jesdga95`)](https://github.com/jesdga95). The core agent engine,
protocol backends, permission broker, session store and local HTTP/SSE daemon
architecture come from his work on `quecto-harness`, with original MIT copyright
and attribution preserved in [`LICENSE`](LICENSE) and [`NOTICE`](NOTICE).

## License

MIT. See [`LICENSE`](LICENSE).
