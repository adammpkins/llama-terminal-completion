# Agent Instructions for LlamaTerm

This file provides context for AI agents working on this codebase.

## Quick Start

```bash
make build          # Build to bin/lt
make test           # Run all tests
go test ./... -cover # Coverage report
```

## Architecture Overview

- **`cmd/lt/main.go`** - Entry point, calls `cli.Execute()`
- **`internal/cli/`** - All CLI commands and TUI
- **`internal/client/`** - OpenAI-compatible API client (chat, tools, embeddings, structured output)
- **`internal/config/`** - Viper-based configuration
- **`internal/shellrun/`** - Shared command execution, dangerous-command detection, confirmation (used by `cmd` and the agent's `run_command` tool — single-sourced to avoid an import cycle)
- **`internal/tools/`** - `Tool` interface, `Registry`, and built-in tools (read_file, list_dir, grep, glob, todo_write, write_file, edit_file, run_command, web_fetch, web_search). MCP tools implement the same interface and register here.
- **`internal/agent/`** - Bounded, confirmation-gated tool-use loop (`lt agent`). Non-streamed; `Risk() >= RiskWrite` tools require confirmation.
- **`internal/instructions/`** - Loads the nearest `AGENTS.md` (walk-up from cwd, 32KB cap) and idempotently appends it to the system prompt of `ask` and the agent (`AppendToSystemPrompt`).
- **`internal/checkpoint/`** - Undo: git shadow refs inside repositories, sidecar copies in the user's config folder outside. Never touches branch, HEAD or index.
- **`internal/gitsafe/`** - Runs git without the programs a hostile `.git/config` names. Every git call goes through `gitsafe.Command`; commands that read or write file contents (even `write-tree`) also need `FilterArgs`.
- **`internal/hooks/`** - User commands before/after tool calls. Read only from the user's config folder, never from a project.
- **`internal/plans/`** - Saved plans (`lt agent --plan`), in the user's config folder.
- **`internal/models/`** - Registry of declared models (`models:`/`gpus:`), probing, stored profiles.
- **`internal/swarm/`** - `Scheduler` (who may use a GPU now), `RunAll`, `Judge`.
- **`internal/worktree/`** - The only code that creates or removes lt's git worktrees. Never remove one any other way: it unlinks junctions first, so that git cannot empty their targets.
- **`internal/jobs/`** - Records of `lt bg` jobs, process identity (a pid alone is not one), detaching and killing.
- **`internal/memory/`** - Notes per project, keyed by the main worktree of its repository.
- **`internal/offline/`** - `lt pack`. Knows both layouts of Ollama's model folder.
- **`internal/doctor/`, `internal/hardware/`, `internal/wsl/`** - Checks, hardware detection and starter models, WSL state.
- **`internal/githooks/`, `internal/rituals/`** - lt's block in git hooks; stored recurring prompts.
- **`internal/acp/`** - Agent Client Protocol server; `cli/acp.go` connects it to the agent.
- **`internal/voice/`, `internal/tune/`, `internal/dataset/`, `internal/hunks/`** - Recording and whisper.cpp; role proposals from the audit log; conversations as training data; diffs by hunk.
- **`internal/repomap/`** - Tree-sitter definitions + PageRank → a size-capped map. `gotreesitter` is pure Go; its `Parser` is not goroutine-safe. The grammars are about 13 MB of the binary.
- **`internal/search/`** - `web_search` provider chain with cache and cooldowns.
- **`internal/textenc/`** - Text that is not UTF-8 (UTF-16, Windows code pages, console output). Read files for a model with `textenc.Text`; `Decode`/`Encode` keep the encoding of a file that is written back.
- **`internal/bench/`** - Reliability scenarios and small real tasks (`lt bench run --rounds N`, only with `-tags bench`). Measure before and after a change that is meant to help small models.
- **`internal/roles/`** - Named system-prompt presets + `text/template` rendering. Built-ins overridable by `roles/*.yaml` in the user's config folder (`os.UserConfigDir()/lt`). Only `ask`, `agent` and the non-TUI chats use a role's prompt.
- **`internal/rag/`** - Pure-Go (no CGO) retrieval: chunk → embed → JSON store → in-memory cosine search.
- **`internal/mcp/`** - MCP client via the official Go SDK (`github.com/modelcontextprotocol/go-sdk`) behind a small interface; adapts remote tools to `tools.Tool`.
- **`internal/conjure/`** - Small commands written by a model (`lt conjure`): JavaScript in `goja`, with no access to files, programs or the network except the files named in the arguments and what the user approved (below). `prelude.js` holds the ready functions the prompt offers. A saved command is `recipe.yaml` (what it does, approved examples) plus `code.js`, in `commands/` in the user's config folder. A recipe never carries code. Shared recipes come from a public Git repository read over HTTPS (`registry.go`): https only (http on loopback for tests), the index at most 4 MB, a recipe at most 256 KiB, and a fetched recipe must parse and be named the one asked for. The CLI seam `conjureRegistry` is off in the tests, so they never reach the network.
  - A sample (`sample.go`, `cli/conjure_sample.go`) is the user's real text. Only `Sample.prompt()` may put it in a request: the first lines and the shapes of a table's values. `Example.Real` marks a use with that text; it is never saved. `Sample.ownValues` drops made-up uses that copy from it, because recipes get shared.
  - Commands that write (`writes: true` in the recipe, approved files under `changes`): `write.go` collects writes in memory and holds the rules for names, for samples and the disk alike; `disk.go` finds the real files, checks again and writes all or none; `undo.go` keeps the old texts in `conjure-undo/`. The code never gets a handle to the disk; only `conjure.Apply` writes, after a yes. `internal/checkpoint` does not fit here: it saves and restores whole folders.
  - Commands that look around (`needs` in the recipe): `access.go` says what can be approved at all, `live.go` holds a command to it. The code asks by number (`listFiles(1)`, `programOutput(1)`), never with a path or a command line. The approval is `allowed.yaml` next to the recipe, on this computer only; it counts only while it fits the recipe's needs and the program is still at the same place. Never let a recipe or the model fill it in. `needs` and `writes` exclude each other, and programs that can reach the network count as network access, which does not exist yet. What the real folders hold may go to the model only through `Live.Sample`, and never into a recipe.
  - `Builder.Unsure` fires when a use fails in either version or the versions differ on `maxShown` or more uses: a sign of a model too weak for the job, not of a wrong result. No signal measured so far picks out which results are wrong, and showing more of them did not help, so change neither without measuring.
  - The shell hooks are in `cli/conjure_hook.go`, the launchers and what the hooks hand to lt in `cli/conjure_link.go`. The environment variables between them: `LT_CONJURE_ARGS` (PowerShell's arguments), `LT_CONJURE_NOASK` (fish), `LT_CONJURE_EARLIER` (there is an older handler; exit 125 hands over to it). Try a change to a hook in the real shell: fish gives its handler no pipes, and PowerShell changes arguments.
- **`internal/fetch/`** - URL fetch + HTML→text, shared by `web_fetch` and `@url` expansion.

## Key Patterns

### API Client (`internal/client/client.go`)

The client handles model-specific quirks:
- **gpt-4o and o1**: Use `max_completion_tokens` not `max_tokens`
- **o1 and gpt-5+**: Don't support `temperature` parameter
- **gpt-5+**: Skip token limits entirely, let API use defaults

See `buildRequest()` for this logic. It matches on the model name.

### Chat TUI (`internal/cli/chat_tui.go`, `chat_agent_tui.go`)

Bubble Tea 2 (`charm.land/bubbletea/v2`, with Lip Gloss, Bubbles and Glamour 2). Key concepts:
- `chatModel` / `agentChatModel` hold all state; `Update()` returns the new model, `View()` a `tea.View` (text, cursor, pictures, window title).
- Commands return `tea.Cmd` for async operations.

The TUI only runs in TTY mode. Non-TTY falls back to simple chat mode.

Both chats share these files; put new look there, not in a chat:
- **`theme.go`**: the only place with colours. `newTheme(dark, profile)` builds the styles for a dark or light terminal and for true colour, 256, 16 or no colours (`tone` holds the four values of a colour). Panes (`pane`), the top hairline (`horizon`), key hints, the meter and the Glamour style sheet come from it. Never write a colour elsewhere; ask the theme.
- **`tui_transcript.go`**: the conversation is a list of `entry` values (user, answer, tool call with a `toolState`, note, failure, hunk, picture), drawn by `drawTranscript` for a width and cached per entry. Change an entry and call `refresh`; do not append rendered strings.
- **`tui_chrome.go`**: `tuiShared` is what both chats know about the terminal (theme, colour profile, pictures, focus, frames). `terminalSaid` takes the terminal's answers; `headerLine` and `welcomeScreen` draw the top line and the empty chat.
- **`tui_images.go`**: pictures are `tea.Image` placements in `View().Images`; Bubble Tea picks the protocol (kitty graphics, iTerm2, Sixel, half blocks), asks the terminal with a timeout and removes them on exit. We only decide what to show and where (`placeImages` cuts them to the transcript). Limits: 16 MB a file, 40 megapixels, 4 pictures a turn. Nothing is fetched to be shown.
- **`tui_motion.go`**: `motionEnabled` (config, then the system's reduced-motion setting through `systemReducedMotionFunc`). Frames (`frameMsg`) run only while a turn or the welcome moment needs them: `tuiShared.frame` returns nil to stop. Anything that moves must go through them, and must end.
- **`tui_palette.go`**: the Ctrl+K list. It never opens while an approval waits or a turn runs.

**Untrusted text**: everything a model, a tool, a server or a file wrote goes through `clean` or `cleanLine` (on top of `shellrun.Visible`) before it is styled. `TestTUIShowsNoEscapeSequencesOfTheModel` feeds escape sequences through every path; add yours to it.

### System Prompts

Non-TUI commands (ask, fix, explain, copy) explicitly request **plain text output** (no markdown) since streaming can't render markdown in real-time. The chat TUI uses glamour for markdown rendering after the full response is received.

### Tool calling & the agent loop

- The client exposes `ChatCompletionWithOptions(messages, CompletionOptions{...})` (non-streamed) and `ChatCompletionStreamWithOptions(...)` which reassembles fragmented streaming `tool_calls` deltas by index. `Agent.Stream` selects which is used.
- The agent loop (`Agent.loop`, exposed via `Run` for one-shot and `RunTurn` for conversational use): send messages + tool defs → if `finish_reason == "tool_calls"`, execute each call (confirming `RiskWrite`/`RiskExec`), append `role:"tool"` results, repeat until no tool calls, a guard against going in circles, or `MaxIterations` (0 = no limit; subagents and swarm workers get `SubagentMaxIterations`). An empty final turn triggers one nudge (reasoning models sometimes stop early). What a thinking model thought (`ChatMessage.Reasoning`/`ReasoningContent`) goes back with its tool calls until the turn ends; it is dropped after a declined call, first in compaction, and before the history is returned.
- `Agent.Audit` records every tool call; the CLI writes it to `agent-audit.jsonl` in the config folder and warns if a run invokes zero tools (endpoint may not support function calling).
- New built-in tools: implement `tools.Tool` and register in `tools.DefaultRegistry`. They get a workspace boundary via `Workspace.resolve`. `edit_file` requires a unique match, counted with all line endings treated alike, and writes the file's own endings. Without an exact match, `edit_match.go` tries whole lines that differ only in whitespace; it refuses when in doubt.

### Evented agent core + frontends

The agent **never writes to stdout**. `Agent.Emit func(Event)` emits structured `agent.Event`s (`EventStarted/Token/ToolRequested/ToolResult/Error/Done`); `Agent.Confirm` is a **blocking** callback. This lets one engine back multiple frontends. Tool events carry both `Args` (a display summary, truncated to 120 chars) and `RawArgs` (the full JSON arguments) — frontends that need to parse arguments (e.g. the TUI's todo strip) use `RawArgs`.

- **Plain REPL** (`chat_agent.go`, `plainAgentPrinter`): renders events to a writer; `Confirm` reads the REPL's stdin reader.
- **Bubble Tea TUI** (`chat_agent_tui.go`): runs the agent in a worker goroutine; `Emit` sends events to the program over a buffered `events chan tea.Msg`; `Confirm` sends an `agentConfirmMsg` and blocks on `<-decision`. A confirmation blocks the **worker**, not the UI — the event loop stays live and a confirm modal answers the channel. Exactly one `waitForAgentMsg` command is outstanding at a time (single channel reader).
- **One-shot `agent`** command uses the same core with `plainAgentPrinter`.

All three get their agent from `newAgentRuntime()` + `newAgent()` (`agent_runtime.go`): tools, hooks, context window, token limits, subagents and the read-only registry of plan mode are wired only there. `lt chat --agent` routes to the TUI in a real terminal, the REPL otherwise (non-TTY/tests). When adding a frontend, consume `agent.Event` — do not make the core print.

### Context, plan mode and failures

- **Compaction** (`agent/compact.go`): before a request that would not fit, old thinking goes first, then old tool results are shortened, then the middle is summarized. The newest user message survives verbatim. Token estimates are calibrated with what the server reports, and a refused prompt teaches the window size.
- **Repo map and notes**: `withProjectContext` puts them at the head of the first *user* message, between markers. They are rebuilt in place on resume and stay byte-identical when nothing changed, to keep the server's prompt cache. Show messages to people through `visibleText`.
- **Typed and piped text**: `readInput` keeps them apart. Only typed text goes through `expandReferences`; piped text, transcripts and file contents never do, or a log could name a local file to send. `agent`, `cmd` and `ci` leave stdin alone when they have an argument.
- **Role tools**: `roleTools` wraps every registry an agent gets and `toolWanted` decides about tools added later. A role's list only ever takes tools away.
- **`--config`**: `loadConfig` in `root.go` is the way to load the config. It calls `config.UseFile`; commands that may create the file carry the `createsConfig` annotation.
- **Folders**: a runtime works in `agentRuntime.dir`, not in the process's folder (`newAgentRuntimeIn`): tools, hooks, `AGENTS.md` and commands follow it. An editor session or a swarm has several at once.
- **Cancelling**: pass the context on (`CompletionOptions.Context`, `shellrun.RunCaptureIn`). A turn that ends early still answers its open tool calls, or the next request is refused.
- **Unattended runs** (`lt ci`, `lt bg`, git hooks) get their tools from `ciRun.allowed`, an allow list by name. New tools stay out unless they only read.
- **Partial approval**: tools that change one file implement `tools.Planner`. When `Agent.Review` is set it replaces `Confirm` for them, and accepted hunks are written by the core instead of the tool (audit decision `partial`).
- **Plan mode** swaps the agent to `Registry.ReadOnly()`. The checkpoint emitter always gets the full registry, so it also sees writes by subagents.
- **Failures** are `agent.FailureError` with a code; `cmd/lt/main.go` maps them to exit codes 3-6.
- **Shell**: `shellrun.ResolveShell` picks one that exists; use `shellrun.Describe` in any prompt that asks a model for a command.
- **TUI layout**: `viewportHeight` is derived from the rendered header and footer. Put new UI in `headerView`/`footerView`, wrap long text (`ansi.Wrap`, or `flow` for parts that must not break), and `TestTUIFitsTheWindow` will tell you if it does not fit.
- **Context meter**: `EventDone` carries `ContextTokens` and `ContextWindow`; the TUI header shows them.

### Reliability & sessions

- `client.doRequest` retries transient failures (network errors, 429/5xx) with exponential backoff. Tests neutralize the sleep via `client.DisableRetryBackoffForTest()` (called in the cli/client `TestMain`).
- Sessions (`internal/cli/session.go`) persist named conversations under `sessions/` in the config folder; `--session` on `ask`/`agent`/`chat` loads prior context and saves the exchange. The agentic TUI renders the model's `todo_write` task list as a status strip.
- The shell widget: `lt complete` is the engine (buffer → one command, silent on error), `lt widget {bash,zsh,fish}` prints the Ctrl-G keybinding.

### Multimodal content

`client.ChatMessage` keeps `Content string` for all existing call sites, plus a `Parts []ContentPart` field excluded from default JSON (`json:"-"`). Custom `MarshalJSON`/`UnmarshalJSON` emit `content` as a string when `Parts` is empty (backward compatible with saved history) and as an array when set. **Never** change `Content` to `any` — it would break every `.Content` caller and the conversation store.

### Testability Patterns

Many functions use injectable dependencies for testing:
- `stdinStatFunc` - Override `os.Stdin.Stat()` checks
- `userConfigDirFunc`, `userHomeDirFunc` (and package-prefixed ones such as `config.ConfigUserConfigDirFunc`) - Override path lookups
- `getOS`, `lookPath`, `runClipboardCmd` - Override clipboard detection
- New packages follow the same seam: package-level `var xFunc = realImpl` for FS/network (e.g. `roles.configDirFunc`, `rag.readFileFunc`, `mcp.readFileFunc`, `referenceFetchFunc`). Tests use `t.TempDir()` + `httptest` + the MCP SDK's `NewInMemoryTransports`.

## Testing

**A test must never start its own test binary** (no `os.Args[0]`, no `os.Executable()`): one unguarded copy starts all tests again, without end. Put the function that starts a program behind a variable and replace it (`ltProgram` names no real program in the cli tests), or build a small helper with `go build` into a temporary folder, as `internal/hooks` does with `testdata/helper`.

Coverage targets, with the figures for v2.2.0 (`go test -cover ./...`, Windows):
- `internal/client`: >90% (currently 92.4%)
- `internal/config`: >85% (currently 95.8%)
- `internal/cli`: Lower due to TUI complexity (currently 76.4%)

The other packages: acp 92.8, agent 90.1, bench 93.0, checkpoint 75.7, dataset 95.7, doctor 87.6, fetch 79.3, githooks 92.1, gitsafe 49.0, hardware 86.4, hooks 95.3, hunks 99.3, instructions 95.7, jobs 82.9, mcp 58.6, memory 94.2, models 86.9, offline 84.1, plans 83.7, rag 61.9, repomap 92.7, rituals 85.8, roles 68.8, search 72.4, shellrun 76.1, swarm 94.9, tools 78.5, tune 96.6, voice 97.8, worktree 84.4, wsl 83.3, cmd/lt 71.4.

Most TUI code is difficult to unit test. Focus tests on:
- Command execution logic
- API client behavior
- Configuration loading
- History management

## Common Tasks

### Adding a New Command

1. Create `internal/cli/newcmd.go`
2. Define `var newCmd = &cobra.Command{...}`
3. Add `rootCmd.AddCommand(newCmd)` in `init()` or `root.go`
4. Add tests in `internal/cli/commands_test.go`

### Adding API Features

1. Add types to `internal/client/types.go`
2. Add client method to `internal/client/client.go`
3. Add tests to `internal/client/client_test.go`

### Modifying Model Compatibility

Change `buildRequest()` in `client.go`: it decides which token parameter and whether `temperature` are sent for a model name.

## Gotchas

1. **Streaming vs Markdown**: Streaming output can't render markdown. Choose one.
2. **TTY Detection**: `runChat()` checks for TTY before launching TUI.
3. **Model List**: `/models` endpoint not available on all providers.
4. **Temperature**: Some models (o1, gpt-5) don't accept temperature.
5. **Cut answers**: one-shot commands and the plain chat go through `getAnswer` (`get_answer.go`). Its error can come with a text worth keeping. Commands go through `commandFrom`, which refuses half a command. A failed agent turn is closed with `agent.KeepUnfinished`.
6. **Token Params**: Newer models reject `max_tokens`, need `max_completion_tokens`.
6. **TUI tests and motion**: `TestMain` of the cli package answers "reduced motion" for the system, so screens are still. A test that wants motion sets `m.ui.motion` itself.
7. **Code blocks in 16 colours**: the highlighter only reads `#rrggbb`; `theme.markdown` brings its output down to the terminal's colours afterwards.

## Dependencies

Key external packages:
- `github.com/spf13/cobra` - CLI framework
- `github.com/spf13/viper` - Configuration
- `charm.land/bubbletea/v2` - TUI framework (also draws the pictures)
- `charm.land/bubbles/v2` - text area, viewport, lists
- `charm.land/glamour/v2` - Markdown rendering
- `charm.land/lipgloss/v2` - Terminal styling
- `golang.org/x/image` - WebP decoding and scaling of pictures
