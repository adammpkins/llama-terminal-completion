# Competitor Implementations — LlamaTerm Prior-Art Reference

**Date:** 2026-12-21
**Purpose:** Implementation prior-art reference for LlamaTerm (`lt`) roadmap decisions. Organized by mechanism area (not by repo) so a reader can look up how competitors solved a specific problem.
**Method:** Read-only source reads of shallow clones; facts extracted with file paths and line references as recorded in the six per-repo notes. No code was copied into LlamaTerm. All content comes exclusively from those notes; details they did not capture are marked "not captured in notes".

## Contents

1. Tool-call loop design & malformed/hallucinated tool-call handling
2. Confirmation / risk gating / permissions
3. Checkpoints / undo / session persistence / forking
4. Context management / compaction / small-window handling
5. Model routing / capability discovery / local-endpoint probing
6. Web search providers & failover
7. TUI / event-stream architecture
8. Eval / test-harness patterns
9. Corrected findings & open questions

## Repos analyzed

| Repo | Clone location (as recorded in notes) | Commit hash |
|---|---|---|
| opencode | `C:/Users/adamm/AppData/Local/Temp/opencode/competitors/opencode` | not recorded in notes |
| albatross | not recorded in notes | not recorded in notes |
| goose | not recorded in notes (version 1.64.0 recorded) | not recorded in notes |
| t3code | not recorded in notes (claims cite absolute paths into the monorepo) | not recorded in notes |
| aider | `C:/Users/adamm/AppData/Local/Temp/opencode/competitors/aider` | not recorded in notes |
| crush | `C:\Users\adamm\AppData\Local\Temp\opencode\competitors\crush` (tag `nightly`) | `6b6bdf8` (HEAD, as recorded in notes) |

## 1. Tool-call loop design & malformed/hallucinated tool-call handling

### opencode
- TS tool loop in `packages/ai/src/loop.ts`: `pendingCalls` (lines 23–35) collects calls from `Message.toolCalls(response.message).filter(c => !c.providerExecuted)` plus invalid ones; `stepMessages` (lines 53–61) assembles assistant + tool messages; `nextRequest` (lines 75–86) appends step messages and demotes `toolChoice: "required"` to `"auto"`; `collect` (lines 170–220) drives the loop over a `Stream<StreamEvent>`, aggregates usage, and fails if the stream ends without a finish event.
- Rust mirror: `packages/ai-rs/crates/opencode-ai/src/loop_runner.rs` (line 775 comment: "Drive a multi-step tool loop, emitting `StepStart`, step events, `StepFinish`, `ToolResult`s").
- Malformed tool JSON: `pendingCalls` (lines 23–35) creates a synthetic empty-input `ToolCallPart` and attaches an error message ("Invalid tool arguments: the input is not valid JSON…"); the loop re-sends the call so the model can retry.
- Missing `finish` event: `collect` (lines 219–220) → `Effect.fail(incompleteStreamError("The stream ended without a finish event."))` aborts the operation.
- Tool runtime errors: `packages/ai/src/tool-runtime.ts` — each dispatched tool returns a `DispatchResult` with either `result` or `error`; the error is included in the `tool-result` event and added to the conversation as a tool message.
- Iteration cap: "no explicit hard cap in the loop code; the model's token limits stop further steps" (server enforces via `max_output_tokens`).
- Parallel tool calls: `pendingCalls` returns all calls; `packages/ai/src/tool-runtime.ts` runs `dispatch` in parallel (`Effect.all`/`Effect.allPar`).
- Streaming vs non-streaming: `collect` works on a `Stream<StreamEvent>` which may be SSE or WebSocket; both treated uniformly.

### goose
- Loop = state machine: `oi-kit-agent/src/machine.rs` — `Machine` holds a `Vec<Step>` (each step an `Operation` producing a `ConversationEffect`); `step` (lines 169–227) `tokio::select!`s in-flight inference against a `CancellationToken`; on cancellation it stores `interrupted_step` and the `finalize` path runs per-step `finalize_cancellation` to flush partial tool/output. `RunStatus` enum (`operation.rs`): `Continuing`, `Yielded`, `Cancelled`. Biased `tokio::select!` ordering makes the cancellation branch win over step completion; effects flow through `Emitter` channels — the agent core never writes stdout.
- Tool execution pipeline: `oi-kit-agent/src/tool.rs` — `ToolOperation`: (1) `parameters()` deserializes arguments and emits an error result on validation failure; (2) `ToolProvider::call` dispatches to sync/async handlers registered via `with_sync_tool<T>` / `with_async_tool<T>` (lines 230–258); (3) `result()` serializes the `CallToolResult`; (4) tool calls within a turn can execute **in parallel**; (5) `finalize_cancellation` flushes partial output when a turn is cancelled mid-execution.
- Post-tool-output hook: `Operation::amend_tool_results` in `oi-kit-agent/src/operation.rs` (lines 133–140, default no-op); overridden in `crates/goose/src/agents/state_machine/ops_subdirectory_hints.rs` to inject hint files into tool responses before they are fed back to the model.
- Pending-tool tracking: `oi-kit-agent/src/tool_call_state.rs` — `pending_tool_requests` walks the conversation for unanswered `ToolRequest`s.
- Conversation repair: `fix_conversation` in `oi-kit-provider-types/src/conversation.rs` — a 9-step pipeline run before re-submitting: `merge_text_content_items`, `trim_assistant_text_whitespace`, `remove_empty_messages`, `fix_empty_tool_results`, `fix_tool_calling` (dangling/mismatched tool calls), `merge_consecutive_messages`, `dedupe_signed_thinking`, `fix_lead_trail`, `populate_if_empty`. It separates agent-visible from non-visible messages, fixes only visible ones via a shadow map, and **never persists the merged result** — a transient repair passed back into the next provider call.
- Provider errors pushed into the conversation: `Message::from_provider_error` (`oi-kit-provider-types/src/conversation/message.rs`) translates each `ProviderError` variant into a user-visible message pushed into the conversation so the next model turn can react (e.g. `ContextLengthExceeded` → "the conversation is too long").
- Tool emulation for non-tool-call models: `oi-kit-local-inference/src/tool_emulation.rs` — prompts the model to emit shell commands as `$ command` lines, JS in ```execute_javascript fences, JSON in ```list_functions fences; a `pulldown_cmark` parser converts them into Goose tool-call messages; the emulated shell tool is named `developer__shell`.

### crush
- Delegates the streaming tool loop to external package `charm.land/fantasy` v0.48.6; crush supplies hooks (`StopWhen`, `RepairToolCall`, `OnToolCall`, `OnAuthRefresh`, `PrepareStep`).
- Fantasy loop: no hard iteration cap; stops on `isStopConditionMet(call.StopWhen, steps)` or when a step reports `!ShouldContinue` (fantasy agent.go). Tool calls are processed **only after the stream ends**.
- Malformed tool calls — four distinct treatments:
  1. Invalid JSON arguments: `sanitizeToolInput` (`internal/agent/agent.go:3520`) replaces the args with `"{}"`, flags the call, and the tool result is `IsError: true` with "Tool call failed: arguments were not valid JSON..." — the model sees the failure instead of the loop dying.
  2. Repairable structure: fantasy validates, then repairs via crush's `RepairToolCall` hook (fallback `jsonrepair.RepairJSON`) before dispatch.
  3. Abnormal finish reason (`length`, `contentFilter`, `error`, `unknown`): the raw call is recorded but **never repaired or dispatched** — comment cites internal bug `CHARM-2020`.
  4. Tool call written as plain text: `textToolCall(text, toolNames)` (`internal/agent/text_tool_call.go`) matches final messages with zero tool calls whose text looks like a leaked call (≤400 chars, ≤3 bare args, leaked-JSON regex). On match, `call.nudge()` is enqueued **once per turn** (`!call.continuation.nudged`, `agent.go:1520-1525`). Nudge prompt (`continuation.go:20`): "Your last reply wrote a tool call as plain text, so nothing ran. Make the tool call itself, then continue the task."
- Empty responses: no dedicated empty-assistant-message nudge located in the notes.
- Parallel execution: semaphore of max 5 concurrent, only tools flagged `Info().Parallel`, only on a clean tool-calls finish; results re-sorted back to call order before being appended.
- Stop conditions (`internal/agent/agent.go:1364-1397`, the `StopWhen` callback): (1) auto-summarize check against `CatwalkCfg.ContextWindow` — if the window is unknown (`cw <= 0`) the session is never auto-summarized; if even the minimum needed context doesn't fit (`contextTooSmall`) the turn stops; (2) loop detection: `hasRepeatedToolCalls(steps, 10, 5)` — a window of the last 10 steps containing >5 repeated identical calls stops the run; (3) per-call `MaxSteps` cap — the main agent leaves it 0 (uncapped); only subagents get a cap (`subAgentMaxSteps = 100`, `coordinator.go:2482`).
- Settling (`internal/agent/settle.go`): every way a turn ends reaches `settleTurn`, which answers **every unanswered tool call** in the last assistant message with a canned `turnEndReason` string; settled results are stored as `IsError: true` ToolResults so the next request is always a valid conversation. `repairInterruptedToolCalls` repairs orphaned calls a dead process left behind on resume.
- Turn-end guarantee: every finished run emits a terminal `notify.RunComplete` carrying the error. A deferred emitter (`agent.go:967-999`) first flushes pending messages to the DB (detached context, 5 s timeout), then publishes `RunComplete` with `complete.Error`/`Cancelled` (lines 985-990) — unless `skipRunComplete` (set only on the queued-recursion handoff, ~1612). `publishRunComplete` prefers a per-call hook else a bounded-blocking must-deliver publish; `MarkRunCompletePublished(ctx)` prevents duplicates.
- Context overflow mid-turn (`agent.go:1425-1446`): on overflow, compact once via `runSummarize(..., compactTriggerAuto, ...)` then `enqueue(call.continueAs(continuationResumed))`; an `overflowRetried` guard ensures this happens at most once.

