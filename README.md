<p align="center"><img src="docs/img/header.png" alt="Raygent" width="100%"></p>

<p align="center">
<a href="https://github.com/apv022/raygent/releases/latest"><img src="https://img.shields.io/github/v/release/apv022/raygent?include_prereleases&sort=semver&color=2b59f3" alt="release"></a>
<a href="https://github.com/apv022/raygent/actions/workflows/ci.yml"><img src="https://github.com/apv022/raygent/actions/workflows/ci.yml/badge.svg" alt="ci"></a>
<img src="https://img.shields.io/badge/deps-stdlib%20%2B%202-18212c" alt="dependencies">
<a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-2b59f3" alt="License: AGPL-3.0"></a>
</p>

Raygent is a self-hosted personal assistant for Sol. Ask it to summarize a document, make a
study guide, turn a plan into tasks, or build an interactive Canvas. It can use your Sol apps
with the permissions you grant, and remember useful context and reusable skills. Start in Chat.
Coding is optional: use Raygent for small scripts or edits, or delegate larger jobs to Codex or
Claude Code.

<p align="center"><img src="docs/img/session-light.png" alt="A task in Raygent: each step on a beam, a refused write, and a confirmation" width="100%"></p>

## Raygent on a headless server

Install Raygent from your normal installer or its Sol app channel, and keep the app running.
SSH into the host as the same OS user that runs Sol:

```sh
raygent --version
raygent
```

On Linux, the Sol app creates `~/.local/bin/raygent` when that name is free. If the
directory isn't on PATH, call `~/.local/bin/raygent` directly. It points to the exact
executable Sol runs, so Sol updates both the web app and terminal command together.

### Switching from an older standalone install

Sol never replaces an existing shell command on its own. If `command -v raygent`
points to an older standalone copy at `~/.local/bin/raygent`, rerun the main installer
or use this one-time switch on Linux. It verifies the installed executable before
moving the old launcher to a private backup. It doesn't move settings or credentials.

```sh
launcher="$HOME/.local/bin/raygent"
installed="${SOL_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/sol}/apps/raygent/raygent"
"$installed" --version &&
  if [ ! "$launcher" -ef "$installed" ]; then
    backup=$(mktemp -d "$HOME/.local/bin/raygent-old.XXXXXX") &&
      mv -- "$launcher" "$backup/raygent" &&
      ln -s -- "$installed" "$launcher" &&
      printf 'Previous command backed up to %s/raygent\n' "$backup"
  fi
```

Terminal Chat uses the web app's live session history, runner, provider and approvals.
Use `/sessions` to open a prior chat, `/models` to choose a model, or
`raygent tui --dir /absolute/project/path` for a new isolated Coder conversation.
The latter uses the same folder checks and tool gates as web Coder; it does not give
Raygent broad server access. `raygent run "your prompt"` offers a noninteractive entry
point with stdout for the response. One-off `raygent ask` is still a direct provider
query, not a saved chat.

Neither the CLI nor the web app starts another model service. The live client connects
over an OS-user-private Unix socket, not an exposed HTTP or SSH service. If the managed
app is stopped, start it in Sol instead of creating a second history.

## Update the standalone CLI

On versions with this command, run `raygent update --check` to check the latest stable build without replacing anything, then `raygent update` to replace only the personal executable in `~/.local/bin`. The CLI verifies the publisher signature on the checksum list before trusting the raw CLI. Keep RAYGENT_BIN_DIR set if you used a custom installer directory. For an installed Raygent Sol bundle use `sol update --app raygent` on a Sol version that supports it.

The previous executable stays beside it as `raygent.previous`. Restart running CLI sessions deliberately. This leaves Sol app data, other devices and running services alone. Source and package installs should use their original build or package manager. Older versions need the verified distribution path for the first upgrade.

## Get started

**Linux and macOS:** Start Sol, make sure `sol` is on your PATH, then run:

```sh
curl -fsSL https://raw.githubusercontent.com/apv022/raygent/master/install.sh | sh
```

The installer downloads Raygent and automatically registers it with Sol. Open **Raygent**
in the Sol sidebar and start a Chat. No source checkout, build, or project folder is
needed. If the installer only installs the binary because it can't find a running Sol,
start Sol, make sure `sol` is on your PATH, and rerun the command.

Regular Chat does not require a folder or Git repository. On a supported host, sandboxed
tools use Raygent's own `SolDrive/Raygent/Workspace`; choose a project only when the job
needs one.

