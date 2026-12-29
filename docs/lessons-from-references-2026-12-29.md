# What we can learn from seven other terminal agents

2026-12-29. Seven open code bases, read for one question: what helps people who run a small model on their own machine?
Every line cited here was opened and checked. The details per topic are in
[competitor-implementations-2026-12-21.md](competitor-implementations-2026-12-21.md).

**In short:** small models rarely fail at the idea. They fail at copying text exactly, at writing a clean tool call, and
at keeping room in a small window. The others catch those three in code. `lt` is strong on honesty and safety, but its
basic tools (read, edit, run) are stricter and less helpful than theirs. Lessons 1 to 5 would change the most.

| Project | Commit | Date | Licence note |
|---|---|---|---|
| opencode | `7633009` | 2026-12-28 | MIT |
| t3code | `aff4b6a` | 2026-12-27 | MIT; runs other agents, has no model loop of its own |
| gemini-cli | `6506765` | 2026-12-23 | Apache 2.0 |
| goose | `250d77d` | 2026-12-24 | Apache 2.0 |
| aider | `5dc9490` | 2026-05-22 | Apache 2.0 |
| crush | `65d4ec1` | 2026-12-29 | **not a free licence** (FSL-1.1-MIT): take ideas, never code |
| albatross | `e458e42` | 2026-09-20 | MIT |

`lt` means the branch `feature/orchestration-and-reach-2026-12` at `65f3d7f`. Newer work on that branch is not included.

## The ten lessons, best first

### 1. An edit should succeed when the model was nearly right

- **Who and how.** opencode, crush and gemini-cli first look for the exact text. If that fails they try again and ignore
  differences that carry no meaning: spaces at line ends, indentation, line endings.
  opencode `packages/core/src/tool/plugin/edit.ts:61`, crush `internal/agent/tools/edit_whitespace.go:24`,
  gemini-cli `packages/core/src/tools/edit.ts:306`. They still insist on one single match. When nothing matches, the
  error shows the real lines that come closest (opencode `packages/core/src/tool/plugin/edit.ts:221`,
  crush `internal/agent/tools/edit_whitespace.go:219`), and says so if the change is already in the file
  (aider `aider/coders/editblock_coder.py:84`).
- **lt today.** Exact match only, and the error is just "'old' text not found" (`internal/tools/builtin_write.go:163`).
  Our test: in a file with Windows line endings, a search text of two or more lines **never** matches, and an edit that
  adds a line leaves mixed line endings. The tool also tells the model it replaces "the first occurrence", while it
  really demands a unique one (`internal/tools/builtin_write.go:126`).
- **Change.** Handle line endings first. Then the tolerant second try, whole lines only and only if unique, with a note
  in the result. Then the closest lines, with numbers, in the error. Correct the description.
- **Effort:** medium. The line endings and the description alone are small.

### 2. Let the model read a file in parts

- **Who and how.** Reading takes a start line and a count, shows line numbers, and says where to go on.
  opencode `packages/core/src/tool/read-filesystem.ts:12`, crush `internal/agent/tools/view.go:91`,
  albatross `src/tools/file_read.rs:104`.
- **lt today.** `read_file` knows only a path (`internal/tools/builtin_read.go:29`). It stops after 16 KiB
  (`internal/tools/builtin.go:20`) with "truncated N bytes". Our test: of a 20,003 byte file the last 3,600 bytes cannot be
  reached with this tool.
- **Change.** Add a start line and a count, number the lines, end with "continue at line N", and say clearly when the
  start lies past the end. Never cut a character in half.
- **Effort:** small.

### 3. Keep the end of a command's output, and never wait forever

- **Who and how.** Test runners print the verdict last, so opencode and crush keep the beginning **and** the end, put
  the whole output in a file and name that file (opencode `packages/core/src/tool-output.ts:109`,
  crush `internal/agent/tools/bash.go:617`). Commands have a time limit: 2 minutes in opencode
  (`packages/core/src/tool/plugin/shell.ts:35`) and albatross (`src/tools/shell.rs:187`). gemini-cli stops after 5 minutes
  without output (`packages/core/src/config/config.ts:1322`).