### aider
- **Not a tool-calling loop.** One turn: chat message → model reply containing fenced code blocks → parse blocks into edits → apply to files → git commit → optionally feed lint/test output back for another model turn.
- Entry: `Coder.run()` → `run_one()` (`aider/coders/base_coder.py` line 924) → `send_message()` (line 1419). Fences detected by `choose_fence` (line 609).
- Apply skeleton `apply_updates` (line 2296): `get_edits` → `apply_edits_dry_run` → `prepare_to_edit` → `apply_edits`. Exception routing: `ValueError` → `num_malformed_responses += 1`, `io.tool_error("The LLM did not conform to the edit format.")`, `reflected_message = str(err)` → retry with the error fed back (cap: 3 reflections, `max_reflections = 3`, line 101); `ANY_GIT_ERROR` → `tool_error`, **no** reflection; generic `Exception` → traceback + reflection. Core pattern: **partial apply + rich ValueError → reflection**; the error text is the retry prompt.
- Lint/test loops: `lint_edited` and `auto_test` run the command; if output is non-empty it is reflected back to the model for a fix — both behind confirmation prompts.
- Shell commands: bash/sh/etc fences become `(None, cmd)` tuples collected into `self.shell_commands`, run via `run_shell_commands` with `confirm_ask(explicit_yes_required=True)`.
- Per-format failure detail:
  - **"diff"** (`aider/coders/editblock_coder.py`, 657 lines; `edit_format = "diff"`, line 18): SEARCH/REPLACE blocks. Filename from up to 3 lines preceding the block (`find_filename`): exact match against in-chat files → basename match → `difflib` fuzzy match (cutoff 0.8); none found → `ValueError`; otherwise the previous block's filename carries forward (`current_filename`). Malformed block → `ValueError(f"{processed}\n^^^ {err}")` — echoes the parsed-so-far text. Match ladder (`do_replace` → `replace_most_similar_chunk`), tried in order: perfect tuple match → uniform-leading-whitespace tolerance (`match_but_for_leading_whitespace`) → drop spurious leading blank line → `try_dotdotdots` (`...` elision; raises "Unpaired ..."/"Unmatched ..." ValueError). A fuzzy `SequenceMatcher` path (threshold 0.8) exists but is **unreachable** — a bare `return` at line 183 precedes it. `apply_edits`: PARTIAL APPLY — successful blocks written immediately; a failed block is retried against every other in-chat file (issue #2258 workaround); if any block failed, raises a ValueError report containing "# N SEARCH/REPLACE blocks failed to match!", per-block `SearchReplaceNoExactMatch` re-echoing the offending block, `find_similar_lines` (ratio ≥ 0.6) suggestions, a "REPLACE lines are already in {path}!" hint when applicable, and "other N blocks were applied successfully. Don't re-send them."
  - **"whole"** (`wholefile_coder.py`, 144 lines): whole-file rewrite in a fence; `apply_edits` overwrites the file unconditionally — effectively never fails (and can silently truncate a file if the model omits content).
  - **"udiff"** (`udiff_coder.py`, 429 lines): per-hunk `apply_hunk`: `directly_apply_hunk` via `flexi_just_search_and_replace` → `make_new_lines_explicit` → `apply_partial_hunk` (progressively drops context lines until the hunk applies). Partial apply; failures raise ValueError with `no_match_error` ("UnifiedDiffNoMatch: hunk failed to apply!") or `not_unique_error` ("Use additional ` ` lines") plus "some hunks did apply successfully".
  - **"patch"** (`patch_coder.py`, 706 lines): Aider's own format (`*** Begin Patch` / `*** Update File: X` / `*** Add File: X` / `*** Delete File: X` / `*** Move to: Y` / `@@` context scopes / `*** End of File` / `*** End Patch`). Deliberately tolerant: missing sentinels OK if the text looks like a patch (`io.tool_warning`); context matching is 3-tier: exact → rstrip (fuzz 1) → strip (fuzz 100); an EOF that isn't at end-of-file adds +10,000 fuzz. `get_edits` pre-reads referenced files (missing → DiffError) and returns `[]` + only a `tool_warning` when the reply isn't patch-like at all — zero edits, **no** ValueError, so no reflection happens in that case. UPDATE (`_apply_update`) re-verifies the deleted lines with stripped comparison → "Mismatch applying patch near line N". Sequential application means partial apply is possible. All errors → ValueError → reflection.
  - Shared engine `aider/coders/search_replace.py` (757 lines): `RelativeIndenter`, `dmp_apply`/`dmp_lines_apply` (diff_match_patch, `Diff_Timeout = 5`), `git_cherry_pick_osr_onto_o`/`sr_onto_o` (temp git repo, `cherry-pick --minimal`, returns None on conflict); `all_preprocs` = 4 combos; `SearchTextNotUnique(ValueError)`. The live udiff path (`flexi_just_search_and_replace`, line 201) uses only `(search_and_replace, all_preprocs)`; fuller `editblock_strategies`/`udiff_strategies` lists (lines 547–562) appear unused by the live coders. Its `main()`/`proc()` is an offline harness scoring each method pass/WRONG/fail against a "correct" reference file.

### t3code (adapter-side loop support)
- Two-stage normalization: transport decode → semantic normalize into the `ProviderAdapterEvent` union (16 event types, `packages/provider-core/src/server/ProviderAdapter.ts` lines 136–307); queue-and-emit pattern `Queue.offer(events, event).pipe(Effect.asVoid)` (v1 adapter ~line 1374, v2 ~line 987, ACP adapter ~line 3835).
- Out-of-order reconciliation: v1 wake/admission system in `acceptEvent` (lines 3156–3251) — `eventPermit` gate, events buffered into `wake.events` until the wake's `admission` Deferred resolves, root session status tracking (`busy`/`idle`/`retry`/`error` states gate admission). v2: simpler session-state-driven dispatch with `held` event buffering (`v2/adapter.ts` ~lines 3728-3739).
- Terminal stream failure: v2 `failAll` (3907–3928) — all active turns failed with `transport_error` class and `broken` thread disposition; all running calls settled as failed; pending wakes dropped; session status set to "error"; event queue ended. v1: stream closure handled in the `Stream.runForEach` exit handler (lines 3506–3531).
- Turn finalization: v2 `finishTurn` (2591+) and v1 `finalizeTurn` (2502+) ensure terminal publication completes even under interruption — runs in an uninterruptible mask. Recovery reconnections use `backfill` (3929+) to replay message history after reconnect.
- Undecodable frames are logged and dropped, not fatal (forward compatibility with provider upgrades).

### albatross
- No general tool-call loop documented in the notes. Closest analogue is the selector call: `parse_route_decision` attempts to extract the first JSON object from the selector model's text; if it fails, it returns an error, and `/route select` prints the error and stops (`src/commands/route.rs:1552`).

| Competitor | Loop-stop signals | Iteration cap |
|---|---|---|
| opencode | no tool calls in response; `finish.reason === "length"` → no further calls; missing finish event → hard fail | none in loop code (server enforces via `max_output_tokens`) |
| goose | `RunStatus`: ends on `Cancelled` or when no steps produce `Continuing` | not captured in notes |
| crush | `StopWhen`: auto-summarize/window check, `hasRepeatedToolCalls(steps, 10, 5)` loop detection, per-call `MaxSteps` | main agent uncapped (0); subagents `subAgentMaxSteps = 100` (`coordinator.go:2482`) |
| aider | reflection cap `max_reflections = 3` (line 101); exhausted state on `ContextWindowExceededError` | reflection rounds, not tool steps |
| t3code | `turn.terminal` publication; terminal stream failure → `failAll` settles every active turn | not captured in notes |
| albatross | single selector call; JSON parse failure prints error and stops | per-task, not per-turn |

**Implication for lt:** settle-on-every-exit + orphan repair on resume (crush) guarantees the stored conversation is always a valid next request; a transient `fix_conversation`-style repair on a *copy* (goose) is low-cost insurance against dangling tool calls looping the model; partial-apply + structured failure report as the retry prompt (aider) converts model mistakes into recoverable ones; re-send-with-error-message for invalid JSON and hard-fail on missing finish event (opencode) are minimal viable behaviors.

## 2. Confirmation / risk gating / permissions

