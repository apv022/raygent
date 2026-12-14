<p align="center"><img src="docs/img/header.png" alt="Raygent" width="100%"></p>

<p align="center">
<a href="https://github.com/apv022/raygent/releases/latest"><img src="https://img.shields.io/github/v/release/apv022/raygent?include_prereleases&sort=semver&color=2b59f3" alt="release"></a>
<a href="https://github.com/apv022/raygent/actions/workflows/ci.yml"><img src="https://github.com/apv022/raygent/actions/workflows/ci.yml/badge.svg" alt="ci"></a>
<img src="https://img.shields.io/badge/deps-stdlib%20%2B%202-18212c" alt="dependencies">
</p>

Raygent is a personal AI agent you run yourself. Give it a task, such as "run the tests and fix
whatever fails", and it works through it with a shell and file tools while you watch each step.
It learns as it goes: facts about you and your projects become **memory**, and procedures it
repeats become **skills** you approve with one click. It runs on any OpenAI-compatible model
(OpenRouter, OpenAI, a local server) and on your phone.

<p align="center"><img src="docs/img/session-light.png" alt="A task in Raygent: each step on a beam, a refused write, and a confirmation" width="100%"></p>

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/apv022/raygent/master/install.sh | sh
cd ~/code/myproject
raygent              # the terminal UI, working in this folder
raygent web          # or the web UI (prints a sign-in link)
```

The first run asks for a model: any OpenAI-compatible endpoint and its key (OpenAI,
OpenRouter, a local server). One static binary, no runtime to install. Linux and macOS, x86-64
and ARM. Like opencode, it works where you start it and gets out of your way: the shell is on and
it doesn't stop to ask. Switch either off in Settings.

**Android:** `raygent.apk` from the [latest release](https://github.com/apv022/raygent/releases/latest).
**Sol:** `make package && sol app install build/raygent-app`; under Sol it works in `~/SolDrive`.

## What it does

| | |
|---|---|
| **Watch it work** | Commands, edits and fetches fold into one line per run of tool calls; click it for each call's arguments and output. Code blocks have a copy button; every reply has copy, retry and details. |
| **See the inference** | Click a model call for its prompt and reply tokens, cache hits, speed, time to first token and cost. Reasoning models' thinking opens the same way. |
| **Memory** | After each task a background pass with your cheap model saves durable facts to `memory/`, one subject per file. The next session starts with a digest of them. |
| **Skills** | A procedure seen twice becomes a draft skill; approve it and it's in the next session's index. **Make a skill** turns any finished task into one now. Skills unused for 30 days are archived unless pinned. |
| **Terminal UI** | `raygent` opens a full-screen UI: the conversation, a bordered input, and a status line with model, context and cost. Esc stops, Ctrl+P switches sessions, `/skill`, `/memory`, `/help`. |
| **Settings** | Model and cheap model, shell and auto mode, working folder, `AGENT.md` and the rules files, all from the web UI. |
| **Rules** | Open by default. Add deny or ask rules by tool, command, path or host if you want them; the agent can never read its own key or rewrite its own rules. |
| **Small context** | A stable prompt prefix for provider caching, outputs capped with the full text saved, and old turns compacted into a summary. |

<p align="center">
<img src="docs/img/session-dark.png" alt="Dark mode" width="49%">
<img src="docs/img/tui.png" alt="The terminal UI" width="49%">
</p>

## Terminal

```sh
raygent                                   # full-screen UI in this folder
raygent --dir ~/code/app "fix the build"  # start with a task
raygent run "update the README"           # plain output, for scripts
raygent rules explain write ~/.ssh/config
```

## In a container (optional)

```sh
scripts/raygent-box.sh ~/code/myproject           # terminal
scripts/raygent-box.sh --web ~/code/myproject     # web UI on http://127.0.0.1:8795
```

A rootless Podman box with Go, Node, Python, git and ripgrep, for when the machine matters:
only the project is mounted, and inside the box the shell can't read the API key or the agent's
rules and memory.

## Configuration

Everything lives in plain files you can read and edit:

```
agent/                      ~/.local/share/raygent/agent
  AGENT.md                  your standing instructions, read at the start of every session
  config.toml               models ([models.main], optional [models.cheap]), limits, prices
  rules/                    what the agent may do; saved approvals
  memory/                   what it has learned about you and your projects
  skills/                   approved skills (skills-pending/ waits for review)
  sessions/                 append-only logs of every session
  workspace/                its own scratch space
~/.config/raygent/secrets.toml   API keys, mode 600, never synced
```

```toml
[models.main]
base_url = "https://openrouter.ai/api/v1"
model = "qwen/qwen3-coder"
key = "main"            # [keys] main = "sk-or-..." in secrets.toml

[models.cheap]          # used for memory, skills and summaries; falls back to main
base_url = "https://openrouter.ai/api/v1"
model = "qwen/qwen3-coder:free"
key = "main"
```

<p align="center"><img src="docs/img/phone.png" alt="Raygent on a phone" width="300"></p>

## Build

```sh
make check          # gofmt, vet, tests with -race
make build          # bin/raygent
make dev            # the UI against a scripted demo agent, no model needed
android/build.sh    # android/build/raygent.apk (no Gradle)
```

Standard library Go plus two modules: a TOML parser and Sol's SDK. The UI is plain HTML, CSS and
JavaScript with no build step. Fonts: Instrument Sans and Martian Mono (SIL OFL).

## On Sol

Raygent is a Sol-native agent. With [Sol](https://github.com/apv022/sol):

- **One brain on every device.** Memory, skills, rules and settings live in `~/SolDrive/Raygent`
  and sync. The API key can live in Raypass, encrypted, so no device stores it in the clear.
- **Your Sol apps are its tools.** Messages, files, notes, tasks, calendar, passwords: the agent
  finds the action and calls it. In auto mode it acts as you; otherwise Sol asks in your inbox.
- **It tells you.** A task that needs you, fails, or finishes after a while lands in your Sol inbox.
- **The phone drives the desktop.** Connect the app to Sol, pick "Run tasks on: desktop", and your
  phone shows the desktop's sessions while the desktop does the work.

`make package && sol app install build/raygent-app` installs it as a Sol app on a computer.
See [docs/SPEC.md](docs/SPEC.md) for the design.

## Native coding sessions

Use Coding sessions for Codex or Claude Code. New coding task remains Raygent's
own Coder. Select the exact host and an existing single folder under its Workspace.
Confirm each new prompt. Reopen the list on that host to follow an existing job.
Closing a viewer never spends quota or stops work. Stop is a request. An interrupted
job needs host-side review before another writer is safe. Never retry an uncertain
start without checking the host list first.

These runners are disabled until the owner explicitly enables runner.network and
configures RAYGENT_CODEX_IMAGE or RAYGENT_CLAUDE_IMAGE on the execution host with a
trusted local sha256 image ID. Images must contain the corresponding native CLI.
Use each CLI's own sign-in inside its isolated project profile, HOME=/native in the
rootless Podman volume raygent-<runner>-<project>. Do not mount host login files.
The only host bind is that project's directory at /project. Images are never pulled.
Use a trusted repo and inspect its provider settings and hooks before starting.
The runner must support noninteractive JSON events and explicit resume IDs.
Native permission denials are surfaced for review in the native tool. No permission
bypass flags. Native usage remains on that account. No analytics or telemetry backend.
Session checkpoints live in the host's private state directory, outside the synced
brain. Treat output as sensitive. Only the most recent 32 KiB per session are shown.
