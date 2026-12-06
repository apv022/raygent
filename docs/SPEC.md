# Raygent Spec

Status: tentative plan, draft v0.5, 2026-12-05
Owner: Angad (apv022)
Related: Sol (github.com/apv022/sol), Sol Drive

Changes from v0.4 (lessons from reading opencode and Hermes Agent):
- **Security stance stated plainly:** only OS-level isolation is a boundary against the model. Regex checks on command text are not (section 10).
- **Saved approvals fixed:** "always" from a confirm prompt no longer adds an allow rule, which most-restrictive-wins would have ignored. It writes a saved approval that settles `confirm` but never overrides `deny` (section 6).
- **Secrets redacted from session logs before they are written,** by exact value (the core knows its own secrets) and by pattern (section 10).
- **Concrete truncation limits** for tool output: 2,000 lines or 50 KiB, with the full output kept in a file (section 4).
- **Compaction designed:** first prune old tool outputs without a model call, then write a structured summary, computed in the background while the cache is still warm. This resolves open question 5.
- **A small, frozen memory snapshot in the prompt prefix.** Memory written during a session reaches the prompt at the next session, never mid-session (section 4).
- **A prompt-surface snapshot test:** any change to the system prompt or tool definitions fails CI until the snapshot is updated on purpose (section 4).
- **Scheduled tasks** are now specified (section 4). v0.4 used `origin = "schedule"` in rules without ever defining a scheduler.
- **Skills:** pinning, a 60-character description cap, inactivity-based staleness without a model call, and a snapshot before each maintenance run (section 7).
- **Workspace snapshots** in a shadow git repository the sandbox cannot see, so a task's file changes can be undone (section 5).
- **Repeated identical calls ask you** instead of aborting the task (section 4).

Changes from v0.3:
- **Raygent ships as one Alpine container image.** The core runs inside the container, not on the host. `shell` runs inside the same container as a sandboxed child process: Landlock, seccomp and its own network namespace, with access to `workspace/` and handed-over folders only (section 5).
- **Rulesets.** One declarative policy, evaluated in the core, decides allow, confirm or deny for every tool call and every network connection the sandbox makes. It replaces the separate Sol allow-list, fetch allow-list, sandbox egress allow-list and taint confirmation list from v0.3 (section 6). Open question 8 is resolved by this.
- Shell network access goes through an egress proxy in the core. The proxy applies egress rules, and any shell egress taints the session.
- Secrets arrive as a Podman secret readable by the core only. They are still node-local and never synced.
- New spikes: shell isolation inside rootless Podman, and reaching Sol from inside the container. Both come before M3.
- Milestones: a minimal rules engine is in M1, because `sol` needs it from the first demo. M3 becomes "container and sandbox" and adds the full ruleset.

Changes from v0.2: secrets moved out of `agent/`, manual takeover with runner terms and per-node logs, tool calls logged before they run, OpenAI-compatible provider client.

Changes from v0.1: web UI is the primary client, Android from the start, always-on anchor is the default runner, email out of scope.

---

## 1. Summary

Raygent is a Sol-native AI agent. It is a single static Go binary shipped in a small Alpine container image. It runs on your own machines, works through plain CLIs and APIs, and uses Sol as its networking and sync layer. Everything it may do is spelled out in a ruleset you own. The only thing delegated to a third party is model tokens. No cloud-hosted agent, no MCP.

One-line pitch: **an agent that lives on your own network, in a box you can read the rules of.**

### Why it exists

- Hosted agents keep your data and context on a vendor's infrastructure. Raygent keeps them on your machines.
- Self-hosted agents like Hermes run on one box and die with it. Raygent has an anchor node it prefers, and every other node holds a full copy of its state and can take over.
- Sol already connects your machines. Raygent makes Sol the default place where work happens, because every Sol capability is a CLI the agent can call.
- Most agents put their permissions in prompts, scattered flags, or nowhere at all. Raygent puts them in one ruleset that the core enforces and that you can test.

### Design principles

1. **Few dependencies.** Standard library first, vendor the rest.
2. **CLI and API first.** Anything a user can do by hand is a CLI command or API. The agent uses the same interface a human does. No MCP.
3. **Disposable container, durable state.** The container and the sandbox can be thrown away. The agent directory is the source of truth.
4. **Least privilege, default deny.** Nothing is allowed unless a rule allows it. The sandbox sees only its workspace plus folders it is explicitly handed. Secrets never enter it.
5. **Policy is data.** Permissions live in a ruleset, not in prompts or code paths. The model is told what was denied and why, but the model never decides.
6. **One UI, everywhere.** A web UI is the primary client, and the same UI runs on desktop and in the Android app.
7. **Efficient by default.** Every token and every round trip has to earn its place.
8. **Skills that grow and shrink.** The agent learns, but the skill set stays small and relevant.

### Non-goals (v1)

- A general-purpose coding agent or a competitor to Claude Code. Raygent is a personal agent for your own machines and Sol.
- Running models locally.
- Email and other account integrations (deferred, see section 12).
- Multi-user or team features.
- A custom UI toolkit.
- Automatic failover (deferred, see section 3).
- Docker, Kubernetes or any orchestrator. Rootless Podman only.

---

## 2. Architecture

