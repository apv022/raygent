# One Raygent, several clients

A runner identifies where work happens. Sol authenticates the device and its owner. Only the execution device resolves provider credentials and applies its existing tool rules. A paired client can read a bounded index of facts and active skill descriptions. No skill bodies, rule files, credentials, provider sessions or shell environment are part of that response.

In Settings, **Choose automatically** follows the Sol Anchor. **This device** is an explicit desktop override. On a phone without an Anchor, existing compatible runner discovery still applies. On a desktop without an Anchor or saved choice, execution stays local. A selected offline runner blocks execution. The terminal accepts a per-command override.

```sh
raygent tui
raygent run --runner local "Inspect the current project"
raygent ask --runner DEVICE_ID "Which port does this project use?"
raygent tui --runner auto
```

Use **/status** to check the runner, session and model. **/resume** opens the session picker. **/memory** shows the index. Type a slash and a prefix, then Tab to complete a unique command. Escape closes a picker or cancels an active task. Ctrl+C interrupts work, clears an idle draft, or starts a two-press exit when idle.

Fresh sessions read the current facts. Existing sessions keep their original context. Explicit corrections replace an exact prior paragraph. A stale replacement fails without deleting newer facts. The Anchor handles automatic learning. An explicit execution override reads its index, falling back to the local SolDrive snapshot if the index is unavailable. The ordinary SolDrive sync still carries standing instructions and full skills. Local locking serializes writes on one machine. It provides no distributed lock across offline devices. Avoid simultaneous manual edits to the same synced file.

## Review an OpenCode directory

```sh
raygent import-plan /path/to/opencode
```

Supply a local directory containing AGENTS.md, notes/*.md or skills/*/SKILL.md. The command prints candidate paths, sizes and suggested destinations only. It never runs plugins or creates an import. It skips links, oversized documents, likely credentials, permission declarations and unrecognized locations. Review candidate facts and tested procedures yourself before adding them to memory or skills. Secret detection is best effort. Keep secrets in the runner's existing credential store.

## Source comparison and priorities

1. **Runner visibility and session control**. [T3 Code v0.1.16 environment selector](https://github.com/pingdotgg/t3code/blob/v0.1.16/apps/web/src/components/BranchToolbarEnvironmentSelector.tsx) has automatic and pinned environment choices. Raygent uses the existing Sol device ID and a compact runner button in the composer. [Codex composer](https://github.com/openai/codex/blob/main/codex-rs/tui/src/bottom_pane/chat_composer.rs), [interrupt handling](https://github.com/openai/codex/blob/main/codex-rs/tui/src/chatwidget.rs) and [slash commands](https://github.com/openai/codex/blob/main/codex-rs/tui/src/slash_command.rs) informed the terminal behavior above. Existing streamed tool blocks, approval UI and cancellation stay on the Go core.
2. **Provider availability and session state**. T3's released [model picker](https://github.com/pingdotgg/t3code/blob/v0.1.16/apps/web/src/components/chat/ProviderModelPicker.tsx) labels unavailable models and distinguishes provider instances. Its [thread rows](https://github.com/pingdotgg/t3code/blob/v0.1.16/apps/web/src/components/sidebar/SidebarThreadRow.tsx) track provider history and unread state. A future Raygent change can display runner-reported provider availability and pending confirmations in existing vanilla session rows. Preserve drafts and require explicit changes of execution target.
3. **Resume and handoff**. The released [Codex adapter](https://github.com/pingdotgg/t3code/blob/v0.1.16/apps/server/src/orchestration-v2/Adapters/CodexAdapterV2.ts) calls native thread resume. The [archived V2 design](https://github.com/pingdotgg/t3code/tree/76de50bc0d3fdd9fc2c5816de4142fbda1ce8364/docs/orchestration-v2) proposes richer provider capability negotiation and delta summaries across providers. Design text alone does not establish support in each release or adapter. Keep Raygent session IDs, Sol routes and Go events. Defer cross-provider transcript transfer and provider-specific resume until supported and tested for each provider.

## Coder after updating

Update both client and runner. New coding tasks require an existing Linux project path on the chosen device. Enter a full path or a path under ~/ on that runner. Choose a clean project without private keys, secret configuration, sockets or nested mounts. Everything inside the selected tree is visible to the task and editable. Review what is there before sending a prompt.

Each task gets a new rootless Debian slim container. Its sole application mount is the selected directory at /work. Git and edits run there through the shell. Returning to the same task reuses its packages. A second task starts clean and sees project files written by the first if you choose that same project. Delete the task to remove its container. The project remains on disk. Host file tools and the host diff viewer are unavailable.

Chat continues to use its own persistent Workbox per runner and network mode. Installed packages stay on that device. The UI Coder path ignores old shell settings and host flags. Start a new project task for older Coder sessions. No host command runs when Podman is missing. The standalone command-line development override remains separate.

### Correcting a shared note

Open the memory panel and check the named device before editing. Keep the
heading and save the revised body. A paired owner sends the edit directly
to the Anchor without a model call. The runner locks the file and compares
the full previous note before writing. Reload after a conflict. Recent edits
get priority in the bounded prompt snapshot. This lock covers writers on
the same runner. Offline edits through independent sync clients can still
conflict.
