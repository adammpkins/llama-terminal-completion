# LlamaTerm

![LlamaTerm Logo](assets/llama-md.png)

**AI assistant in your terminal** — works with any OpenAI-compatible API.

```bash
lt ask "How do I find large files in Linux?"
lt cmd "compress all images in this folder"
```

## Features

- 🚀 **Fast** — Single Go binary, <100ms startup, pure-Go (no CGO)
- 🔌 **Universal** — Works with Ollama, LM Studio, OpenAI, and more
- 💬 **Streaming** — Real-time response display
- 🤖 **Agentic** — `lt agent` (and `lt chat --agent`) run multi-step tool-use loops with live streaming
- 🧰 **Tools & MCP** — Built-in toolset plus any Model Context Protocol server
- 🗺️ **Plans & repo map** — `lt agent --plan` plans first; the agent starts with a map of your repository
- ↩️ **Undo** — every agent turn that changes files can be rolled back (`lt undo`)
- 🐝 **Many models** — `lt swarm` asks several local models and keeps the best answer
- 🧠 **Memory** — notes about a project survive between sessions (`lt memory`)
- 🏗️ **Unattended** — `lt ci` for scripts and pipelines, `lt git-hook` for commits, `lt bg` for background jobs
- ✈️ **Offline** — `lt pack` carries lt and a model to a computer without a network
- 🎭 **Roles** — Named system-prompt presets (`-r code-reviewer`)
- 🧵 **Sessions** — Named, persistent context across invocations (`--session`)
- 📚 **RAG** — Index files/dirs/URLs and retrieve cited context for answers
- 🖼️ **Vision** — Attach images for vision-capable models
- 🧱 **Structured output** — JSON-schema-constrained responses
- 🔗 **Inline context** — `@file` and `@url` references expanded into prompts
- ⌨️ **Shell widget** — Ctrl-G command-line completion (`lt widget`)
- 🛡️ **Safe** — Command confirmation, dangerous-command detection, your own hooks, audit log
- 🔁 **Reliable** — Automatic retry with backoff on transient API errors
- ⚙️ **Configurable** — Config files, env vars, or CLI flags

## Quick Start

### Install