- **lt today.** Only the first 16 KiB survive (`internal/tools/builtin.go:52`), so "3 tests failed" at the end is lost.
  There is no time limit; a command that starts a server blocks the run until someone interrupts it
  (`internal/tools/builtin_exec.go:31`).
- **Change.** Keep both ends, save the rest to a file the model may read, stop after two minutes by default with a
  message that says so. Running commands in the background can wait.
- **Effort:** small.

### 4. Notice a tool call that was written as plain text

- **Who and how.** Small models often print the call instead of making it, and the run ends having done nothing.
  crush recognises such an answer and asks once for the real call (`internal/agent/text_tool_call.go:29`,
  `internal/agent/agent.go:1385`). albatross runs it if the name is a known tool (`src/agent.rs:131`). It had changed its
  default model because sessions stalled silently this way (`CHANGELOG.md:339`).
- **lt today.** The text counts as the final answer (`internal/agent/agent.go:503`). `lt agent` warns only if no tool was
  called in the whole run (`internal/cli/agent.go:157`), and still exits with success.
- **Change.** If the last answer is nothing but a call to a tool we have, ask once for the real call. If it happens
  again, end with a failure code. Asking is safer than running it: the text may be an example.
- **Effort:** small.

### 5. Repair a call whose meaning is clear

- **Who and how.** opencode turns `"20"` into 20 and a list sent as text into a list, but only where the tool's schema
  leaves no doubt (`packages/core/src/plugin/tool-input-repair.ts:12`). goose closes open brackets and escapes stray
  control characters (`crates/oi-kit-provider-types/src/json.rs:9`). crush maps names from other agents and wrong
  capitals to the right tool (`internal/agent/tool_repair.go:14`). opencode tells the model the right name for next time
  (`packages/core/src/plugin/tool-input-repair.ts:85`).
- **lt today.** Arguments are checked strictly and well, then sent back with an error
  (`internal/agent/agent.go:925`). Each of those costs a whole round, and after a few the run fails.
- **Change.** Repair types, names and control characters before the check, and record each repair in the audit log.
  **One limit:** never complete a call that was cut off. A half-written file must not be saved as a whole one.
- **Effort:** small.

### 6. Size everything to the window

- **Who and how.** crush caps every tool result at about a tenth of the window (`internal/agent/capped_tool.go:29`). At 64k
  tokens or less it leaves out nine optional tools, because every description is paid for on each request
  (`internal/agent/compact_tools.go:13`). At 16k or less it reads half as many lines, after its own tests showed fewer
  summaries that way (`internal/agent/compact_tools.go:36`).
- **lt today.** The cap is 16 KiB for everyone (`internal/tools/builtin.go:20`). That is about 4,000 tokens: half of an 8k
  window for one result. lt already knows the real window (`internal/client/window.go:22`) but does not use it here.
- **Change.** Tie the cap to the window. Then offer fewer tools in small windows.
- **Effort:** small for the cap, medium for the tool set.

### 7. Check each edit at once, and show the result

- **Who and how.** aider parses the file after an edit and shows the model the broken place in context
  (`aider/linter.py:201`, `aider/coders/base_coder.py:1599`). albatross returns the changed lines with numbers
  (`src/tools/file_edit.rs:211`). gemini-cli refuses text such as "rest of code ..." where code should be
  (`packages/core/src/tools/omissionPlaceholderDetector.ts:7`, `packages/core/src/tools/write-file.ts:705`).
- **lt today.** Nothing checks the file unless the user has set up a hook.
- **Change.** Use the parser we already ship for the repo map (`internal/repomap/tags.go`). We tried it on 712 real files:
  6 false alarms, all in Go, 12 of 66 deliberate breaks missed in Python, never slower than 19 ms (files up to 60 KB). So report only errors
  that were **not there before the edit**, as a hint and not as a block. Refuse the "rest of code" placeholders.
