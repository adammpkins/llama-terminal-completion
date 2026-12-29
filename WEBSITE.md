# LlamaTerm Website Content

The documentation text of <https://adammpkins.github.io/llamaterm/>, for LlamaTerm 2.1.0. The website builds from `src/content/docs.md` in [adammpkins/llamaterm](https://github.com/adammpkins/llamaterm); the Documentation section below is the same text.

## About Section

### What is LlamaTerm?

LlamaTerm (`lt`) is an AI assistant for the terminal, a single Go binary. It answers questions, writes shell commands and runs an agent that works on your files, asking before it writes or runs anything.

It does not run a model itself. It talks to an OpenAI-compatible server: by default [Ollama](https://ollama.ai) on your own machine, with no account, API key or internet connection needed for the model. You can point it at a hosted service instead. Web search and `@url` use the internet.

---

## Documentation

### Installation

Download a ready-made `lt` binary for Windows, macOS or Linux from the [v2.1.0 release](https://github.com/adammpkins/llama-terminal-completion/releases/tag/v2.1.0), unpack it and put `lt` on your `PATH`. Builds are published for 64-bit Intel/AMD and ARM, with a [checksums.txt](https://github.com/adammpkins/llama-terminal-completion/releases/download/v2.1.0/checksums.txt) file of SHA-256 sums.

On Windows, in PowerShell (for ARM64, replace `amd64` with `arm64`):

```powershell
$r = "https://github.com/adammpkins/llama-terminal-completion/releases/download/v2.1.0"
Invoke-WebRequest "$r/llama-terminal-completion_2.1.0_windows_amd64.zip" -OutFile lt.zip
Expand-Archive lt.zip -DestinationPath lt
.\lt\lt.exe version
```

On macOS (for an Intel Mac, replace `arm64` with `amd64`):

```bash
r=https://github.com/adammpkins/llama-terminal-completion/releases/download/v2.1.0
curl -fsSL "$r/llama-terminal-completion_2.1.0_darwin_arm64.tar.gz" | tar -xzf - lt
./lt version
```

On Linux (for ARM64, replace `amd64` with `arm64`):

```bash
r=https://github.com/adammpkins/llama-terminal-completion/releases/download/v2.1.0
curl -fsSL "$r/llama-terminal-completion_2.1.0_linux_amd64.tar.gz" | tar -xzf - lt
./lt version
```

#### Build from source

Building needs Go 1.25 or later, git and make.

```bash
# Quick install: builds the main branch into /usr/local/bin
curl -sSL https://raw.githubusercontent.com/adammpkins/llama-terminal-completion/main/install.sh | bash

# Or build from source
git clone https://github.com/adammpkins/llama-terminal-completion.git
cd llama-terminal-completion
make install
```

A quick install reports `dev` as its version. Set `INSTALL_DIR` to install somewhere else. `make install` copies `lt` to `$GOBIN`, or `~/go/bin`.

### Getting started

LlamaTerm works out of the box with [Ollama](https://ollama.ai) running on localhost.

```bash
# Ask questions
lt ask "What is the difference between TCP and UDP?"

# Generate shell commands
lt cmd "find all .go files modified in the last week"

# Ask about a file
lt ask "What's wrong here? @error.log"

# Pipe an error into fix
cat error.log | lt fix
```

Piped input is read only when you give no question argument. `cat error.log | lt ask "What's wrong?"` sends the question alone and drops the log. To send both, put both in the pipe:

```bash
{ echo "What changed here?"; git diff; } | lt ask
```

In PowerShell: `"What changed here?", (git diff | Out-String) | lt ask`

More examples:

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

### Configuration

Configure other providers with a config file, environment variables or command-line flags.

#### Config file

The settings file is `config.yaml` in the config folder:

| System | Config folder |
|--------|---------------|
| Linux | `~/.config/lt` (or `$XDG_CONFIG_HOME/lt`) |
| macOS | `~/Library/Application Support/lt` |
| Windows | `%AppData%\lt` |

`lt config init` creates the file there, `lt config path` prints where it is and `lt config show` prints the current settings. On macOS and Windows, `~/.config/lt/config.yaml` is also read when the folder above has none. A `config.yaml` in the current folder is not read. The `--config` flag is listed in the help but has no effect in 2.1.0.

The config folder also holds `mcp.yaml`, your hooks file, `roles/`, saved plans, sessions, chat history, RAG indexes and the agent's audit log.

```yaml
base_url: https://api.openai.com/v1
model: gpt-4o-mini
api_key: sk-...
```

#### Settings

These are the settings and their defaults:

```yaml
base_url: http://localhost:11434/v1
model: llama3.2
api_key: ""

max_tokens: 1024
temperature: 0.7
stream: true
confirm_commands: true
# shell: /bin/bash  # default: $SHELL, else sh; on Windows Git Bash, else PowerShell

default_role: ""                # role applied when no --role is given
structured_output_mode: auto    # --schema: auto | native | prompt
embedding_model: nomic-embed-text

# Agent (lt agent, lt chat --agent)
context_window: 0     # tokens the server accepts; 0 = ask the server
agent_max_tokens: 0   # limit for one agent answer; 0 = pick one that fits the window
repo_map: true        # show the model a map of the git repository
subagents: true       # let the model hand side tasks to a subagent
```

#### Environment variables

```bash
export LT_BASE_URL=https://api.openai.com/v1
export LT_MODEL=gpt-4o-mini
export LT_API_KEY=sk-...
```

Every setting has an `LT_` variable (`LT_MAX_TOKENS`, `LT_SHELL` and so on). `OPENAI_API_KEY`, `OPENAI_BASE_URL` and `OPENAI_MODEL` work too.

#### Command-line flags

```bash
lt --base-url https://api.openai.com/v1 --model gpt-4o ask "Hello"
```

Flags win over environment variables, which win over the config file.

### Supported providers

LlamaTerm works with any OpenAI-compatible API.

| Provider | Base URL | Notes |
|----------|----------|-------|
| Ollama | `http://localhost:11434/v1` | Default, no API key needed |
| LM Studio | `http://localhost:1234/v1` | Local GUI-based |
| llama.cpp | `http://localhost:8080/v1` | llama.cpp server |
| OpenAI | `https://api.openai.com/v1` | Requires API key |
| Azure OpenAI | Custom | Requires configuration |

### Commands

| Command | Description |
|---------|-------------|
| `lt ask <question>` | Ask a question (`-c` to copy, `--image`, `--schema`, `--rag`) |
| `lt cmd <description>` | Generate a shell command |
| `lt quick <description>` | Generate and run immediately |
| `lt copy <question>` | Ask and copy to clipboard |
| `lt chat` | Interactive chat session (`--agent` for tools in chat) |
| `lt agent <task>` | Run a multi-step agentic task with tools (alias: `lt do`) |
| `lt plan list\|show <name\|last>` | Saved plans from `lt agent --plan` |
| `lt undo [restore <n\|last>]` | List and restore the states before agent turns |
| `lt stats` | Tokens, time and tool calls of past agent runs (`--days`, `--json`) |
| `lt explain <file>` | Explain code or file contents |
| `lt fix <error>` | Get help fixing an error |
| `lt role list\|show\|add` | Manage roles (system-prompt presets) |
| `lt session list\|show\|rm` | Manage named sessions (persistent context) |
| `lt rag add\|list\|search\|rm` | Build and query embeddings-backed indexes |
| `lt mcp list\|tools <server>` | List configured MCP servers and their tools |
| `lt complete <buffer>` | Complete a command line into a shell command |
| `lt widget bash\|zsh\|fish` | Print a Ctrl-G command-line completion keybinding |
| `lt config show\|path\|init` | Show the settings, print the file's path, or create the file |
| `lt history list\|delete <id>\|clear` | Manage saved chat conversations |
| `lt completion bash\|zsh\|fish\|powershell` | Print a tab-completion script |
| `lt version` | Show the version, API address and model (`lt --version`: version only) |

### Command flags

```text
Global:
  --base-url    API base URL
  --api-key     API key
  -m, --model   Model to use
  -r, --role    Use a named role (see Roles for where it applies)
  --no-stream   Disable streaming output
  --max-tokens  Maximum tokens to generate
  --temperature Temperature for generation
                (cmd and quick ignore both; complete ignores this one)

lt cmd:
  --dry-run     Show command without running
  -y, --yes     Run without confirmation, also a command flagged as dangerous

lt ask:
  -c, --copy    Copy the answer to the clipboard
  --image       Attach image file(s) or URL(s) for vision models
  --schema      Path to a JSON Schema; returns structured JSON output
  --rag         Augment the prompt with context from a RAG index
  --session     Reuse and extend a named session for context

lt agent:
  -y, --yes         Skip confirmation prompts for write/exec tools
  --plan            Investigate read-only and save a plan
  --from-plan       Carry out a saved plan (name or "last")
  --max-iterations  Maximum model round-trips (default 25, at most 40)
  --allow-outside   Allow file access outside the working directory
  --tools           Restrict to a comma-separated subset of tools
  --mcp             Mount tools from configured MCP servers
  --rag             Expose a rag_search tool backed by an index
  --session         Reuse and extend a named session for context

lt chat:
  --agent           Enable tools in chat
  -R, --resume      Resume a previous conversation (chat without --agent)
  --session         Reuse and extend a named session for context
  -y, --yes, --max-iterations, --allow-outside, --mcp, --rag
                    As for lt agent; they need --agent

lt rag:
  --index       Index to add to or search (add, search; default "default")
  -k, --top     Number of search results (search; default 5)

lt stats:
  --days        Only count the last N days (default: everything)
  --json        Print JSON
```

### Chat

`lt chat` is a full-screen chat in a terminal. Conversations are saved when you leave.

| Input | Effect |
|-------|--------|
| `/new`, `/clear` | Start a new conversation, or clear this one |
| `/history`, Ctrl+H | Open a saved conversation |
| `/model`, Ctrl+O | Switch model |
| `/help` | List the commands |
| `exit`, `quit`, `q`, Esc, Ctrl+C | Leave |

When the output is not a terminal, `lt chat` is a plain line-by-line chat with `/clear`, `/save`, `/help` and `exit`.

### Agent

`lt agent` runs a loop where the model can read, search and write files, run shell commands, search the web and fetch URLs:

```bash
lt agent "create hello.txt with 'hi', then read it back"
lt agent --yes "list the Go files under internal and summarize them"
lt do --tools read_file,run_command "find and explain the failing test"
```

The built-in tools are `read_file`, `list_dir`, `grep`, `glob`, `todo_write`, `write_file`, `edit_file`, `run_command`, `web_fetch` and `web_search`, plus `delegate_task` for subagents and `rag_search` with `--rag`.

Writing files and running commands ask first, and a dangerous-looking command gets a warning. `--yes`, or `confirm_commands: false`, skips both. File tools stay inside the working directory unless you pass `--allow-outside`; shell commands are not confined. Every tool call is recorded in `agent-audit.jsonl` in the config folder.

Tool calling needs an endpoint and a model that support function calling (for example `qwen3.5` or `gpt-oss` in Ollama, or OpenAI). If no tool is called, `lt` warns you that the model may only be describing what it would do.

#### Plan first

With `--plan` the agent only has read-only tools and its answer is saved as a plan:

```bash
lt agent --plan "add a --json flag to the list command"
lt plan show last
lt agent --from-plan last
```

#### Undo

The state before a turn's first change is kept: `lt undo` lists the checkpoints, `lt undo restore last` goes back. Your branch, HEAD and index are never touched. Files that git ignores are not saved. In 2.1.0, `lt undo` cannot reach checkpoints from runs started with `--session`.

#### Context and subagents

Inside a git repository the agent starts with a map of the most used definitions, sized to the model's window. It covers Go, Python, JavaScript, TypeScript, Java, C, C++, Rust, PHP and Ruby. Long conversations are compacted before they overflow. If your server does not report its window, set `context_window` in the config (or `LT_CONTEXT_WINDOW`). `repo_map: false` turns the map off. The nearest `AGENTS.md` is added to the agent's instructions.

The model can hand a side task to a subagent with its own fresh context, which reports back only its answer. `subagents: false` turns this off.

#### Web search

Web search needs no key. Your queries go to the first service that answers: TinyFish, Tavily (only if `TAVILY_API_KEY` is set), Bing, a public SearXNG server, then Wikipedia. Set `LT_SEARCH_URL` to use only your own SearXNG server, or `LT_SEARCH_DISABLE_BING=1` to leave Bing out.

#### Exit codes

`lt agent` never reports a failed run as success.

| Code | Meaning |
|------|---------|
| 0 | The run finished |
| 1 | Any other error, including an unreachable server or a bad config |
| 3 | The model kept producing broken tool calls and fell back to a plain answer |
| 4 | The model kept calling a tool that does not exist |
| 5 | The context overflowed, or the answer was cut off, and compaction could not fix it |
| 6 | The model repeated the same call, or hit the iteration limit |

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

The call arrives as JSON on stdin. A `pre_tool` hook that exits with 2 blocks the call and its stderr is the reason; a hook that breaks blocks too, unless it has `on_error: allow`. What a `post_tool` hook prints is added to the tool's result. A hook that guards files should name `run_command` as well, because a shell command can write any file. An unknown key or a broken `hooks.yaml` stops the run.

### Chat with tools

`lt chat --agent` is a chat where each turn can use tools, with context kept across turns:

```bash
lt chat --agent              # read/write files, run commands, fetch URLs
lt chat --agent --yes        # skip confirmations
lt chat --agent --mcp fs     # also mount the MCP server named fs
```

In the chat, `/plan` turns plan mode on, `/plan run` carries the plan out, `/plan off` leaves it, and `/undo` lists the checkpoints (restore with `lt undo restore`). `exit` or `quit` leaves. In the full-screen view, `y` approves a tool call, any other key declines it, PgUp/PgDn scroll and Ctrl+C quits. When the output is not a terminal there are also `/clear`, `/tools` and `/help`; the full-screen view sends those to the model.

### Roles

Roles are named system prompts, chosen with `-r`/`--role` or the `default_role` setting:

```bash
lt -r code-reviewer ask "review @main.go"
{ echo "write a commit message"; git diff; } | lt -r commit-message ask
lt role add sql "You are a senior SQL expert. Answer with portable SQL."
```

A role's prompt is used by `ask`, `agent`, `chat --agent` and the plain (non-terminal) chat. `cmd`, `quick`, `copy`, `explain`, `fix`, `complete` and the full-screen chat keep their own prompts. A role's `model` applies to every command. Its `temperature` applies wherever the temperature setting does.

Built-in roles: `shell`, `code-reviewer`, `commit-message`. Your own roles are YAML files in `roles/` in the config folder, with `name`, `system` and optionally `model`, `temperature` and `tools`. They replace built-ins of the same name. `tools` is shown by `lt role show` but does not limit the agent; use `lt agent --tools` for that.

### Sessions

Sessions keep context across separate runs. Pass `--session <name>` to `ask`, `agent` or `chat`:

```bash
lt ask --session debug "what does errno 13 mean?"
lt ask --session debug "and how do I fix it?"   # remembers the above
lt session list
lt session show debug
lt session rm debug
```

### Shell widget

Bind a key (Ctrl-G) that rewrites your current command line into a shell command. It works in zsh, bash and fish:

```bash
# zsh (~/.zshrc)
source <(lt widget zsh)
# bash (~/.bashrc)
source <(lt widget bash)
# fish
lt widget fish | source
```

Then type a partial command or a description and press **Ctrl-G**:

```text
$ list pdfs changed this week<Ctrl-G>
$ find . -name "*.pdf" -mtime -7
```

The widget uses `lt complete "<text>"`, which prints one command and nothing else.

### Shell completion

```bash
# Bash
lt completion bash > /usr/local/etc/bash_completion.d/lt

# Zsh (add to ~/.zshrc)
source <(lt completion zsh)

# Fish
lt completion fish > ~/.config/fish/completions/lt.fish

# PowerShell (add the line to your $PROFILE)
lt completion powershell | Out-String | Invoke-Expression
```

### Inline context

Reference files and URLs directly in a prompt with `@`; they are fetched and inlined.

```bash
lt ask "summarize @README.md and compare to @https://example.com/spec"
```

This works in `ask` and `agent`. A reference can be a file, a pattern such as `@*.go`, or a URL. Each is cut at 32 KB, all together at 128 KB. Use `\@` to write a literal `@`.

References are also expanded in piped text, so an `@word` in a piped log can pull in a local file of that name.

### Retrieval (RAG)

Index local files, directories or URLs and use them as context.

```bash
lt rag add ./docs --index handbook
lt rag search "how do I configure the proxy" --index handbook
lt ask --rag handbook "what's the retry policy?"    # inlines top matches
lt agent --rag handbook "update the proxy docs"     # exposes a rag_search tool
```

Embeddings use the model set by `embedding_model` (default `nomic-embed-text`). The store is a flat file in pure Go.

### Structured output

Force JSON output that matches a schema, with a prompt-based fallback for models without native support.

```bash
lt ask --schema person.json "Jane Doe is 31 and lives in Berlin"
```

### Vision

Attach images to a prompt for models that can see them.

```bash
lt ask --image diagram.png "explain this architecture"
lt ask --image https://example.com/chart.png "what trend does this show?"
```

### MCP servers

Connect to [Model Context Protocol](https://modelcontextprotocol.io) servers and expose their tools to the agent. Configure them in `mcp.yaml` in the config folder:

```yaml
servers:
  filesystem:
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/path"]
    env:                        # optional
      LOG_LEVEL: warn
  remote:
    transport: http             # default is stdio
    url: https://example.com/mcp
```

```bash
lt mcp list
lt mcp tools filesystem
lt agent --mcp filesystem "organize my notes directory"
```

### Development

```bash
make deps     # download dependencies
make build    # build
make test     # run tests
./bin/lt ask "Hello"
```

### License

LlamaTerm is released under the MIT License.
