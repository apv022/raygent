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
raygent web
```

`raygent web` prints a sign-in link. Open it, pick a model and paste its key, and start a task.
One static binary, no runtime to install. Linux and macOS, x86-64 and ARM.

**Android:** download `raygent.apk` from the [latest release](https://github.com/apv022/raygent/releases/latest).
The phone runs its own agent, without a shell.

## Work on a project (with a real shell)

```sh
scripts/raygent-box.sh ~/code/myproject            # in this terminal
scripts/raygent-box.sh --web ~/code/myproject      # web UI on http://127.0.0.1:8795
```

The box is a rootless Podman container with Go, Node, Python, git and ripgrep. Inside it the agent
and its shell are two different users. Shell commands can change your project and nothing else:
they can't read your API key (a root-only Podman secret), the agent's memory or its session logs,
and they can't rewrite its rules. Files come out owned by you. Auto mode is on, so the agent
doesn't stop to ask; `RAYGENT_BOX_AUTO=0` makes it ask.

The first run creates `~/.config/raygent-box/config.toml` and `secrets.toml` for the model and key.

## What it does

| | |
|---|---|
| **Watch it work** | Every step is a tick on the task's beam: commands, file edits, fetches. Click one for its arguments and output. A refused step breaks the beam; after the agent reads untrusted web content the beam turns hatched. |
| **See the inference** | Click a model call for its prompt and reply tokens, cache hits, speed, time to first token and cost. Reasoning models' thinking opens the same way. |
| **Memory** | After each task a background pass with your cheap model saves durable facts to `memory/`, one subject per file. The next session starts with a digest of them. Nothing is learned from a task that read untrusted content. |
| **Skills** | A procedure seen twice becomes a draft skill; approve it and it's in the next session's index. **Make a skill** turns any finished task into one now. Skills unused for 30 days are archived unless pinned. |
| **Rules** | Every tool call is checked against `rules/`. Allow, ask or deny by tool, command, path or host, with hard floors no rule can lift. `raygent rules explain shell` shows why. |
| **Small context** | A stable prompt prefix for provider caching, outputs capped with the full text saved, and old turns compacted into a summary. |

<p align="center">
<img src="docs/img/memory-skills.png" alt="Memory and skills: a drafted skill waiting for review" width="49%">
<img src="docs/img/session-dark.png" alt="Dark mode" width="49%">
</p>

## Terminal

```sh
raygent run "update the README to match the CLI flags"
raygent run --auto --dev-unsandboxed      # interactive; shell on, no questions (use the box)
raygent rules explain write ~/.ssh/config
```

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

Raygent is built to run on [Sol](https://github.com/apv022/sol) nodes too, where sessions move
between your machines; see [docs/SPEC.md](docs/SPEC.md) for the design and what's next.