```
   Web UI (browser tab on desktop, WebView in Android app)
        |
        |  WebSocket over Sol (or localhost on the same machine)
        v
  +---------------------------------------------------------+
  |  ANCHOR node (always on), rootless Podman               |
  |                                                         |
  |  +- raygent container (Alpine) ----------------------+  |
  |  |  core: loop, rules engine, tools, memory, skills  |  |
  |  |    reads  /run/secrets/raygent   (core only)      |  |
  |  |    mounts /agent                 (synced dir)     |  |
  |  |    talks  to Sol via mounted socket               |  |
  |  |    runs   egress proxy for the sandbox            |  |
  |  |      |                                            |  |
  |  |      v  fork + exec, per shell call               |  |
  |  |  sandboxed shell: Landlock, seccomp, own netns    |  |
  |  |    sees /agent/workspace + handed folders only    |  |
  |  +---------------------------------------------------+  |
  |                                                         |
  |  Sol daemon + Sol Drive (host)  syncs ~/Sol/agent       |
  +-------------------------+-------------------------------+
                            |
           Sol network (Tor), agent/ directory synced
                            |
       +--------------------+------------------+
       |                    |                  |
   Desktop node        Laptop node       Phone (client)
   (synced copy,       (synced copy,
    image pulled)       image pulled)
                            |
                 Model provider (tokens only)
```

### Components

**Core**
- The agent loop, rules engine, tool dispatcher, memory manager and skill manager, all in one Go binary.
- Holds secrets and runs the `sol`, `read`, `write`, `edit` and `fetch` tools itself (section 4).
- Runs the egress proxy that the sandbox's network traffic must pass through (section 5).
- Serves the web UI and a WebSocket API from the same process.
- Optional minimal TUI client for development, using the same WebSocket API.

**Container image**
- Alpine base, the static `raygent` binary, the `sol` CLI, and a small curated toolset for `shell` (section 5).
- Runs rootless, read-only root filesystem, all capabilities dropped.
- Started by a Podman Quadlet unit on the anchor, so systemd keeps it running.

**Sandboxed shell**
- A child process of the core inside the same container, created fresh for each `shell` call. Runs only the `shell` tool.

**Rules engine**
- Evaluates every tool call and every sandbox connection against the ruleset (section 6). Lives in the core. Nothing in the sandbox can reach it except through the proxy.

**Sol integration**
- The core calls the Sol CLI as scoped capabilities, outside the sandbox, gated by rules.

**Web UI**
- Static assets embedded in the binary (Go `embed`), so there is still one file to ship.
- Plain HTML, CSS and a small amount of JavaScript. No framework build step unless it becomes necessary.

---

## 3. Anchor and runner model

### Anchor

If a Sol network has an **anchor**, meaning an always-on device such as the homeserver, Raygent runs there.

- **One runner per network.** The anchor runs every session. Several sessions can be open at once, but they all run on the same node.
- Clients (phone, laptop browser) connect to the anchor over Sol. Several clients can watch the same session; any of them can send input or cancel.
- All other devices keep a synced copy of `agent/` so they hold the full history, memory, skills and rules. A standby node needs only Sol Drive running. The Raygent container is pulled but not started.

### v1: manual takeover

Automatic failover is the hardest part of this design and the least needed for daily use, so v1 does not do it.

