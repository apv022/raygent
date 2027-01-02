<p align="center"><img src="docs/img/header.png" alt="Raygent" width="100%"></p>

<p align="center">
<a href="https://github.com/apv022/raygent/releases/latest"><img src="https://img.shields.io/github/v/release/apv022/raygent?include_prereleases&sort=semver&color=2b59f3" alt="release"></a>
<a href="https://github.com/apv022/raygent/actions/workflows/ci.yml"><img src="https://github.com/apv022/raygent/actions/workflows/ci.yml/badge.svg" alt="ci"></a>
<img src="https://img.shields.io/badge/deps-stdlib%20%2B%202-18212c" alt="dependencies">
<a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-2b59f3" alt="License: AGPL-3.0"></a>
</p>

Raygent is a self-hosted personal AI assistant for [Sol](https://github.com/apv022/sol).
Chat from a computer or paired phone, run work on a runner you choose, and keep reusable
skills and memory in files you control. Ask it to summarize a document, make a study guide,
turn a plan into tasks, or build an interactive Canvas using the Sol apps you authorize.
The model is separate: configure an OpenAI-compatible provider (including a suitable local
endpoint), or use a supported ChatGPT plan sign-in on the runner. Raygent does not bundle an
inference model or a provider subscription.

**From a question to an interactive page.** Ask Chat for a wave simulator, open the result in Canvas and adjust the amplitude. These browser views use the scripted demo from [0.3.34](https://github.com/apv022/raygent/releases/tag/v0.3.34). No model account or private conversations were used.

<p align="center">
<a href="docs/tour/raygent-canvas.webp"><img src="docs/tour/raygent-canvas.webp" alt="Wave simulator running beside the chat that requested it" width="75%"></a>
<a href="docs/tour/raygent-phone-chat-dark.webp"><img src="docs/tour/raygent-phone-chat-dark.webp" alt="Reading a pairing explanation on a phone" width="21%"></a>
</p>

## Get started

**Linux and macOS:** install and start [Sol](https://github.com/apv022/sol#install), make sure
`sol` is on your PATH, and have `curl` and `sha256sum` (or `shasum`) available. Download and
review the installer in its own directory, then run it:

```sh
curl -fsSL https://raw.githubusercontent.com/apv022/raygent/master/install.sh -o raygent-install.sh
less raygent-install.sh
sh raygent-install.sh
```

The installer trusts the project's GitHub release and checksum list, checks the download,
and registers Raygent with Sol when the daemon is reachable. No source checkout, build,
sudo, or project folder is needed. If only the binary was installed, start Sol, put `sol`
on PATH, and rerun the installer. Open **Raygent** in the Sol sidebar.

1. Open Settings, choose **Run tasks on**, and select the execution host where the app is installed.
2. In Settings or the runner's **Configure model** view, configure the Main model and its provider
   credentials on that host. Keep provider secrets out of SolDrive and Git. If the endpoint is
   local, its address must be reachable from that runner, not just from the client phone.
3. Open Chat and send a small non-sensitive prompt. No project is needed. Check the model and
   runner shown in the conversation before sending real files or tasks.
4. Every chat has a shell. The line under the message shows the device, the location (**Host**, the
   device itself as your user, or **Podman**, a container apart from it) and the access (**Read
   Only**, **Always Ask**, **Full Access**). New work starts on Host and asks before each change
   until you choose otherwise. See [Where work runs, and how freely](docs/EXECUTION.md).

### OpenAI API keys and reasoning

For regular Chat with an API key, choose the runner under **Settings → Run tasks on**.
Use `https://api.openai.com/v1` as the endpoint and the exact model ID, for example
`gpt-6.2-sol`. Leave **API protocol** on **Automatic** and **Reasoning effort** on
**Model default**. Known OpenAI reasoning models use Responses, including when selected
inside a conversation. Other endpoints keep Chat Completions unless you explicitly select
Responses. Enter the base URL directly because authenticated requests do not follow redirects.

Existing settings without an explicit protocol use Automatic after the runner updates.
For a saved Chat Completions override that returns a tools and reasoning error, choose
**Responses** and **Model default**. On a paired runner, choose **Reuse saved key at this
exact endpoint**. Update both devices before changing these options remotely. The equivalent
role setting in TOML is `api = "responses"` with `reasoning_effort` omitted for the default.
ChatGPT plan sign-in and native coding sessions are separate.

### Choose the right work surface

| Surface | Choose it for | Boundary |
|---|---|---|
| **Chat** | Everyday work on a device: files, services, Sol apps, documents, questions | Host, or a shared offline container; the access level decides what asks. |
| **Coder** | Editing or testing a project | Host in the project's folder, or a rootless Podman container with only that project; outbound internet there depends on that runner's policy. |
| **Coding sessions** | A task using native Codex or Claude Code | Optional native CLI runners enabled and configured by the owner; separate account and usage. |

Regular Chat does not require a folder or Git repository. Coder needs a project selected on the
execution host. Podman as a location needs rootless Podman and the images there. Host is no
sandbox: it is your own account.

Raygent hosts the assistant on your own runner, but the configured model provider can receive
chat messages, tool results and file content included in a request. Review the provider's
privacy and billing terms, keep secrets out of the prompt, and use a local endpoint if you need
inference to stay on your own hardware. Permissions and tool isolation do not replace provider
trust or an independent security review.

**Android:** install `raygent.apk` from the [latest release](https://github.com/apv022/raygent/releases/latest),
connect it to Sol, and select a paired laptop or Anchor running Raygent. The phone is a client for
that runner's work; configure its model on the execution host. An unreachable selected runner
must be brought online rather than assumed to have moved your session to the phone.

**Try the UI without a model account:** on a development checkout, run `make dev`. It starts a
scripted demo instead of making provider calls. It is not the installed personal assistant.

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

### Listening and speaking

These instructions apply to builds after v0.3.36. Both the client and
selected runner need the new streaming protocol.

Dictation and calls use TinyASR on the selected runner. Phonon speaks calls and
reads replies aloud. English starts with **Toby (British)**. In **Settings →
Voice → Speaking voice**, choose a model and voice, tap **Preview**, then **Save voice**.
The 15 British, 15 American and 12 character voices share one English model.
Preview plays on this device without saving. The saved choice applies to
read-aloud and new calls on this device, including Android hands-free calls.

Install the **complete app package** on your runner. Earlier Piper and Kokoro
choices start with Toby.
Existing settings, downloaded files and chat data stay in place. Speech needs
no package installation or download. The phone uses the runner's payload.

From the same user’s terminal, use `raygent voice list`, `raygent voice set Brooklyn` or
`raygent voice set 31m-en Toby`. `raygent voice sample 'Good morning.' > sample.pcm`
writes 24 kHz mono signed 16-bit little-endian samples. The running app
shares its voice and runner with the terminal. See [voice selection,
offline packs and playback](docs/PHONON.md), [notices](docs/VOICE-NOTICES.md)
and [upgrading from Whisper](docs/VOICE-BENCH.md#tinyasr-deployment-and-migration).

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
The line above the input shows the plan's progress and the commands still running. `/plan` lists the steps, `/ps` shows those
commands with their output and stops them, and Enter or `/continue` goes on with paused work. Use `/sessions` to open a prior chat,
`/models` to choose a model, or
`raygent tui --dir /absolute/project/path` for a new isolated Coder conversation.
The latter uses the same folder checks and tool gates as web Coder; it does not give
Raygent broad server access. `raygent run "your prompt"` offers a noninteractive entry
point with stdout for the response. One-off `raygent ask` is still a direct provider
query, not a saved chat.

Neither the CLI nor the web app starts another model service. The live client connects
over an OS-user-private Unix socket, not an exposed HTTP or SSH service. If the managed
app is stopped, start it in Sol instead of creating a second history.

## Update the standalone CLI

On versions with this command, run `raygent update --check` to check the latest stable build without replacing anything, then `raygent update` to replace only the personal executable in `~/.local/bin`. The CLI verifies the publisher signature on the checksum list before trusting the raw CLI. Keep RAYGENT_BIN_DIR set if you used a custom installer directory. For an installed Raygent Sol bundle, run `sol update --app raygent --check` then `sol update --app raygent` on a Sol version that supports it. Don't replace the standalone binary to update the managed Sol app.

The previous executable stays beside it as `raygent.previous`. Restart running CLI sessions deliberately. This leaves Sol app data, other devices and running services alone. Source and package installs should use their original build or package manager. Older versions need the verified distribution path for the first upgrade.

## What it does

| | |
|---|---|
| **Watch it work** | Commands, edits and fetches fold into one line per run of tool calls; click it for each call's arguments and output. Code blocks have a copy button; every reply has copy, retry and details. |
| **See the inference** | Click a model call for its prompt and reply tokens, cache hits, speed, time to first token and cost. Reasoning models' thinking opens the same way. |
| **Memory** | After each task a background pass with your cheap model saves durable facts to `memory/`, one subject per file. The next session starts with a digest of them. |
| **Skills** | A procedure seen twice becomes a draft skill; approve it and it's in the next session's index. **Make a skill** matches a completed Workbox text conversion and tests a draft on synthetic data for review. Skills unused for 30 days are archived unless pinned. |
| **Terminal UI** | `raygent` opens a full-screen UI: the conversation, a bordered input, and a status line with model, context and cost. Esc stops, Ctrl+P switches sessions, `/skill`, `/memory`, `/help`. |
| **Settings** | Model, optional background model, and tool permissions in the web UI. Project selection is for scoped work, not a first-run step. |
| **Rules and access** | The runner's rules, scoped tool grants and access level apply together; the stricter decision wins. Change access under the message. See [where work runs, and how freely](docs/EXECUTION.md). |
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

In a standalone configuration, files can live under the local directories shown below. On a Sol-managed
installation, the shared brain (memory, skills, rules and model settings) lives in `~/SolDrive/Raygent`;
execution state and provider secrets remain on the runner. Confirm the active configuration before
editing any files by hand:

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

`provider = "anthropic"` and `provider = "google"` use those vendors' own APIs. See
[model providers](docs/PROVIDERS.md) for every setting, local servers, retries and fallback.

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

- **One shared brain.** Memory, skills, rules and model settings live in `~/SolDrive/Raygent`
  and sync. Keep provider credentials on the execution host, not in the synced workspace.
  A runner's live session, private execution state and tool availability are not automatically
  moved to another host.
- **Your Sol apps are its tools.** The action list on the runner determines which app operations
  are available. Raygent's rules and the Sol grants/approvals can restrict them; a model can't
  substitute its own approval.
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

## Status and verification

Start with `make check`, `make browser-test` and `make terminal-smoke` for a development checkout.
The scripted demo and automated browser tests do not verify your real model account, host
configuration, paired phone microphone or speaker. For paired execution, confirm the selected
runner, reopen the same session on the phone and web UI, and test a disposable read followed by
an explicitly approved change. For speech, see [benchmarks and limits](docs/VOICE-BENCH.md).
For the container checks see [the Podman containers](docs/CHAT-ACCESS.md#verification).

## License

Raygent is open source under the [GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0).
The fonts keep their own [SIL Open Font License](ui/fonts), and the speech components that ship
beside Raygent keep [theirs](docs/VOICE-NOTICES.md). [NOTICE.md](NOTICE.md) names the projects it learned from.

## Schedules and hooks

Say "remind me at 5" or "every weekday at 8 check the backups" in any chat. [Schedules](docs/SCHEDULES.md) also wait for a command, a file, a finished build or an answer in the Sol inbox, and the answer arrives in the same chat. `raygent schedules` lists them.
