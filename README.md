# LlamaTerm

<img src="docs/brand/sizes/badge-512.png" width="220" alt="LlamaTerm logo: a calm llama behind frosted glass at dusk">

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

Download a ready-made binary for Windows, macOS or Linux from the [releases page](https://github.com/adammpkins/llama-terminal-completion/releases), unpack it and put its `bin` folder on your `PATH` (in 2.3.0 and earlier, `lt` is at the top instead). Keep the `share` folder next to `bin`: it holds the icon that some terminals show for `lt`. Or build it:

```bash
# Quick install: needs git, make and Go 1.25 or later
curl -sSL https://raw.githubusercontent.com/adammpkins/llama-terminal-completion/main/install.sh | bash

# Or build from source
git clone https://github.com/adammpkins/llama-terminal-completion.git
cd llama-terminal-completion
make install
```

The quick install builds the `main` branch and installs to `/usr/local/bin` (set `INSTALL_DIR` to change it), so `lt version` shows `dev`. `make install` copies `lt` to `$GOBIN`, or `~/go/bin`. Both put the icon in the `share` folder next to that `bin` folder. Release files and `checksums.txt` are on the releases page.

### First run

```bash
lt setup     # finds a model server or helps install Ollama, downloads a model that fits this computer
lt doctor    # checks the config, the server, the model, tool calls and the context window
```

`lt setup` says what each step does and asks before it does it. Without a terminal it only reports what it found. It also says when the model's context window is too small for the agent, and on Windows it suggests WSL2 once.

### Shell Completion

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

### Usage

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

`ask` and `fix` take an argument and piped input together. The argument comes first, then a blank line and the piped text:

```bash
git diff | lt ask "What changed here?"
```

`lt agent` and `lt cmd` read piped input as the task only when there is no argument; with one, standard input answers their questions. A script that runs `lt ask "..."` with an open standard input it never writes to should add `</dev/null`, or `lt` waits for that input.

### Configuration

LlamaTerm works out of the box with [Ollama](https://ollama.ai) running on localhost.

For other providers, configure via:

1. **Config file** (`config.yaml` in the config folder, see below):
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
```

Every setting has an `LT_` variable (`LT_MAX_TOKENS`, `LT_SHELL` and so on). `OPENAI_API_KEY`, `OPENAI_BASE_URL` and `OPENAI_MODEL` work too. `models:` and `gpus:` can only be set in the file. `LT_WHISPER_MODEL` names the model for `lt listen`, and `lt pack` follows `OLLAMA_MODELS`.

If your key already lives in a variable of another name, put `api_key_env: MY_KEY` in the file instead of `api_key`. Only `LT_API_KEY` and `--api-key` win over it, and `OPENAI_API_KEY` is not used then.

3. **CLI flags**:
```bash
lt --base-url https://api.openai.com/v1 --model gpt-4o ask "Hello"
```

Flags win over environment variables, which win over the config file.

The config folder is:

| System | Folder |
|--------|--------|
| Linux | `~/.config/lt` (or `$XDG_CONFIG_HOME/lt`) |
| macOS | `~/Library/Application Support/lt` |
| Windows | `%AppData%\lt` |

`lt config init` creates `config.yaml` there, and `lt config path` prints where it is. `lt` also reads `~/.config/lt/config.yaml` on macOS and Windows when the folder above has none. It never reads a config file from the current folder. `lt --config <file>` uses that file instead, for one command; a file that is missing is an error, except for the commands that create one (`lt setup`, `lt config init`, `lt pack install`). Background jobs use the same file. `lt ritual install` does not remember it: scheduled rituals read the default config.

The config folder also holds `mcp.yaml`, `hooks.yaml`, `roles/`, saved plans, sessions, chat history, RAG indexes, the agent's audit log (`agent-audit.jsonl`), project notes (`memory/`), measured model profiles, rituals and the records of background jobs. The worktrees of background jobs are in your cache folder, under `lt/worktrees`.

Every setting, with its default, is in [config.example.yaml](config.example.yaml).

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
| `lt conjure <name>` | Make a small command that does not exist yet (experimental) |
| `lt listen` | Speak instead of typing, transcribed on this computer (experimental) |
| `lt acp` | Serve the agent to an editor that speaks the Agent Client Protocol (experimental) |
| `lt plan list\|show <name\|last>` | Saved plans from `lt agent --plan` |
| `lt undo [restore <n\|last>]` | List and restore the states before agent turns |
| `lt stats` | Tokens, time and tool calls of past agent runs (`--days`, `--json`) |
| `lt explain <file>` | Explain code or file contents |
| `lt fix <error>` | Get help fixing an error |
| `lt role list\|show\|add\|tune` | Manage roles (system-prompt presets), learn from past mistakes |
| `lt session list\|show\|rm` | Manage named sessions (persistent context) |
| `lt export lora` | Saved conversations as a training set |
| `lt rag add\|list\|search\|rm` | Build and query embeddings-backed indexes |
| `lt mcp list\|tools <server>` | List configured MCP servers and their tools |
| `lt complete <buffer>` | Complete a command line into a shell command |
| `lt widget bash\|zsh\|fish` | Print a Ctrl-G command-line completion keybinding |
| `lt config show\|path\|init` | Show the settings, print the file's path, or create the file |
| `lt history list\|show <id>\|delete <id>\|clear` | Manage saved chat conversations |
| `lt completion bash\|zsh\|fish\|powershell` | Print a tab-completion script |
| `lt version` | Show the version, API address and model (`lt --version`: version only) |

### Command Flags

```
Global:
  --base-url    API base URL
  --api-key     API key
  -m, --model   Model to use
  -r, --role    Use a named role (see Roles for where it applies)
  --no-stream   Disable streaming output
  --max-tokens  Limit for one answer, thinking included (default 8192)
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
  --max-iterations  Maximum model round-trips (default 0, no limit)
  --allow-outside   Allow file access outside the working directory
  --tools           Restrict to a comma-separated subset of tools
  --mcp             Mount tools from configured MCP servers
  --rag             Expose a rag_search tool backed by an index
  --session         Reuse and extend a named session for context

lt chat:
  --agent           Enable tools in chat
  -R, --resume      Resume a previous conversation
  --session         Reuse and extend a named session for context
  -y, --yes, --max-iterations, --allow-outside, --mcp, --rag
                    As for lt agent; they need --agent

lt rag:
  --index       Index to add to or search (add, search; default "default")
  -k, --top     Number of search results (search; default 5)

lt stats:
  --days        Only count the last N days (default: everything)
  --json        Print JSON

lt ci:
  --write           Let the agent change files in this folder
  --allow-exec      Let it change files and run shell commands
  --check           Command that must exit with 0 afterwards
  --retries         How often a failing check goes back (default 2)
  --timeout         Time limit for everything, 0 for none (default 30m)
  --json            One JSON object per line
  --max-iterations, --mcp   As for lt agent

lt swarm:
  --models          Models to ask, by their names in the config (default: all)
  --judge           Model that picks the best answer (default: the default model)
  --no-judge        Print every answer
  --json            Print one JSON object

lt setup:  -y, --yes   Accept the preselected answers (never installs Ollama)
lt doctor: --json      Print the results as JSON
lt models: --json; probe --tries N (1 to 20, default 5)
lt bg:     start --check --allow-exec --wait; merge and drop -y
lt git-hook install:  --run (required) --blocking --force
lt ritual: add --at (required) --dir --write --force; install --every (minutes, default 10); log --raw
lt memory: add --kind decision|fact|task|session|fix; list --json; clear -y
lt undo:   --session (checkpoints of a run with that session)
lt role tune:  --days (default 30, 0 = all) --yes --undo
lt export lora:  -o --session --keep-tools --force --dry-run
lt pack:   make --model --add --models-dir; install --models-dir -y
lt listen: --seconds (default 15) --file --language --model-file --device --ask --agent -y
```

### Chat

`lt chat` is a full-screen chat in a terminal. The answer appears while it is written. Conversations are saved when you leave.

| Input | Effect |
|-------|--------|
| Ctrl+K | Open the list of commands; type to filter it |
| Ctrl+J | Start a new line in your message |
| `/new`, `/clear` | Start a new conversation, or clear this one |
| `/history`, Ctrl+H | Open a saved conversation |
| `/model`, Ctrl+O | Switch model |
| `/llama` | Show the llama |
| `/help` | List the commands and keys |
| Esc, Ctrl+C | Stop the answer that is being written; otherwise leave |
| `exit`, `quit`, `q` | Leave |

**Look.** The chats follow your terminal: a dark or a light theme, and as many colours as it has, down to 16 or none (`NO_COLOR`). On terminals that show pictures (kitty, Ghostty, WezTerm, iTerm2, and Sixel terminals such as Windows Terminal) the llama mark greets you; elsewhere it is the llama in text. Little moves, and nothing when the chat is idle. The `ui` section of the config changes this:

```yaml
ui:
  theme: auto    # auto | dark | light
  motion: auto   # auto | on | off; auto follows the system's "reduce motion" setting
  images: auto   # auto | off
  notify: true   # tell the terminal when an answer is ready while you look elsewhere
```

The variables are `LT_UI_THEME`, `LT_UI_MOTION`, `LT_UI_IMAGES` and `LT_UI_NOTIFY`.

When the output is not a terminal, `lt chat` is a plain line-by-line chat with `/clear`, `/save`, `/help` and `exit`.

### Roles

Roles are named system prompts, chosen with `-r`/`--role` or the `default_role` setting:

```bash
lt -r code-reviewer ask "review @main.go"
git diff | lt -r commit-message ask "write a commit message"
lt role add sql "You are a senior SQL expert. Answer with portable SQL."
```

A role's prompt is used by `ask`, `agent`, `chat --agent` and the plain (non-terminal) chat. `cmd`, `quick`, `copy`, `explain`, `fix`, `complete` and the full-screen chat keep their own prompts. A role's `model` applies to every command. Its `temperature` applies wherever the temperature setting does.

Built-in roles: `shell`, `code-reviewer`, `commit-message`. Your own roles are YAML files in `roles/` in the config folder, with `name`, `system` and optionally `model`, `temperature` and `tools`. They replace built-ins of the same name. `tools` limits what the agent may use with that role, in every kind of agent run. Names can be patterns such as `mcp__*`, an empty list (`tools: []`) means no tools, and no list means no limit. It only takes tools away: it never adds one that the run would not have, and with `lt agent --tools` a tool must be in both lists.

`lt role tune sql` looks for mistakes that keep happening in the agent's audit log and proposes sentences for the role that prevent them. You see the change as a diff and confirm it; `lt role tune sql --undo` takes it out again.

### Agent (tool use)

`lt agent` runs a loop where the model can read, search and write files, run shell commands, search the web and fetch URLs:

```bash
lt agent "create hello.txt with 'hi', then read it back"
lt agent --yes "list the Go files under internal and summarize them"
lt do --tools read_file,run_command "find and explain the failing test"
```

The built-in tools are `read_file`, `list_dir`, `grep`, `glob`, `todo_write`, `write_file`, `edit_file`, `run_command`, `web_fetch` and `web_search`, plus `delegate_task` for subagents, `rag_search` with `--rag`, and `remember` and `recall` for project notes. `grep` and `glob` leave out files that git ignores unless the model asks for them. Long files are read in parts, long command output is shortened in the middle, and a command is stopped after 2 minutes unless the model asks for more (10 at most).

Writing files and running commands ask first, and a dangerous-looking command gets a warning. `--yes`, or `confirm_commands: false`, skips both. File tools stay inside the working directory unless you pass `--allow-outside`; shell commands are not confined. Every tool call is recorded in `agent-audit.jsonl` in the config folder.

> **Tool calling needs an endpoint and a model that support function calling** (for example `qwen3.5` or `gpt-oss` in Ollama, or OpenAI). If no tool is called, `lt` warns you that the model may only be describing what it would do.

**Part of a change.** Asked about a write or an edit in `lt agent` or an agent chat, answer `r` to go through it hunk by hunk: `y` keeps one, `n` refuses it, `a` keeps all the rest, `q` refuses everything. The agent learns what you refused.

**Plan first.** With `--plan` the agent only has read-only tools and its answer is saved as a plan:

```bash
lt agent --plan "add a --json flag to the list command"
lt plan show last
lt agent --from-plan last
```

**Undo.** The state before a turn's first change is kept: `lt undo` lists the checkpoints, `lt undo restore last` goes back. Your branch, HEAD and index are never touched. Files that git ignores are not saved. For a run with `--session <name>`, say so here too: `lt undo --session <name>`. `lt undo` tells you when other sessions have checkpoints in this folder.

**Context.** Inside a git repository the agent starts with a map of the most used definitions, sized to the model's window. It covers Go, Python, JavaScript, TypeScript, Java, C, C++, Rust, PHP and Ruby. Long conversations are compacted before they overflow. If your server does not report its window, set `context_window` in the config (or `LT_CONTEXT_WINDOW`). `repo_map: false` turns the map off.

**Subagents.** The model can hand a side task to a subagent with its own fresh context, which reports back only its answer. `subagents: false` turns this off.

**Memory.** The agent keeps notes about a project (decisions, facts, open tasks, fixes) and sees the relevant ones at the start of the next run. They are plain files in your config folder, never in the repository. The agent writes and reads them with its `remember` and `recall` tools. `lt memory` lists them, `lt memory add "We use tabs"` adds one, `lt memory search tabs` finds it, `lt memory forget <id>` removes one, `memory: false` turns them off.

**Web search** needs no key. Your queries go to the first service that answers: TinyFish, Tavily (only if `TAVILY_API_KEY` is set), Bing, a public SearXNG server, then Wikipedia. Set `LT_SEARCH_URL` to use only your own SearXNG server, or `LT_SEARCH_DISABLE_BING=1` to leave Bing out.

**Exit codes** of `lt agent`:

| Code | Meaning |
|------|---------|
| 0 | The run finished |
| 1 | Any other error, including an unreachable server or a bad config |
| 3 | The model kept producing broken tool calls and fell back to a plain answer |
| 4 | The model kept calling a tool that does not exist |
| 5 | The context overflowed, or the answer was cut off, and compaction could not fix it |
| 6 | The model repeated the same call, or hit the iteration limit |

`lt ci` uses the same codes, and 1 also for a failed check or a timeout. `lt doctor` exits with 1 when a check fails.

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
lt swarm --no-judge "summarize the TODO comments"
```

`lt swarm` is read-only: every model answers, and a judge (the default model, or `--judge`) picks the best answer. `--no-judge` prints every answer and `--json` prints one JSON object. Entries under `models:` take `name`, `model`, `base_url`, `api_key_env`, `gpu`, `vram_gb`, `max_parallel`, `context_window` and `good_for`; see [config.example.yaml](config.example.yaml).

### Unattended runs

`lt ci` never asks. It can only read unless you add `--write` (change files here) or `--allow-exec` (also run commands); commands that look dangerous are refused even then.

```bash
lt ci "List the exported functions without a doc comment"
lt ci --write --check "go test ./..." "Fix the failing tests"
(echo "Review this change:"; git diff main) | lt ci -
```

`--check` runs a command after the agent is done; with `--write` a failing check goes back to the agent, up to `--retries` times (default 2). `--timeout` limits the whole run (default 30m), `--json` prints one JSON object per line, and `--mcp` needs `--allow-exec`. Exit codes: 0 success, 1 error, failed check or timeout, 3 to 6 as for `lt agent`.

`lt git-hook install` puts such a command into a git hook without touching the rest of the hook, and `lt git-hook remove` takes it out again:

```bash
lt git-hook install pre-push --run 'ci --check "go vet ./..." "Look for leftover debug output"' --blocking
lt git-hook list
```

`lt ritual` runs a prompt on a schedule in a fixed folder, read-only unless you add `--write`:

```bash
lt ritual add standup --at "weekdays 08:30" --dir ~/work/app "What changed in this repository since yesterday?"
lt ritual run standup     # try it now
lt ritual install         # prints the one command that lets your system's scheduler call lt
lt ritual log standup
lt ritual disable standup   # also: enable, remove, list
```

Times: `every 30m`, `daily 07:30`, `weekdays 07:30`, `weekly mon 09:00`, `monthly 1 09:00`.

`lt bg` (experimental) does the work while you do something else. A job starts from your last commit in a git worktree of its own. It never merges or pushes, that is up to you:

```bash
lt bg start "fix the failing test" --check "go test ./..."
lt bg list
lt bg show <id>           # the first characters of an id are enough
lt bg merge <id>
```

`--allow-exec` lets the agent run shell commands, and those are not confined to the worktree or the folder. `lt bg log <id>` shows what a job did, `lt bg stop <id>` stops it, `lt bg drop <id>` throws its changes away, and `lt bg start --wait` stays until the job is done. If a job changed the tests that its own `--check` runs, `lt bg` says so: read those first, because a check can also be passed by weakening the tests.

### Commands that do not exist yet

`lt conjure` (experimental) makes the small command you wish you had:

```bash
lt conjure slug "turn each line into a web address part: Crème Brûlée -> creme-brulee"
echo "Hello World" | lt conjure run slug
```

Your model writes the command twice, `lt` tries both versions on several inputs, and shows you what comes out. Where the two disagree you are asked to look closely, and `lt` asks which one is right before it saves. Answer `y` to keep the command, type a number to correct one result, or `t` to say what is wrong. The results you approve stay with the command as its examples: `lt conjure fix slug "keep dots"` shows you every one of them that a change affects.

Show it the real thing if you can. The command is then made for the text you have, and the first result you check is the one for that text:

```bash
lt conjure errors "count the errors per component" < app.log   # a pipe works too
lt conjure artists "listening time per artist" --sample music.json
```

In PowerShell, use `--sample` or a pipe (`Get-Content app.log | lt conjure ...`). When your wish is about a file in the current folder, `lt` offers it as a sample and asks first. The first lines of a sample (at most 2,000 bytes) go to the model you use, and for a table also the names of the columns and the shapes of their values, such as `9.9` for a number. Results for your own text can go there too when a version has to be corrected. The sample is not saved with the command. Without one, `lt` tells you what it takes for granted about your text, and you can correct it.

From then on the command runs at once, without a model and without a network. It gets text and the files you name, and answers with text.

Some wishes need more than that: the command has to find things by itself. Then `lt` shows you what it would look at, and asks before anything is read:

```
> lt conjure memhogs "the five running programs that use the most memory"

memhogs has to look at this, every time it runs:
  runs     tasklist /FO CSV /NH
    from:  C:\WINDOWS\system32\tasklist.exe
    why:   List running processes and memory usage as CSV.
lt holds it to this: nothing else, no network, and no change to any file.
While lt makes it, your model (localhost:11434) sees a few file names, the first lines of what it finds, and results that have to be corrected.
Allow this? [y/N]
```

- **Folders** are approved one by one, with patterns for the files (`appmanifest_*.acf`), and either for names, sizes and dates only or for the text too. Type `f` to choose other folders. Links that lead out of a folder are not followed. Places for keys and passwords, such as `.ssh`, `.env` files and browser logins, cannot be approved, and hidden files are left out unless a pattern names them.
- **Programs** are approved word for word. The command cannot change an argument or add one. Shells, interpreters, programs that use the network and known ways to change something are refused. `lt` knows a list of programs that only look, such as `tasklist`, `ps` and `git log`. A recipe from someone else may name only those. In a command of your own you can allow another one, and `lt` then says that it does not know it: it runs with your rights, so say yes only if you know it. No program gets the variables whose names look like keys or passwords.
- **The network** is closed to the command itself, and `lt` refuses programs that it knows to use it.
- **The model** sees a few file names, the first lines of what is found, and results that have to be corrected, while the command is being made. `lt` says so before you answer. Afterwards the command runs without a model.
- Your yes counts for this computer and for exactly this. It is not part of the recipe. Whoever adds your recipe is asked on their own computer. If a command later wants to look at something else, `lt` asks you again. `lt conjure allow memhogs` lets you choose again. In a script, a command that you have not allowed fails.

A command that looks around cannot also write files.

A command can also write files, if that is what you ask for:

```bash
lt conjure splitcsv "split a CSV into one file per value of a column, next to it"
lt conjure run splitcsv orders.csv city
lt conjure undo                              # take the last change back
lt conjure undo --list                       # what can be taken back
```

`lt` says so before it builds such a command, and tries it only on samples in memory. If it says that the command will only print, and you want the file itself changed, stop and ask again with "in place". When you run it, it works on a copy in memory too. Then `lt` shows every change and asks `Write this? [y/N]`. It writes all of the files or none of them, and only if they are still as they were when you were asked. A script has nobody to ask, so there the command changes nothing and fails, unless you approve in advance: `lt conjure run --yes splitcsv orders.csv city`. With `--yes` a name that leads through a linked folder is refused; without it, `lt` shows you the real place.

- It may change files that you name, and make new files next to them or in a folder that you name. A file that is there and that you did not name is never replaced. Nothing is deleted or renamed, and no folder is made.
- It makes no hidden files, and no scripts or shortcuts for Windows, unless you name them yourself. It writes nothing in `.git` or in `lt`'s own folder, and never to a file that is itself a link.
- Files must be UTF-8 text. Line endings, a byte order mark and the permissions stay, and a file that ended with a line break still does. So a command cannot change Windows line endings to Unix ones.
- `undo` keeps the old text of the last 20 changes (at most 256 MB) in your config folder, readable only by you. It refuses when a file was changed again since.

You do not need a new command for what a good program already does. So `lt` first checks for a typing mistake, for a program you have, and for a package (winget, Homebrew or apt). It shows how to install that package, and leaves the installing to you. Where the system cannot say which package has a command (apt without `command-not-found`, or an older Homebrew), `lt` says that only the name of a package matches.

To type just `slug`, and to be asked "Make it with `lt`?" when a command does not exist, add one line to your shell's start file:

```bash
eval "$(lt conjure hook bash)"                               # ~/.bashrc
eval "$(lt conjure hook zsh)"                                # ~/.zshrc
lt conjure hook fish | source                                # config.fish
lt conjure hook powershell | Out-String | Invoke-Expression  # PowerShell $PROFILE
```

The question is asked only where you can see it and answer it: not in a script, in `$(...)`, in a pipeline or with errors thrown away. A few things differ between shells:

- bash, zsh and fish still call the "command not found" handler you had before, such as Ubuntu's package hint, for what `lt` has nothing to say about. PowerShell's is replaced.
- In fish each conjured command becomes a function. The first run right after making one still ends with status 127.
- In PowerShell a `--` among the arguments is dropped, as it is for PowerShell's own commands, and a script file finds the conjured commands only if it runs in a session that has the hook.

cmd.exe, shell scripts, editors, make and other programs do not use a hook. `lt conjure link` puts a launcher for each conjured command in one folder and prints where it is. Add that folder to your PATH. Commands you make later get a launcher by themselves; run `lt conjure link` again after you install a newer `lt`. On Windows a launcher is `lt` itself under the command's name (a hard link, or a copy on another disk), not a `.cmd` file, so that cmd.exe cannot read your arguments as more commands.

`lt conjure show slug > slug.yaml` writes the recipe: what the command does and its examples, without the code. Someone else builds it with their own model, and the examples decide whether that worked: `lt conjure add slug.yaml`. It tells you first if the command writes files, and asks what it may look at.

There is also a public shelf of recipes, one file per command in the [lt-commands](https://github.com/adammpkins/lt-commands) repository. `lt conjure search csv` looks through it; `lt conjure add csvsum` fetches a recipe by its name, shows it, and asks before anything is built. When you make a command whose name is already on the shelf, `lt` offers that recipe instead of starting from scratch; if the shelf cannot be reached, nothing changes. To put a recipe there, `lt conjure share slug` prints it with a warning to read the examples first — they can hold private data — and a link where to paste it. It sends nothing. After you make a new command, `lt` also asks whether you want to submit it: it shows you the recipe, and after a second yes it opens GitHub with the recipe filled in, where you send it yourself. The shelf is set with `conjure_registry` in the config (`LT_CONJURE_REGISTRY`); `off` never contacts it.

Check the results with care: a command can be right on every example and still wrong on something nobody tried.

Small models do worse at this. When yours seems to struggle (a use fails, or the two versions differ on four or more inputs, or it cannot make your corrections fit) `lt` says so and tells you how to try another one, with `lt -m <model> conjure ...`. It cannot tell you that one result is wrong: a model can be sure and mistaken.

### Without a network

`lt` itself needs no network with a local model. To set up a computer that has none, fill a USB stick on one that does:

```bash
lt pack make /media/stick/lt-pack --model gemma4:12b --add OllamaSetup.exe
```

On the other computer install Ollama from the stick, then run `lt pack install` there. It checks every file, gives the model to Ollama and saves the config. The tools `web_search` and `web_fetch` do need a network; without one they fail and the agent goes on.

### Speak instead of typing

`lt listen` (experimental) records from the microphone, transcribes on this computer with [whisper.cpp](https://github.com/ggml-org/whisper.cpp) and prints the text. It needs `whisper-cli`, a ggml model file and a recorder (`ffmpeg`, `sox` or `arecord`).

```bash
export LT_WHISPER_MODEL=~/models/ggml-base.en.bin
lt listen --seconds 30     # print what you said
lt listen --ask            # send it as a question
lt listen --agent          # send it to the agent as a task
```

It asks before it sends, unless you pass `--yes`. On Windows with ffmpeg, name the microphone with `--device`.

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

The call arrives as JSON on stdin. A `pre_tool` hook that exits with 2 blocks the call and its stderr is the reason; a hook that breaks blocks too, unless it has `on_error: allow`. What a `post_tool` hook prints is added to the tool's result. A hook that guards files should name `run_command` as well, because a shell command can write any file. An unknown key or a broken `hooks.yaml` stops the run.

### Tools in chat

`lt chat --agent` is a chat where each turn can use tools, with context kept across turns:

```bash
lt chat --agent              # read/write files, run commands, fetch URLs
lt chat --agent --resume     # go on with a saved chat
lt chat --agent --yes        # skip confirmations
lt chat --agent --mcp fs     # also mount the MCP server named fs
```

In the chat, `/plan` turns plan mode on, `/plan run` carries the plan out, `/plan off` leaves it, and `/undo` lists the checkpoints (restore with `lt undo restore`). `exit` or `quit` leaves. In the full-screen view, `y` approves a tool call, `r` reviews a change piece by piece, `n` or Esc declines it, PgUp/PgDn scroll. While the agent works, Esc or Ctrl+C stops it and what it did so far stays in the chat; Ctrl+C at the prompt quits. `/clear` starts over, `/tools` lists the tools and `/help` the commands and keys; Ctrl+K opens the same commands as a list you can filter.

The top line shows how full the model's context window is. Each tool call has a mark for its state: `○` running, `●` done, `✗` failed, `⊘` declined. A picture you name with `@` (`what is in @shot.png`), or that the agent reads, is shown in the conversation on terminals that show pictures. The model itself still gets only text.

### Sessions

Every chat is saved by itself: go on with one through `lt chat --resume` or `lt chat --agent --resume`, see them with `lt history list`, and delete them with `lt history delete <id>` or `lt history clear`. An agent chat includes what its tools read.

Sessions keep context across separate runs. Pass `--session <name>` to `ask`, `agent` or `chat`:

```bash
lt ask --session debug "what does errno 13 mean?"
lt ask --session debug "and how do I fix it?"   # remembers the above
lt session list
lt session show debug
lt session rm debug
```

`lt export lora` turns saved sessions and chats into a training set for a model of your own, with common secrets replaced by `[redacted]` (not every one, so read the file). [docs/personal-model.md](docs/personal-model.md) goes from there to a model `lt` can use.

### Shell completion widget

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

```
$ list pdfs changed this week<Ctrl-G>
$ find . -name "*.pdf" -mtime -7
```

The widget uses `lt complete "<text>"`, which prints one command and nothing else.

### Inline context with `@`

Reference files and URLs directly in a prompt; they're fetched and inlined:

```bash
lt ask "summarize @README.md and compare to @https://example.com/spec"
```

This works in `ask`, `chat` and `agent`. A reference can be a file, a pattern such as `@*.go`, or a URL. Put a path with spaces in quotes: `@"my notes.txt"`. Each is cut at 32 KB, all together at 128 KB; `lt` tells you when something was cut or could not be read. Use `\@` to write a literal `@`.

Only what you type is searched for references. Piped text and spoken text are sent as they are, so an `@word` in a log cannot pull in a local file.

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

## Contributing

You can help without writing code: [try `lt` on your setup, measure your model or share a command](CONTRIBUTING.md#the-best-way-to-help). Small pull requests are welcome, first ones too. [CONTRIBUTING.md](CONTRIBUTING.md) shows how to build and test, and [good first issues](https://github.com/adammpkins/llama-terminal-completion/labels/good%20first%20issue) are a place to start.

## License

MIT License
