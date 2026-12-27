# Shell, processes and files

Every Chat, every Coder task and the terminal client have the same tools: `shell`, `process`, `read`, `search`, `edit`, `write` and `patch`. Only the place differs, and the owner chooses it ([EXECUTION.md](EXECUTION.md)).

| Session | Place | Starts in | Network |
|---|---|---|---|
| Any, on Host | the device, as its normal user with their login environment | home, or the project | the device's |
| Chat in Podman | the Workbox (`internal/runner`), SolDrive at `/work` | `/scratch`, private to the runner | none |
| Coder task in Podman | the task's own project container, project at `/work` | `/work` | as chosen for the task |
| Terminal Coder | the v1 Workbox on Workspace | `/work` | `[runner] network` |
| Host mode (`--dev-unsandboxed`) | this machine, as this user or the shell user | the work folder | the machine's |

## What a command can count on

- `shell {command, dir, timeout, background, pty, stdin}` runs any script: pipes, here-documents, many lines. bash where the box has it, else sh.
- The folder and exported variables carry over to the next call, across turns and restarts (`sessions/<id>/shell.json`, without values the redactor knows). `dir` is for one call.
- The result is stdout and stderr as they came, then `[exit N]` last. A signal is named and shown as 128 + n.
- A call waits `timeout` seconds (120, at most 600). Then the command is **not** stopped: it goes on in the background. `background: true` returns after a one second look.
- Without `pty` the input is empty (or `stdin`), and programs are told not to page, colour or ask.
- With `pty` the command has a 120 by 40 terminal. The call returns when the program ends or goes quiet.
- Cancelling the turn stops the command and everything it started, never the container. Other commands go on.
- `cmd &` returns at once. What it left running is listed and can be stopped.

`process` looks after commands that go on: `list`, `output` (only what is new), `wait` (for the end, or a line matching `until`), `input` with named `keys`, `screen`, `log` (any line range or grep of the full output, also after the end) and `stop` (TERM to the whole tree, KILL after 3 seconds).

`read` shows numbered lines, folders, and describes images, PDFs and binaries. `search` is ripgrep where installed, else a plain walk. `edit` tries the exact text, then typographic characters, trailing spaces and indentation, and each must match one place. `patch` uses the `*** Begin Patch` format. Every change is checked whole before anything is written and undone if a later file fails.

## How it works

```
Raygent  proc.Manager ── one connection per box ── keeper ── commands
         registry, full logs, masking              pids, spool, exit status, signals
```

- The keeper (`internal/proc`) is Raygent's own binary. In a container it is copied once per version into `/var/lib/raygent-box` and joined with one `podman exec`, which carries every command. A command costs about 15 ms and no exec.
- The keeper adopts orphans and marks what it starts, so `setsid` children are found too. It outlives the client: killing the `podman` client, or Raygent, kills nothing.
- After a restart Raygent joins the keepers again, reads on where its log ended and reports ends it missed. A command whose keeper or container is gone is **lost**, never finished.
- The file tools run in the same keeper, so container mounts are the boundary for shell and files alike, also through links.
- Logs live in `sessions/.processes` in the node-local state folder, out of reach of every box and file tool. Known secrets are overwritten before anything is stored. Kept: the first and last 64 MiB per command, 7 days, 400 commands, 2 GiB in all. At most 32 commands of a chat run at once.
- A terminal one-shot (`raygent run`) keeps its own list and ends its commands when it closes.

### Ends wake the chat

A background command that ends while nobody watches it delivers one `Notice` (`process-<id>`, kind `process`) through `core.Notifier`: how it ended, and the output not seen yet. It wakes the same chat once, also after a restart. A command the model already saw end, or that the owner stopped, wakes nobody. News wakes a chat at most 100 times in a row without a message from its owner. After that the news waits for the owner's next message. A dispatched Coder task stops its commands when it ends.

## Access

`core/policy.go` decides. The tools say what a call is:

| Call | Rule | Effect |
|---|---|---|
| `shell` | `shell` | read when every command is a known reader, external when something leaves, else change |
| `process` input that types or confirms | `shell`, the text counts as the command | change or external |
| other `process` actions | none, none asks | read or change |
| `read`, `search` | `read` with the path | read |
| `edit`, `write`, `patch` | `edit` or `write`, once per file of a patch | change |

