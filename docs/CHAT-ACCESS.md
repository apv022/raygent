# Chat access: the Workbox v2, SolDrive at /work, three access levels

Regular Chat runs on the selected runner (Settings → Run tasks on). Its shell and file work go
through one persistent rootless Podman container per runner, the **Workbox**. Since this
change the Workbox mounts the runner's **actual SolDrive root** at `/work`, protects Raygent's
trusted files and Sol's own state, and every Chat tool call is checked against the owner's
**access level** in the core, at the tool boundary.

Code: `internal/runner/layout.go` (mounts), `internal/cli/access.go` (what is protected, where
the level is stored), `internal/core/access.go` and `internal/core/loop.go` (enforcement),
`internal/tools/access.go` (read/change/external classification), `ui/access.js` (panel).

## Why the typed "How many folders are in my SolDrive?" failed before

Reproduced on the base commit (4c19672) with a scripted model and a synthetic SolDrive holding
six visible top-level folders: the Chat Workbox mounted only `SolDrive/Raygent/Workspace` at
`/work`, so `find /work -mindepth 1 -maxdepth 1 -type d ! -name '.*' | wc -l` answered `0` (the
only entry was `.raygent-jobs`). The `run` tool told the model "Only Workspace is mounted at
/work", the Chat prompt never mentioned SolDrive and carried a rule to answer one-off lookups
directly with web search available. A correct model could only say it had no access (or look
elsewhere); it could never count the folders. The UI's private "what's in SolDrive/…" shortcut
did not match a "How many…" question, so the turn went to the model. This is an access and tool
problem, separate from the speech recognition error ("store drive").

## Containers and mounts

| Container | Purpose | Mounts |
|---|---|---|
| `raygent-workbox-v2` (`-net` when the owner enabled runner networking) | Chat's read-write Workbox | SolDrive root → `/work` rw; runner-local scratch → `/scratch` rw; protected paths below |
| `raygent-workbox-v2-read` | Read-only view for provable reads | SolDrive root → `/work` **ro**; scratch → `/scratch` ro; hidden paths masked; `--read-only` root filesystem, tmpfs `/tmp`, no network, no capabilities |
| `raygent-workbox-v1` (old) | The previous box on `SolDrive/Raygent/Workspace` | untouched (see Migration) |
| `raygent-coder-<hash>` | Coder tasks | only the selected project → `/work` (unchanged) |

Both v2 containers: rootless Podman, `--cap-drop=all` (the rw box adds back only CHOWN,
DAC_OVERRIDE, FOWNER, SETUID, SETGID for apt/dpkg inside the container), `no-new-privileges`,
`--network=none` unless the owner enabled networking, `--security-opt label=disable` (SolDrive
is never relabeled recursively; namespaces, capabilities and seccomp still apply), no Podman or
Docker socket, no `SSH_AUTH_SOCK`, no `~/.ssh`, no Sol or Raygent environment, no Sol app data.
Container user 0:0 is the runner account under rootless Podman's user namespace: files written
in `/work` are owned by the runner user on the host. There is no host sudo path; `sudo` is not
needed (and not provided) inside the container.

**Never mounted:** `/home` or the runner's home directory (the root is refused when it is the
home folder or one of its parents), the agent's config dir, state dir, secrets file, session
logs, Raypass/SolCrypt material, Sol's app data and feeds.

### Protected paths inside `/work`

| Path (relative to the SolDrive root) | In the rw box | Why |
|---|---|---|
| `Raygent/` (AGENT.md, memory/, skills/, rules/, config.toml, Chats/ …) | read-only | the agent's trusted rules and brain |
| `Raygent/Workspace/` | read-write | scratch projects that sync, as before |
| `Shared/` | read-only (when present) | other people's folders: writing there sends changes to them |
| `.solignore` | read-only (when present) | Sol Files' sync configuration |
| `.sol/` | hidden (empty read-only folder; created if missing, Sol Files ignores it) | Sol's themes, appearance and wallpapers |
| `Raypass/`, `SolCrypt/`, `.raypass/`, `.solcrypt/`, `.ssh/`, `.gnupg/` | hidden (when present) | vault and key material |
| the agent's config dir, state dir or secrets file, if configured inside SolDrive | hidden | node-local state never syncs or reaches a shell |