Download a ready-made binary for Windows, macOS or Linux from the [releases page](https://github.com/adammpkins/llama-terminal-completion/releases), unpack it and put `lt` on your `PATH`. Or build it:

```bash
# Quick install (requires Go)
curl -sSL https://raw.githubusercontent.com/adammpkins/llama-terminal-completion/main/install.sh | bash

# Or build from source
git clone https://github.com/adammpkins/llama-terminal-completion.git
cd llama-terminal-completion
make install
```

### First run

```bash
lt setup     # finds a model server or helps install Ollama, downloads a model that fits this computer
lt doctor    # checks the config, the server, the model, tool calls and the context window
```

`lt setup` says what each step does and asks before it does it.

### Shell Completion

```bash
# Bash
lt completion bash > /usr/local/etc/bash_completion.d/lt

# Zsh (add to ~/.zshrc)
source <(lt completion zsh)

# Fish
lt completion fish > ~/.config/fish/completions/lt.fish
```

### Usage

```bash
# Ask questions
lt ask "What is the difference between TCP and UDP?"

# Generate shell commands
lt cmd "find all .go files modified in the last week"

# Pipe content
cat error.log | lt ask "What's wrong here?"
```

### Configuration

LlamaTerm works out of the box with [Ollama](https://ollama.ai) running on localhost.

For other providers, configure via:

1. **Config file** (`~/.config/lt/config.yaml`):
```yaml
base_url: https://api.openai.com/v1
model: gpt-4o-mini
api_key: sk-...
```

2. **Environment variables**:
```bash
export LT_BASE_URL=https://api.openai.com/v1
export LT_MODEL=gpt-4o-mini
export LT_API_KEY=sk-...
# or
export OPENAI_API_KEY=sk-...
```

3. **CLI flags**:
```bash
lt --base-url https://api.openai.com/v1 --model gpt-4o ask "Hello"
```

On Windows the file is `%AppData%\lt\config.yaml`, on macOS `~/Library/Application Support/lt/config.yaml`; `lt config init` creates it in the right place. Every setting, with its default, is in [config.example.yaml](config.example.yaml).

## Supported Providers

| Provider | Base URL | Notes |
|----------|----------|-------|
| Ollama | `http://localhost:11434/v1` | Default, no API key needed |
| LM Studio | `http://localhost:1234/v1` | Local GUI-based |
| llama.cpp | `http://localhost:8080/v1` | llama.cpp server |
| OpenAI | `https://api.openai.com/v1` | Requires API key |
| Azure OpenAI | Custom | Requires configuration |

## Commands

| Command | Description |
|---------|-------------|
| `lt ask <question>` | Ask a question (`-c` to copy, `--image`, `--schema`, `--rag`) |
| `lt cmd <description>` | Generate a shell command |
| `lt quick <description>` | Generate and run immediately |
| `lt copy <question>` | Ask and copy to clipboard |
| `lt chat` | Interactive chat session (`--agent` for tools in chat) |
| `lt agent <task>` | Run a multi-step agentic task with tools (alias: `lt do`) |
| `lt setup` | Find or install a model server, pick a model, save the config |
| `lt doctor` | Check that everything the agent needs works |
| `lt models [probe]` | Declared models, and what measuring them showed |
| `lt swarm <task>` | Give one task to several models, keep the best result |
| `lt bg start\|list\|show\|merge\|drop` | Agent runs in the background, in their own worktree (experimental) |
| `lt ci <task>` | Agent run without questions, for scripts and pipelines |
| `lt ritual add\|list\|run\|log\|install` | Prompts on a schedule |
| `lt git-hook install\|list\|remove` | Run lt from a repository's git hooks |
| `lt memory` | Notes lt keeps about a project |
| `lt pack make\|install` | Take lt and a model to a computer without a network |
| `lt listen` | Speak instead of typing, transcribed on this computer (experimental) |
| `lt acp` | Serve the agent to an editor that speaks the Agent Client Protocol (experimental) |
| `lt plan list\|show` | Saved plans from `lt agent --plan` |
| `lt undo [restore <n\|last>]` | List and restore the states before agent turns |
| `lt stats` | Tokens, time and tool calls of past agent runs (`--days`, `--json`) |
| `lt explain <file>` | Explain code or file contents |
| `lt fix <error>` | Get help fixing an error |
| `lt role list\|show\|add\|tune` | Manage roles (system-prompt presets), learn from past mistakes |
| `lt session list\|show\|rm` | Manage named sessions (persistent context) |
| `lt export lora` | Saved conversations as a training set |
| `lt rag add\|list\|search\|rm` | Build and query embeddings-backed indexes |
| `lt mcp list\|tools` | Manage Model Context Protocol servers |
| `lt complete <buffer>` | Complete a command line into a shell command |
| `lt widget bash\|zsh\|fish` | Print a Ctrl-G command-line completion keybinding |
| `lt config show` | Show current configuration |
| `lt config init` | Create config file |
| `lt history list` | View saved conversations |
| `lt version` | Show version info |

### Command Flags

```
Global:
  --base-url    API base URL
  --api-key     API key
  -m, --model   Model to use
  -r, --role    Use a named role (system-prompt preset)
  --no-stream   Disable streaming output
  --max-tokens  Maximum tokens to generate
  --temperature Temperature for generation

lt cmd:
  --dry-run     Show command without running
  -y, --yes     Run without confirmation

lt ask:
  --image       Attach image file(s) or URL(s) for vision models
  --schema      Path to a JSON Schema; returns structured JSON output
  --rag         Augment the prompt with context from a RAG index
  --session     Reuse and extend a named session for context

lt agent:
  -y, --yes         Skip confirmation prompts for write/exec tools
  --plan            Investigate read-only and save a plan
  --from-plan       Carry out a saved plan (name or "last")
  --max-iterations  Maximum model round-trips (default 25)
  --allow-outside   Allow file access outside the working directory
  --tools           Restrict to a comma-separated subset of tools
  --mcp             Mount tools from configured MCP servers
  --rag             Expose a rag_search tool backed by an index
  --session         Reuse and extend a named session for context

lt chat:
  --agent           Enable tools in chat (agentic REPL)
  -R, --resume      Resume a previous conversation
  --session         Reuse and extend a named session for context
```

### Roles

Roles are named system-prompt presets, selectable on any command with the global `-r`/`--role` flag:

```bash
lt -r code-reviewer ask "review this diff" < changes.diff
git diff | lt -r commit-message ask "write a commit message"
lt role add sql "You are a senior SQL expert. Answer with portable SQL."
```

Built-in roles: `shell`, `code-reviewer`, `commit-message`. User roles live in `~/.config/lt/roles/*.yaml` and override built-ins of the same name.

`lt role tune sql` looks for mistakes that keep happening in the agent's audit log and proposes sentences for the role that prevent them. You see the change as a diff and confirm it; `lt role tune sql --undo` takes it out again.

### Agent (tool use)

`lt agent` runs a bounded, confirmation-gated loop where the model can read, search and write files, run shell commands, search the web and fetch URLs:

```bash
lt agent "create hello.txt with 'hi', then read it back"
lt agent --yes "list the Go files under internal and summarize them"
lt do --tools read_file,run_command "find and explain the failing test"
```

Write and command-execution tools prompt for confirmation (reusing the dangerous-command detection) unless `--yes` is given. File access is restricted to the working directory unless `--allow-outside` is set. Every tool invocation is recorded to an audit log at `~/.config/lt/agent-audit.jsonl`.

> **Tool calling requires a function-calling-capable endpoint** (e.g. local Ollama models like `qwen3.5`/`gpt-oss`, or OpenAI). If the endpoint ignores the `tools` parameter, `lt` warns that no tools were called rather than letting the model pretend to act.

**Part of a change.** Asked about a write or an edit, answer `r` to go through it hunk by hunk: `y` keeps one, `n` refuses it, `a` keeps all the rest, `q` refuses everything. The agent learns what you refused.

**Plan first.** With `--plan` the agent only has read-only tools and its answer is saved as a plan:

```bash
lt agent --plan "add a --json flag to the list command"
lt plan show last
lt agent --from-plan last
```

**Undo.** The state before a turn's first change is kept: `lt undo` lists the checkpoints, `lt undo restore last` goes back. Your branch, HEAD and index are never touched.

**Context.** Inside a git repository the agent starts with a map of the most used definitions, sized to the model's window. Long conversations are compacted before they overflow. If your server does not report its window, set `context_window` in the config (or `LT_CONTEXT_WINDOW`). `repo_map: false` turns the map off.

**Subagents.** The model can hand a side task to a subagent with its own fresh context, which reports back only its answer. `subagents: false` turns this off.

**Memory.** The agent keeps notes about a project (decisions, facts, open tasks, fixes) and sees the relevant ones at the start of the next run. They are plain files in your config folder, never in the repository. `lt memory` lists them, `lt memory forget <id>` removes one, `memory: false` turns them off.

**Web search** needs no key. Set `LT_SEARCH_URL` to use your own SearXNG server, or `LT_SEARCH_DISABLE_BING=1` to leave Bing out.

**Exit codes.** `lt agent` never reports a failed run as success: 3 = retries used up, 4 = the model called a tool that does not exist, 5 = the context overflowed, 6 = stopped in a loop or at the iteration limit, 1 = anything else.

### Several models

Declare more models, and how much memory your graphics cards have, in the config:

```yaml
model: gemma4:12b          # the default model
gpus:
  - id: "0"
    vram_gb: 16
models:
  - name: quick
    model: qwen3.5:9b
    vram_gb: 7
    good_for: short read-only lookups
  - name: big
    model: some-model
    base_url: https://llm.example.com/v1
    api_key_env: BIG_API_KEY   # the main api_key is only sent to the main base_url
    gpu: remote                # its own card, so it does not wait for the local ones
```

Models that do not fit on a card together wait for each other. The agent can hand a side task to a declared model by name, and `lt stats` shows what each of them did. `lt models probe` measures speed, tool use, vision and context window.

```bash
lt swarm "how does the scheduler decide who goes first?"
lt swarm --models quick,big --judge big "find the bug in the retry loop"
lt swarm --edit --check "go test ./..." "fix the failing test"    # experimental
```

`lt swarm` is read-only: every model answers, a judge picks the best answer. With `--edit` each model works in a git worktree of its own, results that fail `--check` are out, and you are asked before the winner's changes reach your folder.

### Unattended runs

`lt ci` never asks. It can only read unless you add `--write` (change files here) or `--allow-exec` (also run commands); commands that look dangerous are refused even then.

```bash
lt ci "List the exported functions without a doc comment"
lt ci --write --check "go test ./..." "Fix the failing tests"
(echo "Review this change:"; git diff main) | lt ci -
```

`lt git-hook install` puts such a command into a git hook without touching the rest of the hook, and `lt git-hook remove` takes it out again.

`lt ritual` runs a prompt on a schedule in a fixed folder, read-only unless you add `--write`:

```bash
lt ritual add standup --at "weekdays 08:30" --dir ~/work/app "What changed in this repository since yesterday?"
lt ritual run standup     # try it now
lt ritual install         # prints the one command that lets your system's scheduler call lt
lt ritual log standup
```

Times: `every 30m`, `daily 07:30`, `weekdays 07:30`, `weekly mon 09:00`, `monthly 1 09:00`.

`lt bg` (experimental) does the work while you do something else. A job starts from your last commit in a git worktree of its own. It never merges or pushes, that is up to you:

```bash
lt bg start "fix the failing test" --check "go test ./..."
lt bg list
lt bg show 20261229      # the first characters of an id are enough
lt bg merge 20261229
```

`--allow-exec` lets the agent run shell commands, and those are not confined to the worktree or the folder.

### Without a network

`lt` itself needs no network with a local model. To set up a computer that has none, fill a USB stick on one that does:

```bash
lt pack make /media/stick/lt-pack --model gemma4:12b --add OllamaSetup.exe
```

On the other computer install Ollama from the stick, then run `lt pack install` there. It checks every file, gives the model to Ollama and saves the config. The tools `web_search` and `web_fetch` do need a network; without one they fail and the agent goes on.

### In an editor

`lt acp` (experimental) speaks the [Agent Client Protocol](https://agentclientprotocol.com). In Zed, for example:

```json
{ "agent_servers": { "LlamaTerm": { "command": "lt", "args": ["acp"] } } }
```

The editor shows what the agent does and asks you before it changes files or runs commands.

### Hooks

Hooks are your own commands, run before and after the agent's tool calls. They are read only from your config folder (`hooks.yaml` next to `config.yaml`), never from a project:

```yaml
pre_tool:
  - name: no-secrets
    tools: [write_file, edit_file, run_command]   # empty = every tool; globs work
    command: ["python", "/home/me/bin/guard.py"]
post_tool:
  - name: vet
    tools: [edit_file, write_file]
    command: ["go", "vet", "./..."]
    timeout_seconds: 30                           # default 10
```

The call arrives as JSON on stdin. A `pre_tool` hook that exits with 2 blocks the call and its stderr is the reason; a hook that breaks blocks too, unless it has `on_error: allow`. What a `post_tool` hook prints is added to the tool's result. A hook that guards files should name `run_command` as well, because a shell command can write any file.

### Tools in chat

`lt chat --agent` is an interactive REPL where each turn can use tools, with context preserved across turns:

```bash
lt chat --agent              # read/write files, run commands, fetch URLs
lt chat --agent --yes        # skip confirmations
lt chat --agent --mcp fs     # also mount an MCP server's tools
```

In the chat, `/plan` turns plan mode on, `/plan run` carries the plan out, `/plan off` leaves it, and `/undo` restores an earlier state.

### Sessions

Sessions keep context across separate invocations — pass `--session <name>` to `ask` or `agent`:

```bash
lt ask --session debug "what does errno 13 mean?"
lt ask --session debug "and how do I fix it?"   # remembers the above
lt session list
```

`lt export lora` turns saved sessions and chats into a training set for a model of your own, with common secrets removed. [docs/personal-model.md](docs/personal-model.md) goes from there to a model `lt` can use.

### Shell completion widget

Bind a key (Ctrl-G) that rewrites your current command line into a shell command via AI:

```bash
# zsh (~/.zshrc)
source <(lt widget zsh)
# bash (~/.bashrc)
source <(lt widget bash)
# fish
lt widget fish | source
```

Then type a partial command or a description and press **Ctrl-G**:

```
$ list pdfs changed this week<Ctrl-G>
$ find . -name "*.pdf" -mtime -7
```

### Inline context with `@`

Reference files and URLs directly in a prompt; they're fetched and inlined:

```bash
lt ask "summarize @README.md and compare to @https://example.com/spec"
```

Use `\@` to write a literal `@`.

### Retrieval (RAG)

Index local files, directories, or URLs and use them as context:

```bash
lt rag add ./docs --index handbook
lt rag search "how do I configure the proxy" --index handbook
lt ask --rag handbook "what's the retry policy?"   # inlines top matches
lt agent --rag handbook "update the proxy docs"     # exposes a rag_search tool
```

Embeddings use the model set by `embedding_model` (default `nomic-embed-text`). The store is a pure-Go, CGO-free flat file.

### Structured output

Force JSON output matching a schema (with an automatic prompt-based fallback for models lacking native support):

```bash
lt ask --schema person.json "Jane Doe is 31 and lives in Berlin"
```

### Vision

Attach images to a prompt for vision-capable models:

```bash
lt ask --image diagram.png "explain this architecture"
lt ask --image https://example.com/chart.png "what trend does this show?"
```

### MCP servers

Connect to [Model Context Protocol](https://modelcontextprotocol.io) servers and expose their tools to the agent. Configure them in `~/.config/lt/mcp.yaml`:

```yaml
servers:
  filesystem:
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/path"]
```

```bash
lt mcp list
lt mcp tools filesystem
lt agent --mcp filesystem "organize my notes directory"
```

## More Examples

```bash
# Interactive chat with memory
lt chat

# Analyze a file
lt explain main.go
lt explain config.yaml "What does this configure?"

# Debug errors
lt fix "Error: module not found"
npm run build 2>&1 | lt fix
```

## Development

```bash
# Download dependencies
make deps

# Build
make build

# Run tests
make test

# Run
./bin/lt ask "Hello"
```

## License

MIT License