**Android:** Install `raygent.apk` from the [latest release](https://github.com/apv022/raygent/releases/latest),
connect it to Sol, and use a paired laptop or anchor running Raygent. Configure your model on the
execution host. Raygent supports OpenAI-compatible endpoints, including local models.

### Using an existing ChatGPT plan on a runner

On a Sol manager, open **Settings → Run tasks on**, select your runner and
open **Configure model**. Check the runner name, sign-in store and account.
Choose a listed model and select **Use ChatGPT for Main**. Only Main changes.
**Restore previous Main** returns to the earlier runner override or shared
configuration when available. A failed plan request never switches to API billing.

Both devices need the updated app. The runner checks Sol administrator status.
For a new sign-in, use `raygent chatgpt login` as the runner's OS user, with
the browser callback on that computer. The official flow uses a loopback
callback tied to that sign-in. Settings neither forwards the callback nor
copies credentials. An existing Sol app sign-in takes priority. When absent,
the app can reuse a private CLI sign-in under the same user's default XDG
config directory. Explicit config paths remain separate.

### Optional English speech

Piper is the default. On a Sol manager, select your Linux x64 runner
under **Settings → Run tasks on**. In **Speaking voice**, choose
**Install Kokoro** and check the computer name before confirming the
optional download. Settings shows progress and reconnects if you reopen
it. Once verified, select Kokoro from the voice list. Select Piper to
switch back at any time. Both devices need the updated release.
See [speech notices and storage](docs/VOICE-NOTICES.md).

## What it does

| | |
|---|---|
| **Watch it work** | Commands, edits and fetches fold into one line per run of tool calls; click it for each call's arguments and output. Code blocks have a copy button; every reply has copy, retry and details. |
| **See the inference** | Click a model call for its prompt and reply tokens, cache hits, speed, time to first token and cost. Reasoning models' thinking opens the same way. |
| **Memory** | After each task a background pass with your cheap model saves durable facts to `memory/`, one subject per file. The next session starts with a digest of them. |
| **Skills** | A procedure seen twice becomes a draft skill; approve it and it's in the next session's index. **Make a skill** matches a completed Workbox text conversion and tests a draft on synthetic data for review. Skills unused for 30 days are archived unless pinned. |
| **Terminal UI** | `raygent` opens a full-screen UI: the conversation, a bordered input, and a status line with model, context and cost. Esc stops, Ctrl+P switches sessions, `/skill`, `/memory`, `/help`. |
| **Settings** | Model, optional background model, and tool permissions in the web UI. Project selection is for scoped work, not a first-run step. |
| **Rules** | Open by default. Add deny or ask rules by tool, command, path or host if you want them; the agent can never read its own key or rewrite its own rules. |
| **Small context** | A stable prompt prefix for provider caching, outputs capped with the full text saved, and old turns compacted into a summary. |

<p align="center">
<img src="docs/img/session-dark.png" alt="Dark mode" width="49%">
<img src="docs/img/tui.png" alt="The terminal UI" width="49%">
</p>

### Continue a chat or reuse a conversion

In an open runner conversation, enter `/model` to see the current model and available choices. Choose one or type `/model <name>`. The choice applies to that chat on its next turn. Use Settings for host defaults. The terminal accepts the same commands.

Enter `/compress` to shorten the working context when there is enough older material to save space. Automatic compaction uses the same local procedure. It keeps recent messages and extracts a bounded set of historical notes from original events. The notes can miss details. Check the original transcript for exact wording and evidence. Neither command answers pending approvals. Finish the turn first.

On the owning runner, ask Chat to use the offline Workbox to trim or normalize spacing and case, for example `In the Workbox, collapse spaces and lowercase "  HELLO   World  ". Print only the result.` When the turn finishes, open the chat menu and choose **Make a skill**. Confirm the synthetic test and review the inferred steps, observed result and permissions. The test requires existing Skills and Workbox grants and a rule allowing execution. Unsupported conversions, ambiguous inputs and untrusted sessions cannot produce a draft this way.

**Approve** enables only that revision on this runner. Ask Chat to use the skill by name on fresh text. **Archive** disables it. **Restore** requires review again. The recipe only transforms text, with no script, files, network or additional permissions.

## Terminal

```sh
raygent                                   # optional terminal UI
raygent --dir ~/code/app "fix the build"  # start with a task
raygent run "update the README"           # plain output, for scripts
raygent rules explain write ~/.ssh/config
```

## Legacy standalone container launcher (optional)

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

[models.cheap]          # used for memory and skills; falls back to main
base_url = "https://openrouter.ai/api/v1"
model = "qwen/qwen3-coder:free"
key = "main"
```

<p align="center"><img src="docs/img/phone.png" alt="Raygent on a phone" width="300"></p>

## Build from source (developers only)

```sh
make check          # gofmt, vet, tests with -race
make build          # bin/raygent
make dev            # the UI against a scripted demo agent, no model needed
android/build.sh    # android/build/raygent.apk (no Gradle)
```

To test a package built from your checkout, run `make package && sol app install build/raygent-app`.
This is not required when using the curl installer.

Standard library Go plus two modules: a TOML parser and Sol's SDK. The UI is plain HTML, CSS and
JavaScript with no build step. Fonts: Instrument Sans and Martian Mono (SIL OFL).

## On Sol

Raygent is a Sol-native agent. With [Sol](https://github.com/apv022/sol):

- **One brain on every device.** Memory, skills, rules and settings live in `~/SolDrive/Raygent`
  and sync. Keep provider credentials on the execution host, not in the synced workspace.
- **Your Sol apps are its tools.** Messages, files, notes, tasks, calendar, passwords: the agent
  finds the action and calls it. In auto mode it acts as you; otherwise Sol asks in your inbox.
- **It tells you.** A task that needs you, fails, or finishes after a while lands in your Sol inbox.
- **The phone drives the desktop.** Connect the app to Sol, pick "Run tasks on: desktop", and your
  phone shows the desktop's sessions while the desktop does the work.

See [Get started](#get-started) for installation and [docs/SPEC.md](docs/SPEC.md) for the design.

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

## License

Raygent is open source under the [GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0).
The fonts keep their own [SIL Open Font License](ui/fonts), and the speech components that ship
beside Raygent keep [theirs](docs/VOICE-NOTICES.md).