A protected path that is a symlink is refused (a synced link must never choose a mount). A
protected path that **appears later** (for example a `.gnupg` folder synced from another device)
makes the next job recreate the v2 box with the new mask, and the job's output says so; files
in `/work` are untouched and installed packages start fresh. If jobs are running, the next job
waits for them with an error instead of recreating.

**Calendar and Tasks** are not files in SolDrive: Sol keeps them as feeds in its own app data
(`design/apps/CALENDAR.md`, `TASKS.md` in the Sol repo; the read-only `.ics` subscription files
live in the Calendar app's data dir, not the synced folder). They stay on Raygent's existing
scoped Sol integration (the `tasks` and `calendar` grants through the core's Sol link); nothing
of theirs is reachable through the mount, and no Sol key or token is given to the model or the
shell. No new Sol agent key is generated for Chat.

**Conflict copies** ("name (conflict from X date).md") in the brain stay read-only and are still
ignored by the memory and skill loaders.

### Home, caches and scratch

Runner-local, outside `/work`:

- `HOME=/root`, `XDG_CACHE_HOME=/root/.cache`, `PIP_CACHE_DIR`, `npm_config_cache` under it, and
  `PYTHONDONTWRITEBYTECODE=1`: in the container's own filesystem (Podman storage on the runner).
- Job scripts and input files: `<state dir>/workbox-v2/scratch/jobs/<id>/` on the host, mounted
  at `/scratch`; jobs start there (`$JOB_DIR`), pruned after a day. Before, they were written to
  `/work/.raygent-jobs` and `HOME` was `/work/.home`, i.e. into the synced Workspace.
- The prompt and tool description tell the model to keep venvs, caches and dependencies under
  `/root`, not `/work`. A project's own `npm install` inside a `/work` folder still writes
  `node_modules` there; untrusted project code belongs in a Coder task anyway.

When the state dir itself is inside SolDrive, these go to the user cache dir instead.

### What persists

| Event | `/work` files | `/scratch` | Installed packages, `/root` | Access level |
|---|---|---|---|---|
| Next turn, new chat | kept | kept (pruned after 1 day) | kept | kept |
| Narrow/revoke (box stopped) and next use | kept | kept | kept (same container ID) | new level |
| Raygent restart | kept | kept | kept (same container) | kept (runner-local file) |
| Box deleted (`podman rm`, Reset) and recreated | kept | kept | **gone** | kept |
| Protected path appears (auto-recreate) | kept | kept | **gone** (job output says so) | kept |
| Device reboot | kept | kept | kept (containers persist; not tested on hardware) | kept |

### Migration from the v1 box

The v1 box (`raygent-workbox-v1`, or `-net`, `-rootless`) is never removed, renamed or changed.
Its mount check insists on exactly one `/work` mount from Workspace, so the broad mount uses a
new container name. After updating, Chat creates `raygent-workbox-v2` on first use:

- Files that were in `/work` before are in `SolDrive/Raygent/Workspace`, now at
  `/work/Raygent/Workspace` (still writable).
- Packages installed in the v1 box are not in v2; reinstall them (or keep using the v1 box from
  a terminal: the terminal's Coder still uses it).
- `Workspace/.home` and `Workspace/.raygent-jobs` from v1 stay where they are; nothing new is
  written there.
- To reclaim space, the owner can remove the old box by hand: `podman rm raygent-workbox-v1`.

Without a SolDrive on the runner, `/work` is the node-local `<state dir>/workbox` folder (as
before), in the v2 layout.

## Access levels

Shown in Chat next to the runner (a chip in the composer opens the panel: runner, mounted root,
read-only and hidden paths, container, level). Stored on the runner in
`<config dir>/chat-access.toml` (never in SolDrive, never mounted).

| Level | Reads | Changes (write, create, move, delete, install, unknown) | Publish / share / send to others |
|---|---|---|---|
| Ask Every Time | ask | ask | ask |
| **Ask Before Changes** (default) | no prompt | ask | ask |
| Full Access (explicit opt-in: a second confirmation in the panel) | no prompt | no prompt | **ask** |
| File access revoked | the Workbox (`run`, previews) is refused; other Chat tools behave as Ask Before Changes | | |

How a call is classified (`internal/tools/access.go`):

- **Read**: a `run` call with `language: sh`, no input files, no project, whose script is only
  simple commands from a fixed allowlist (`ls`, `find` without `-exec/-execdir/-ok/-delete/-fprint*`,
  `wc`, `cat`, `head`, `tail` without `-f`, `grep`, `du`, `stat`, `sort` without `-o`, `uniq` with
  one operand, `jq`, `git status/log/diff/show/ls-files/blame/…` …) joined by `|`, `;`, `&&`, `||`
  or newlines, with no redirection except to `/dev/null` and `2>&1`, no `$(…)`, backticks,
  subshells, braces, here-documents, background jobs, assignments or paths as commands. Also web
  search/read, Tasks and Calendar lookups, skill search/read and reviewed text recipes.
- **External**: calendar invite/share/respond, tasks share, and in a networked Workbox a script
  with `git push`, `scp`, `rsync`, `ssh`, `nc`, `curl` uploads (`-d`, `-F`, `-T`, `-X POST/PUT`),
  `wget --post-*` and similar in command position.
- **Change**: everything else, including every Python job, every unknown command and every tool
  that does not declare an effect (the zero value is "change").

**Defense in depth:** reads run in `raygent-workbox-v2-read`, where `/work` and `/scratch` are
read-only, the root filesystem is read-only and there is no network. A classifier mistake
cannot write. Everything else runs in the rw box only after the level allowed it or the owner
approved it.

**Approving a command does not make its subprocesses ask.** An approved script, and everything
it starts, can do whatever the rw box allows until it ends. Full Access likewise covers whatever
the commands it runs do. The classifier cannot see what a program does at run time: in a
networked Workbox under Full Access a Python script could still send data; the default Workbox is
offline.

**Where it is enforced:** `core.(*Agent).runCall`, for Chat sessions, after the rules decide:
the stricter of the rules' decision and the level's decision wins (deny > confirm > allow). The UI
only displays. "Always" on a prompt the level raised is recorded as "for this task" (it is a rules
approval and would not change the level).

**Who can change it:** only `SetChatAccess`, reached from the owner's own UI (`POST
/api/chat-access` requires no `Sol-Agent`, a same-origin JSON request with
`X-Raygent-Settings: access`, and this device's own Sol person and device) or from the owner's
paired device over the remote protocol (Sol-Self, not an agent). No tool sets it; content read
from files, the web or model output cannot change it (tested with an injection file that asks
for Full Access and a deletion: the read runs, the invented tool is refused, the write asks and is
declined, the level is unchanged).

### Switching and revoking

- A new level applies at the **next tool call** of every Chat on that runner.
- **Narrowing** (Full → Ask Before Changes → Ask Every Time → revoked) and revoking also
  **stop the Workbox containers** (and stop running previews), which ends jobs that are still
  running, and drop "for this task" approvals of running chats. The chat's task itself continues:
  the model gets the job's failure and the next call follows the new level. This is the safer
  choice over letting a job approved under the wider level finish.
- A confirmation still pending when access changes keeps waiting for the owner. An approval
  given after the change still runs that one call, except after file access was revoked: then
  an approved Workbox call is refused. A call that was allowed without a prompt but had not
  started when the level changed is decided again under the new level.
- Widening never stops anything.
- Levels are per runner. A terminal session already running on the same runner reads the stored
  level on each call too, but its in-memory "for this task" approvals are only dropped by the
  process that made the change.

### Wrong or offline runner

The panel and every change go to the selected runner. If it can't be reached, the chip shows
"Access unavailable" and the panel shows the runner's error with no level controls. Nothing falls
back to this device or another runner, and no host shell is ever used.

## Where a spoken request enters

Typed and spoken Chat turns use the same final-turn path. A spoken turn is the transcript with
the line `(Spoken on a voice call.)` appended (`core.VoiceTag`), then the ordinary start/prompt:

- Web/desktop voice call: `ui/app.js` (the `spokenPrompt(text)` calls in the voice send
  function) → `raygent.start` / `raygent.prompt` → `appcore` `hotCore.Start`/`Prompt` (local
  runner: host default grants) or `remote.Client` → `core.(*Agent).Start`/`Prompt` → `runTask` →
  `runCall`, where the access level is enforced.
- Android hands-free call: `internal/solapp/phone_call.go` (after `Voice(... "transcribe")`,
  `text += "\n\n(Spoken on a voice call.)"`) → `p.target.Start`/`Prompt` → the same core path.

`TestChatAccessPodman` sends the count both plain and with the voice tag through the paired
phone's `remote.Client.Start`; both answer 8 without a prompt.

## Coder stays separate

Unfamiliar packages, installers and project code belong in a Coder task: its own
`raygent-coder-*` container with only the selected project at `/work` (never the broad mount,
whatever the Chat level). Routing is guidance, not a classifier: the run tool tells the model
to suggest a Coder task for unfamiliar installers and project code, and the Workbox itself never
gets a project's credentials or another device's files. Ordinary package installs in the Workbox
(apt, pip into /root) are changes: they ask under Ask Before Changes and run under Full Access.
Tested with a Debian package whose install script tries to read a
SolDrive sibling, the brain, a vault and a key and to find credentials: it saw none of them.

## Tests

Unit (in `make check`): `internal/tools` TestClassifyShell, TestOutbound, TestRunEffects;
`internal/runner` TestLayoutArgs, TestLayoutRefusals; `internal/core` TestChatAccessLevels,
TestFullAccessStillAsksBeforeSharing, TestAccessIgnoresInjectedContent, TestRevokeDuringTask,
TestNarrowingDropsTaskApprovals, TestParseAccess; `internal/remote` TestRemoteChatAccess;
`internal/solapp` TestChatAccessEndpoint.

Real rootless Podman (opt-in, on a disposable account; refuses to run where a Workbox exists):

```sh
RAYGENT_TEST_CHAT_PODMAN=1 go test ./internal/cli -run TestChatAccessPodman -v
RAYGENT_TEST_CHAT_PODMAN=1 go test ./internal/runner -run TestWorkboxV2NetworkPodman -v
RAYGENT_TEST_CODER_PODMAN=1 go test ./internal/runner -run 'TestCoderPackageSeesOnlyItsProject|TestProjectContainers' -v
RAYGENT_TEST_CODER_PODMAN=1 go test ./internal/appcore -run TestProjectStartAction -v
```

`TestChatAccessPodman` drives the real `BuildCore`, rules, level store and Workbox v2 with a
scripted OpenAI-compatible model and a paired phone over the remote protocol: typed and spoken
counts of the actual top-level folders, read-only view, denied write, write and edit after
approval, Ask Every Time, Full Access with protected paths checked from inside the box, an
install that persists across a stop/start and a Raygent restart, revocation during a running job,
the injection fixture, the untouched v1 box, Reset, and the auto-recreate for a newly appeared
protected folder. The stock image build needs `snapshot.debian.org`; tests use a fixture tagged
`localhost/raygent-workbox:v1` (python:3.13-slim with no apt layer) and
`localhost/raygent-coder:v1` (python:3.13-bookworm).

Browser: `SOL_BROWSER=… make browser-test` (ui/test/shell: the chip, the panel, switching,
Full Access confirmation, revoke, an unreachable runner).
