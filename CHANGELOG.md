# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.6.1] - 2026-12-30

### Changed

- The agent has no step limit any more. It used to stop after 25 steps, also in the middle of good work. `--max-iterations` still sets a limit. Subagents and the workers of `lt swarm`, whose steps nobody watches, stop after 100.
- `lt` now also notices longer circles: it stops a model whose last 12 calls all ran before with the same results.

### Fixed

- `--max-iterations` was cut to 40 without a word. It now means the number you give.

## [2.6.0] - 2026-12-30

### Added

- `lt conjure` can make commands that look around by themselves, such as `lt conjure memhogs "the five running programs that use the most memory"`. `lt` shows which folders the command would look into and which programs it would run, word for word, and asks first. The command is then held to that by `lt`, not by the code that the model wrote.
  - Folders: only files that match the approved patterns, and names only or their text too. No links that lead out, and no places for keys and passwords.
  - Programs: only with the approved arguments. No shells or interpreters, no programs that use the network, and no known ways to change something. A recipe from someone else may name only programs that `lt` knows to just look.
  - Nothing reaches the network, and a command that looks around cannot write files.
- When the model guesses wrong places again and again, `lt` asks whether it may see the names of the files in the folders it probably means. Names only, and only after your yes.
- `lt conjure allow <name>` chooses again what a command may look at.
- Recipes can say what a command needs (`needs`). Approvals stay on your computer: whoever adds a recipe is asked.

### Fixed

- The agent stopped with `failure [truncated_context]` when a model needed more than 16,384 tokens to think and write one large file, even with plenty of room left. One answer may now use a quarter of the model's window, up to 65,536 tokens. `agent_max_tokens` still sets your own limit.
- The chat screen shows the reason for a failure and what to do about it, not only its code.

## [2.5.2] - 2026-12-30

### Added

- `lt conjure` can look at your real text while it makes a command, so that it does not have to guess what a column or a field is called. Pipe the text in, name a file with `--sample`, or say yes when lt offers a file of the current folder that your wish is about. It works with any text: tables, logs, JSON, settings, notes. The first result you check is the one for your own text. `lt conjure fix` takes a sample in the same way.
- Without a sample, lt tells you what the new command takes for granted about your text, and you can correct it before anything is written.

The first lines of a sample (at most 2,000 bytes) go to the model you use. For a table, so do the names of all columns and the shapes of their values, such as `9.9` for a number. Results for your own text can go there too when a version has to be corrected. The sample is not saved with the command, and made-up examples that repeat its longer values are left out. Read the examples before you share a recipe all the same.

### Fixed

- A conjured command that misses something it needs, such as a column, is now written to end with an error that names what is missing and what is there. Before, it could print nothing and look as if it had worked.
- `lt conjure run` says so when a command got text and printed nothing. The note goes to the terminal only, never into a pipe.
- An existing program is no longer suggested only because its name matches: your model has to agree that it does what you asked for.
- When lt cannot make a command because it would need more than text, it says why: a conjured command is code that later runs without anyone checking it, so it only gets its arguments, the text you pipe in and the files you name.

## [2.5.1] - 2026-12-30

### Added

- `api_key_env` in the config file names the variable that holds your API key, if you already have one under another name. `OPENAI_API_KEY` is not used then.
- After `lt conjure` saves a new command, it asks whether you want to submit it to the public shelf. It shows you the recipe first, and after a second yes it opens GitHub with the recipe filled in. You send it there yourself.

### Fixed

- When two versions of a conjured command disagree, `y` no longer accepts the first one's results unseen: lt asks which one is right, for each of them.
- A conjured command that got no text says so and shows how to pipe some in, and `lt conjure` in a pipeline says to make the command first.
- When the server wants an API key, the error says what to do: that no key is set and where to put one, or that the key was not accepted. If you have just set the variable, it reminds you to restart the terminal app.
- `lt conjure` more often notices when a command would need what another program, a website or an account keeps, such as your games or bookmarks. When it cannot make a command, it shows the `lt agent` line to try instead.

### Changed

- The agent's `grep` and `glob` leave out files that git ignores, so build output and other generated files no longer bury what matters. When nothing is found, they say that ignored files were not searched, and the model can include them. A file or folder that is named is searched even if it is ignored.

## [2.5.0] - 2026-12-30

### Added