- **Effort:** medium.

### 8. Use the last step for an honest summary

- **Who and how.** On the last allowed step opencode switches tools off and asks what was done, what is left and what
  comes next (`packages/core/src/session/runner/llm.ts:48`). goose tells the model from the half-way point how many steps
  are used (`crates/oi-kit-agent/src/max_turns.rs:22`).
- **lt today.** After 25 steps (`internal/agent/agent.go:38`) the run ends with a failure code, but the user gets no
  account of what was already changed. The request without tools exists, but only for unusable calls
  (`internal/agent/agent.go:1040`).
- **Change.** Use that request at the step limit too. **Keep the failure code**: a summary is not success.
- **Effort:** small.

### 9. Close two open doors: web addresses and API keys

- **Who and how.** gemini-cli refuses web addresses that lead into the private network, and refuses when unsure
  (`packages/core/src/utils/fetch.ts:428`). It marks web, search and MCP text as untrusted
  (`packages/core/src/tools/web-fetch.ts:502`, `packages/core/src/tools/mcp-tool.ts:585`). albatross removes API keys from
  the environment of the commands it runs (`src/tools/shell.rs:135`).
- **lt today.** `web_fetch` needs no confirmation (`internal/tools/builtin_web.go:23`) and accepts any address, including
  `localhost` and the router (`internal/fetch/fetch.go:30`). Only project notes are marked as "not instructions"
  (`internal/cli/agent_runtime.go:240`). Commands inherit `LT_API_KEY` and `OPENAI_API_KEY`
  (`internal/shellrun/shell.go:104`).
- **Change.** Ask before private addresses (check redirects too), mark outside text, and remove lt's own keys from
  commands. The mark is a help, not a wall: a small model may still follow a planted sentence.
- **Effort:** small.

### 10. Measure several times, and count how it failed

- **Who and how.** gemini-cli runs each test three times per model every night and wants at least two passes before a test
  goes in (`evals/README.md:169`). aider counts malformed answers, full windows, syntax errors and lazy comments, not
  just passes (`benchmark/benchmark.py:943`). t3code adds a case only if it fails before the fix, plus cases that catch
  overcorrection (`evals/README.md:43`). goose publishes a bad number: a 30B model that can run locally solved 1 of 89
  tasks, because it gave up or lost the form of tool calls (`evals/harbor/README.md:46`).
- **lt today.** Six scripted scenarios (`internal/bench/scenarios.go:45`) and a good hand-made comparison with three
  rounds ([benchmark-16gb-2026-12-28.md](benchmark-16gb-2026-12-28.md)). `lt bench` has no option to repeat a run.
- **Change.** Add rounds and counters: edits missed, calls repaired, calls written as text, steps used. Measure before
  and after lessons 1 to 5, or we will not know whether they helped.
- **Effort:** medium. Do the counters first.

**Suggested order:** counters from 10, then 2, 3 and 4, then the line endings from 1. Everything else after that.

### Close behind

- **Refuse to edit a file that changed since the model read it** (crush `internal/agent/tools/edit.go:229`). Small.
- **After an interrupted run, tell the model** that its last command may have finished, so it checks before repeating it
  (t3code `apps/server/src/orchestration-v2/RestartContinuation.ts:40`). Small.
- **Ask before reading `.env` files** (opencode `packages/schema/src/agent.ts:57`). Small; `read_file` has no such check.
- **Try once more after an answer hit its length limit,** asking for smaller pieces (opencode
  `packages/core/src/session/runner/llm.ts:51`). lt stops with a clear error (`internal/agent/agent.go:475`). Small.
- **Notify the user when a run is done,** only if the terminal is not in front (opencode
  `packages/tui/src/attention.ts:81`). Small.

## What they do that we should not copy

