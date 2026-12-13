# Raygent build plan (overnight run, 2026-12-06)

Working notes for building Raygent. The spec (docs/SPEC.md) is the design; this file records
decisions made while building that refine it, and who builds what.

## Decisions made while building (review these)

1. **Raygent is a Sol app in its own repo**, like Raychat and Raypass: `app.json` with
   actions, a UI Sol serves at `raygent.localhost`, the Go SDK `github.com/apv022/sol/sdk/go/sol`
   (v0.2.0-beta.3, same as Raychat), `memsol` for tests.
   - Every operation is an action: `sol do raygent.ask --prompt ... --json`.
   - **Remote control comes from Sol**: a peer's Raygent opens at
     `raygent.<petname>.localhost` through Sol's proxy, and requests carry verified
     `Sol-Person`, `Sol-Device` and `Sol-Self` headers. This replaces Raygent's own device pairing (spec M4):
     a node accepts control only from `Sol-Self: 1` callers (my own devices).
   - Confirmations can also go to the **Sol inbox**, which already notifies on Android.
2. **Android is its own APK** (`android/`, same toolchain and pattern as Raychat: Android framework
   only, no Gradle). The Go program is `libraygent.so`, started by the APK, connected to Sol's loopback
   app API through the external-app handshake, UI in a WebView. On the phone it runs as a
   phone node: no `shell` (spec section 5).
3. **The Alpine part.** Sol starts the app's executable directly, so the core is a plain process
   under Sol. The `shell` tool runs inside an **Alpine minirootfs** (downloaded and verified by
   `raygent sandbox setup`), entered through unprivileged user, mount and network namespaces, with
   Landlock and seccomp on top. The agent's commands run in Alpine, without Podman between Sol
   and the app. The Podman image (`Containerfile`) remains an option for a headless server.
4. Default agent directory: `$SOL_APP_DATA/agent` under Sol, else `~/.local/share/raygent/agent`
   (not `~/Sol`, which is the Sol source tree here).
5. Session logs start as files in `agent/sessions/` (spec section 3). Moving them to Sol feeds
   (signed, synced, per device) is the next step after the loop works.

## Contracts (code these against; don't change them without updating this file)

- `internal/core/api.go`: the `Core` interface, events, sessions. Clients use only this.
- `internal/rules/api.go`: `Decider`, `Call`, `Session`, `Decision`.
- `internal/sandbox/api.go`: `Runner`, `Request`, `Result`, `Status`.
- `internal/llm`: provider-neutral messages; `internal/llm/openai`: the client.

## Rule file syntax used by the starter ruleset

`internal/agentdir/template/rules/*.toml`: `tool` may be a string or a list of strings;
`{agent}` in a path pattern means the agent directory; `**` matches any depth; `match` keys per
spec section 6. `tests.toml` holds `[[case]]` with `call`, optional `when`, `expect`.

## Work split

| Track | Package(s) | Builder |
|---|---|---|
| Rules engine | `internal/rules` + `raygent rules check/explain` | agent (Opus) |
| Sandbox + egress proxy | `internal/sandbox`, `internal/egress` | agent (Opus) |
| Core loop, tools, session store | `internal/core`, `internal/tools` | agent (Opus) |
| Sol app layer + web UI | `app.json`, `internal/solapp`, `ui/`, `cmd/raygent-dev` | agent (Sonnet) |
| Android APK | `android/` | agent (Sonnet), after the Sol app layer |
| Integration, review, merges | everything | main session |

## Status

- [x] M0 skeleton: config, secrets, redaction, logging, OpenAI-compatible streaming client, `init`, `ask`
- [x] Rules engine
- [x] Core loop and tools
- [x] Sol app layer and UI (web UI, terminal UI; released as v0.1.0-beta.5)
- [ ] Sandbox (Alpine rootfs, namespaces, Landlock, seccomp) and egress proxy: **parked**
  (2026-12-06). The Podman box (`scripts/raygent-box.sh`) is the isolation boundary instead:
  the core runs as container root, the shell as an unprivileged user with no capabilities.
  Unfinished, unreviewed work (`internal/egress` proxy, `internal/sandbox/seccomp.go`, with
  tests) is kept on the `sandbox` branch on GitHub. Resume from there only if APV asks.
- [x] Android APK
- [ ] End to end on a dev Sol node: desktop UI, phone through Sol (works on an emulator; not yet
  verified on real paired devices)
