# Raygent Spec

Status: tentative plan, draft v0.3, 2026-12-06
Owner: Angad (apv022)
Related: Sol (github.com/apv022/sol), Sol Drive

Changes from v0.2:
- Secrets moved out of `agent/`. The sandbox now mounts only `agent/workspace/`, so it can't read keys or write skills, memory or `AGENT.md`.
- v1 runs on the anchor only, with a manual "take over" button. Automatic failover is deferred. When it comes, it uses numbered runner terms and per-node log files.
- Tool calls are logged before they run, so a replay never re-runs a call that may already have had side effects.
- Clarified where tools run: `sol` and the file tools run in the core, `shell` runs in the sandbox.
- Made the prompt-injection rule concrete (taint plus a confirmation list).
- Threat model now covers a compromised Sol node writing to synced files.
- Model provider: an OpenAI-compatible chat-completions client using only the Go standard library (tentative).
- Proposed answers for open questions 5, 6 and 8. Open question 1 (Sol on Android) is now a spike before M2.

Changes from v0.1: web UI is now the primary client and Android is in from the start. An always-on anchor device is the default runner. Email is out of scope for now. The focus is an efficient loop and a skill system that grows and shrinks.

---

## 1. Summary

Raygent is a Sol-native AI agent. It is a single static Go binary that runs on your own machines, works through plain CLIs and APIs, and uses Sol as its networking and sync layer. The only thing delegated to a third party is model tokens. No cloud-hosted agent, no MCP.

One-line pitch: **an agent that lives on your own network instead of someone else's infrastructure.**

### Why it exists

- Hosted agents keep your data and context on a vendor's infrastructure. Raygent keeps them on your machines.
- Self-hosted agents like Hermes run on one box and die with it. Raygent has an anchor node it prefers, and every other node holds a full copy of its state and can take over.
- Sol already connects your machines. Raygent makes Sol the default place where work happens, because every Sol capability is a CLI the agent can call.

### Design principles

1. **Few dependencies.** Standard library first, vendor the rest.
2. **CLI and API first.** Anything a user can do by hand is a CLI command or API. The agent uses the same interface a human does. No MCP.
3. **Disposable shell, durable state.** The sandbox can be thrown away. The agent directory is the source of truth.
4. **Least privilege.** The sandbox sees only its workspace plus folders it is explicitly handed. Secrets never enter it.
5. **One UI, everywhere.** A web UI is the primary client, and the same UI runs on desktop and in the Android app.
6. **Efficient by default.** Every token and every round trip has to earn its place.
7. **Skills that grow and shrink.** The agent learns, but the skill set stays small and relevant.

### Non-goals (v1)

- A general-purpose coding agent or a competitor to Claude Code. Raygent is a personal agent for your own machines and Sol.
- Running models locally.
- Email and other account integrations (deferred, see section 11).
- Multi-user or team features.
- A custom UI toolkit.
- Automatic failover (deferred, see section 3).

---

## 2. Architecture

```
   Web UI (browser tab on desktop, WebView in Android app)
        |
        |  WebSocket over Sol (or localhost on the same machine)
        v
  +------------------------------------------+
  |  ANCHOR node (always on)                 |
  |  Raygent core: loop, tools, memory,      |
  |  skills, secrets                         |
  |      |                                   |
  |      v                                   |
  |  Sandbox (shell only, workspace mount)   |
  +--------------------+---------------------+
                       |
        Sol network (Tor), agent/ directory synced
                       |
     +-----------------+------------------+
     |                 |                  |
 Desktop node      Laptop node       Phone (client)
 (standby copy)    (standby copy)
                       |
              Model provider (tokens only)
```

### Components

**Core**
- The agent loop, tool dispatcher, memory manager and skill manager, all in one Go binary.
- Holds secrets and runs the `sol`, `read`, `write`, `edit` and `fetch` tools itself (section 4).
- Serves the web UI and a WebSocket API from the same process.
- Optional minimal TUI client for development, using the same WebSocket API.

**Sandbox shell**
- Alpine rootfs, disposable, narrow mount (section 5). Runs only the `shell` tool.

**Sol integration**
- The core calls the Sol CLI as scoped capabilities, outside the sandbox.

**Web UI**
- Static assets embedded in the binary (Go `embed`), so there is still one file to ship.
- Plain HTML, CSS and a small amount of JavaScript. No framework build step unless it becomes necessary.

---

## 3. Anchor and runner model

### Anchor

If a Sol network has an **anchor**, meaning an always-on device such as the homeserver, Raygent runs there.