### opencode
- Permission check before a tool runs: `Permission.Service` consulted in `packages/core/src/tool/plugin/websearch.ts` lines 60–66.
- Tool allow-list: the server only registers tools defined in the schema (`packages/schema/src/tool.ts`).
- Destructive-op gating: tools marked `RiskWrite`/`RiskExec` require user confirmation in the TUI (`packages/tui/src/feature-plugins/confirm.ts`, not quoted in notes).
- Plugin sandboxing: plugins run in isolated workers; the MCP client isolates network calls.
- Abort on missing provider: `WebSearch.ProviderRequiredError` aborts the flow if no provider is selected (lines 83–84 in `websearch.ts`).

### goose
- `ToolConfirmationCoordinator` (`goose/src/agents/tool_confirmation_coordinator.rs`) tracks `SessionToolConfirmationState` per session and exposes `ConfirmationAnswer` (Approve/Deny/DenyAll/ApproveAll); consults per-session state to short-circuit repeat prompts (the "ApproveAll" case).
- Executable-by-default: `request_executable` (`tool_call_state.rs`) reads `tool_meta["goose.executable"]` — when a tool/extension marks a call executable, the coordinator skips the prompt. Policy carried *on the request*, not a name-based allowlist in the UI.
- No explicit `RiskWrite`/`RiskExec` split exposed to frontends; the decision is delegated to `ToolProvider`/`ToolOperation` via `ToolAccess` + `ToolCallContext` (`goose/src/agents/tool_execution.rs`). The local shell tool (`crates/goose/src/agents/platform_extensions/developer/shell.rs`) is the primary confirmation gate.

### t3code
- Approval state: `McpProviderSessions.ts` (~lines 280–295) — `approvalRequests` is a per-thread map of pending approval requests with `takeApprovalRequest`, `recordApprovalRequest`, `forgetApprovalRequest`; the `approvalRequestsShownBy` Ref tracks which provider instances already showed approvals, avoiding duplicates across reconnects.
- ACP approvals: emitted as `runtime_request.updated` events (`OrchestrationV2RuntimeRequest`, `provider-acp/adapter.ts` ~lines 9105–9117: `status: "pending"`, `responseCapability: { type: "live", providerSessionId }`) and resolved via the ACP `session/request_permission` protocol.
- Deferred approval (`provider-acp/adapter.ts` ~lines 9100–9118): the decision is held in a `Deferred` that the orchestrator resolves; only after the decision arrives does the adapter send the ACP response back — the server controls approval flow rather than trusting the provider's own permission model.

### aider
- `confirm_ask` (`aider/io.py` line 807) supports y/n/a-with-group; `explicit_yes_required` flips the default answer to "n" (line 867). Shell commands always use `explicit_yes_required=True`; creating new files and lint/test reflection loops are also confirm-gated.
- Edit preconditions (`prepare_to_edit` → `allowed_to_edit`, `base_coder.py` line 2191): gitignored file → skip + warn; missing file → `confirm_ask("Create new file?")` + touch; untracked file → confirm.

### crush
- Modes (`internal/permission/permission.go:57-74`): `Normal` — prompts for all non-safe commands; `Yolo` — never prompts, **refuses** dangerous commands; `Sysadmin` — never prompts, refuses nothing.
- Race-safe resolution: requests are pending entries `{req, respCh}`; `resolve()` atomically `Take`s the entry so racing UIs resolve exactly once ("the first caller wins, the rest become no-ops"); the stored request — not the client's echo — is what gets recorded as approved.
- Session grants keyed by `PermissionKey{SessionID, ToolName, Action, Path, Grant}`; for bash, `Grant` carries the command because "Path is only the working directory... without this, approving `ls` for the session would approve every later command run in the same directory, `sudo` included" (lines 187–193). `GrantPersistent` records the auto-approve entry only if it wins the race against a Deny (lines 296–304).
- `SessionScope` serializes prompts per scope (one at a time per scope; scopes never wait on each other). Subagent sessions inherit auto-approval only from an already-auto-approved parent (`autoApproveSessions` + `InheritAutoApproval(parent, child)`). `WithHookApproval(ctx, toolCallID)` short-circuits the prompt when a PreToolUse hook pre-approved the call (unexported context key bound to the specific call ID). `PromptObserver` runs off the requesting goroutine.
- Dangerous shell commands (`internal/agent/tools/bash.go`, `safe.go`): `defaultBlockedCommands` (~90 names, bash.go:96+) — network/download tools, privilege escalation, **indirect execution** (env, eval, nohup, xargs — "run commands the check can't see"), package managers, system modification; config can extend/shrink the list (`resolveBlockedCommands`). Classification is structural, not substring: `shell.CheckCommand(command, blockFuncs)` returns a `CommandCheck` with matched names, wrappers, hidden commands and a reason; wrappers-by-path treated as opaque.
- Auto-approve path (`autoApproved`, bash.go:379–390): command matches the user-extensible safe list, the block list doesn't name it, and any git it runs passes `UntrustedGitConfig`. Safe list shape (`safe.go:21-41, 93+`): `safeCommand{argv, restrictFlags, allowFlags, denyFlags, requireFlag, allowOperands}` — exact leading-token match plus flag policy (date denies `-s`; read-only git porcelain with deny flags incl. `--submodule`; `git config` read forms distinguished by `requireFlag`).
- Prompt path (bash.go:307–348): yolo mode refuses with an actionable message naming the way out; otherwise `permissions.Request` carries `Danger` and a `GrantKey` — program-wide for safe programs, **exact command** for dangerous ones (`bashGrantKey`, safe.go:272–276). After approval, `shell.Approve(blockFuncs, check)` waives exactly what the prompt showed and keeps the block list for the rest of the line — "approving one command cannot carry another on the line past it" (bash.go:350–357).
- Fetch tool requires a permission per URL (action `"fetch"`, `fetch.go:91-108`), http(s) only, timeout capped at 120 s. OS-level sandboxing: NOT FOUND — confinement via working-dir roots, block lists, and prompts.

### albatross
- Not captured in notes.

| Competitor | Gating unit | Repeat-approval | Distinctive |
|---|---|---|---|
| opencode | per-tool `Permission.Service` consult | not captured in notes | `RiskWrite`/`RiskExec` TUI confirm; schema-defined tool allow-list |
| goose | per-session coordinator state | Approve/Deny/DenyAll/ApproveAll answers | executability as `tool_meta` on the request |
| t3code | per-thread `approvalRequests` map | `approvalRequestsShownBy` dedupe across reconnects | orchestrator-held `Deferred`; server owns the decision |
| aider | per-action `confirm_ask` | y/n/a-with-group | `explicit_yes_required` for shell; gitignore-aware edit preconditions |
| crush | per-scope serialized prompts | session grants keyed incl. exact bash command | structural block-list check; grant waives exactly what was shown |