- `lt conjure` (experimental) makes a small command that does not exist yet. The model writes it, you check a few results, and from then on it runs without a model. It handles text and the files you name. It points to an existing program first. `lt conjure hook` sets up your shell (bash, zsh, fish or PowerShell) so that a missing command can be made on the spot, and `lt conjure link` makes conjured commands work in cmd.exe, scripts and editors. When the model seems to struggle with a command, it says so and how to use another one. A model that uses up its answer with thinking is asked again without it.
- Conjured commands can write files when you ask for that: "sort the lines of the file in place", "one file per value of a column". lt shows the changes and asks before it writes, writes all files or none, and `lt conjure undo` takes a change back. A command can only change files you name and make new ones next to them or in a folder you name. `lt conjure run --yes` approves in advance, for scripts.
- `lt conjure search`, `lt conjure add <name>` and `lt conjure share` work with a public shelf of recipes, the [lt-commands](https://github.com/adammpkins/lt-commands) repository: search it, build a recipe by its name (shown and asked before anything is built), and print one of yours with a link where to paste it — it sends nothing. When the name you conjure is already on the shelf, lt offers that recipe first; a shelf that cannot be reached changes nothing. The shelf is set with `conjure_registry` in the config (`LT_CONJURE_REGISTRY`); `off` never contacts it.

### Changed

- An answer may have 8192 tokens, not 1024 (`max_tokens`). Models that think first often used up the old limit before they wrote a word. If your config file has `max_tokens: 1024`, that limit still applies: remove the line. A server that refuses the limit is asked again without one.
- Esc or Ctrl+C stops an answer, or the agent, while it works. The chat stays open, and what the agent did so far stays in it. A second Ctrl+C leaves.

### Fixed

- Text from a model, a file or a web page can no longer steer your terminal. Control sequences in an answer, a saved chat or a session could set the clipboard, hide text or move the cursor; they now show as codes like `\x1b`. Output that you send to a file or another program stays as it was.
- A chat whose first message holds a control character is saved on Windows too.
- `lt history list` no longer cuts a title in the middle of a character.
- An answer that was cut off, came back empty or ended with the connection looked like a complete one, with exit code 0. `lt` now shows what arrived, says what is missing and ends with an error. A command that was cut off is never offered.
- When a turn of the agent failed after it had done work (no network, too many steps), the chat forgot that work, and it was not saved. Now both keep it, so "go on" works. The same goes for `lt agent --session`.
- A long chat could stop for good with "exceeds model's maximum context length", because `lt` knew this refusal only in the words of some servers. Now it shortens the history and goes on.
- `lt bg merge` works next to untracked files, such as the `__pycache__` that a check leaves behind; git still refuses to write over one. A job that changes `calc.py` is no longer said to have changed the test `test_calc.py`.
- A blocking hook of `lt git-hook` says that its check did not run when git does not find `lt`, instead of letting the commit through without a word. Install the hook again to get this.
- `lt ask` says after 3 seconds that it waits for the end of its piped input.
- `/clear` in the full-screen `lt chat` starts a new chat and keeps the old one. Before, the next answer was saved over it. A chat that cannot be saved says so.
- `lt doctor` names keys in the config file that `lt` does not know and used to ignore without a word, such as `max_token`, and says when a variable such as `LT_MODEL` replaces the file's setting. `lt setup` says so too, instead of "Ready".
- `/undo` in the full-screen agent chat lists the 10 newest checkpoints. In a long chat the newest ones were off the screen.
- A question that got no answer returns to the input of the full-screen chats, to be sent again. Before, it was lost.
- `lt chat` cut pasted text after 4,000 characters without a word.
- Long answers were ended after 5 minutes although text was still arriving.
- A server that cannot be reached is reported after 10 seconds, not after a minute. A busy one (429) gets more tries and the time it asks for.
- Clearer errors for a `base_url` without `/v1` or without `http://`, for a model that is listed but cannot be run, and for the ways different servers say that a model is not there.
- `lt history delete` with the start of an ID deleted the first chat that fitted. Now a start that fits several is an error that lists them, and an empty ID is refused.
- On Windows, a chat whose first message had a tab or a pasted line break was not saved. A save that fails keeps the old file.
- Files in UTF-16 or an old Windows code page, and those with Windows line breaks, keep both when the agent changes them. Before, it saw question marks for umlauts, could not edit such a line, and wrote the whole file anew in UTF-8 with other line breaks. `ask`, `explain`, piped text, `rag` and the output of commands are read the same way.
- A path with spaces can be attached: `@"my notes.txt"`. `lt` says when an attached file was cut or could not be read; before, only the model was told.
- The warning about dangerous commands also covers the home folder, the current folder, the one above and variables (`rm -rf ~`, `rm -rf .`, `Remove-Item * -Recurse`). `lt quick` ran those without asking.
- The agent knows how to write `cmd //c` in Git Bash. `cmd /c` starts an empty prompt there.
- The review of a change no longer says "only the line endings change" when a line moved.
- `lt chat` attaches `@file` and `@url`, as `lt ask` and the agent do. Until now it sent only the name, without a word.
- `lt copy` and `lt ask --copy` keep umlauts, accents and emoji on Windows.

### Security

- From this release on, every published file carries a signed statement from GitHub about where and from which commit it was built. `gh attestation verify <file> -R adammpkins/llama-terminal-completion` checks it.

## [2.4.0] - 2026-12-30

The full-screen chats have a new look, in the colours of the brand.

### Added

- Pictures in the chat, on terminals that can show them (kitty, Ghostty, WezTerm, iTerm2, and Sixel terminals such as Windows Terminal). The llama mark greets you, and a picture you name with `@` or that the agent reads is shown in the conversation. Everywhere else you see the 2023 llama in text, which `/llama` shows at any time.
- `lt chat --agent` saves every chat by itself, after each turn. `lt chat --agent --resume`, or `/resume` in a chat, goes on with one; those held in the current folder come first. `--session` still names a chat that you want to keep apart.
- Ctrl+K opens a list of the commands that you can filter by typing.
- A meter in the top line says how full the model's context window is.
- A `ui` section in the config: `theme` (auto, dark, light), `motion` (auto, on, off), `images` (auto, off) and `notify`. Each has an `LT_UI_` variable.
- The terminal can tell you when an answer is ready or an approval waits while you look at another window (`ui.notify`, in terminals that pass notifications on).
- `lt` has an icon for terminals that show one per program: the llama badge, in `share/icons/hicolor` next to the `bin` folder. Over SSH the chats send the name `lt` and whether they are working, waiting for you or idle, with the Program Status Protocol (OSC 7501).

### Changed

- Release archives now hold `bin/lt` and `share/`, not `lt` at the top. A script that unpacks a release needs the new path.
- One theme for `lt chat` and `lt chat --agent`, for dark and light terminals, from true colour down to 16 colours. `NO_COLOR` is respected: structure is then carried by weight alone.
- Tool calls show their state: running, done, failed or declined. A run of calls reads as one group.
- An approval has a pane of its own with the whole command, wrapped and never cut. A dangerous command is red and says so in words. `y` approves, `r` reviews each change, `n` or Esc declines. Any other key now does nothing; before, a stray Enter declined.
- Changes under review are shown as green and red bands across the window.
- `lt chat` shows the answer while it arrives, and the message box grows with what you type (Ctrl+J starts a new line).
- Motion is small and stops by itself: a light on the edge of the pane while the agent works, an even flow of streamed text, a first light on the welcome screen. An idle chat uses no timer. `ui.motion: off` turns it off, and so does a system that asks for reduced motion.
- When the server does not have the model, the error names the models it has and says how to choose one. Before, it only said "not found".
- A picture named with `@` is no longer pasted into the message as bytes.
- The terminal UI moved to Bubble Tea, Lip Gloss, Bubbles and Glamour 2.

### Fixed

- The agent knows its working directory. Before, it had to run `pwd`, and could not say where a file was when you declined.
- Outside a git repository, undo no longer copies a home folder, a whole disk, or a folder of more than 5,000 files or 100 MB: the chat says once that undo is off. The copies of a session stay below 1 GB, and a copy that is cut off is cleaned up.
- Special spaces that some models write showed as codes such as `\u202f` in answers of the full-screen chats, and words in angle brackets such as `<file>` were not shown at all.
- Saved chats and sessions can be read only by you (macOS and Linux).
- `lt chat` saved the conversation under the model it started with after you switched models.
- What a model, a tool or a server writes is shown with its escape sequences as codes in every part of the full-screen chats, so text cannot draw a picture, change colours or move the cursor.

## [2.3.0] - 2026-12-29

This version is about small local models: fewer runs that fail for reasons that are not the model's thinking.

### Added

- The agent reads long files in parts. `read_file` takes `start_line` and `max_lines`, and says where to go on. Before, everything after the first 16 KB was out of reach.
- `run_command` stops a command after 2 minutes. The model can ask for more or less with `timeout_s`, up to 10 minutes.

### Changed

- Long command output keeps its beginning and its end and loses the middle. Before, it lost the end, where test runners print their verdict.
- `edit_file` accepts text whose indentation or spaces at line ends differ from the file, when it fits exactly one place, and gives the new lines the indentation of the file. When nothing fits, the model gets to see the closest lines.
- A model that writes a tool call as text instead of making it is told so once. If it does it again, the run fails with a clear message. Before, that text counted as the answer and the run as a success. `lt role tune` knows this mistake too.

### Fixed

- The warning for dangerous commands knows more spellings: `rm -fr /`, `rm -r -f /`, `rm --recursive --force /`, and downloads piped into `sh` or `sudo bash`.

## [2.2.0] - 2026-12-29

### Added

- `lt setup` takes a new computer to a working model: it finds servers, helps install Ollama, picks a model that fits the hardware and saves the config. A first request that finds no server points there. It says when the context window is too small for the agent and how to raise it, and on Windows it suggests WSL2, once.
- `lt doctor` checks the config, the server, the model, tool calls, the context window and git.
- Several models: declare `models:` and `gpus:` in the config. Subagents can be pinned to one of them, models that do not fit on a card together wait for each other, `lt models probe` measures them and `lt stats` counts them apart.
- `lt swarm` gives one task to several models and a judge picks the best answer.
- Project memory: the agent keeps notes between sessions with its `remember` and `recall` tools, `lt memory` manages them (`memory: false` turns them off).
- `lt ci` runs the agent without questions, read-only unless told otherwise; `lt git-hook` calls lt from git hooks.
- A file change can be accepted in part: answer `r` to a write or edit and decide hunk by hunk, in `lt agent` and in the agent chat. The model is told what you refused.
- `lt ritual` runs a prompt on a schedule through the system's own scheduler, read-only unless told otherwise.
- `lt role tune` proposes additions to a role from mistakes in the audit log, as a diff you confirm; `--undo` takes them out again.
- `lt export lora` writes your saved conversations as a training set, with common secrets removed. `docs/personal-model.md` shows the rest of the way.
- The llama from the first release is back: an empty chat opens with it when the window is large enough.
- `lt pack` carries lt and an Ollama model to a computer without a network.
- `lt undo --session <name>` reaches the checkpoints of runs with `--session`, and `lt undo` says when other sessions have some.
- `/clear`, `/tools` and `/help` in the full-screen agent chat. Before, they were sent to the model.
- Experimental: `lt bg` (background jobs in their own worktree; it warns when a job changed the tests its own check runs), `lt listen` (speech, transcribed locally), `lt acp` (the agent inside an editor).

### Changed

- Stopping a run stops its request to the server too, and ends everything a command of the agent had started, not only its shell.
- The warning after a run without tool calls says what it means and where to check.
- A thinking model gets its thinking back until the turn is over. Before, it had to think from the beginning after every tool call. Thinking that led to a call you refused is left out, and the thinking is not saved with the session.
- Thinking or a tool call that runs into the automatic answer limit gets one more try, with up to twice the room if the context window has it. Thinking models lose fewer runs that way. A limit you set with `agent_max_tokens` stays a limit.
- `lt ask` and `lt fix` send an argument and piped input together. Before, an argument made them drop the piped text. `lt ask "..."` therefore reads standard input whenever it is not a terminal; add `</dev/null` in a script that leaves it open.
- `lt undo` and the agent chat print the full command that restores a checkpoint.

### Fixed

- `--config` was ignored. It now names the config file, also for the background jobs a command starts, and a missing file is an error.
- The `tools` list of a role was only shown. It now limits the agent, and it can only take tools away. An empty list survives `lt role tune`.
- `edit_file` finds text of several lines in files with Windows line endings, keeps the endings of the file, and says in its description that the text must occur exactly once.
- Conversations saved with `/save` in the plain chat show up in `lt history list`.
- `lt quick` and `lt complete` ask for a command in the syntax of the shell that will run it. Before, they asked for Unix commands on Windows.
- Agent runs in a session whose name has a space or another character git refuses in a ref get git checkpoints too.

### Security

- Control characters in a command or a file change are shown as codes such as `\x1b` where you approve it, so text cannot hide what it does. This also holds for `lt cmd`.
- An `@word` in piped or spoken text no longer pulls in a local file or a URL. Only what you type is searched for references.

## [2.1.0] - 2026-12-29

### Added

- Plan mode: `lt agent --plan` investigates read-only and saves a plan, `--from-plan` carries it out, `lt plan` lists and shows plans, and `/plan` does the same in `lt chat --agent`.
- Checkpoints and `lt undo` (also `/undo` in chat): the state before each turn's first change can be restored, in and outside git repositories.
- Hooks: your own commands run before and after tool calls (`hooks.yaml` in the config folder) and can block a call.
- Context compaction: long conversations are shortened or summarized before they overflow the model's window. The window is asked from the server, or set with `context_window`.
- Repository map: the agent starts with a map of the most used definitions in the git repository (11 languages, `repo_map: false` turns it off).
- Subagents: the model can hand a side task to a subagent with its own context (`subagents: false` turns it off).
- `lt stats` shows tokens, time and tool calls of past agent runs, from the local audit log.
- Tools: `grep`, `glob`, `todo_write` and `web_search` (no key needed).
- The nearest `AGENTS.md` is added to the agent's instructions.
- `lt chat --session`, and a live token count in the agent chat screen.

### Changed

- A run that fails says so: malformed tool calls, unknown tools, cut-off context, loops and used-up retries end with their own exit codes (3 to 6) and are never reported as success. The help text no longer follows such an error.
- The model gets one chance to correct a call to a tool that does not exist, and only hears about tools it really has.
- The default limit for one agent answer is larger, also with a server that reports its window only once the model is loaded, so thinking models are cut off less often.
- An agent run may take 25 steps by default instead of 12. Models that make one tool call at a time ran out in the middle of small edits.
- A blocked or declined call is final: the model is told not to reach the same effect another way.
- The release binary grew from about 22 to 35 MB; the difference is the language grammars of the repository map.

### Fixed

- Shell commands work on Windows. The default shell was `/bin/zsh` everywhere; now it is `$SHELL`, else `sh`, and on Windows Git Bash, else PowerShell. The model is told which one it is.
- The agent chat screen fits its window: the title and long lines are no longer cut off, and typing no longer scrolls the transcript.
- `lt config show` no longer crashes on a short API key.
- `lt undo` gives files back with the line endings they had, whatever git is set to convert, and a checkpoint no longer misses an edit made in the same second as `git add`.

### Security

- `config.yaml` in the current folder is no longer read. A project could point `lt`, and the API key from your environment, at a server of its own. Use the file in your config folder, or `--config`.
- The file tools no longer follow links out of the workspace, and never change anything inside a `.git` folder, where configuration and hooks name programs that git runs.
- `lt` runs git without the hooks, filters and other programs that a repository's own configuration names.
- Checkpoints of folders without git live in your config folder, not in the project, and a restore cannot write outside the project.

## [2.0.0] - 2026-12-20

First Go-era release: the project was rewritten from Python to Go in Dec 2025
and gained agent mode (tools, MCP, RAG, roles, sessions) in May 2026.

### Added

- Agent mode: `lt agent` / `lt do` multi-step tool-use loop with confirmation-gated writes, JSONL audit log, named sessions (`--session`).
- Built-in tools (read/write/edit/list files, run command, web fetch) plus MCP client (stdio + streamable HTTP).
- RAG indexes (`lt rag`), role presets (`lt role`), vision input, structured output, Ctrl-G shell widget (`lt complete` / `lt widget`).

### Fixed

- CI Go-version matrix aligned with go.mod (1.25/1.26).
- Windows test failures in shellrun and tools packages resolved via platform-aware skips.
- GoReleaser version ldflags pointed at the correct module path so releases report real versions.
- `install.sh` clone-directory fix: the script now `cd`s into the actual clone directory (`llama-terminal-completion`) instead of the stale `llamaterm` name.
- `lt config init` now writes all documented config keys.
- Dependency updates: MCP Go SDK v1.9.1, Cobra v1.10.2, Viper v1.21.0.

## [1.0.0] - 2023-12-29

- Initial release (Python era, llama.cpp terminal completion).