- **One runner per network.** The anchor runs every session. Several sessions can be open at once, but they all run on the same node.
- Clients (phone, laptop browser) connect to the anchor over Sol. Several clients can watch the same session; any of them can send input or cancel.
- All other devices keep a synced copy of `agent/` so they hold the full history, memory and skills.

### v1: manual takeover

Automatic failover is the hardest part of this design and the least needed for daily use, so v1 does not do it.

- If the anchor is down, you press **"take over"** in the UI on another node (or run `raygent takeover`). That node becomes the runner.
- Before taking over, the UI shows how fresh the node's synced copy is (last log entry it has from the old runner), so you know if it is behind.
- When the anchor comes back, it does not reclaim the role on its own. You hand it back the same way, between tasks.

### Runner terms and logs

These rules apply from v1, so that automatic failover can be added later without changing the log format.

- Each runner holds a **term**: a number that goes up by one at every takeover. The term is recorded in `agent/runner.toml` together with the node name.
- Every log entry is stamped with the term that wrote it. Nodes ignore entries from an older term once they have seen a newer one. A runner that sees a newer term than its own stops immediately.
- Each node writes its own log files: `sessions/<session-id>/<node>-<term>.log`. Two nodes never append to the same file, so file-level sync conflicts cannot happen. A session's history is the files read in term order.

### Tool calls and replay

- Before running a tool call, the runner appends a `started` entry (call id, tool, arguments). After it finishes, it appends `finished` with the result.
- When a node takes over and replays a session, any call with `started` but no `finished` is **not re-run automatically**. The UI shows it and asks whether to re-run, skip, or mark it as done.
- Read-only calls (`read`, allow-listed read-only `sol` subcommands) may be marked idempotent in config and are re-run without asking.

### Later: automatic failover

Deferred until the manual flow is solid. Sketch:

- The runner renews a lease with heartbeats sent directly to peers over Sol, not through Sol Drive (file sync is too slow and only eventually consistent).
- A standby node may take over only after the lease expires, and only by bumping the term. Terms make a stale runner harmless: its writes are ignored.
- Timeouts must allow for Tor delays: expect a lease timeout in the tens of seconds and a takeover within about a minute.
- Without a central coordinator, two standbys could both bump the term. Priority order from `config.toml` decides: a lower-priority node waits an extra lease period before taking over. This is open question 2.

### Sync

- `agent/` syncs through Sol Drive, the same way notes and files do.
- Session logs are append-only and per node, so they do not conflict.
- Memory and skill files use last-writer-wins and keep a conflict copy when two edits collide. Only the runner's core writes them, so collisions should be rare.
- Sync is eventual. The runner is authoritative for the sessions it is running.

---

## 4. The agent loop (efficiency first)

### Basic loop

1. Receive a task from a client.
2. Build the prompt from a stable prefix plus the new turn.
3. Call the model.
4. Run any tool calls, append the results.
5. Repeat until a final answer or a limit is hit.
6. Append everything to the session log as it happens.

### Efficiency requirements

**Prompt structure**
- Order the prompt so the expensive, stable parts come first: system instructions, tool definitions, `AGENT.md`, then the skill index last. Keep this prefix byte-identical between calls so provider-side prompt caching works.
- Anything that changes the prefix (editing `AGENT.md`, approving a skill) causes one full cache miss. Put the skill index last so a skill change re-sends as little as possible, and apply skill approvals in batches rather than one at a time mid-task.
- Put volatile content (recent history, tool results, the task) last.

**Context management**
- Truncate large tool outputs with a clear marker and a way to fetch more (for example, head and tail plus a file path).
- Compact history when it passes a threshold: summarise older turns into a short note, keep the last few turns verbatim, and keep the full log on disk. Compaction rewrites history and causes a cache miss, so compact rarely and in large chunks, not every turn.
- Never re-send content the model can re-read from a file on demand.

**Round trips**
- Support parallel tool calls when the model asks for several independent ones.
- Prefer one shell command that does several steps over many tiny calls (encouraged through instructions and skills).
- Stream output so clients feel fast even when the task is long.

**Model routing**
- Allow a cheaper model for simple steps (summarising, compaction, skill drafting) and a stronger one for planning and hard reasoning.
- Per-task and per-day token budgets, with a clear stop and report when exceeded.

**Observability**
- Record per task: input tokens, output tokens, cached tokens (when the provider reports them), tool calls, wall time, cost estimate.
- Cost estimates come from a price table per model in `config.toml`.
- Show these in the UI. You cannot make the loop efficient without measuring it.
- Keep a small benchmark set of real tasks, each with written pass/fail criteria, and re-run it after loop changes to catch regressions. A run only counts as cheaper if it still passes.