**Implication for lt:** lt's `Risk() >= RiskWrite` confirm model sits between goose's single gate and crush's structural checks; the cheap additions are crush's "grant carries the exact command" keying (so approving `ls` can't cover `sudo`) and goose's policy-on-the-request metadata so tools can declare themselves safe to auto-run.

## 3. Checkpoints / undo / session persistence / forking

### goose
- SQLite storage: `goose/src/session/session_manager.rs` — `SessionManager` backed by a `sqlx` SQLite pool. `CURRENT_SCHEMA_VERSION: i32 = 18` (line 38); `run_migrations` (line 1405) applies numbered migrations 1→18 idempotently, including a legacy JSON→SQLite import path. Tables: `schema_version(version, applied_at)`; `sessions(id, name, description, user_set_name, session_type, working_dir, created_at, updated_at, extension_data, ...)` (line 1169); `messages` (with `metadata_json`, line 1210); `usage_ledger` (line 1228). Schema-version table + `INSERT OR IGNORE` makes migrations safe to re-run; `SessionUpdateBuilder` batches metadata edits.
- Resident sessions: `goose/src/agents/session_runtime.rs` — `SessionRuntime` keeps an `LruCache` of resident sessions and an `IndexMap<connection, Attachment>` per session so one session can attach to multiple clients (last attach = who the session currently talks to); `is_open`/`is_attached`/`detach` manage fan-out.
- Auto-naming: `goose/src/session/session_naming.rs` — after `MSG_COUNT_FOR_SESSION_NAME_GENERATION` (= 3) user messages, goose generates a title from short quoted/lead text + `strip_xml_tags`; the `user_set_name` flag distinguishes auto-generated names (overridable by the user).
- Undo/fork: not captured in notes.

### t3code
- Fork lineage: `ThreadForkService.ts` (~lines 137–148) records `parentThreadId`, `relationshipToParent: "fork"`, `rootThreadId`, optional `sideChatContextThreadId` and `sideChat`. Fork checks: side chats cannot fork side chats; subagents cannot start side chats; only settled/completed/waiting/failed/interrupted/cancelled runs can be forked; native context preserved only for forks with `strong` native thread refs.
- Strong-ref handoff (~lines 182–196): `sourceTokenUsage` carried forward only when the source run status is `completed`/`waiting` AND `nativeThreadRef.strength === "strong"`, else `undefined` with error "Source provider thread does not expose a strong native thread ref." Portable handoffs rebuild context from historical turn items.
- Git workspaces & checkpoints: `ThreadLaunchWorkspaceStrategy` (`ThreadLaunchService.ts` ~lines 84–98) — `root` | `existing_worktree` | `worktree` (temp git worktree from a base ref). `CheckpointService.ts` (~lines 194–223) links threads to git worktrees; "Records a missing checkpoint without touching git, for side chats sharing a parent's worktree." `WorktreeBranchSync.ts` synchronizes branch state between the T3-managed worktree and the native provider session.
- History reconstruction: `selectHistory` (line 285+) — priority-based selection (conversation items over reference items `dynamic_tool`/`web_search`); max 20 omitted items listed with truncation; `historyResponseItems`/`renderHistory` produce Anthropic-compatible arrays or plain text; each message rendered with a `[Historical role; kind; source; item=id; status=...]` header preserving provenance across providers.

### albatross
- Persistence: sessions stored as `.jsonl` files in a session directory (`src/session.rs:56`); each line is a `SessionEntry` containing a timestamp and a `ChatMessage` (`src/session.rs:12`); a corresponding `.meta.json` stores the session title and pinned status (`src/session.rs:27`).
- Original note claim (§5): "**Not found**: Implementation of `/undo` and `/path fork` was not found in the provided source files."
- **Correction (orchestrator-verified 2026-12-21, direct grep of clone):** albatross DOES have `/undo` — `src/commands/session.rs:522` (`cmd_undo`, backed by `turn_checkpoint.rs`; integration test `integration_two_turns_undo_reverts_last_only`) — and `/path fork` — `src/commands/session.rs:85`, implemented with `session_paths.rs` (`fork_message_index`; subcommands fork/switch/diff/pick/drop/status).

### opencode
- Session storage: persisted in a SQLite database (`packages/core/src/database/sqlite.*.ts`); the `Session` model stores metadata, messages, and instruction entries.
- Resume token: read at CLI start (`packages/cli/src/main.rs` line 27) via `env::take_resume_token()`.
- Session API: CRUD endpoints under `/api/session/*` (`packages/protocol/src/groups/session.ts`).
- Instruction entries: stored via the `session.instructions.entry` API; updates are incremental and do not rewrite the whole system prompt.
- Undo/fork: not captured in notes.

### aider
- Durable state between sessions is git itself (auto-commits) plus the history file; no separate session-store format found beyond these.
- `/undo` (`aider/commands.py` `cmd_undo`, line 553) is strictly session-scoped and precondition-checked: last commit hash must be in `self.coder.aider_commit_hashes` (commits this chat session made) — otherwise it refuses and points at manual `/git reset --hard HEAD^` with a destructive warning (lines 573–578); merge commits (>1 parent) refused (line 581); any changed file dirty on disk → refuse, "stash them first" (line 591); file absent from the previous commit's tree → refuse (line 599); already pushed to origin → refuse (lines 615–621). Restore = per-file `git checkout HEAD~1 <file>` then `reset --soft HEAD~1` (lines 626–644), with a full restored/unrestored report if any file fails.
- Chat history file is append-only and self-disables on write failure: "Warning: Unable to write to chat history file ..." then `self.chat_history_file = None` (`aider/io.py` lines 1128–1136).

### crush
- Storage: pure-Go SQLite (`modernc.org/sqlite`), file `crush.db` in the data dir (plus `-wal`); schema managed by goose migrations (`internal/db/migrations/`, 18 files from `20250424200609_initial.sql` to `20261201000001_add_compaction_ledger.sql`). No at-rest encryption.
- Schema highlights: `sessions` (id, `parent_session_id`, title, `message_count` maintained by INSERT/DELETE triggers, prompt/completion tokens, cost); later migrations add `summary_message_id`, `is_summary_message`, todos, channel, `summary_cut_message_id`, provider/prism-model/model-name columns on messages. `messages`: one row per message; `parts TEXT NOT NULL default '[]'` — JSON array of typed parts (text, tool call, tool result, reasoning...). `files`: **versioned file content per session** (`UNIQUE(path, session_id, version)`) — the file-history backing diffs/undo, not just storage. `compaction_ledger`: append-only distilled memory rows.
- Session model (`internal/session/session.go:59-83`): `SummaryMessageID`, `SummaryCutMessageID` ("the first message the checkpoint left untouched... Empty when a checkpoint replaced the whole transcript"), and `PrevSummary*` for one-level undo. `EstimatedUsage` stays in an in-memory map so fetch-modify-save paths don't clear the UI "~" marker (lines 120–124).
- Subagent sessions: `CreateTaskSession(toolCallID, parentSessionID, title)` uses the tool call ID as the session ID; `ParseAgentToolSessionID` encodes `(messageID, toolCallID)`. Deletion must remove descendants explicitly because the parent link has no foreign key (session.go:194–208); space reclamation runs coalesced on a 5 s interval (`db.Reclaim`).
- Title generation: dedicated child session (`CreateTitleSession`, `"title-" + parentID`), small→large model fallback, with a guaranteed fallback rename so "the session always gets a title even if every path below fails or the context is cancelled" (agent.go:2781–2793).
- Resume: no separate snapshot format — resume is reconstruction. `GetLast`/`List` pick the session; the agent rebuilds the model-facing view via `getSessionMessages`: tail read from the checkpoint boundary, checkpoint hoisted to the front as a user turn, dangling state falls back to the full transcript; `repairInterruptedToolCalls` (settle.go) then makes any orphaned tool calls valid before the next request.

| Competitor | Undo unit | Mechanism | Safety bounds |
|---|---|---|---|
| aider | git commit per accepted edit batch | `/undo`: per-file checkout from `HEAD~1` + `reset --soft HEAD~1` | scoped to the session's own commit hashes; refuses merge/dirty/pushed/absent |
| crush | compaction checkpoint (summary msg + cut ID + prev pointer) | one-level undo restores the previous checkpoint, not raw history | plus versioned `files` table for file-history diffs/undo |
| t3code | thread fork + git worktree checkpoint | fork lineage record; `CheckpointService` links thread↔worktree | only settled runs forkable; `strong` native ref required for context carry-over |
| albatross | turn checkpoint (corrected finding) | `cmd_undo` reverts the last turn only (per test name) | `/path fork` forks at a message index |
| goose | not captured in notes | SQLite + migrations (schema v18) | — |
| opencode | not captured in notes | SQLite sessions + resume token | — |

**Implication for lt:** aider's bounded undo (own commit hashes + preconditions, checkout-from-parent + soft reset) is directly portable to lt's git use; crush's checkpoint-as-data (cut ID + prev pointer, one-level undo) shows how to make compaction reversible without a snapshot format.

## 4. Context management / compaction / small-window handling

### opencode
- Prompt compaction: `packages/ai/src/cache-policy.ts` lines 103–112 — `markSystemBoundaries` drops cached system parts when budget exhausted; the `Budget` type limits how many system parts can be sent, preventing prompt overflow.
- System-prompt handling: system messages are converted to `<system-update>` user text and folded into `request.tools` (comment in `packages/ai/src/api.ts` line 493).
- Usage aggregation: `addUsage` in `loop.ts` (lines 113–124) merges per-step usage counters so token limits are respected across loops.

### goose
- Compaction engine: `oi-kit-context-management` — `compact(model, estimator, input, output)` (`lib.rs` line 51) takes a `CompactionModel`, optional `TokenEstimator`, and `CompactionInput`/`CompactionOutput` trait objects; calls `summarize()` with the input messages + templates, then writes the summary back through `output.set_summary` / `set_usage`.
- Message formatting: `format_message_for_compacting` (`format.rs`) renders a `Message` to text for the summarizer: text content, `[image: mime]`, `[document: name (mime)]`, and `tool_request(name): json`.
- Tool-pair compaction (goose-specific): `goose/src/agents/state_machine/ops_tool_pair_compaction.rs` — replaces whole tool request/response pairs with compact summaries. `tool_ids_to_summarize` selects IDs below a token cutoff; `summarize_tool_call` renders the pair. A message can carry multiple sibling calls, so the *entire message pair* is summarized as a group and then hidden (per-message visibility); the `pair.len() != 2` guard skips malformed pairs.
- Templates: `templates.rs` — `builtin_template(name)` returns a `MiniJinja` template; `render<T: Serialize>` renders it. Goose's templates are MiniJinja files, not embedded strings.

### crush
- Window math (`internal/compaction/compaction.go:1-250`): `ShouldCompact(used, cw, maxOut)`: **`cw <= 0` → false** (protects unknown/local windows from first-turn summarization); else `cw - used <= Reserve`. `Reserve`: 20% of the window, or fixed 20k when the window > 200k, raised to `min(maxOutputTokens, 25%*cw)` if larger. `TailBudget`: configured value wins up to `min(25%*cw, ≥4096)`; else `max(15%*cw, 4096)`; for `cw <= 0`, configured value or a 20k default. `Overhead` = measured `reportedPromptTokens − estimatedMessages`, capped at 50% of the window — how crush accounts for system prompt + tool schemas by measuring, not sizing the JSON (comment at `agent.go:1741-1743`). `UsableWindow = max(cw−overhead, cw/2)`. Checkpoint output budget clamped to [1024, 8192]; `RegionLimit` = 60% of the usable window. `DefaultPolicy{KeepRecentTokens: 20_000, MinTailTurns: 2}`.
- Cut planning (`Plan`, compaction.go:273-344): one pass of prefix token estimates; walk backward until the tail reaches `KeepRecentTokens`, then `snapForward` to the next user-turn boundary (`validCuts` = messages where `Role == User`); tail ceiling = `min(ceilingFor(policy), MaxTailShare × transcript)`; widen backward to honor `MinTailTurns` only while under the ceiling. The ceiling is a **post-condition**: if the chosen cut still keeps too much, `tighten` moves it forward to the first *safe* boundary that fits — which may split a turn (`SplitTurn` flag). `safeCuts` (363-392): indices where every non-provider-executed tool call already has its result on the same side of the cut — "a cut never separates a tool call from its result".
- Pruning (`prune.go`): cheaper, non-model pass that trims stale tool output from every request (storage untouched). Pruned results marked `prunePrefix = "[tool output pruned:"`; errors keep a 200-char preview ("that line is what tells the next model not to repeat the attempt"); the spill pointer `full output: (\S+)` is always preserved "or pruning would destroy the only pointer to the bytes".
- Estimation (`estimate.go`): `charsPerToken = 4`, `framingTokens = 16` per tool call/result, `imageTokens = 1600` per image part. Usage fallback (`internal/agent/usage_fallback.go`): when the provider reports all-zero usage, tokens estimated as `(len(s)+3)/4` over messages plus step content including media bytes; carries an `estimated bool`, persisted as `Session.EstimatedUsage`, shown as a "~" marker (session.go:66, 120-124).
- Checkpoints (`checkpoint.go`): structured, machine-parseable — `Info` with attributes rendered into the summary text and parsed back (`Render`/`ParseInfo`/`parseAttrs`/`parseProse`), plus `Preview` (summary + cut metadata) for the confirm/discard flow.
- Ledger (`ledger.go` + migration `20261201000001_add_compaction_ledger.sql`): append-only distilled memory rows per session (`kind`, `text`, `relevance`, `sources`, `retires`; unique `(session_id, seq)` — "the seq is the ledger's only clock, so a duplicate would fork history"). Migration comment: "Compaction renders a checkpoint from these rows **without a model** when any exist." Budgeted rendering via `Select(budget)`/`Render(budget)`.
- Transcript (`transcript.go`): before summarizing, the full pre-checkpoint region is written to disk (`WriteTranscript(dir, sessionID, summaryID, msgs)`) and the path handed to the summary prompt — "the checkpoint sends the model there for what pruning hid"; the dir is pruned over time.
- Summarize run (`agent.go` `runSummarize`, 1704-1900+): PreCompact hook can block (`ErrCompactionBlocked`); an existing checkpoint in context is merged rather than re-summarized (`splitCheckpoint`); plans against the **pruned view** (what the model actually sees); if the full region exceeds `RegionLimit`, summarizes the pruned view instead — "summarizing what the model was actually shown" because some servers truncate rather than reject oversized requests; signed Anthropic thinking blocks are stripped from the summarized messages; compaction is a **visible pause** (`publishSummarizing(start)` + deferred closing event "always, including on cancel and failure"); the summary is stored as a real message row (`IsSummaryMessage: true`); commit sets `PrevSummaryCutMessageID = SummaryCutMessageID` then `SummaryCutMessageID = preview.CutID` (agent.go:2100-2103) — one level of undo restores the previous checkpoint "instead of falling all the way back to the raw history" (session.go:73-77). `buildSummaryPrompt` (3451+): "Write the checkpoint for the conversation above." + `<recorded_memory>` (ledger entries attached verbatim: "do not restate them... If the conversation above contradicts a recorded entry, say so explicitly rather than quietly following either") + optional `<instructions>`.
- Resume/replay read path (`getSessionMessages`, agent.go:2476-2536): reads only the tail from the boundary (`ListFromSummary`) — "The full transcript can be tens of megabytes on the single shared connection"; the checkpoint row sits after the kept turns in creation order but is moved to the front and presented as a user turn; a dangling checkpoint/cut falls back to the **full** list — "must not silently erase history".
- Unknown context window disables the whole compaction machinery: `ShouldCompact` false for `cw <= 0` (compaction.go) and the StopWhen auto-summarize check never fires (agent.go:1364-1397) — local models with no discoverable window simply never auto-compact, deliberately.

### t3code
- Handoff caps (`handoffBudget.ts` ~lines 15–20): `DEFAULT_HANDOFF_TOKEN_CAP = 16_000`; `HANDOFF_BYTE_CAP = 64_000`; `estimateTextTokens` = `Math.ceil(Buffer.byteLength(text) / 4)` — "Stored history is mostly prose and tool output, about four UTF-8 bytes per token."
- Budget formula (~lines 114–141): `window = min(model window cap, maxTokens cap, autoCompactThreshold)`; `native = usage?.usedTokens ?? nativeContextEstimate`; `current = byteLength(JSON.stringify(userText)) + attachmentTokenAllowance`; `workReserve = min(max(16_000, ...), ceil(window/2))`; result = `max(0, min(handoffByteCap(tokenCap), window − native − current − workReserve))` — the handoff can never consume the entire context window.
- History selection: `selectHistory` (line 285+) prioritizes conversation items (`user_message`, `assistant_message`, `proposed_plan`, `error`) over reference items (`dynamic_tool`, `web_search`); lists at most 20 omitted items with truncation; provenance headers per message (see §3).

### aider
- Repo map (`aider/repomap.py`): symbol-level context instead of embeddings. On-disk tag cache `.aider.tags.cache.v{CACHE_VERSION}` (line 43) backed by `diskcache.Cache` (line 220), keyed per file with mtime (lines 241–262); `sqlite3` errors classified separately (`SQLITE_ERRORS`, lines 6, 32). Symbol extraction via tree-sitter (`grep_ast.TreeContext`/`filename_to_lang` line 15, `tree_sitter.Query` line 19). Ranking: `nx.MultiDiGraph` (line 470) with definer→referencer edges per identifier; unreferenced definitions get a self-edge of weight 0.1 (lines 472–479); snake_case identifiers get a weight multiplier (line 489+); PageRank `ranked = nx.pagerank(G, weight="weight", **pers_args)` (line 525) with a fallback rerun without personalization on error (line 529).
- Personalization inputs (lines 381–445): base `personalize = 100 / len(fnames)` (line 383); files in the chat get +personalize (lines 424–426); filenames mentioned in the message use `max(current, personalize)` to avoid double counting (lines 428–430); path components/basenames matching `mentioned_idents` add +personalize once (lines 432–442).
- Budget: default `map_tokens=1024` (line 49); with no chat files the budget expands to `min(map_tokens * map_mul_no_files (default 8), max_context_window - 4096 padding)` (lines 122–132); `max_map_tokens <= 0` → no map at all (lines 111–112); `RecursionError` during ranking → "Disabling repo map, git repo too large?" and `max_map_tokens = 0` permanently for the session (lines 143–145). Fitting tags: iterative narrowing — `middle = min(int(max_map_tokens // 25), num_tags)` (line 676); accept a candidate if within budget and best so far, or if relative error improves (lines 689–691). Fast token estimation: sample every 100th line and scale (lines 89–101).
- Chat summarization (`aider/history.py` `ChatSummary`): default budget `max_tokens=1024` (line 8); `summarize_real` (line 33): if everything fits and depth == 0, return unchanged; otherwise split head/tail so the tail holds up to half the budget and the head ends on an assistant message (lines 46–67); keep as many head messages as fit in `model_max_input_tokens - 512` buffer (lines 73–84); summarize the kept head; if summary+tail still exceeds the budget, recurse with `depth + 1`, capped at depth 3 (lines 43, 96). `summarize_all` (line 98) renders the transcript as `# USER\n...\n# ASSISTANT\n...` blocks and sends it to each model in a list until one succeeds (lines 109–123); the result is prefixed with `prompts.summary_prefix` and returned as a single user-role message (lines 118–119). Guarantees alternation after summarizing: appends `{"role": "assistant", "content": "Ok."}` if the last message isn't assistant (summarize, lines 27–31).
- Context overflow: `check_tokens` (base_coder.py line 1396) errors and asks "Try to proceed anyway?" when estimated input ≥ `max_input_tokens`; `ContextWindowExceededError` → exhausted state (`show_exhausted_error`, line 1628); `FinishReasonLength` → resend with assistant prefill if `supports_assistant_prefill`, else exhausted.
- Ollama dynamic context: `num_ctx = int(token_count(messages) * 1.25) + 8192` injected per request (`models.py` lines 1012–1014) — grows Ollama's `num_ctx` to fit the actual prompt each time.

### albatross
- Not captured in notes (notes record only: "Context Length: Not explicitly handled in the analyzed files; uses `estimated_input_tokens` for cost calculations (`src/commands/route.rs:782)`").

| Competitor | Budget signal | Compaction trigger | Unit kept atomic |
|---|---|---|---|
| crush | provider-reported prompt tokens vs own estimate (`Overhead`) | `cw − used ≤ Reserve`; mid-turn overflow → compact once (`overflowRetried`) | tool call+result pairs (`safeCuts`); tail ≥ 20k recent tokens |
| goose | `TokenEstimator` + token cutoff for tool pairs | `compact()` engine invocation (trigger threshold not captured in notes) | whole tool request/response message pairs summarized as groups |
| t3code | bytes/4 estimator; `window − native − current − workReserve` | computed at provider handoff (caps 16k tokens / 64k bytes) | priority-based history selection with provenance headers |
| aider | tiktoken/tokenizers counting; `map_tokens=1024` default | `check_tokens` error → ask; `ChatSummary` when context grows | repo-map symbols (PageRank); head/tail chat summary |
| opencode | `Budget` type over system parts | `markSystemBoundaries` drops cached system parts when budget exhausted | system parts |
| albatross | not captured in notes | not captured in notes | — |

**Implication for lt:** for local models the decisive pattern is crush's honesty about unknown windows (`cw <= 0` → no automatic context surgery, discover the serving window from native endpoints); goose's split (generic compaction engine + specific tool-pair operation) is the cleanest shape for adding compaction without coupling it to the loop; aider's deterministic, cacheable repo map works identically with local models where lt's RAG needs an embedding model.

## 5. Model routing / capability discovery / local-endpoint probing

### opencode
- Provider selection by model ID: `packages/ai/src/providers.ts`; local providers (`ollama`, `lmstudio`, `vllm`) are discovered at runtime and used automatically.
- Ollama detection: `packages/core/src/plugin/provider/ollama.ts` probes `http://127.0.0.1:11434`; docs show the default `"baseURL": "http://localhost:11434/v1"`.
- Parameter mapping: `client.buildRequest` (`packages/client/src/promise/generated/client.ts` lines 462–468) sets `max_completion_tokens` when required and omits `max_tokens` otherwise; temperature likewise omitted for models that disallow it (field optional in the Rust schema, `packages/ai-rs/crates/opencode-ai/src/schema/options.rs`).
- VRAM: not explicit in the TypeScript side; the Rust provider (`ollama.rs`) queries model metadata including `size` before loading.

### goose
- Capability discovery lives in the trait: `ProviderMetadata` (`oi-kit-provider-types/src/base.rs`) carries `name`, a capabilities bitmask (CHAT, TOOL_CALL, VISION, REASONING), `auth_strategy`, `default_model`, and a model `Catalog` — feature support advertised by the provider instead of special-cased in the client.
- Ollama: `OllamaOptions` + capability caching — model info is fetched **once** and cached rather than re-probed; `stream_options` gating emits reasoning/stream flags only when the negotiated model actually supports them (avoids Ollama 400s) (`oi-kit-providers/src/ollama.rs`). No active probing beyond that one fetch.

### crush
- **Port auto-detection: NOT FOUND** (no `11434`/`:1234` constant anywhere; `server_probe.go`/`root.go` probe crush's *own* socket, not LLM servers). **VRAM/GPU awareness: NOT FOUND.**
- Discovery enrichers (`internal/discover/`): an `Enricher` interface self-registers via `init()`; `IsKnownCustomProvider` = "has an enricher"; shared 10 s HTTP client; `$ENV_VAR` refs resolved; native endpoints served at root (`stripV1Suffix`).
- Ollama enricher: `POST /api/show` per model (semaphore 5) + `GET /api/ps` for loaded instances; effective window = serving context capped by the trained max (`model_info` key suffix `.context_length`); a running instance can only **lower** the window, never raise it; models lacking the `"tools"` capability are **dropped from the listing with a warning** (crush sends tool schemas on every request); `:latest` tags normalized.
- LM Studio enricher: `GET /api/v1/models` (native shape, `"models"` key not `"data"`); window = loaded instance `context_length` else `max_context_length`; vision capability surfaced; `MaxOutputTokens` omitted when 0 (`agent.go` ~1116).
- All enricher failures silently return the un-enriched model list — discovery degrades, it doesn't break. `catalog.go`: jq-program model catalogs (url/program/headers/method/body, 8 MB body cap); overlays never let a zero/false veto a reported value.
- Local-stack routing: known custom providers (litellm, llamacpp, lmstudio, ollama, omlx) route through `buildOpenaiCompatProvider` (`coordinator.go:1603-1661`); `top_k` is forced into `extra_body` (it is not in the OpenAI protocol).
- Per-provider reasoning quirks (`coordinator.go:635-1010`): merge order catwalk < providerCfg < model cfg; per-provider effort mappings (openai/azure `reasoning_effort`; anthropic/bedrock `effort` vs `thinking.budget_tokens`; gemini `thinking_budget`/`thinking_level`; openaicompat per-provider-ID switch).
- Small→large title routing (`agent.go:2796-2844`, `/no_think` suffix at 2804/2811); OpenRouter sticky session ID via `injectOpenrouterSessionID`.
- Unknown context window disables the whole compaction machinery (`ShouldCompact` false for `cw <= 0`; StopWhen auto-summarize never fires, `agent.go:1364-1397`). Usage fallback `(len(s)+3)/4` with an `estimated bool` persisted and shown as a "~" marker (`usage_fallback.go`, `session.go:66, 120-124`).

### aider
- A static per-model registry drives defaults: `edit_format` dataclass default `"whole"` (`models.py:131`), most named models `"diff"` (lines 439–588), one `"udiff"` (line 516); `editor_edit_format` (line 146) holds the architect-mode format. `--code-mode` None → inherit the previous coder's format, else `main_model.edit_format` (`base_coder.py:142-148`).
- `litellm==1.82.3` pinned (requirements line 184); lazy-imported (`aider/llm.py:16-41` — "`import litellm` takes 1.5 seconds, defer it!").
- Ollama is the only locally-accommodated endpoint: `is_ollama()` (`models.py:931`, name prefix); `send_completion` injects per-request `num_ctx = int(token_count(messages) * 1.25) + 8192` (lines 1012–1014, injected at 985) — it grows Ollama's context to fit the actual prompt each time. LM Studio/llama.cpp: not found — they ride the generic LiteLLM path.
- Unknown context window: `max_tokens = max_output_tokens = context_size` (`models.py:315-316`).
- Reasoning: `set_reasoning_effort` (line 791) sends `extra_body.reasoning.effort` for openrouter, `reasoning_effort` otherwise; reasoning models get a `max_tokens` budget (lines 855, 876–878); `parse_token_value` (line 807) accepts "8k"/"10.5k"/"0.5M".
- Model metadata: OpenRouter JSON cache with 24 h TTL at `~/.aider/caches/openrouter_models.json` (`openrouter.py:30-35`); fallback scrapes the model's web page with a 5 s timeout (`models.py:276-295`).
- Multi-model splits: architect mode pairs an architect with a coder (`architect_coder.py:7, 20-44, 47-48`); weak-model commit messages (`repo.py:326`).
- Provider-quirk defense: `sanity_check_messages` (`sendchat.py:5-26`) raises with a formatted transcript if roles don't strictly alternate; `ensure_alternating_roles` (line 29+) inserts filler messages. Retry policy: `RETRY_TIMEOUT = 60` (line 26), `request_timeout = 600` (line 28), doubling delay, retryable-flag table in `aider/exceptions.py`.

### albatross
- Routing is per-task, decided by an LLM selector, not automatic per-turn: `/route select` takes the task (`src/commands/route.rs:992`); `evaluate_coder_candidates` filters by `RoutingPolicy` (local-only, max cost, effort support; `src/model_system.rs:354`); the selector model returns JSON with `complexity`, `coderEffort`, `review`, `securityReview`, `confidence`, `candidateScores`, `reason` (`route.rs:1472/1475`, selector call at 1356); `enforce_routing_policy` checks eligibility + `min_confidence` (`route.rs:1279`), else `policy_fallback` by objective (Quality → max complexity, Cost → min cost, Balanced → Med → High → Low; `route.rs:1237`); `resolve_route` maps complexity to a `ModelRef` in the `ModelTierSet` (`route.rs:1157`); every decision is appended to `.albatross/routes.jsonl` (`RouteLedgerEvent::RouteDecision`, `route.rs:1134`).
- Tiers: orchestrator (`route.rs:1167`), coder (`route.rs:1161`), reviewer by `ReviewTier` play/production (`route.rs:1169`). The planner emits a task graph with per-task `complexity` and dependencies (`src/planner.rs:75, 88`).
- Local endpoints configured via env vars (`OLLAMA_BASE_URL` default `http://localhost:11434/v1`, `src/backends.rs:109`). **No active probing found**; relies on `BackendName`/`ModelRef` specs.
- `EffortLevel` mapped per provider: OpenRouter `xhigh` for Max, OpenAI High/XHigh/Max → `high` (`src/model_system.rs:96, 103`). Context length not explicitly handled; `estimated_input_tokens` used for cost calculations (`route.rs:782`). Metering: local models costed $0.00 (`model_system.rs:367`), cloud via `catalog::turn_cost_usd` (`model_system.rs:370`), ledger records `provider-reported` vs `catalog-estimate` (`route.rs:1424`).

### t3code
- Model catalog refreshed by events: the v2 adapter's `handleEvent` (~line 3634) handles `model.updated` to refresh the catalog — no capability probing.
- Managed service discovery is local-registration-only: `OpenCode2Service.ts` `discover` "only contacts the address in the local registration"; `isRegisteredService` validates the discovered URL matches the configured server URL (prevents redirect-to-arbitrary-host); basic auth uses UTF-8 base64 because `HttpClientRequest.basicAuth` is Latin-1 and would corrupt non-ASCII passwords.
- Provider processes spawned via `processRunner.ts` (`runProcessCore` ~line 297): bounded stdout/stderr with `maxOutputBytes`, timeouts via `timedOutResult`/`ProcessTimeoutError`, uninterruptible cleanup for children in uninterruptible sleep.
- The `effect-acp` `AcpAgent` service exposes `sessionUpdate`, `session/request_permission`, `elicitation/create`, MCP connection management, and notification streaming.

| Competitor | Learns model capabilities via | Active probing | Unknown-window behavior |
|---|---|---|---|
| opencode | model-ID provider selection; runtime discovery of local providers | Ollama probe of `127.0.0.1:11434`; Rust `ollama.rs` queries metadata incl. `size` | not captured in notes |
| goose | `ProviderMetadata` capabilities bitmask + model `Catalog` on the trait | one fetch, then cached (no re-probe) | not captured in notes |
| crush | native-endpoint enrichers (Ollama `/api/show` + `/api/ps`, LM Studio `/api/v1/models`) | yes, per startup; degrades to un-enriched list on failure | `cw <= 0` → compaction fully disabled |
| aider | static registry (edit format, budgets) + LiteLLM; OpenRouter metadata cache (24 h) | no (cached metadata; per-request `num_ctx` growth for Ollama) | `max_tokens = max_output_tokens = context_size` |
| albatross | `BackendName`/`ModelRef` specs + LLM selector per task | none found | not explicitly handled (cost estimate only) |
| t3code | `model.updated` event → catalog refresh | none | not captured in notes |

**Implication for lt:** crush's enricher design is the most complete local-first story: native endpoints yield the *effective* window (serving context capped by trained max), non-tool models are dropped before selection, and any enricher failure degrades to the plain list. goose's capability bitmask on provider metadata is the cleanest home for lt's existing per-model quirk functions (`usesMaxCompletionTokens`, temperature rejection). aider's per-request `num_ctx` growth is a one-line win for Ollama users.

## 6. Web search providers & failover

### opencode
- Providers listed via `/api/websearch/provider` (`packages/protocol/src/groups/websearch.ts` lines 10–14): a built-in **standalone** (keyless) backend plus external services such as **Claude Agent** (added in v2.2.7, changelog line 1132), which also requires no API key.
- Selection: the tool (`packages/core/src/tool/plugin/websearch.ts`) tries the default provider first; if none is set it acquires a semaphore lock and prompts the user to **allow**, **choose**, or **disable** web search (lines 67–108); the choice is stored via `websearch.select(...)` (lines 140–146); a special `"random"` option distributes calls randomly.
- Error mapping: `httpErrors` map (notes §10(c) says lines 16–19; notes §4 says 16–22 — see Inconsistencies) — 429 → *rate limited*, 401 → *authentication failed*; `ToolFailure` construction (notes §10(c) lines 176–192; notes §4 lines 176–188) handles 402 payment required (`hostedPaymentRequired`, line 21), 429/401 via the map, generic fallback otherwise; errors carry the provider ID in metadata (line 190).
- **No caching**: each query goes through the selected provider anew.
- Result shape: `output` = array of `{url, title?, content?, published?}` (lines 158–163); `content` = Markdown concatenation with heading/published date per hit (lines 164–173); zero hits → constant `NO_RESULTS` message (line 14); returns `{output, content, metadata: {provider: result.providerID}}` (line 175) — callers truncate before feeding back to the model.
- Gating: `Permission.Service` consulted before running (lines 60–66); `WebSearch.ProviderRequiredError` aborts when no provider is selected (lines 83–84).

### crush
- Backend: DuckDuckGo **lite HTML endpoint** (`search.go:68`, `https://lite.duckduckgo.com/lite/?q=`) — no API key. Randomized User-Agent/Accept-Language per request; HTTP 202 or anomaly markers ("Unfortunately, bots use DuckDuckGo too") map to an explicit rate-limit error "rather than parsing it into an empty result set"; `maybeDelaySearch()` paces repeated searches; results capped at 20.
- Code search: separate `sourcegraph` tool (`sourcegraph.go`) — a second search backend aimed at source code.
- Web fetch (`fetch.go`): 100 KB cap; reads past the limit by a slack so a secret straddling the boundary stays whole before redaction; UTF-8 validation; html→markdown (JohannesKaufmann/html-to-markdown), html→text (goquery), or body-only HTML; `redact.Hide` before the cut; truncation noted inline; a save variant streams to disk under the working dir with a longer timeout; the tool description advertises `gh` CLI availability when present.
- Failover patterns observed across the app: title small→large model; DDG throttle → explicit error (never silent empty); fetch non-200 → status text surfaced to the model; enricher failure → un-enriched model (degraded, not broken); token refresh failure → proceed with stale token, logged; compaction region too big → summarize the pruned view instead of failing.

### goose / t3code / aider / albatross
- Not captured in notes (none of the four notes has a web-search section).

| Competitor | Search backends | Key handling | Failover behavior |
|---|---|---|---|
| opencode | standalone keyless + Claude Agent (keyless) + external services | semaphore prompt allow/choose/disable; `"random"` distribution; provider ID in error metadata | provider-level only (user picks); no result caching |
| crush | DuckDuckGo lite (no key); Sourcegraph for code | anomaly markers → explicit rate-limit error; pacing delay; cap 20 | explicit error, never silent empty; fetch non-200 → status text to model |
| goose | not captured in notes | — | — |
| t3code | not captured in notes | — | — |
| aider | not captured in notes | — | — |
| albatross | not captured in notes | — | — |

**Implication for lt:** for a keyless local-first default, crush's DDG-lite approach (explicit anomaly detection, pacing, hard cap, never-silent-empty) is the pattern to copy; opencode's allow/choose/disable prompt with a stored selection (and `"random"` fallback) is the right UX shell around any provider chain; keeping the tool cache-free and truncating at the call site (opencode) keeps it thin.

## 7. TUI / event-stream architecture

### opencode
- `packages/tui` — TypeScript (Solid), "Bubble‑Tea‑style" terminal UI rendering chat, progress, logs; `packages/ui` is a separate React web UI; `packages/server` serves HTTP + websockets.
- The frontend consumes the same `Stream<StreamEvent>` the loop drives: `collect` in `packages/ai/src/loop.ts` works uniformly over SSE or WebSocket (§1). Deeper TUI internals: not captured in notes.

### goose
- Effects flow through `Emitter` channels to frontends; the agent core never writes stdout — the same engine backs a CLI REPL, a Bubble Tea TUI, and headless server modes (`oi-kit-agent/src/machine.rs`, step loop lines 169–227).
- Biased `tokio::select!` ordering makes the cancellation branch win over step completion, guaranteeing interruption even mid-stream; `finalize_cancellation` flushes partial tool/output (§1).

### crush
- Typed pubsub bus with delivery tiers (`internal/pubsub/broker.go`): `Publish` is lossy (drop counters); `PublishMustDeliver` is bounded-blocking with a 50 ms per-subscriber timeout; coalescing keeps one pending event per key; buffer size 4096; a closed overflow channel surfaces as `PayloadTypeResync`. Terminal events use must-deliver so a slow UI cannot lose a turn-end; token deltas use lossy publish + coalescing.
- TUI = one large Bubble Tea model; `ui.go` dispatches a giant `switch` over typed events: `pubsub.Event[notify.RunComplete]` (ui.go:1207), `permission.PermissionRequest` (ui.go:1546), `mcp.Event` (ui.go:1533), `terminal.Request` (ui.go:1594) (dispatch range ui.go:1203-1600).
- Remote clients get a sequenced, resumable event log (`internal/backend/eventlog.go`): IDs `<epoch>-<seq>` (epoch random per workspace instance, so a restarted server's IDs can't collide); recent events buffered; `SubscribeEventStream(ctx, wsID, lastEventID)` returns `Replay []SequencedEvent` or a `Resync` reason ("unknown, out of the buffer, from another epoch, or before a gap") plus a `ResyncID` positioning the client at the latest event (eventlog.go:89-128); an `Overflow` channel closes when drops occur and the stream should end and resume (eventlog.go:105-109).
- Out-of-order reconciliation for queued prompts: the non-interactive run mints a per-call RunID so "the stream loop would exit on whichever RunComplete arrived first for the same session and drop the queued prompt's output" (`internal/cmd/run.go:339-347`); the terminal `notify.RunComplete` echoes the RunID.
- Two topologies: local mode (in-process TUI over the backend) and remote mode (server + thin client; `internal/client/proto.go` exposes `SubscribeEvents`, `SendMessage`, `CancelAgentSession`).
- `internal/event/` is **PostHog telemetry only** (endpoint `https://data.charm.land`) — not the agent event system; do not conflate.

### t3code
- Unified event model: the `ProviderAdapterEvent` tagged union — 16 types (`packages/provider-core/src/server/ProviderAdapter.ts` lines 136–307): `app_thread.created`, `provider_session.updated`, `provider_thread.updated`, `provider_turn.updated`, `node.updated`, `subagent.updated`, `message.updated`, `turn_item.updated`, `steer.updated`, `background_work.updated`/`lost`, `command_output.delta`, `prompt_suggestion.updated`, `runtime_request.updated`, `plan.updated`, `turn.terminal`.
- Two-stage pipeline in every adapter: transport decode (SSE or ACP JSON-RPC over stdio) → semantic normalize into the union → `Queue.offer(events, event).pipe(Effect.asVoid)` (v1 adapter ~line 1374, v2 ~line 987, ACP ~line 3835).
- v1 wake/admission reconciliation in `acceptEvent` (lines 3156–3251): `eventPermit` gate; events buffered into `wake.events` until the wake's `admission` Deferred resolves; root session status (`busy`/`idle`/`retry`/`error`) gates admission — handles native events arriving out of order.
- v2 transport: ACP over a local HTTPS server with SSE; `SILENT_STREAM_TIMEOUT = "45 seconds"` (heartbeats arrive every 10–15 s; longer silence means the stream is stuck); undecodable frames are logged and dropped, not fatal (forward compatibility with provider upgrades); `handleEvent` (3634–3741) dispatches by type, with `held` buffering pushing events onto the latest wake while held (~lines 3728-3739); `route` (3743–3902) dispatches into `onTurnEvent` (3096+).
- Block tracking: `emitText` (1295+) keeps a per-turn `texts` Map keyed `${assistantMessageID}:${kind}:${ordinal}`, emitting `turn_item.updated` with `status: "running"`/`"completed"` and tracking when the final block is still streaming (OpenCode only saves block text on block end); `emitTool` (1508+) tracks tools in a `turn.tools` Map of `id → {name, input}`.
- Bounded collection: `collectStreamText.ts` (~lines 30–36) `collectUint8StreamChunks` folds chunks against a `maxBytes` cap. Server-side delta coalescing: `ProviderTextDeltaCoalescer` (~lines 43–47, `flushIntervalMs`) buffers deltas per (turnId, itemId) and flushes on interval or completion — reducing write amplification versus persisting per chunk.
- ACP protocol layer (`effect-acp/protocol.ts`, ~lines 97–107): `onUndecodableNotification` drops malformed notifications without crashing the reader; `transformSessionUpdate` allows intercepting/sanitizing updates; `acpRequestIdentity` prefixes JSON-RPC request IDs with `$t3:jsonrpc:` to namespace them against native IDs.
- Terminal failure & finalization: v2 `failAll` (3907–3928) fails every active turn with `transport_error` class and `broken` thread disposition; `finishTurn` (2591+)/`finalizeTurn` (2502+) run under an uninterruptible mask; `backfill` (3929+) replays message history after reconnect (§1).

### aider
- prompt_toolkit REPL, no event bus: `prompt-toolkit==3.0.52` (requirements line 260), `rich==14.3.3` (line 344); `aider/io.py` is the prompt_toolkit UI hosting confirmations and the history file; replies stream straight to the terminal (streaming paths at `base_coder.py` lines 424, 1900); input history via prompt_toolkit `FileHistory`.

### albatross
- Not captured in notes (no TUI/event-stream section; the notes cover routing, plans/critic, sessions, metering).

| Competitor | Engine→frontend channel | Ordering / reconciliation | Resumability |
|---|---|---|---|
| opencode | Effect `Stream<StreamEvent>` consumed by `collect`; Solid TUI | SSE and WebSocket treated uniformly | not captured in notes |
| goose | `Emitter` channels; core never writes stdout | biased `tokio::select!` (cancellation wins) | not captured in notes |
| crush | typed pubsub with delivery tiers (lossy vs must-deliver) + per-key coalescing | RunID correlation; epoch-scoped sequence IDs | yes: `Replay`/`Resync` from the event log |
| t3code | tagged-union queue (16 types) behind every adapter | `eventPermit` + `held` buffering; 45 s silent-stream timeout | `backfill` replays history after reconnect |
| aider | direct streaming into a prompt_toolkit REPL | n/a | file-backed input history only |
| albatross | not captured in notes | — | — |

**Implication for lt:** crush's two-tier delivery (must-deliver for terminal events, lossy + coalesced for deltas) is directly portable to lt's `Agent.Emit` seam; t3code's normalize-early-to-a-tagged-union with undecodable frames logged-and-dropped is the robust shape for multi-provider adapters; goose's Emitter split confirms lt's existing "core never prints" direction.

## 8. Eval / test-harness patterns

### aider
- `benchmark/` is a serious eval harness: `benchmark.py`, `rungrid.py`, `swe_bench.py` (+ `swe-bench.txt`, `swe-bench-lite.txt`), `over_time.py`, `plots.py`, `problem_stats.py`, `prompts.py`, `refactor_tools.py`, plus per-language test scripts (`clone-exercism.sh`, `cpp-test.sh`, `npm-test.sh`, `docker.sh`) — it runs SWE-bench, Exercism problems, and time-over-cost plots.
- `tests/` layout: `basic/`, `browser/`, `fixtures/`, `help/`, `scrape/`.
- The shared search/replace engine ships its own offline harness: `search_replace.py`'s `main()`/`proc()` scores each match strategy pass/WRONG/fail against a "correct" reference file.

### albatross
- Critic grading rubric: weighted criteria, defaults Quality 3.0, Originality 2.0, Craft 2.0, Functionality 3.0 (`src/rubric.rs:63`); the **harness** — not the model — computes `weighted_total` by normalizing 0–10 scores against total weight (`rubric.rs:41`); a pass requires `weighted_total >= pass_threshold` (default 7.0, `rubric.rs:262`). Keeping the verdict in code prevents grade inflation.

### goose
- The only test pattern recorded: `oi-kit-providers/src/openai_compatible.rs` carries explicit wiremock tests for SSE framing and error translation (via `map_http_error`, shared with the OpenAI provider); `GOOSE_PROVIDER_SKIP_BACKOFF` skips backoff sleeps in tests. No eval harness captured in notes.

### opencode / crush / t3code
- Not captured in notes.

**Implication for lt:** aider's per-format offline scorer (pass/WRONG/fail vs a reference file) is the cheapest template for validating lt's edit formats before any SWE-bench-scale run; albatross's split — model scores criteria, code computes the weighted verdict — is directly reusable for any critic feature.

## 9. Corrected findings & open questions

### Correction (orchestrator-verified 2026-12-21, direct grep of clone)
- **albatross undo/fork.** The note's original claim (§5, verbatim): "**Not found**: Implementation of `/undo` and `/path fork` was not found in the provided source files." Direct grep of the clone shows both exist: `/undo` at `src/commands/session.rs:522` (`cmd_undo`, backed by `turn_checkpoint.rs`; integration test `integration_two_turns_undo_reverts_last_only`) and `/path fork` at `src/commands/session.rs:85`, implemented with `session_paths.rs` (`fork_message_index`; subcommands fork/switch/diff/pick/drop/status). Reflected in §3.

### Internal inconsistencies in the notes (flagged, not silently resolved)
- opencode-notes `httpErrors` range: §4 says "`packages/core/src/tool/plugin/websearch.ts` lines 16–22 (`httpErrors` map)" while §10(c) says "(`httpErrors` at lines 16–19)".
- opencode-notes `ToolFailure` range: §4 says "lines 176–188 where `ToolFailure` is constructed" while §10(c) says "`ToolFailure` construction (lines 176–192)".
- Both ranges are cited where used (§6); treat the true extent as somewhere inside 16–22 / 176–192 until re-verified against the clone.

### Negatives & open questions from the notes
- crush: OS-level sandboxing NOT FOUND (confinement = working-dir roots, block lists, prompts); port auto-detection NOT FOUND; VRAM/GPU awareness NOT FOUND; no empty-assistant-message nudge located.
- goose: compaction trigger threshold not captured; undo/fork not captured; no interactive confirmation beyond the optional per-step `requires_approval` gate.
- opencode: no explicit hard iteration cap in loop code (server enforces via `max_output_tokens`); TUI internals beyond the package inventory not captured.
- t3code: no capability probing (catalog refresh via `model.updated` only); web-search and eval-harness sections absent from the notes.
- albatross: context length "Not explicitly handled"; no active endpoint probing; TUI/event-stream architecture not captured.
- aider: no LM Studio/llama.cpp-specific handling found (Ollama only).
- Versioning: only crush records a commit hash (`6b6bdf8`, tag `nightly`); the other five clones are unversioned in the notes, so their line references are as written in the notes, not re-verified against the clones.