- If the anchor is down, run `raygent takeover` on another node. It starts the container on that node, which becomes the runner. (The UI's "take over" button only works when some Raygent instance is up to serve it. A standby node can optionally run `raygent serve --standby`, which serves the UI and node status but no loop.)
- Before taking over, Raygent shows how fresh the node's synced copy is: the last log entry it has from the old runner. Then you know whether it is behind.
- When the anchor comes back, it does not reclaim the role on its own. You hand it back the same way, between tasks.

### Runner terms and logs

These rules apply from v1, so that automatic failover can be added later without changing the log format.

- Each runner holds a **term**: a number that goes up by one at every takeover. The term is recorded in `agent/runner.toml` together with the node name.
- Every log entry is stamped with the term that wrote it. Nodes ignore entries from an older term once they have seen a newer one. A runner that sees a newer term than its own stops immediately.
- Each node writes its own log files: `sessions/<session-id>/<node>-<term>.log`. Two nodes never append to the same file, so file-level sync conflicts cannot happen. A session's history is the files read in term order.

### Tool calls and replay

- Before running a tool call, the runner appends a `started` entry with the call id, tool, arguments, the rules decision, and the names of the matching rules. After it finishes, it appends `finished` with the result. A denied call gets a `denied` entry and never a `started` one.
- When a node takes over and replays a session, a call with `started` but no `finished` is **not re-run automatically**. The UI shows it and asks whether to re-run, skip, or mark it as done.
- Calls allowed by a rule marked `idempotent = true` (section 6) are re-run without asking.

### Later: automatic failover

Deferred until the manual flow is solid. Sketch:

- The runner renews a lease with heartbeats sent directly to peers over Sol, not through Sol Drive (file sync is too slow and only eventually consistent).
- A standby node may take over only after the lease expires, and only by bumping the term. Terms make a stale runner harmless: its writes are ignored.
- Timeouts must allow for Tor delays: expect a lease timeout in the tens of seconds and a takeover within about a minute.
- Without a central coordinator, two standbys could both bump the term. Priority order from `config.toml` decides: a lower-priority node waits an extra lease period before taking over. This is open question 2.

### Sync

- `agent/` syncs through Sol Drive, the same way notes and files do. Sync runs on the host, not in the container.
- Session logs are append-only and per node, so they do not conflict.
- Memory and skill files use last-writer-wins and keep a conflict copy when two edits collide. Only the runner's core writes them, so collisions should be rare.
- Rule files are written by you, not by the agent (section 6), so they behave like `AGENT.md`.
- Sync is eventual. The runner is authoritative for the sessions it is running.

---

## 4. The agent loop (efficiency first)

### Basic loop

1. Receive a task from a client.
2. Build the prompt from a stable prefix plus the new turn.
3. Call the model.
4. For each tool call, ask the rules engine. Run allowed calls, pause on confirm, return denials to the model as tool results.
5. Repeat until a final answer or a limit is hit.
6. Append everything to the session log as it happens.

### Efficiency requirements

**Prompt structure**
- Order the prompt so the expensive, stable parts come first: system instructions, tool definitions, `AGENT.md`, the memory snapshot, then the skill index last. Keep this prefix byte-identical between calls so provider-side prompt caching works.
- **The prefix is fixed for the life of a session.** Changes to `AGENT.md`, memory or skills reach the prompt at the next session, never mid-session. Anything that must reach the model mid-session goes in as a user message or a tool result, never as a change to the system prompt. Compaction is the only sanctioned cache break.
- **Memory snapshot:** a short, capped digest of `memory/` (about 2,000 characters), taken when the session starts. It holds what should always be known, such as your preferences and the machines on the network. Everything else in memory is read on demand with `read`. Memory written during a session goes to disk at once and appears in the snapshot of the next session.
- The ruleset is **not** in the prompt. Rule edits never cost a cache miss. The model learns about rules only from denial messages, which are short and name the rule and its reason.
- Put volatile content (recent history, tool results, the task) last.
- **Prompt-surface test:** CI renders the stock system prompt and tool definitions and compares them with a committed snapshot. Any change fails until the snapshot is regenerated in the same commit, so every change to the prefix is deliberate and visible in review.

**Context management**
- **Tool output cap:** 2,000 lines or 50 KiB, whichever comes first. Beyond that the model gets the head and tail with a marker, and the full output is saved to `workspace/.outputs/<call-id>` so `shell` can search it. Saved outputs are deleted after 7 days.
- **Compaction**, when the context passes about 50% of the model's window:
  1. First, without a model call, replace old tool outputs with one-line stubs ("output of call X, saved at path"). Often this alone is enough.
  2. If not, the cheap model writes a structured summary of everything before the last few turns, which stay verbatim. Sections: objective, requirements, decisions, work state (done, active, blocked), next move, relevant files, important context. Exact paths, commands, error strings and identifiers are kept word for word.
  3. A later compaction updates the existing summary rather than summarising from scratch.
- **Compute the summary ahead of time.** When the context nears the threshold, start the summary in the background while the provider's cache is still warm, and swap it in when compaction is due. The task does not pause for it.
- Compaction rewrites history and costs a cache miss, so it happens rarely and in large chunks. The full log stays on disk, and the agent can search it with `shell`.
- Never re-send content the model can re-read from a file on demand.

**Round trips**
- Support parallel tool calls when the model asks for several independent ones. Each is checked against the rules on its own; one confirm does not block the allowed calls beside it.
- Prefer one shell command that does several steps over many tiny calls (encouraged through instructions and skills).
- Stream output so clients feel fast even when the task is long.

**Model routing**
- Allow a cheaper model for simple steps (summarising, compaction, skill drafting) and a stronger one for planning and hard reasoning.
- Per-task and per-day token budgets, with a clear stop and report when exceeded.

**Observability**
- Record per task: input tokens, output tokens, cached tokens (when the provider reports them), tool calls, denials and confirmations by rule, wall time, cost estimate.
- Cost estimates come from a price table per model in `config.toml`.
- Show these in the UI. You cannot make the loop efficient without measuring it.
- Keep a small benchmark set of real tasks, each with written pass/fail criteria, and re-run it after loop changes to catch regressions. A run only counts as cheaper if it still passes.

**Limits and safety**
- Hard caps on iterations, tokens and wall-clock time per task, and per-call timeouts for `shell`.
- Loop detection: when the agent makes the same call with the same arguments three times in a row, the task pauses and asks you whether to continue. It is a confirmation, not an abort, so a legitimate retry costs one tap.
- Cancellation from any client at any time. Cancelling kills the sandboxed process group.

### Tools (v1)

| Tool | Runs in | Description |
|------|---------|-------------|
| `shell` | sandbox | Run a command in a fresh sandboxed process |
| `sol` | core | Run a Sol CLI command allowed by the rules |
| `read` / `write` / `edit` | core | File operations on paths allowed by the rules |
| `fetch` | core | HTTP request to a host allowed by the rules |

- `sol` runs in the core so the sandbox never needs Sol credentials or the Sol socket. The core runs the command directly from an argument list, never through a shell.
- The file tools run in the core and check every path after resolving `..` and symlinks. Rules match the resolved path. Writing `skills/` and `AGENT.md` goes through the review flow, never through the file tools (a hard floor, section 6).
- Each `shell` call is a new process. The core remembers the working directory between calls in a session. Environment changes do not carry over. Background processes die with the call.

New capabilities should be CLIs the shell can call, not new tool types. The tool list stays small, which keeps the prompt prefix small. The order of preference is: extend what exists, then a CLI plus a skill, and only then a new tool.

### Scheduled tasks

A task can run on a schedule instead of being typed in, for example "every morning, summarise what changed on Sol Drive".

- Schedules are TOML files in `agent/schedules/`, written by you or proposed by the agent through the same review flow as skills. Each has a prompt, a schedule (a 5-field cron expression, an interval such as `6h`, or a one-off time), a time zone, and optional `model`, `skills` and `grace` (catch-up window).
- **Only the runner fires schedules.** After a takeover, the new runner picks them up from the synced files.
- **At most once:** the runner records the next run time *before* it starts a run. A crash mid-run never causes a second run. A missed run is caught up only within its grace window (default: half the period, between 2 minutes and 2 hours), and every skipped run is logged with its reason.
- **Inactivity watchdog:** a scheduled task that produces no output and makes no tool calls for 10 minutes is stopped. A long task that keeps working is not cut off.
- Scheduled sessions have `origin = "schedule"`, so rules can treat them differently. Nobody is watching them, so the default ruleset asks for confirmation more often in them. A confirmation in a scheduled task notifies you and waits.

---

## 5. Container and sandbox

There are two boundaries. The **container** separates Raygent from the host. The **sandbox** separates `shell` from the core inside the container. The sandbox is the one that matters most day to day, because `shell` is where the model's commands actually run.

### Image

- Base: pinned Alpine release, pinned by digest.
- Contents: the static `raygent` binary, the `sol` CLI, busybox, and a short toolset: `git`, `curl`, `jq`, `ripgrep`, `python3`. The list stays short and every tool on it must earn its place.
- Users who need more tools build their own image on top: `FROM raygent:<version>` plus `apk add`. The sandbox cannot install packages itself: it is unprivileged and the root filesystem is read-only.
- Multi-arch builds (amd64, arm64), because the anchor may be a small ARM board.
- Raygent never updates itself. You change the image tag.

### Running it

The anchor runs the container from a Quadlet unit. The equivalent command line:

```
podman run --name raygent \
  --userns=keep-id \
  --read-only --tmpfs /tmp \
  --cap-drop=all --security-opt no-new-privileges \
  --init \
  --secret raygent,target=/run/secrets/raygent \
  -v ~/Sol/agent:/agent \
  -v $XDG_RUNTIME_DIR/sol/sol.sock:/run/sol/sol.sock \
  -v ~/code/sol:/hand/sol \
  -p 127.0.0.1:7420:7420 \
  raygent:<version> serve
```

- `--userns=keep-id`: the core runs as your host uid, so files it writes into `agent/` and handed folders are owned by you, and Sol Drive syncs them normally.
- `--init`: a tiny init reaps zombie processes left by sandboxed commands.
- The web port is published on localhost only. Sol exposes it to the network (open question 9).
- `raygent init` writes the Quadlet unit, creates `agent/` with the default ruleset, and creates the Podman secret from a prompt. You do not type the command above by hand.

### Handed-over folders

- A folder is handed over by declaring it in `config.toml` under `[hand]`. It is mounted into the container at `/hand/<name>`. Mounts are fixed when the container starts, so adding one means restarting the container between tasks.
- A mount does not give the sandbox access to the folder. Access is granted **per session** by rules: the core lists the folders that a rule lets a session use, and grants only those to that session's sandbox.

### Sandbox

Each `shell` call works like this:

1. The core forks and re-executes its own binary as `raygent sandbox-exec` (an internal subcommand), passing the command, working directory and granted folders.
2. `sandbox-exec` makes a new user namespace and a new network namespace, in which only the loopback interface exists. Inside it, a tiny forwarder listens on `127.0.0.1:3128` and passes connections to the core's egress proxy over a Unix socket. A Unix socket is a file, so it crosses the namespace boundary.
3. It applies resource limits (CPU time, memory, processes, file size) and puts the command in its own process group, so the whole group can be killed on cancel or timeout.
4. It sets `no_new_privs` and applies a **Landlock** ruleset:
   - read and execute: `/usr`, `/bin`, `/sbin`, `/lib`, `/etc`
   - read and write: `/agent/workspace`, the folders granted to this session, and a private temporary directory
   - nothing else: in particular not `/agent` outside `workspace/`, `/run/secrets`, `/run/sol`, or `/hand` folders that were not granted
5. It applies a **seccomp** filter that blocks `ptrace`, `mount`, `bpf`, `keyctl`, `unshare` and `setns` (both already used in step 2), and raw sockets.
6. It runs `/bin/sh -c <command>` with `HTTP_PROXY` and `HTTPS_PROXY` set to the forwarder.

The core also marks itself non-dumpable (`PR_SET_DUMPABLE = 0`). A process with the same uid then cannot read its memory or environment through `/proc`, as a second layer beside Landlock.

**Same uid, not a second uid.** The sandbox runs as the same uid as the core. In rootless Podman a second uid inside the container maps to a subuid on the host. Every file `shell` wrote into `workspace/` or a project folder would then belong to a uid like 101999, and that breaks Sol Drive sync and editing by hand. Isolation comes from Landlock, seccomp, namespaces and the non-dumpable core, not from uids.

**Fallback.** If nested user namespaces are refused inside the container (spike S2), step 2 is replaced by Landlock network rules (ABI 4, kernel 6.7 or later): TCP connections are allowed only to the proxy port, and seccomp blocks UDP sockets so DNS cannot be used to send data out. This is weaker, because Landlock filters by port, not by address. It is still acceptable for v1.

**Fail closed.** At startup the core checks the Landlock ABI version and whether namespaces are available. If the sandbox cannot be built at the level the config asks for, the `shell` tool is disabled and the UI says why. It never runs unsandboxed, except with an explicit `--dev-unsandboxed` flag that also shows a banner in the UI.

**Workspace snapshots.** Before each task, the core takes a snapshot of `workspace/` and of the folders granted to the session, into a shadow git repository under `/var/lib/raygent/snapshots/`. That directory is outside the sandbox's view, so commands cannot tamper with it. The UI can show a task's file changes as a diff and undo them. Snapshots are local to the node and kept for 7 days.

**Native development.** Landlock, seccomp and user namespaces are all unprivileged, so the same sandbox code works when `raygent` runs directly on a Linux host without a container. Development and production use the same sandbox. Only the packaging differs.

### Egress proxy

- The core runs an HTTP proxy that supports `CONNECT`. The sandbox's only route out is through it.
- For each connection the proxy asks the rules engine about the `egress` tool with the host and port (section 6). HTTPS is not intercepted: the host comes from the `CONNECT` line, and the traffic inside stays encrypted end to end.
- Every connection is logged in the session with its host, port, bytes in and out, and the rules decision.
- **Any allowed egress taints the session.** The command could have downloaded anything. A rule can opt specific hosts out of tainting (section 6).
- The core's own traffic (model provider, `fetch`, Sol) does not pass through the proxy. The core is trusted, and its calls are already gated as tools.

### Secrets

- API keys and tokens live in a **node-local file that is not synced**: `~/.config/raygent/secrets.toml`. `raygent init` loads it into a Podman secret. It is never in `agent/`.
- Inside the container the secret is mounted at `/run/secrets/raygent`. Landlock keeps it out of the sandbox, and the core reads it once at startup.
- A tool that needs a credential receives it from the core through a narrow, logged call.

### Android

- The phone is a client in v1, so it does not need a sandbox or a container.
- If the phone later runs the agent itself, it uses an Alpine rootfs via proot, since a real container needs root. Landlock availability on the phone's kernel decides how strong that sandbox can be (open question 10).

---

## 6. Rulesets

One ruleset decides what Raygent may do. Every tool call and every sandbox connection goes through it. Rules are TOML files you write and review. The agent cannot change them.

### Files

```
agent/rules/*.toml                 synced; your main ruleset, created by `raygent init`
agent/rules/tests.toml             expected decisions, checked on every load
~/.config/raygent/rules.toml       node-local, not synced; for denies that must hold on this node
```

- All files are loaded together into one set of rules. File order does not matter.
- `raygent init` copies a default ruleset into `agent/rules/`. After that you own it. The image does not keep loading its own defaults over the top of your files.

### A rule

```toml
[[rule]]
name   = "sol-drive-read"
tool   = "sol"
match  = { cmd = ["drive", "ls"] }
action = "allow"
idempotent = true

[[rule]]
name   = "sol-drive-put"
tool   = "sol"
match  = { cmd = ["drive", "put"] }
action = "allow"

[[rule]]
name   = "sol-drive-put-tainted"
tool   = "sol"
match  = { cmd = ["drive", "put"] }
when   = { tainted = true }
action = "confirm"
reason = "Writing to Sol Drive after reading untrusted content."

[[rule]]
name   = "egress-git-forges"
tool   = "egress"
match  = { host = ["github.com", "*.githubusercontent.com"], port = [443] }
action = "allow"

[[rule]]
name   = "fetch-own-homeserver"
tool   = "fetch"
match  = { host = ["home.sol"] }
action = "allow"
taints = false
reason = "My own API; responses are trusted."

[[rule]]
name   = "hand-sol-repo"
tool   = "hand"
match  = { name = ["sol"] }
action = "allow"
```

### Fields

| Field | Meaning |
|-------|---------|
| `name` | Unique. Shown in logs, the UI and denial messages. |
| `tool` | `sol`, `read`, `write`, `edit`, `fetch`, `shell`, `egress` (sandbox connections), or `hand` (granting a handed-over folder to a session). |
| `match` | Tool-specific, see below. Missing means "any". |
| `when` | Conditions on the session: `tainted`, `origin` (`client` or `schedule`), `node`. Missing means "always". |
| `action` | `allow`, `confirm` or `deny`. |
| `reason` | Shown to you on confirm and to the model on deny. |
| `idempotent` | For replay after takeover (section 3). Only valid with `allow`. |
| `taints` | For `fetch`, `read` and `egress`: whether results taint the session. Default `true` for `fetch` and `egress`, and for `read` outside `agent/`. |

Match keys by tool:

- `sol`: `cmd`, an argument-list prefix. `["drive", "put"]` matches `sol drive put a b`.
- `read`, `write`, `edit`: `path`, globs on the **resolved** path, with `**` for any depth.
- `fetch`: `host` (exact, or `*.` suffix), `method`, `scheme` (default `https` only).
- `egress`: `host`, `port`.
- `hand`: `name` of a folder from `[hand]` in `config.toml`.
- `shell`: **no command matching.** A shell command line cannot be judged reliably by pattern: quoting, variables and pipes make it easy to get around a pattern. `shell` rules use only `when`, for example "confirm `shell` when the origin is a schedule". What a command can actually do is limited by the sandbox, egress rules and granted folders.

### Evaluation

1. **Hard floors** first (below). They are built into the binary and no rule can override them.
2. Collect every rule whose `tool`, `match` and `when` apply.
3. **The most restrictive action wins:** deny over confirm over allow. Order and priority do not exist, so adding a deny can never be undone by a rule somewhere else.
4. **No matching rule means deny.**
5. If the result is `confirm`, check saved approvals (below). A matching one turns it into `allow`. Saved approvals never change a `deny`.

Because a deny always wins, a node-local `rules.toml` that denies something holds even if the synced ruleset is changed by another node. That is the defence against a compromised node until signing exists (section 10).

### Confirm

- A call that needs confirmation pauses the task. The prompt appears in the chat view and as an Android notification, with the call, the rule name and the reason.
- Answers: **once**, **for this task** (the same match is allowed until the task ends), **deny**, or **always**.
- "Always" writes a **saved approval** to `agent/rules/approvals.toml` after showing you its exact match. A saved approval is not a rule. It can only settle a `confirm`, and it can never override a `deny`, so it can't loosen anything you deliberately blocked. (An ordinary allow rule would not work here: under most-restrictive-wins, an allow never beats the confirm that triggered the prompt.)
- Saved approvals are listed in the UI and can be revoked there or by editing the file.
- A confirmation never times out into "yes". If nobody answers, the task waits until it is cancelled.

### Hard floors

These are not rules. No ruleset can turn them off:

- The file tools never write `rules/`, `skills/`, `AGENT.md`, `config.toml`, `runner.toml` or `sessions/`. Skills change only through review, and rules only through you.
- `read` never returns `/run/secrets` or the secrets file.
- The sandbox never sees secrets, the Sol socket, or `agent/` outside `workspace/`.
- A tainted session stays tainted until the task ends.
- `fetch` never reaches the model provider's endpoint, and the sandbox never reaches link-local or metadata addresses (`169.254.0.0/16`, `fe80::/10`).

### Taint

- These taint a session: `fetch` results, `read` of files outside `agent/`, and any allowed sandbox egress. A rule with `taints = false` exempts a specific host or path.
- Taint matters only through rules with `when = { tainted = true }`. The default ruleset marks Sol subcommands that write or send, `fetch` to hosts not yet used in the task, and `write` or `edit` outside `workspace/` as `confirm` once a session is tainted.

### Reload and errors

- Rules are reloaded between tasks, never in the middle of one.
- A new ruleset that does not parse, or that fails any case in `tests.toml`, is rejected. The last good ruleset stays active and the UI shows the error. A broken edit can never fail open.
- If no ruleset was ever loaded, only the hard floors apply, and everything else is denied.

### Tooling

- `raygent rules check`: parse, lint (unknown keys, unused `when`, a rule shadowed by a broader deny), and run `tests.toml`.
- `raygent rules explain sol drive put notes/a.md --tainted`: the decision and every rule that matched.
- The UI's metrics panel shows denials and confirmations per rule. A rule that asks for confirmation dozens of times a day is costing your attention, and you should look at it.

`tests.toml` example:

```toml
[[case]]
call   = { tool = "sol", cmd = ["drive", "put", "x"] }
when   = { tainted = true }
expect = "confirm"

[[case]]
call   = { tool = "egress", host = "pastebin.com", port = 443 }
expect = "deny"
```

---

## 7. Skills (grow and shrink)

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

Details:
- **Index entries are short.** A skill's description is one sentence of at most 60 characters, because the index sits in every prompt. Longer descriptions are rejected at review.
- **Noticing runs off the main path.** After a task, a background job using the cheap model reads the finished session and decides whether anything is a candidate. The main session's context and cache are not touched.
- **Staleness without a model call.** Each skill's state (active, stale, archived) follows from its last-use time: stale after 14 days unused, proposed for retirement after 30. Only merges and rewrites need a model.
- **Pinning.** A pinned skill is exempt from staleness and retirement. Pin the ones you rarely need but always want available.
- **A snapshot before each maintenance run,** so a bad merge or rewrite can be rolled back as a whole.

A skill cannot grant permissions. If a skill's procedure needs a call the rules deny, the call is denied the same way it would be without the skill. If a skill needs a new rule, the review shows that as a separate change for you to make.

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
- What the agent is allowed to do goes in `rules/`.

The agent should not turn one-off events into skills.

---

## 8. Memory and state

```
agent/                (host: ~/Sol/agent, container: /agent)
  AGENT.md            your instructions, user-controlled
  config.toml         provider, limits, prices, handed folders, node priority (no secrets, no permissions)
  runner.toml         current runner node and term
  rules/              ruleset, rule tests, saved approvals; user-controlled
  schedules/          scheduled tasks
  memory/             markdown memory files; a short digest goes in the prompt
  sessions/           append-only session logs, one file per node and term
  skills/             approved skills
  skills-candidates/  procedures seen once, not yet drafted
  skills-pending/     drafts awaiting review
  skills-archive/     retired skills
  metrics/            per-task token, cost and rule-decision records
  workspace/          the only part of agent/ the sandbox can see
    .outputs/         full tool outputs past the cap, kept 7 days

~/.config/raygent/    (node-local, never synced)
  secrets.toml        API keys and tokens; loaded into a Podman secret
  rules.toml          node-local rules, mainly denies
```

- Everything is plain markdown or TOML, human-readable and editable.
- Memory writes are small and targeted, with one subject per file.
- The agent reads memory through the same file tools it uses for everything else.
- Nothing important lives only in the container or the sandbox. Deleting the container loses nothing.

---

## 9. Web UI and Android

### Web UI

- Served by the core at a local address and reachable from other devices over Sol.
- Chat view with streaming output, tool call display (including the rules decision for each call), cancel, and session list.
- Panels for: pending skills (approve, edit, reject), memory files, rules (read-only view, `explain` box, per-rule metrics, last load error), metrics, sandbox status (Landlock ABI, namespace mode, granted folders), node status (who is the runner, current term, how fresh each node's copy is), and the "take over" button.
- Confirmation prompts (section 6) appear in the chat view and in the Android notification.
- Responsive layout designed for a phone screen first, then widened for desktop.
- Installable as a PWA where the browser can reach the anchor.

Rules are shown in the UI but edited as files. Policy edits should be deliberate, and a text editor plus `raygent rules check` is the right tool for that. The one exception is approving an "always" from a confirm prompt.

### Android (from the start)

- v1 Android app is a thin **WebView shell around the same web UI**, so there is one UI codebase.
- The app connects to the anchor over Sol.
- The app needs a way to reach the Sol network from the phone. This is the main dependency (open question 1), and it decides open question 7: a PWA cannot reach Sol on its own, so if Sol has to run inside the app, a native shell is required.
- Native extras that are worth adding early: notifications when a long task finishes or needs a confirmation, share-sheet "send to Raygent", and a foreground connection to stay reachable.
- The phone does not run the agent loop in v1. Running Raygent on the phone as a standby node is a later option, using Alpine under proot.

### Optional TUI

- A minimal terminal client over the same WebSocket for development and quick use. Not a priority. Bubble Tea is vendored if and when it is built.

---

## 10. Security model

**Stance.** Only OS-level isolation is a security boundary against the model: the container, the sandbox, and the core not doing what the rules deny. Anything that inspects text the model produced, such as pattern checks on commands or redaction of output, is a heuristic that a determined model or injected content can defeat. Raygent uses such checks only to prevent accidents and never relies on them for security. That is why `shell` commands are not pattern-matched (section 6). The rules can be trusted for `sol`, the file tools, `fetch` and `egress`, because there the core itself performs the action from structured arguments.

**Boundaries, outermost first**
1. **Host and container.** Rootless Podman, read-only root filesystem, all capabilities dropped, `no-new-privileges`. A container escape lands as your unprivileged user, not as root.
2. **Core and sandbox.** Landlock, seccomp, separate user and network namespaces, resource limits, and a non-dumpable core. The sandbox sees `workspace/`, the folders granted to the session, and a private temporary directory.
3. **Rules.** Every action the core takes for the model, and every connection the sandbox makes, is decided by the ruleset with default deny.

**Secrets**
- Node-local, never synced, delivered as a Podman secret, readable by the core only.
- **Redaction before logging.** Session logs, metrics and saved outputs sync to every node, so everything is redacted before it is written. Every secret value the core holds is replaced by exact match, which is reliable. Common token formats (API keys, bearer tokens, private key blocks) are replaced by pattern, which is best effort. Redaction protects the logs. It is not a boundary, because the sandbox never had the secrets in the first place.

**Sol**
- Only the core can reach the Sol socket. Each subcommand needs a rule. Subcommands that write or send are marked `confirm` in tainted sessions by the default ruleset.

**Prompt injection**
- Anything fetched from the web, read from files outside `agent/`, or downloaded by the sandbox is untrusted data, never instructions.
- Untrusted content taints the session for the rest of the task (section 6). Tainted sessions hit the `confirm` rules.
- `shell` itself is not confirmed in tainted sessions, because what it can reach is limited by the sandbox and egress rules. Keep the egress allow rules short: they are the remaining way out for data.

**Authentication**
- The web UI is reachable only over Sol or localhost, and still requires a device-bound token, so a compromised node on the network cannot just talk to the agent. Pairing and revocation (open question 3) are needed by M4.

**Synced files trust every node**
- Any node that syncs `agent/` can write `AGENT.md`, `skills/`, `rules/` or session logs that another node will later load or replay. A compromised Sol node can therefore loosen the synced ruleset.
- Mitigation now: denies in the node-local `~/.config/raygent/rules.toml` always win and cannot be changed from another node. Put the denies you care most about there.
- Planned mitigation (after v1): the anchor signs each approved skill and each ruleset version, each runner signs its log entries, and nodes refuse unsigned or badly signed ones. Until that exists, treat every synced node as fully trusted.

**Egress**
- The sandbox reaches the network only through the core's proxy, under `egress` rules. Only the core talks to the model provider.

**Audit log**
- Every tool call, rules decision, confirmation and sandbox connection is recorded and visible in the UI.

**Dependencies**
- Vendor third-party code, run `govulncheck` regularly, and refresh vendored copies when it reports something. It reports vulnerabilities but does not update anything.
- Rebuild the image when Alpine publishes security updates. Pin by digest so every rebuild is deliberate.

**Skills are code-adjacent**
- Pending skills are never active until reviewed, and only the core can write `skills/`, so a prompt-injected "learned skill" cannot slip in. Skills cannot grant permissions.

---

## 11. Model provider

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

## 12. Deferred

- **Email.** Out of scope for now. If it comes back, it would be a separate CLI the shell calls, with sending always requiring confirmation.
- Other account and API integrations.
- **Automatic failover.** v1 uses manual takeover (section 3).
- Phone as a full runner.
- Rule profiles (named rule sets chosen per session). `when` conditions cover v1.
- **Credential-injecting egress proxy.** The sandbox would hold only placeholder tokens, and the proxy would swap in the real ones for allowed hosts. This would let `git push` work without the token ever entering the sandbox. It needs TLS interception and a Raygent CA installed in the sandbox, so it waits until a real task needs it.
- Signed skills, rulesets and log entries (section 10).
- Post-quantum upgrade of Sol's crypto is a Sol task, tracked separately.

---

## 13. Milestones

### M0: Skeleton
- Go module, config (`config.toml` plus node-local `secrets.toml`), logging, OpenAI-compatible model call with streaming.
- Containerfile: static binary on pinned Alpine, multi-arch build. `raygent init` creates `agent/`.

### Spike S1: Sol on Android
- Before M2: find out how Sol runs on Android and whether an app can reach the anchor through it (open question 1). If it cannot, the phone plan changes, and it is better to know now.

### M1: Loop, rules engine, minimal web UI (first demo)
- Type a task in the browser, the agent runs a Sol command allowed by a rule, and the result streams back. A denied command comes back to the model as a denial and shows in the UI.
- Rules engine with `allow` and `deny`, hard floors, default deny, `rules check` and `rules explain`, and `tests.toml`. Covers `sol` and the file tools.
- Single machine, native process. `shell` is disabled or runs with `--dev-unsandboxed`.
- Session log format with terms, `started`/`finished`/`denied` entries and rule names from the start.
- Redaction of secrets before anything is written to a log, from the first log line.

### M2: Efficient loop
- Stable prompt prefix and caching, frozen memory snapshot, prompt-surface snapshot test.
- Output cap with saved full outputs, compaction (prune, then structured summary, computed ahead of time), parallel tools.
- Metrics recorded and shown in the UI. Benchmark task set with pass/fail criteria in place.
- Check cache hit rates with the chosen provider.

### Spike S2: Shell isolation inside rootless Podman
- Before M3, on the actual anchor hardware: check the Landlock ABI version, whether nested user and network namespaces work inside the container under Podman's default seccomp profile, and whether the Unix-socket forwarder works. The result decides between the namespace design and the Landlock-network fallback (section 5).

### Spike S3: Sol from inside the container
- Before M3: confirm the Sol CLI can work through a mounted socket, and what else it needs (config, keys) without that leaking to the sandbox (open question 9).

### M3: Container and sandbox
- Image runs on the anchor via Quadlet, `--userns=keep-id`, read-only root, Podman secret.
- `sandbox-exec`: namespaces, Landlock, seccomp, limits, fail-closed startup check.
- Egress proxy with `egress` rules and taint.
- Workspace snapshots and undo.
- Full rules: `confirm` with once, for this task, deny and always (saved approvals); `when` conditions; `hand` grants; node-local rules.
- A test suite of escape attempts that must all fail: reading secrets, reading `agent/config.toml`, reaching the Sol socket, writing `skills/`, connecting out without the proxy, DNS exfiltration, ptrace of the core.

### M4: Anchor and sync
- Run on the homeserver as the anchor, reach it from another device over Sol.
- Device pairing and tokens.
- `agent/` synced, per-node append-only logs, manual takeover with replay confirmation.
- Scheduled tasks: at-most-once firing, catch-up windows, inactivity watchdog, picked up by a new runner after takeover.

### M5: Android shell
- WebView app connecting to the anchor over Sol, with notifications for finished tasks and confirmations.

### M6: Skills
- Candidates, capture, pending review in the UI, loading via the index and `read`, usage tracking.

### M7: Skill maintenance
- Merge, rewrite and retire proposals, size budget, archive, pinning, snapshot before each run.

### M8: Polish and release
- Docs, install script (`raygent init`), published image, public repo, a short demo recording.

### Later
- Signed skills, rulesets and log entries (section 10).
- Automatic failover with leases (section 3).

Android is deliberately early (M5), right after the anchor works, because the phone depends on it. The spikes come before the milestones that depend on their answers.

---

## 14. Success criteria

- You use it daily, from both phone and desktop.
- If the anchor goes down, you can take over from another node in under a minute, and no tool call runs twice without your say-so.
- A typical task costs measurably fewer tokens after M2 than before it, still passes its benchmark criteria, and the metrics show it.
- Every escape test in M3 fails, on every node that can be the runner.
- You can answer "what is Raygent allowed to do?" by reading `agent/rules/` and nothing else.
- After a month of use, the active skill set stays within its size budget and most skills have been used recently. No rule asks for confirmation so often that you approve it without reading.
- A short demo recording of the phone driving the agent on your own machines.

---

## 15. Open questions

1. How does Sol run on Android, and can the app reach the anchor through it? (Spike S1, before M2.)
2. Automatic failover: lease and heartbeat design over Sol without a central coordinator. Deferred; see the sketch in section 3.
3. Anchor authentication: how devices pair and how tokens are issued and revoked. Needed by M4.
4. Default provider and models for the main, cheap and compaction roles, and whether their OpenAI-compatible endpoints report cached tokens.
5. ~~Compaction strategy.~~ Resolved in section 4: prune old tool outputs first, then a structured summary computed ahead of time. The full log stays on disk for `shell` to search.
6. Skill matching. **Proposed:** the index is in the prompt and the model loads skills with `read`. No keyword matcher.
7. PWA versus native WebView as the first Android deliverable. Depends on question 1: if Sol must run inside the app, it has to be the native shell.
8. ~~Sol allow-list format.~~ Resolved by rulesets (section 6).
9. Sol from inside the container: does the Sol CLI work through a mounted daemon socket, what else does it need, and how does Sol expose the web port to other nodes (port forward on the host, or a Sol service pointing at `127.0.0.1:7420`)? (Spike S3.)
10. Kernel requirements. The namespace design needs nested user namespaces in rootless Podman. The fallback needs Landlock ABI 4 (Linux 6.7). Which kernels do the anchor and the likely standby nodes run? (Spike S2.)
11. SELinux hosts (Fedora and similar): relabelling the synced `agent/` directory with `:z` may interfere with Sol Drive. Is a custom policy or `--security-opt label=disable` acceptable on those hosts?
12. Default toolset in the image: is `python3` worth its size, or should it go in a user-built image?
13. Can Sol Drive exclude paths from sync? `workspace/.outputs/` and other bulky scratch files should not travel over Tor to every node.

---

## 16. Decisions so far

- Go, single static binary, web assets embedded.
- **Shipped as one Alpine container image, run with rootless Podman via Quadlet.** The core runs inside the container.
- **`shell` runs in a per-call sandbox inside the container:** same uid, Landlock, seccomp, own user and network namespaces, resource limits. It fails closed.
- **Sandbox network traffic goes only through the core's egress proxy, under `egress` rules.** Any egress taints the session.
- **Rulesets:** one declarative TOML policy in `agent/rules/`, plus node-local rules. Default deny, the most restrictive match wins, built-in hard floors, tested by `tests.toml`, rejected on error, reloaded only between tasks. Shell commands are not pattern-matched.
- Web UI is the primary client, shared with Android. Android is part of the plan from the start.
- Always-on anchor is the runner. Other nodes sync `agent/` and can take over manually. One runner per network.
- Session logs are per node and per term, with tool calls and their rules decisions logged before they run.
- `sol` and the file tools run in the core.
- Secrets are node-local, delivered as a Podman secret, never synced, never in the sandbox.
- State is markdown and TOML in `agent/`, synced through Sol Drive on the host, with append-only logs.
- Model provider (tentative): OpenAI-compatible chat completions, standard library only, behind a provider-neutral interface.
- TOML config parsed with a vendored `BurntSushi/toml` (no dependencies of its own). Landlock and seccomp through vendored `golang.org/x/sys/unix`.
- Email is out for now.
- The prompt prefix is fixed for a session; compaction is the only cache break. Changes to the prefix are caught by a snapshot test.
- Saved approvals settle `confirm` only, never `deny`.
- Session logs are redacted before they are written.
- Skills always pass human review before they are active. (Hermes writes learned skills directly; Raygent deliberately does not.)
- Focus: an efficient loop, rules you can read and test, and skills that grow and shrink under review.
- No MCP. Plain CLIs and APIs.
- Name: Raygent.