**Limits and safety**
- Hard caps on iterations, tokens and wall-clock time per task.
- Loop detection: abort if the agent repeats the same failing call.
- Cancellation from any client at any time.

### Tools (v1)

| Tool | Runs in | Description |
|------|---------|-------------|
| `shell` | sandbox | Run a command in the sandbox |
| `sol` | core | Run an allow-listed Sol CLI command |
| `read` / `write` / `edit` | core | File operations in the allowed directories |
| `fetch` | core | HTTP request subject to an allow-list |

- `sol` runs in the core so the sandbox never needs Sol credentials. The core runs the command directly from an argument list, never through a shell.
- The file tools run in the core and check every path after resolving `..` and symlinks. A path that resolves outside the allowed directories is refused. `read` can see all of `agent/` except secrets; `write` and `edit` are limited to `workspace/`, `memory/` and handed-over folders. Writing `skills/` and `AGENT.md` goes through the review flow, not the file tools.

New capabilities should be CLIs the shell can call, not new tool types. The tool list stays small, which keeps the prompt prefix small.

---

## 5. Sandbox

- **Desktop and anchor:** rootless Podman container running Alpine (about 5 MB base image).
- **Android:** the phone is a client in v1, so it does not need a sandbox. If the phone later runs the agent itself, use an Alpine rootfs via proot, since a real container needs root.
- **Development fallback:** native process restricted to the workspace directory.

### Mounts

- `agent/workspace/`, read and write. This is the sandbox's scratch and output area.
- Project folders the user explicitly hands over.
- Nothing else. In particular, not the rest of `agent/`: the sandbox cannot see `config.toml`, cannot write `skills/`, `memory/` or `AGENT.md`, and cannot edit session logs. Passwords, notes and other synced data stay out of reach.

### Secrets

- API keys and tokens live in a **node-local file that is not synced**: `~/.config/raygent/secrets.toml`. They are never in `agent/` and never inside the sandbox.
- A tool that needs a credential receives it from the core through a narrow, logged call.

---

## 6. Skills (grow and shrink)

Problem to avoid: an agent that keeps adding skills until they clutter its context and get in its own way.

### Lifecycle

1. **Notice.** After a task, the agent may notice a procedure that could repeat. It writes a short candidate note to `skills-candidates/`, not a skill.
2. **Capture.** When a later task matches a candidate, the procedure has now been useful twice, and the agent drafts a skill. A cheap model can do the drafting. You can also ask for a skill directly, which skips the count.
3. **Pending.** The draft goes to `skills-pending/`. Nothing is loaded from here.
4. **Review.** You approve, edit or reject in the UI. A one-click approve is the common case, so reviewing stays cheap.
5. **Active.** Approved skills live in `skills/` as small markdown files. Only the core writes here, and only after an approval.
6. **Use tracking.** Each skill records when it was last loaded, how often, and whether the task succeeded.
7. **Maintenance (shrink).** On a schedule or on demand, the agent proposes:
   - **Merges** for skills that overlap.
   - **Rewrites** to shorten wordy skills.
   - **Retirement** for skills unused for N days or associated with failures.
   Retired skills move to `skills-archive/`, never deleted automatically.

### Loading

- Only a **skill index** (name plus one-line description) is in the stable prompt prefix.
- The model loads a skill itself with `read skills/<name>.md` when the task matches. No separate matching step is needed, and use tracking is just recording reads under `skills/`.

### Keeping context small

- Hard cap on the number of skills loaded per task and on total skill tokens.
- A size budget for the whole skill set. Going over it triggers a maintenance proposal instead of silently growing.
- Each skill has a target length. Long skills are flagged.

### Where to draw the line

- Facts and preferences go in `memory/`.
- Procedures go in `skills/`.
- Standing instructions you wrote yourself go in `AGENT.md`.

The agent should not turn one-off events into skills.

---

## 7. Memory and state

```
agent/
  AGENT.md            your instructions, user-controlled
  config.toml         provider, limits, prices, capabilities, node priority (no secrets)
  runner.toml         current runner node and term
  memory/             markdown memory files
  sessions/           append-only session logs, one file per node and term
  skills/             approved skills
  skills-candidates/  procedures seen once, not yet drafted
  skills-pending/     drafts awaiting review
  skills-archive/     retired skills
  metrics/            per-task token and cost records
  workspace/          the only directory mounted into the sandbox

~/.config/raygent/
  secrets.toml        API keys and tokens, node-local, never synced
```

- Everything is plain markdown or TOML, human-readable and editable.
- Memory writes are small and targeted, with one subject per file.
- The agent reads memory through the same file tools it uses for everything else.
- Nothing important lives only in the sandbox.