- **Approve everything by default.** goose (`crates/oi-kit-provider-types/src/goose_mode.rs:22`), opencode
  (`packages/schema/src/agent.ts:56`) and t3code (`docs/user/permission-modes.md:5`). Small models make more mistakes, not
  fewer.
- **A model as the guard, which lets things pass when it fails.** goose
  (`crates/goose/src/security/adversary_inspector.rs:446`), gemini-cli
  (`packages/core/src/safety/conseca/conseca.ts:63`). A guard must refuse when in doubt, and a second model costs minutes
  on a home PC.
- **Turn broken arguments into an empty object without a word** (albatross `src/agent.rs:610`). The model never learns
  what was wrong.
- **Guess the window.** albatross goes by the model's name (`src/context_guard.rs:135`), gemini-cli assumes a million tokens
  for unknown models (`packages/core/src/core/tokenLimits.ts:49`).
- **Summary sizes for big models.** opencode keeps at least 16,000 tokens free
  (`packages/core/src/session/compaction.ts:128`). That is twice an 8k window.
- **Guess at similar text.** gemini-cli accepts up to 10% difference (`packages/core/src/tools/edit.ts:72`). aider switched
  its own version off (`aider/coders/editblock_coder.py:183`). A wrong place changed silently is worse than an error.
- **Undo that deletes new files.** gemini-cli's restore removes untracked files that appeared after the snapshot
  (`packages/core/src/services/gitService.ts:415`), and those can be the user's own.
- **A thousand steps** (goose `crates/goose/src/config/base.rs:1478`). For a small model that is a long loop.
- **A second model that translates tool calls** (goose `crates/goose/src/providers/toolshim.rs`). It needs memory a
  16 GB card does not have. Lessons 4 and 5 get most of the benefit.
- **Pressure in the prompt.** aider measured that appeals to emotion made results worse
  (`aider/website/_posts/2023-12-21-unified-diffs.md:38`).

## Where lt is already ahead

- **It asks the server for the real window** and never trusts the trained size (`internal/client/window.go:22`).
  opencode takes the trained size for Ollama (`packages/core/src/plugin/provider/ollama.ts:86`). crush is as careful as
  lt for loaded models.
- **It does not call a failure a success.** Four failure types have their own exit code
  (`internal/agent/failure.go`), and cut-off answers are never accepted (`internal/agent/agent.go:470`). The gap is
  lesson 4.
- **It stops repeated calls by default** (`internal/agent/agent.go:56`). goose has the check but registers it without a
  limit (`crates/goose/src/agents/services.rs:786`). In opencode we found none. crush and gemini-cli are equal; gemini-cli
  also notices cycles of up to five calls (`packages/core/src/services/loopDetectionService.ts:326`).
- **Undo works without git too** (`internal/checkpoint/checkpoint.go`). opencode's needs a git project
  (`packages/core/src/snapshot.ts:131`), aider undoes its own commits, crush stores versions but we found no restore.
- **A check command decides, not the model:** `lt ci --check` (`internal/cli/ci.go:57`). goose and albatross have similar
  ideas.
- **It helps with setup.** `lt doctor` makes a real tool call and explains how to raise Ollama's small default window
  (`internal/doctor/doctor.go:490`).
- **One file, no telemetry, free licence.** crush contains PostHog telemetry (`internal/event/event.go`) and has the
  restricted licence.

Not ahead: reading, editing and running commands. There at least three of the others are better today.

## What could not be checked

- **Nothing was run.** We read code; we did not build or start the other projects. "Better" means better designed, not
  measured. Our own numbers above come from small tests of `lt` and of its parser.
- **"Not found" is weaker than "does not exist".** It means a search in the code found nothing.
- **Only one commit per project.** The clones have no history, so lessons from the past come from changelogs and
  documents in the repository. Online issues were not read.
- **goose's 1 of 89** is its own single published run, with its own test setup.
- **Looks and feel** (layout, speed, first start) were judged from code and documents only.
- **Which lessons help our models most** is a judgement until lesson 10 is in place.