- Rules are written for the runner's own paths, so `/work/x` is judged as the folder mounted there, links followed.
- Where a change would ask, a command that counts as a read loses the right to write: by Landlock, or in Chat's read-only view where the kernel has none. In a Coder container without Landlock only the classification stands.
- Read Only refuses every change without asking. With files and shell off all seven tools are denied. Narrowing or revoking ends the running commands first, then stops the container.
- In a box, vaults, Sol state, rules, sessions and private names (`.env`, `.ssh`, ...) are not mounted or masked. A new private file in SolDrive is noticed within 15 seconds and blocks the box until the owner looks. On this machine the file tools refuse Raygent's secrets, rules and session state, its settings folder and Sol's folder, and a search leaves out what a read rule denies. **Host is no isolation**: the shell itself can open what its user can. Use a shell user (`scripts/raygent-box.sh`) or the containers for that.
- A Coder project must hold no private configuration, socket or device when it is first mounted. Later only credentials that no project makes for itself (`.ssh`, `.aws`, `id_ed25519`, ...) block it, checked when Raygent connects to the container. A task's own `.env` and dev server sockets do not. `.env.example` and the like never do.

## For clients

`SessionInfo.Processes` holds what runs now. Events: `tool_output` (live output of a running call, `call.id` and `text`), `process` (a `ProcessInfo` that started, changed or ended) and `notice`.

`core.ProcessKeeper`, implemented by the agent, `remote.Client` and the app's core:

```go
Processes(ctx, id SessionID) ([]ProcessInfo, error)               // newest first, running and ended
ProcessLog(ctx, id SessionID, q ProcessQuery) (ProcessLog, error)
StopProcess(ctx, id SessionID, process string) (ProcessInfo, error) // TERM, then KILL after 3 s
```

| Sol action, `POST /_sol/actions/<name>` | Input | Answer |
|---|---|---|
| `raygent.processes` | `{session}` | `{processes: [ProcessInfo]}` |
| `raygent.process_log` | `{session, id}` and one of `after`, `from` + `count`, `grep`, `screen` | `{process, text, next, lines, cut}` |
| `raygent.process_stop` | `{session, id}` | `ProcessInfo` |

With only `id` the log answers its end. To follow it, send `next` as `after`. Pages hold up to 64 KiB of plain, redacted text. `ProcessInfo` has `id, command, state, pty, exit_code, started, ended, bytes, tail`; `state` is running, exited, killed or lost. Unknown ids answer `not_found`. The remote calls are `processes`, `process_log` and `process_stop`; an older runner answers that it needs an update.

## Images and platforms

New images hold git, ripgrep, curl, jq, make, node, less, procps and Python 3 (Coder also npm and venv). Tags stay `v1`, so existing containers keep working and keep their packages. They lack the new programs until the owner starts a fresh one. A custom image needs only `sh`.

The keeper runs on Linux, Android and macOS. The binary must be static (`CGO_ENABLED=0`, as every release is). The macOS package carries `raygent-box`, a Linux build, for its containers. macOS has no Landlock and finds children by session and parent only.

## Older sessions

A session from before gets the new tools with the owner's next message. Until then its `run`, `list`, `sol_actions` and `sol_call` keep working. The test of a skill's script moved from `run` with `expect` to `skill_test`.

## Tests

`go test ./internal/proc ./internal/fileops ./internal/tools ./internal/core` runs the whole table on the host: exit codes, signals, here-documents, timeouts, `cmd &`, bash and python over a terminal, 12 MB of output, cancel, restart, loss.

The same table in rootless Podman, as a normal user with the images cached:

```sh
CGO_ENABLED=0 RAYGENT_TEST_CHAT_PODMAN=1 RAYGENT_TEST_CODER_PODMAN=1 go test ./internal/tools -run Podman -v
CGO_ENABLED=0 RAYGENT_TEST_CHAT_PODMAN=1 RAYGENT_TEST_CODER_PODMAN=1 go test ./internal/runner ./internal/core ./internal/cli -run 'Podman|Workbox|Project|Coder' -v
CGO_ENABLED=0 RAYGENT_TEST_CHAT_PODMAN=1 RAYGENT_TEST_CODER_PODMAN=1 go test ./internal/tools -run Latency -v
```

`-race` needs cgo, so it cannot be combined with these. Any Debian image with git, make, gcc and Python 3 tagged `localhost/raygent-workbox:v1` and `localhost/raygent-coder:v1` will do as a fixture (`docker.io/library/python:3.13`).