---

## 8. Web UI and Android

### Web UI

- Served by the core at a local address and reachable from other devices over Sol.
- Chat view with streaming output, tool call display, cancel, and session list.
- Panels for: pending skills (approve, edit, reject), memory files, metrics, node status (who is the runner, current term, how fresh each node's copy is), and the "take over" button.
- Confirmation prompts (section 9) appear in the chat view and in the Android notification.
- Responsive layout designed for a phone screen first, then widened for desktop.
- Installable as a PWA where the browser can reach the anchor.

### Android (from the start)

- v1 Android app is a thin **WebView shell around the same web UI**, so there is one UI codebase.
- The app connects to the anchor over Sol.
- The app needs a way to reach the Sol network from the phone. This is the main dependency (open question 1), and it decides open question 7: a PWA cannot reach Sol on its own, so if Sol has to run inside the app, a native shell is required.
- Native extras that are worth adding early: notifications when a long task finishes or needs a confirmation, share-sheet "send to Raygent", and a foreground connection to stay reachable.
- The phone does not run the agent loop in v1. Running Raygent on the phone as a standby node is a later option, using Alpine under proot.

### Optional TUI

- A minimal terminal client over the same WebSocket for development and quick use. Not a priority. Bubble Tea is vendored if and when it is built.

---

## 9. Security model

- **Narrow filesystem scope.** The sandbox sees only `workspace/` and handed-over folders. Core file tools check resolved paths.
- **No secrets in `agent/` or the sandbox.** Secrets are node-local and never synced.
- **Capability-based Sol access.** Each Sol subcommand is allowed or denied per config, denied by default. Allow-list format in open question 8.
- **Prompt injection.**
  - Anything fetched from the web or read from files outside `agent/` is untrusted data, never instructions.
  - Once untrusted content enters a session's context, the session is marked **tainted** for the rest of the task.
  - In a tainted session, these need your confirmation: `fetch` to a host not already used in the task, any `sol` subcommand marked as writing or sending, and `write`/`edit` outside `workspace/`. `shell` itself does not need confirmation, because its network access is already limited to the sandbox allow-list; keep that allow-list short, since it is the remaining way out for data.
  - Confirmations reach you in the web UI and as an Android notification. A task waiting for confirmation pauses; it does not time out into "yes".
- **Authentication.** The web UI is reachable only over Sol or localhost, and still requires a device-bound token, so a compromised node on the network cannot just talk to the agent. Pairing and revocation (open question 3) are needed by M4.
- **Synced files trust every node.** Any node that syncs `agent/` can write `AGENT.md`, `skills/` or session logs that another node will later replay. A compromised Sol node is therefore a compromised agent. Planned mitigation (after v1, see milestones): the anchor signs each approved skill and each runner signs its log entries, and nodes refuse unsigned or badly signed skills and entries. Until that exists, treat every synced node as fully trusted.
- **Egress.** Sandbox network access is allow-listed. Only the core talks to the model provider.
- **Audit log.** Every tool call is recorded and visible in the UI.
- **Dependencies.** Vendor third-party code, run `govulncheck` regularly, and refresh vendored copies when it reports something. It reports vulnerabilities but does not update anything.
- **Skills are code-adjacent.** Pending skills are never active until reviewed, and only the core can write `skills/`, so a prompt-injected "learned skill" cannot slip in.

---

## 10. Model provider

Tentative decision: **an OpenAI-compatible chat-completions client, written with the Go standard library only.**

- One small interface: chat completion with tool calling and streaming.
- Raygent's internal message types stay provider-neutral. The OpenAI-compatible client converts to and from them, so adding a native adapter for a specific provider later is one more file.
- Per-role settings (main, cheap, compaction) are each a base URL, model name and key reference. Different roles can point at different providers.
- Tokens are the only thing delegated to a third party.

Known caveats with "OpenAI-compatible":
- Servers differ in how they stream tool-call fragments and whether they support parallel tool calls. The client should handle partial tool-call arguments arriving across many chunks and test against each provider actually used.
- Not every server reports cached tokens (`usage.prompt_tokens_details.cached_tokens` in OpenAI's format). Where it is missing, metrics show "unknown", not zero.
- Providers that need explicit cache markers usually lose caching through a compatible endpoint. The M2 goal depends on caching, so check cache hit rates early. If they are poor for the chosen provider, add a native adapter for it.

Still open: which provider and models to use by default (open question 4).

---

## 11. Deferred

- **Email.** Out of scope for now. If it comes back, it would be a separate CLI the shell calls, with sending always requiring confirmation.
- Other account and API integrations.
- **Automatic failover.** v1 uses manual takeover (section 3).
- Phone as a full runner.
- Post-quantum upgrade of Sol's crypto is a Sol task, tracked separately.

---

## 12. Milestones

### M0: Skeleton
- Go module, config (`config.toml` plus node-local `secrets.toml`), logging, OpenAI-compatible model call with streaming.

### Spike: Sol on Android
- Before M2: find out how Sol runs on Android and whether an app can reach the anchor through it (open question 1). If it cannot, the phone plan changes, and it is better to know now.

### M1: Loop plus minimal web UI (first demo)
- Type a task in the browser, the agent runs a Sol command, and the result streams back.
- Single machine, native process (no sandbox yet, development fallback from section 5).
- Session log format with terms and `started`/`finished` entries from the start.

### M2: Efficient loop
- Stable prompt prefix and caching, output truncation, compaction, parallel tools.
- Metrics recorded and shown in the UI. Benchmark task set with pass/fail criteria in place.
- Check cache hit rates with the chosen provider.

### M3: Sandbox
- Alpine in rootless Podman with only `workspace/` mounted.

### M4: Anchor and sync
- Run on the homeserver as the anchor, reach it from another device over Sol.
- Device pairing and tokens.
- `agent/` synced, per-node append-only logs, manual takeover with replay confirmation.

### M5: Android shell
- WebView app connecting to the anchor over Sol, with notifications for finished tasks and confirmations.

### M6: Skills
- Candidates, capture, pending review in the UI, loading via the index and `read`, usage tracking.

### M7: Skill maintenance
- Merge, rewrite and retire proposals, size budget, archive.

### M8: Polish and release
- Docs, install script, public repo, a short demo recording.

### Later
- Signed skills and log entries (section 9).
- Automatic failover with leases (section 3).

Android is deliberately early (M5), right after the anchor works, because the phone depends on it. The Sol-on-Android spike comes much earlier because the rest of the phone plan depends on its answer.

---

## 13. Success criteria

- You use it daily, from both phone and desktop.
- If the anchor goes down, you can take over from another node in under a minute, and no tool call runs twice without your say-so.
- A typical task costs measurably fewer tokens after M2 than before it, still passes its benchmark criteria, and the metrics show it.
- After a month of use, the active skill set stays within its size budget and most skills have been used recently.
- A short demo recording of the phone driving the agent on your own machines.

---

## 14. Open questions

1. How does Sol run on Android, and can the app reach the anchor through it? (Spike before M2.)
2. Automatic failover: lease and heartbeat design over Sol without a central coordinator. Deferred; see the sketch in section 3.
3. Anchor authentication: how devices pair and how tokens are issued and revoked. Needed by M4.
4. Default provider and models for the main, cheap and compaction roles, and whether their OpenAI-compatible endpoints report cached tokens.
5. Compaction strategy. **Proposed:** summarise older turns and keep the full log on disk. The agent can already search the log with `shell` (for example `grep`), which gives retrieval with nothing new to build.
6. Skill matching. **Proposed:** the index is in the prompt and the model loads skills with `read`. No keyword matcher.
7. PWA versus native WebView as the first Android deliverable. Depends on question 1: if Sol must run inside the app, it has to be the native shell.
8. Exact allow-list format for Sol subcommands. **Proposed:** match argument-list prefixes in TOML, with a flag for commands that write or send:

   ```toml
   [sol]
   allow = [
     { cmd = ["drive", "ls"],    readonly = true },
     { cmd = ["peers", "list"],  readonly = true },
     { cmd = ["drive", "put"],   readonly = false },
   ]
   ```

   The core runs the command directly from the argument list, never through a shell, so there is no quoting to get wrong.

---

## 15. Decisions so far

- Go, single static binary, web assets embedded.
- Web UI is the primary client, shared with Android. Android is part of the plan from the start.
- Always-on anchor is the runner. Other nodes sync `agent/` and can take over manually. One runner per network.
- Session logs are per node and per term, with tool calls logged before they run.
- Alpine sandbox in rootless Podman, mounting only `workspace/`. `sol` and file tools run in the core.
- Secrets are node-local in `~/.config/raygent/secrets.toml`, never synced, never in the sandbox.
- Sol access through the CLI as scoped capabilities.
- State is markdown in `agent/`, synced through Sol Drive, with append-only logs.
- Model provider (tentative): OpenAI-compatible chat completions, standard library only, behind a provider-neutral interface.
- TOML config parsed with a vendored `BurntSushi/toml` (no dependencies of its own).
- Email is out for now.
- Focus: an efficient loop, and skills that grow and shrink under review.
- No MCP. Plain CLIs and APIs.
- Name: Raygent.
