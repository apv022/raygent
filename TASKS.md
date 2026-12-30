# TASKS.md

## After the overhaul (December 26, 2026)

See [docs/OVERHAUL.md](docs/OVERHAUL.md). Done: Host and Podman by choice (docs/EXECUTION.md), loop, shell, access levels, schedules, providers, Sol tools, offers, memory, skills, MCP, UI, voice calls, acceptance suite.

- [ ] Use it for a day with a real model and write down where it stops too early, asks too much or wastes calls. Turn each into a scenario in `internal/evals`.
- [ ] Check on the Pixel: upgrade, one chat on phone and desktop, a reminder arriving, a call with talking over it, gesture navigation with the keyboard open.
- [ ] Check on the home server: an old chat opens, a background command survives a restart of Raygent, idle CPU on a small machine.
- [ ] Try the Anthropic and Google adapters with real keys.
- [ ] Let the owner clear single "always" answers. Now only revoking access clears them.
- [ ] On the home server and laptop: a chat on Host manages a real service and Sol share, `sudo` under Sol's own service, a background command across a Sol update (docs/EXECUTION.md).
- [ ] Interrupting the phone's own call screen while it speaks.

## Owner schedules and hooks

- [x] (Replaced by the `schedule` tool.) Same-chat follow_up tool for timers, cron, bounded conditions, shell completion and lifecycle management. One owner approval and existing session authority. Tested synthetic paired Chat, non-admin rejection, quiet checks, rootless Coder shell, generic background command and synthetic Coin completion over a runner restart. See [examples](docs/SCHEDULES.md).

- [x] Deliver owner-enabled schedules and count-only local events to existing runner-bound Chat and dedicated Coder sessions. See [setup and limits](docs/SCHEDULES.md). Tested the paired owner UI route, CLI, restart, same-chat notifications and synthetic delivery.
- [x] Reuse the session tool loop and grants for timers and hooks, with event digest and counts. Pause legacy schedules for review. The Coder composer uses the same access choices as Chat with a task-local shell policy. See [levels](docs/CHAT-ACCESS.md). Covered paired policy changes, pending revocation, restart, rootless Chat and Coder parity, and an offline synthetic project fixture.
- [ ] Check a physical paired device, offline Inbox delivery and an owner-authorized morning run on a real runner.

## Android system bars

- [x] Match the standalone WebView surface and icon contrast to the active page. Fit controls inside system bars, cutouts and keyboard without stacking overlapping insets. Check light and dark navigation fixtures.
- [ ] Check gesture and three-button navigation on a physical Pixel with the keyboard open, rotated and during a call.

## Voice in the current chat

- [x] Keep local Whisper, Piper and Kokoro on the existing session and runner. Retire the separate paid call path and its negotiation endpoints. Ignore legacy provider choices.

## Daily-assistant reliability

- [x] Keep shell arguments optional in Responses. In dedicated Coder only, recognize the exact empty read placeholder alongside a command. Reject mixed file actions and stop after three consecutive rounds of invalid shell arguments. Exercise the real offline project mount through paired Sol and both transports with synthetic files using `RAYGENT_TEST_CODER_PODMAN=1 go test -race -count=1 ./internal/cli -run TestProjectShellProtocols` with rootless Podman and the cached Coder image.

- [x] Route API-key requests for known OpenAI reasoning IDs including `gpt-6.2-sol` to Responses on the official v1 endpoint when the protocol is unspecified. Preserve explicit protocols, independent ChatGPT sign-in and compatible provider defaults. Local and paired model forms support protocol and reasoning choices. The runner handshake checks support before forwarding new options with a key. Mock tests exercise the tools conflict, settings saves and a paired Chat turn without paid requests.

- [x] Give the browser's 320 ms speculative transcription priority over a stalled display preview. Keep both endpoint thresholds, invalidate resumed turns, and compare bundled automatic and Tiny-only recognition with the [offline benchmark](docs/VOICE-BENCH.md#choosing-a-runner-profile).
- [x] Register the local chat mirror before returning from rebuild and join its workers on shutdown. A terminal history test caught a late export recreating the chat directory during cleanup.

- [x] Keep a paired `Wait` within its caller's lifetime rather than applying the ordinary 30-second RPC limit; bound connection setup and make observer cancellation release the stream without cancelling the underlying task. Close ended event connections and stop on malformed frames instead of silently skipping them.
- [x] Terminal follows the same session from its last sequence after disconnect, retries with bounded backoff, resets history on a changed stream epoch (or a legacy runner with no epoch), fences old queued events, and retains unsent drafts. Hide stale/uncertain approvals while disconnected. Regression fixtures cover dropped streams, epoch replay, duplicate events, and cancellation.
- [x] Cancel an obsolete partial transcription immediately at the final speech endpoint. Keep valid speculative-tail reuse. Pin call and read-aloud speech chunks to the selected runner; stop on runner change rather than redirecting reply text. Browser/HTTP fixtures cover a stalled partial and binding continuity.
- [ ] Verify a real Android background turn whose model answer takes over 30 seconds, the laptop's physical mic with an intentionally slow preview, and reconnect the existing headless terminal after disconnecting its runner. Confirm that only one spoken turn and no extra model request are sent. These changes do not alter the native speech engines, project isolation or release/update policy.
- [x] Clarify first-run model and runner setup, Chat vs Coder vs native sessions, access/provider boundaries, checked updates and scripted demo/verification limits in README.

## Canvas links and public web access

- [x] Route public document links through the Android browser bridge and show links outside sandboxed HTML. Cover phone Canvas taps, unsafe links and repeated public Chat lookups with restrictive policy cases. See [research](docs/RESEARCH-SKILLS.md).
- [ ] Verify external navigation on a physical Android device.

## Local speech

- [x] Recover missed call previews, cancel superseded decodes on continued speech and check the noise floor during interruption. Add [matched replay and paired Chromium measurements](docs/VOICE-CALLS.md).
- [ ] Verify quiet interruptions, physical playback cutoff and microphone release on Pixel and Bluetooth. Check final delays under target runner load before rollout.

- [x] Extend Base English through 11 s on four-thread AVX2 finals and skip all-zero recordings. On 36 matched synthetic dictations WER fell from 15.1% to 8.8% at a cost of 0.87 s median. Keep the eight-second threshold under load. See [measurements and limitations](docs/VOICE-BENCH.md#longer-english-dictation-on-linux-x86-64).
- [x] Trim only exact leading zero samples from optional Kokoro playback with a 20 ms margin. Measure startup, prefetch and cancellation alongside Whisper. See [Kokoro timings](docs/VOICE-BENCH.md#kokoro-startup-and-contention).
- [ ] Test Kokoro on the target runner during real paired audio. Compare one and two synthesis threads with 65 and 110 character chunks. Measure first sound, missed prefetch deadlines, interruption delay and loss of short opening syllables before tuning defaults.
- [x] Dictate into Chat and Coder drafts with the composer microphone. Preserve the draft, use the selected speech runner and leave sending to the owner. See [VOICE-BENCH.md](docs/VOICE-BENCH.md).
- [x] Integrate final-only vocabulary, adaptive noise handling, earlier previews and bounded recognition recovery. Check stale runners, muted and ended calls, and replay. See [VOICE-BENCH.md](docs/VOICE-BENCH.md).
- [ ] Confirm microphone, speaker echo and foreground service behavior on a physical Pixel using the beta build.

## Model picker

- [x] Choose per-chat or Coder reasoning effort from the selected runner’s advertised model capabilities. Unknown capabilities leave the existing runner configuration alone.

## Background Coder from Chat

- [x] Keep shared memory, personal notes, skill indexes and Sol app listings out of the delegated prompt. Retain owner standing instructions and the reviewed brief.
- [x] Ask Chat to propose a project task. Open **Review task** or **Run Coder in background…** in the Chat menu, edit the title and brief, check an existing project on the current Sol runner, then approve. The task starts in its own rootless container. Chat remains available during setup and execution. Open Coder from the Chat strip to inspect or stop it.
- [x] The Chat-only `coder_task` tool proposes, lists, checks status or result, and requests one-time confirmation to cancel. A draft grants nothing. Only the local owner UI can submit `POST /api/chat-coder`. Paired clients use `chat-coder-start` and require an updated runner. Review pins directory identity and network policy. No new model account, Chat grants or separate fetch tool. One retained child per Chat. Delete its history before replacing it or deleting its parent. Request receipts last as long as the session.
- [x] The child log persists `chat_parent` and reconstructs `coder_status`. Chat gets a live `coder_status` notice and current execution state on subsequent calls. Completion means the turn finished. Check changes and tests in Coder. No verified file or test summary is available from the isolated workspace API. No automatic retry after interruption.
- [x] Paired memsol, synthetic provider and simulated Podman acceptance runs in `go test -race ./internal/appcore -run TestProjectStartAction`. For browser acceptance, install Python Playwright and run `RAYGENT_TEST_DISPATCH_BROWSER=1 go test -count=1 ./internal/appcore -run TestProjectStartAction -v` with Playwright Chromium or SOL_BROWSER pointing at Chromium. Leave RAYGENT_TEST_CODER_PODMAN unset for these simulations.
- [ ] Verify on two physical Sol devices with rootless Podman. Exercise a real edit and test, disconnect, cancel during a command, then restart. Hard process death may leave a container running. Reconcile interrupted tasks against verified container IDs before automating recovery. Cross-runner dispatch from a Chat hosted elsewhere is out of scope.

## Runner permissions

- [x] Preserve existing containers and refuse jobs when protected Chat mounts differ. Review before renaming the old view. New boxes do not inherit installed packages.

- [x] Keep the Chat access picker compact. Review the runner, folder and sharing rules before changes. Move protected paths and revocation into Details.
- [x] Gate broad Chat access, bind settings and approvals to the selected runner, isolate read-only operations and keep Chat offline.
- [x] Give fresh Coder projects outbound networking by default, preserve explicit restrictions and existing task policy, and create one authorized project folder from the picker.
- [x] Preflight the typed Coder path on the selected runner and offer explicit creation for one missing directory under an existing parent. Do not broaden the isolation boundary.
- [ ] Design a separate owner-authorized host operations mode with an execution identity that cannot read Raygent credentials. Do not use a broad project mount or reuse the development-only host shell.
- [x] Separate Coder history deletion from optional verified stopped-container cleanup. Reject running tasks, stale requests, missing identities and other containers.
- [ ] Repeat on physical paired hardware, including the older offline task migration. See docs/CHAT-ACCESS.md for scope and limitations.

## Disposable smoke checks

- The read-only CI workflow also runs browser tests on master, pull requests and validation/raygent-* pushes. Signed Latest remains restricted to master.

- Coder smoke requires a rootless Podman runner and a prepared Coder image. It chooses an explicit synthetic project, checks a missing project before inference, runs the edit, tests and Git diff through the approved project shell, checks the host diff refusal, denies a second task and cancels a running command. No host-shell override.
- Alfred smoke treats a blocked Workbox as unsuccessful. Both fixtures keep local mock requests out of the environment proxy. Use disposable Podman storage so that the Chat fixture has its own persistent container.

## Headless CLI in the main Raygent install

- [x] Ship the existing `raygent` CLI as part of the main Raygent install, including the Sol-managed Linux package. Over an ordinary SSH shell, the owner should be able to run Raygent without a desktop session or a second Raygent install. Reuse the main app’s state, configured providers, and runner permissions; do not start a second service or create a second credential store. Acceptance: on a fresh headless Linux VM, install only the main app, SSH in, check `raygent --version`, run one task, and verify its history appears in the web UI.
  - The only shell command is `raygent`, pointing to the same Sol-installed executable as the web app. The terminal connects to the same core via a private, same-UID Unix socket. The app never overwrites existing user commands; the README explains moving a stale standalone copy. Chat streams and resumes from shared history. An explicitly selected project still uses ordinary Coder isolation.
  - Local package and protocol tests cover version matching, shared event/session state and refusal of unapproved paths. Verify the signed install from a real SSH client before reporting end-to-end deployment.


## Local CLI update

- [x] Add `raygent update [--check]` for the personal installer binary using the shared Sol CLI updater. Reject peer targeting. The signed fixture and real 0.3.14 binary passed on Linux. Keep Sol-managed voice bundles on their own signed channel.
- [ ] Confirm the first released version containing the new command before directing users of older builds to it.


## Implementation order from [the pinned source audit](research-results.md)

Each item below needs a verified path in the Go agent and its relevant clients. Existing device-specific acceptance notes further down still apply.

### P0. Execution boundaries and continuity

- [x] Managed Chat and project Coder use rootless Podman's default UID/GID mapping with container user 0:0. Only a verified, never-started stock Chat box with the old zero-target keep-id flag selects a separate `-rootless` box on the same Workspace. Used boxes retain their names and data. Custom images and preview flags are unchanged.
- [x] Cloud tests used single-ID rootless Podman and disposable Python-based fixture images. A direct runc mapping probe wrote shell and Python times as host 1000:1000. Full launches on runc failed closed at Cloud's undelegated cgroup limits. With crun, TestChatWorkboxRestart, TestProjectStartAction and TestProjectContainers passed. A paired Chat action fixture preserved an old created container and a workspace sentinel. TestManagedMappingUpgrade simulates the legacy uid_map failure. No host fallback, reset or runtime setting change on the target.
- [ ] APV retest on personal with the original subordinate-ID maps and runc after updating the runner. In Chat run `date -u` and Python UTC time through Workbox, write and reopen a test file in /work, then start a fresh Coder task on a disposable project and update one file across turns. Confirm owner writes and the selected folder boundary. Leave existing containers intact.
- [x] Every UI Coder start requires a project on the chosen runner. The project container uses pinned official Debian slim, Git, make, Python and venv. Host overrides and legacy settings cannot select host execution. The project folder is the only bind mount. Chat retains its persistent Workbox. Regression cases include the paired start action, a missing Podman executable, stale settings, wrong device, parent access, link replacement, socket denial, a new task on the same folder and reconnecting to the original one.
- [ ] Recheck device upgrade with a physical phone, Linux runner and live provider. Exercise a cold registry and snapshot build with subordinate IDs, slow setup, offline runner and a missing project. The cloud fixture built with a local mirror of the same signed Debian snapshot under single-ID rootless Podman.
- [x] Persist redacted follow-up admissions and pickup results in the session log. A stable request ID deduplicates retries and rejects changed payloads. Replay unfinished admissions as unconfirmed for review. A new stream epoch resets a stale event cursor after a runner restart. Tests cover equal messages, retry after reload, interruption, redaction and paired transport.
- [x] Deduplicate typed starts on the same updated runner for the lifetime of the session. Browser retry after a missing response, concurrent creation, restart before pickup, redaction and paired project retries tested. A matching request returns the same task. A changed project or prompt with that request ID is refused.
- [ ] Bound replay eviction and cover manual runner changes, old runners without receipts, session deletion and voice starts. Check stale steering, revocation, cancellation and deliberate resend after provider loss. Preserve existing approval enforcement.
- [x] Paired owners can correct a shared note in the memory panel. Two synthetic clients verified fresh reads, stale edit refusal, device binding and secret checks. See TestPairedMemory and the browser shell suite.
- [ ] Make fresh-session recall and correction consistent for an explicit local override, CLI, phone and Anchor. Cover stale edits, session search versus current facts, missing secrets and offline conflicts. Preserve one owner memory and shared skill index. Keep runner grants and credentials local.
- [ ] Verify actual model and runner on each active turn, including OAuth, stale readiness, reconnect and explicit local override. Preserve drafts. Prove no local fallback or local key write when remote setup fails.
- [x] New Chat on an explicit phone runner now uses a service-owned hands-free conversation after native confirmation. Host Java and Go tests cover synthetic PCM, two paired Chat turns, rejoin without replay and Stop during transcription. Browser tests cover renderer replacement. See android/VOICE-LIFECYCLE.md.
- [ ] Existing conversation and Coder calls still require their renderer. Verify the new foreground service on an emulator separately from physical lock and routing tests.
- [ ] Verify Android call survival and cleanup on hardware. Separate Home, lock, task removal, process death and End. Measure recognition error and cutoff rate alongside first audible speech and interruption latency.

- [ ] Verify Android assistant handoff on a paired phone: explicit Open Raygent opens a separate Chat composer. Back restores the ordinary unsent draft. Reopening resumes an unsent assistant draft. Browser test covers focus and draft isolation; hardware selection and keyboard behavior are separate.
- [ ] Verify Settings → Run tasks on → Check phone voice control in a paired Android WebView. The native confirmation probes a short loopback ticket for the selected runner and closes it without microphone or model use. A successful check only confirms the local control binding, not remote reachability or a live call.

- [x] Give each spoken start and follow-up its own request ID. The browser does not automatically replay captured audio. Verify the actual paired provider path and reconnect separately.
- [ ] Anchor transfers remain disconnected from production. The paired memsol proof validates device identity, a separate scope revision, host-only exact approval, status and cancellation. A real scoped Sol API and destination authority are required before phone approval and notifications can be enabled.
- [x] Add [focused public reads and reusable script review](docs/RESEARCH-SKILLS.md), exact synthetic test receipts, ranked skill search and explicit live Chat project reuse. Keep skill states in the brain and temporary job files in scratch. Test with a synthetic search provider and scripted runner.
- [ ] Run TestResearchScriptWorkbox and TestWorkboxV2OfflinePodman with cached rootless Podman, and verify review on physical paired devices. Tree pagination and project-wide text search remain follow-up work.
- [x] **Make a skill** on the owning runner matches a quoted sample to the last completed Chat Workbox conversion. The offline Workbox independently checks the inferred text recipe on synthetic data before exact-revision review. Chromium at 390×760 exercised approval, fresh input, archive, restore and refusal with a scripted provider, in-memory Sol and rootless Podman on the pinned Python base. Run TestWorkflowWorkbox with RAYGENT_TEST_WORKBOX, RAYGENT_TEST_NAME and RAYGENT_TEST_IMAGE pointing to an isolated test fixture. The full production image and physical clients remain unverified for this flow.
- [x] Web and terminal share session-only `/model` and local `/compress`. Original events remain available. TestChatControlsContinue covers restart, model isolation and continuation. TestControlsLeaveApprovalPending covers denial. Chromium verified both commands, the no-op case and the smaller model receiving goal and decision context. The handoff uses bounded excerpts and completion receipts. It can miss implicit decisions or intervening details.
- [x] Test bounded recipe authoring with a scripted model, fixture matching, owner review by revision, fresh-session reuse and archive revocation. Review on the owning runner. Remote shared skill listings remain read-only.

### P1. Reliable work and inspectable state

- [ ] Add cancellable queued turns, pickup receipts, turn-bound steering, resumable event cursors, bounded replay and explicit full refresh on gaps. Exercise stream races in browser and terminal.
- [ ] Add session fork, archive recovery, read and approval state and scoped search over prior turns. A fork must never inherit a running process, container, approval or pending command.
- [ ] Add a bounded learning queue with source revision, eligibility, leases, cancellation, capped retries and no-op results. Test crash recovery and concurrent completion. Surface saved, failed and superseded facts with source and forget controls, including derived summaries.
- [ ] Make context budgets inspectable. Exercise automatic and manual compaction with oversized tool output, protected recent turns, safe tool-call pairing and a failed summary. Check bounded index, search and on-demand skill loading.
- [x] [Project file operations and owner Chat recall](docs/PROJECT-FILES-AND-RECALL.md) cover bounded reads, exact preview, approved apply and one-step undo, selected image samples or PDF text and dated prior conversations. No second index or extra mount.
- [ ] Verify on real rootless Podman and paired clients. Consider multi-file review, durable undo and artifact export only with explicit scope, conflict handling and recovery. Defer OCR, raster and semantic visual review pending a vetted route.
- [ ] Add runner diagnostics for missing providers, capability versions, tools and offline dependencies. Distinguish host, container, Sol and third-party authorization. Test cancellation, revocation and misleading success reports.
- [ ] Exercise skill discovery precedence, metadata validation, provenance, duplicate and stale edits, reviewed import, authoring, promotion and rollback. No permission inheritance. Test reuse after a runner switch.
- [x] Drain terminal redraws during the PTY smoke test’s /exit check while keeping the eight-second deadline and zero exit requirement.
- [ ] Extend keyboard controls, draft recovery, multiline paste, slash completion, configurable input, terminal sizing and visible streaming tool progress. Test interrupt versus exit through a real PTY.

### P2. Additional capabilities with explicit authority

- [ ] Add inspectable plans, bounded child tasks and independent background job control. Verify child cancellation, limits, scoped outputs, no inherited authority and no duplicate completion.
- [x] **Planning checks** in Settings schedules one daily or weekly recurring read-only check per configured Linux or macOS runner. Select its time and IANA zone, optionally enable a generic Sol notice, then schedule. Refresh to see the next run, latest outcome and counts. Cancel before replacing it. Changing the viewing device’s runner does not migrate or cancel the schedule on the original device.
- [x] While Raygent is running, check every 30 seconds. Persist the claim before work. Catch up within four hours on the same civil day, otherwise mark missed. Skip a spring gap and use the first occurrence of a repeated minute. Allow one retry for unavailable reads inside 25 seconds. A crash leaves a claimed occurrence interrupted. An unconfirmed inbox send is never retried.
- [x] Only read `tasks.list` (scheduled) and `calendar.agenda` under runner rules. Save counts in node-local state. New owner Chats can use that day’s brief alongside existing memory. No titles, raw event text, automatic model calls, Task or Calendar writes, shell jobs or new delivery permissions. Cancellation removes the current brief, but cannot retract an in-flight notice or erase prior Chats.
- [x] Exercise restart, claim, DST, notification and cancellation with `go test -race ./internal/planning ./internal/appcore -run 'Test(Zone|RestartAndClaims|CrashAndCancellation|ScopedReads|PairedDaily|Unavailable)' `. For the paired browser fixture use Python Playwright and `RAYGENT_TEST_PLANNING_BROWSER=1 go test -count=1 ./internal/appcore -run TestPairedDaily -v` with SOL_BROWSER pointing to Chromium.
- [x] [Weekly review and checks](docs/PLANNING-CHECKS.md) cover seven civil dates, catch up after downtime and allow one owner retry of a failed or interrupted read. Use `TestPairedWeeklyRetry` alongside `TestPairedDaily`.
- [x] Add built-in weekly goals, owner-operated SSH evidence and Coder verification procedures. Keep the server probe outside the agent. Return bounded recent tool counts to the originating Chat.
- [ ] Verify the schedule and opt-in notice across physical Sol devices. Other job types, general cron expressions and waking a closed app remain out of scope.
- [ ] Evaluate optional typed MCP and extension adapters, guarded hooks, channel pairing and authenticated external clients. Start with a read-only fixture. Verify capability negotiation, actor and conversation isolation, revocation, replay and bounded artifacts before enabling writes.
- [ ] Extend provider discovery, model availability, role routing and diagnostics. Verify approved fallback policy, credential isolation, cancellation, usage visibility and cold-start errors without switching runners.
- [ ] Evaluate bounded web research, isolated browser interaction, media inputs, previews and explicit artifact export. Check local versus hosted processing, injection resistance, provenance, private inputs, overwrite protection and deletion.
- [ ] Add reusable scripted evaluation fixtures and a redacted, opt-in trace export for performance regressions. No raw transcripts, provider tokens or private project payloads. Keep proprietary hosted internals out of acceptance criteria.

## Coder host boundary and Chat persistence

- [x] Reproduced the Android Coder report with synthetic files. In 0.3.8 Settings defaulted shell and auto on. ParseFlags enabled sandbox.Host, and ResolveWorkDir could choose ~/SolDrive under Sol. A host shell can read a permitted sibling outside that starting folder. This required neither a Podman failure nor a fallback. The screenshot alone cannot identify the installed runner build, effective UID or its full permissions. The second physical screenshot confirmed sibling directory names were visible. The first mitigation in 0.3.9 used the Chat Workbox. Dedicated project containers now supersede it in UI Coder even when host settings or launch flags are present. The paired CLI fixture confirmed Podman failure left the host untouched. The real Podman fixture confirmed Coder saw the Chat package and /work but could not see a synthetic host sibling. Display runner-reported mode, auto approval and the task workspace. Treat missing mode as unknown.
- [x] TestChatWorkboxRestart used two scripted Chat sessions with a local Debian package and rootless Podman. The offline container ID and package survived stop/start. The explicit pasta box had its own ID and package state but saw the same /work file. This covers a runner restart, not a device reboot. Enable with RAYGENT_TEST_CHAT_PODMAN=1 and a cached managed image.
- [ ] Keep authorized SSH to owner machines separate from ordinary Chat. Define explicit destinations and revocation before enabling it. No ambient keys, socket forwarding, host mounts or implicit LAN access. Sol actions stay in the trusted runner.

## Shared agent and execution targets

- [x] Prefer the Sol Anchor on desktop, phone and terminal. Keep explicit overrides, block silent fallback, and expose the runner in Chat and the terminal. See [shared agent notes and upstream comparison](docs/SHARED-AGENT.md).
- [x] Use one bounded read-only index across paired clients, exact paragraph correction and serialized local writes. Keep automatic learning on the Anchor when configured. Preserve existing rules and runner credentials. Review OpenCode Markdown locally with import-plan.
- [ ] Verify on physical laptop and phone with a live provider, including recovery from offline SolDrive edits. Check the import plan against owner-supplied sanitized examples. No actual import or rule migration.
- [ ] Consider provider availability and unread/approval state on session rows. Defer provider-specific history transfer.


## Private SolDrive selections in Chat

- [x] Open **+ → Browse SolDrive privately** or type “what's in SolDrive/Docs?”, “read SolDrive/Docs/a.txt” or “summarize SolDrive/Docs/a.txt”. The UI handles these explicit selections on the selected runner outside Chat history and model requests. Summary extracts opening points. Text limit is 64 KiB. Count offline uses only the built v1 image, read-only stdin, no mounts, no network, a short timeout and automatic removal. No output is saved.
- [x] Recheck paired ownership and Sol file access, verify exact path and blob digest, exclude hidden paths, Shared and private Raygent folders. The desktop app needs Sol's blobs scope to resolve files.read results. The phone and shell receive no blob credential. No new desktop mirror, workspace move or upload. Tested with disposable paired Sol nodes, desktop and narrow Chromium, and rootless Podman.
- [ ] Sol Files returns a whole folder and a content hash. It has no cursor or path-bound read ticket. Raygent limits results to 30 per page, rejects oversized responses and limits selection to the owner UI. Keep model-driven browsing closed until Sol supports revocable path-scoped authority. No cloud summary, private file export, arbitrary processing or write-back. Require a separate owner-selected destination and exclusive creation for any future export.
- [ ] Check the signed upgrade and scope consent on physical devices. Confirm private preview on an Android client paired to the updated desktop. Test recovery from forced OS termination.


## Automatic Chat tools and Workbox v1

- [x] Use available tools on the selected runner automatically, including for existing chats. Settings reports status. Sol approvals and Coder boundaries remain independent. Show actual shell availability and skill save failures.
- [x] Build the pinned Debian slim workbox on first use with Git, curl, jq, CA certificates and Python with venv. The build needs Docker Hub and Debian snapshots. Keep the old container and custom images intact. Workspace carries over, changes outside Workspace stay with their container. Jobs remain offline by default. Explicit runner networking uses a separate persistent pasta container. Ask APV in Chat and wait for yes before installing, as an editable AGENT.md instruction.
- [x] Disposable paired Sol and Chromium with scripted responses exercised Git, Python, skill reuse and duplicate failure, Tasks and Calendar with Sol approval, and a Debian hello package across rootless Podman stop/start. Only /work was mounted.
- [ ] Verify a cold Podman build and public apt mirrors on Homelab, including arm64 where applicable. Cloud Podman used a prebuilt image from the same recipe and a local package fixture. Check the experience with a live model and a physical phone.


## Paired runner model setup

- [ ] Verify Settings → Run tasks on → Configure model on a physical paired laptop and phone. Check switching to the Anchor, replacing a key, an offline save, and optional reuse of an existing unlocked SolCrypt reference. Remote setup uses a runner-local main model override and the runner’s private secrets file. Both devices need a compatible Raygent. OAuth stays local.

## Chat and voice follow-up

- [ ] Recheck Tasks and Calendar on a physical paired phone after Sol revocation. The beta 7 desktop-only per-chat grant issue was superseded by automatic availability on the runner. Verify same-chat revocation, no phone fallback and Sol approval for invitations and deletion.
- [ ] On a physical phone, start a call with mic and notification access. After the ongoing notification appears, press Home and lock. Check two turns, return, mute, notification End and permission revocation. Repeat with notifications disabled (foreground only). Verify swipe-away stops the service. Force-stop and process death must never restart recording.
  Android now owns PCM capture and playback while the authenticated page coordinates turns. A stalled renderer ends the call. Check OEM background limits and Bluetooth separately.
- [x] Optional local Kokoro on Linux x64. See [install, licensing and measurements](docs/VOICE-NOTICES.md#optional-english-kokoro-voice). Piper stays the default. Verified warm reuse, short chunks, interruption, paired synthesis and desktop/narrow Settings.
- [ ] Verify Kokoro on actual runner and phone hardware, speaker dropouts, client switching and upgrades. Investigate gaps under sustained Whisper load. Require faster end-to-end speech, offline upgrade coverage and full redistribution clearance before considering a default change.

## Beta release integration

Pin Sol beta 9 source afadee09b219. Validate with GOWORK=off against the published bundled app inputs. Physical upgrade, phone handoff and device-only checks remain open. Preserve previous installers and data.

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and any Sol integration changes needed.

## Chat delivery and drafts

- [x] Retry uses the same receipt path as typed follow-ups and ignores double taps. Library-only messages keep Edit and continue through a new chat. A late start preserves edits in the original draft and does not navigate away from a different conversation. Keep pending file reads with the original composer. Checked with synthetic browser fixtures.

## Library deletion and model label

- [ ] Verify on a real paired phone and desktop: deleting a runner chat on either device
  removes its Library copy after Sol Drive sync; deleting a Library-only row from its More
  menu does not remove any live session or saved Drive file. Earlier deletions with no
  synced record are not inferable; use the new Library-only delete control.
- [ ] Check the phone shows the active request model while a real provider streams, then
  the provider-reported model when usage arrives. Changes to background models should not
  replace the displayed main model.

## Key continuity

Resolve keys on each new lookup so lock and revocation take effect. Recheck an
exact name under the setup mutex before adding. A lost reply followed by a retry
reuses a matching item and rejects a conflicting one. No automatic retries.
Concurrent writers on separate devices still require coordination.

## Android Chat: inline images and tappable links

- [x] Chromium with a simulated Android bridge opened bare and Markdown HTTPS sources once per tap in streamed and reopened replies. Embedded Markdown PNGs support up to four bounded previews per reply. Remote images remain explicit links, with no automatic fetch, new permission or CSP change.
- [ ] Verify on the paired Pixel. The artifact store currently supports HTML and Markdown only. A runner returning only a remote URL still needs an authorized media delivery path for an inline preview.

- [ ] Make ordinary HTTPS links and Markdown source links in assistant replies tappable in the Android Chat WebView. APV reproduced non-clickable links on the Pixel while using Homelab Raygent. Verify a single tap opens the intended URL through the existing safe link path, without allowing `javascript:`, `file:`, or other unsafe schemes. Cover streamed and re-opened replies.
- [ ] Render returned images inline in Android Chat instead of displaying only alt text or the Markdown source. Repro: ask for an image of Ra and its source on the paired Pixel; expect a visible image attachment/preview plus a tappable source link. Handle unavailable images with a clear fallback; use the supported media/artifact flow and preserve authorization. Canvas is a separate preview surface, not a substitute. Image display must not depend on saving a skill.

## Host notices and Canvas

- [x] Cancel a pending artifact attachment on conversation change. Ignore stale list replies including failures after a newer list refresh. Browser tests use delayed synthetic responses.

On the host choose Settings → Task notifications → paired device. Confirm Sol notification
permission on that device. Each approval prompt, failure or completion sends generic copy
with chat ID and a unique event. No queue. A tap only navigates. Reopen an offline chat
from the shared library. Verify real Android lock, reconnect and HTML chooser separately.
Go checks, isolated Firefox suites, Java tests and debug build are the automated gates.
Canvas keeps tabs, exposes HTTPS links and shares one chosen HTML document for two minutes.
The tool chip shows active permissions and the menu shows queued changes.

## Beta 9 working pass (2026-12-13): checkpoints

Previous checkpoint dfdf107; slice 1 = 245df71, slice 2 = 9ed1c29, slice 3 = a5cc846, slice 4 = bb23ea8, slice 5a = 8fb0fe5, slice 5b = 1bcc3a4, slice 6a = 5af6428, slice 6b = c6b9c6f, slice 7 = cadd6f9, slice 5c = 26462ff, round-2 slice A = ce8f4d6, slice B = f916305, slice C = 358718f (+ test fix fe9667d), slice D = (this commit). Each slice below is a local commit (not pushed). Checks per slice:
`make check` green; `make browser-test` = ui/test pass, ui/test/shell 21/22 (the one failure is
the pre-existing CSP `style-src-elem inline` report, identical on unmodified master).

- **Slice 1, Android call mic failures (done in source, device-unverified).** Failures are now
  classified in `VoiceFailure.java` (no Android classes; `android/test.sh` runs
  `VoiceFailureTest` with plain javac, 21 checks) and sent to the page as `{type:error, kind,
  text, fatal}` with kind permission | service | capture | recognizer | tts. Fixes found by
  reading: (1) the microphone permission is checked before `startForeground` (a microphone FGS
  without it throws; the old message blamed Android); (2) `startForegroundService` refused on
  Android 12+/14 (app not visible) was an uncaught crash, now a "service" error; (3) any
  recognizer error other than no-match/timeout was "Speech recognition failed (N)" and the page
  retried every 1.5 s forever, so a missing language model on the on-device recognizer
  (ERROR_LANGUAGE_NOT_SUPPORTED/UNAVAILABLE) looped silently: it now falls back to the phone's
  regular recognizer with the engine label, other errors retry at most 3 times on a fresh
  recognizer (clears CLIENT/BUSY), then end the call with the reason; INSUFFICIENT_PERMISSIONS
  ends it at once pointing to Settings; (4) denied vs blocked ("don't ask again") are told
  apart; (5) TTS missing/language/utterance errors are notes that keep the call; (6) Disconnect
  from Sol stops a running call; the service already releases recognizer, TTS and the mic in
  onDestroy (End, notification End, swipe away). Page side: `voiceErrorPlan` in ui/lib.js
  (browser test). Emulator (API 34 x86_64, debug build, no signing): APK built against the real
  android.jar, installs and launches; the image has TTS but no speech recognizer, so the real
  recognizer paths could not run there. Still needs a physical phone: grant, deny, block,
  recognizer on a different language, call interrupted by a phone call, mic released on End.
- **Slice 2, desktop two-way voice (done, stub-tested; no real microphone).** Call button now
  listens: `ui/speech.js` uses the Web Speech API only when it is provably on-device
  (`SpeechRecognition.available({processLocally:true})`, then `processLocally = true`); a
  browser whose recognizer may use its maker's servers needs the person's explicit yes (button
  "Use this browser's speech service", remembered in localStorage `raygent.cloudspeech`, and
  switchable off); no recognizer or a block leaves the typed panel, which is always present.
  Barge-in: while a reply is spoken a recognition watches; speech start/partial cuts the voice
  and the words become the next turn (echo from speakers can self-interrupt: headsets are
  best; not yet tuned). Stop talking and typing also cut the voice. Mute aborts the recognition
  (mic released); End, pagehide and fatal errors abort it. Errors (not-allowed, audio-capture,
  network, language) say which part failed and drop to typing; 3 odd errors in a row stop voice
  input rather than loop. 3 new browser tests; shell suite 1/25 failed = the same CSP report.
  Needs APV on real Chrome/Edge: spoken turn, interrupt mid-reply, mute LED, End. Firefox has
  no recognizer, so it stays typed.
- **Slice 3, remote prompting and runner discovery (done, memsol-tested; no real phone).**
  Diagnosis of "laptop doesn't support streams": that is Sol's own answer, `app does not accept
  streams` (not_found, ~/Sol internal/appapi/dial.go `dialApp`), returned by the laptop's Sol
  when its app list has no `raygent` (Raygent not installed there, or only the retired bundled
  copy; Sol 012aa17 removed the builtin) and `app raygent is not running` when installed but
  stopped. It is not a transport or capability-version problem: the host protocol has no stream
  capability flag. Raygent showed it raw as "not reachable (app does not accept streams)".
  Now `HostError` says "Raygent is not installed on <laptop> ... install the Raygent app there
  and open it" or "installed but not running", never runs locally, and the draft stays
  (TestNoRaygentAppOnHostIsExplained). New host request `hello` (`remote.Info`: proto, version,
  model_configured, sandbox, caps chat/coder/events/...; old hosts answer "unknown request" and are
  treated as ready via `node`). Discovery (`appcore/runners.go`): probes every other online
  device in parallel; states ready | no_app | not_running | offline | denied | old, shown in
  Run tasks on. Client-only devices (Android, or RAYGENT_CLIENT_ONLY=1) never build a core: with
  no explicit choice they pick the single ready runner, else the single one with a model set up
  (the configured anchor), else fail with a per-device reason; an automatic pick is saved with
  `host_auto` and may move, an explicit choice (including via Settings) is never replaced
  ("This device" becomes "Choose automatically" on a client). Tests: appcore
  TestClientDiscoversRunnerAndKeepsExplicitChoice, TestClientWithNoRunnerFailsClearly,
  TestPickRunner; remote TestHelloAdvertisesWhatAClientNeeds. Not done: phone-local
  RaygentService/notification paths still exist (slice 7), and on a real phone the Android
  shell still bundles libraygent.so as its UI server (it no longer builds an agent). Sol-side
  authorization: grants stay Sol's (dial scope, `caller.Self`); provider keys never leave the
  host. Revocation proof (a revoked client stops) needs two real Sol nodes.
- **Slice 4, one synced chat library (writer side done and tested; reader/UI not wired).**
  `internal/chatlib`: `<brain>/Chats/<chat>/m/<id>.json` one immutable file per message
  (created with link(), never overwritten), `meta.<device>.json` one per device (title, mode,
  archived, deleted tombstone; newest `updated` wins, earliest `created`). IDs are derived from
  device+session+seq, so re-export, reconnect or two concurrent exporters cannot duplicate;
  strict names mean sync conflict copies and stray files are ignored; user prompts, finished
  replies, errors and artifact references only (no tool calls/output, reasoning, confirmations,
  grants, usage, tokens, jobs or leases). `appcore` mirrors the local agent's sessions on start
  (existing chats are migrated, originals untouched) and each session's turns as they finish,
  only when the brain is in SolDrive (AgentDir != StateDir); remote-run devices write nothing.
  Tests: TestTwoCoresOneFolderNoDuplicates (two fakecores, concurrent repeated migration, third
  device reads), TestOfflineEditsMergeWithoutLoss (offline edits, both-way merge, rename and
  delete), TestNoSecretsNoToolOutputAndStrictNames, TestLocalChatsAreMirroredIntoTheLibrary
  (all pass with -race -count=3..5). Not done: the UI/phone does not read the library yet (a phone
  has no SolDrive on disk, so it needs Sol Files `files.list/read` on `Raygent/Chats`, a read-only
  `raygent.library` action, and a session list that merges library chats the host no longer
  has); Sol Drive's own conflict behavior for same-path files was not exercised (the design avoids
  it by never writing a path twice); import of retired Android chats stays gated on Sol.
- **Slice 5a, permission changes in the same chat (done, unit-tested).** Reproduced by reading
  and testing: between turns a grant already applied on the next turn (new
  TestGrantChangesApplyOnTheNextTurnOfTheSameChat: grant, run, revoke with a model that still
  calls the tool, same session and history). The real gap was a change made while a task runs,
  which was refused ("a task is running"), and over "Run tasks on" the phone's client had no
  grant request at all ("isn't available here yet"). Now: a revoke during a task is in force for
  the very next call (a stale call is refused "not available: the owner turned tools off"); an
  addition is queued as `pending_grants` and applied, logged and announced at the start of the
  next task of the same chat; `s.tools/defs` are guarded by `tmu` (the loop reads them from
  call goroutines); remote `grant` request + `Client.SetGrants`. Tests: core
  TestGrantChangesDuringATask, remote TestClientSetsGrantsOnTheHost (-race -count=3 green). The UI
  does not show pending grants yet. Slice 5 is otherwise open: default web search/read in
  Chat without a toggle, Chat shell in the Podman workbox, managed previews, token trimming,
  skill fixture test.
- **Slice 5b, Chat has web search and page reading by default (done; browser + unit tested).**
  `raygent.start` with `grants` omitted gives a regular Chat the host's defaults: web_search and
  web_read, each only where it works (`chatDefaults` over GrantStatus; nothing broader is ever
  defaulted); `grants: []` still means none on purpose (`NewSession.NoDefaultGrants`), the core
  itself adds nothing, and the host applies it, so a phone and a laptop agree. The chip names
  the defaults, they are ordinary grants the owner can switch off, and web content stays
  untrusted. app.json documents the omit/[] difference (a null would fail input validation,
  which the browser test caught). `cmd/browsertest` timeout 60 s -> 180 s (the shell suite
  now takes about 80 s). Not done in slice 5: a Chat shell in the Podman workbox (the `run`
  grant already runs python/sh in the workbox and fails closed; Podman here cannot run because
  unprivileged user namespaces are refused on this VM, `unshare -Ur` fails and there is no
  newuidmap/conmon, so real isolation is UNVERIFIED here; only fail-closed is tested:
  TestRunGrantFailsClearlyWhenPodmanCant), managed previews, token trimming (~25k input per call
  not yet measured), skill fixture test.
- **Slice 6a, artifacts saved as the user's Sol files (done; fake-Files tested, not against a real Files app).**
  `internal/drive` + action `raygent.artifact_to_drive` + a "Save to Drive" button in the canvas.
  Only Files actions (`files.list/stat/mkdir/write`) through Sol, so scopes and approvals apply;
  the saved file is confirmed by `files.stat` (type and byte size) and the answer carries
  path, size and the Files link (write's `url`, else `#/<lowercased path>`). Folder: the user's
  own if given; else an existing Documents/documents (or Downloads) matched case-insensitively and
  never renamed or duplicated; else lowercase `documents`/`downloads` created. Name: the title made
  safe, numbered " (2)" if taken (checked with `files.stat`, never overwritten); `exclusive:true`
  is sent only when the Files catalog advertises it (feature detection; a conflict reply moves to
  the next name). Offline/unavailable is a retryable error saying nothing was saved; denial is
  not retryable. Survives chat deletion (tested: deleting the session leaves the Drive
  untouched). Tests: internal/drive (7), solapp TestArtifactToDriveSurvivesDeletingTheChat.
  Needs a real run against sol-files: exact `files.list` result shape (the code accepts a bare
  array or {items}), the approval prompt text, and HTML preview from the saved file. Not done
  from slice 6: resizable sidebars, multiple Canvas tabs, "Open externally" link, Android "Open
  in browser", and saving a revision never silently overwriting is satisfied by always creating a
  new numbered file.
- **Slice 6b, resizable panes (done; browser-tested in Firefox).** History sidebar and Canvas pane
  have `role=separator` handles: pointer drag, arrows (Shift = 64px), Home/End = limits,
  Enter/Escape = default; widths clamped (`clampPane`: sidebar 200-480, canvas 320-900, chat
  keeps 560/460 px) and remembered in localStorage (`raygent.sidew`, `raygent.canvasw`); no
  handles on phone layouts. Still open from slice 6: multiple Canvas tabs, normal-click "Open
  externally" for approved links, Android "Open in browser".
- **Slice 7, no permanent phone background service (done in source; debug APK builds, not run on a device).**
  Removed `RaygentService` (the always-on "Raygent is running" foreground service and its
  SPECIAL_USE permission). The APK's loopback UI server now lives with the activity (restart
  with backoff moved into MainActivity; leaving the app stops it), and the only foreground
  service left is `VoiceService` for a call the person started. The phone runs no agent (slice
  3), so there is nothing to keep alive. Notifications for remote completion, approval needed and
  failure come from the host's Sol inbox notices (`Settings.Notify`), delivered by Sol; Raygent
  itself holds no background connection on the phone. Unverified: that Sol Mobile shows those
  inbox notices promptly with the screen locked and opens the right chat (needs a real phone and
  Sol's side), and dedupe across the inbox and an open chat. If Sol cannot deliver them reliably,
  the UI should say so; not yet shown.
- **Round 2, slice A: chat library reader and UI (done; fake-Files and browser tested; no real Files app or phone).**
  `chatlib.Reader` mirrors `Raygent/Chats` through Files only (`files.list` exact shape
  `{path, here, entries[]}` and Sol blob fetch, never a local path) into `<state>/library-cache`:
  `Refresh` = chat list + metas (meta re-fetched only when its blob changed), `Open(chat)` = new
  immutable message files only; strict names, conflict copies and foreign messages ignored; a failed
  refresh keeps the copy and reports the error (stale). Actions `raygent.library` and
  `raygent.library_chat` (read-only, `solapp.Library`, `appcore` picks SolDrive-on-disk else the
  Reader). UI: library chats the selected runner doesn't have are listed with a Library tag
  (also when the runner is offline or denied), open read-only from the library
  (`libraryTimeline`: one item per stable id), and sending starts a NEW chat on the runner with
  the earlier messages as quoted context (`libraryPrompt`, no replay, no grants). Also fixed:
  `sollink.PullFolder` and `drive` now parse the real `{entries}` list (the brain pull on a phone
  would have read nothing), and the brain pull skips `Chats/`. Tests: chatlib
  TestReaderTwoCoresOneClientConcurrentReconnect, TestReaderIgnoresStrayFiles; appcore
  TestClientReadsTheLibraryThroughFilesAndKeepsItOffline (memsol fake Files app); lib.test.js 2;
  shell test x2 sizes (devserver has a fixed fake library). Remaining: continuing a library chat
  under the same chat id on a different runner needs a core feature (seed a session with a given
  id) so history is not split; library chat delete/rename from a client; real Files run.
- **Round 2, slice B: Regular Chat basic shell in the workbox (done; fail-closed + exact args tested; real Podman isolation UNVERIFIED, this VM refuses user namespaces).**
  The `run` grant (label now "Shell and Python") is the Chat shell: sh or Python in the persistent
  rootless workbox (`internal/runner`), optional `project` subfolder of SolDrive/Raygent/Workspace
  (validated: relative, plain names, no hidden/`..`, <=4 deep, links refused with Lstat; created
  only after Podman is known to work). No folder picker, no mode switch. It is a default grant of a
  new Chat only where Podman works (`chatDefaults`; `grants: []` still turns it off), still goes
  through the rules as a `shell` call (so confirmations/denies apply). Mounts: exactly one,
  Workspace at /work (TestExactWorkboxArgs asserts the full create argv: network none, cap-drop
  all, no-new-privileges, one -v; no home, vault, tokens, rules, memory). Fail closed:
  TestMissingPodmanFailsAndRunsNothing, TestProjectRefusesLinksAndFailsClosedBeforeCreatingAnything,
  core TestRunGrantFailsClearlyWhenPodmanCant. Needs a real run on a host with rootless Podman:
  image pull, `--userns=keep-id` ownership of Workspace files, Z label, persistence across restart,
  a preview port (slice C).
- **Round 2, slice C: previews wired as tools (done; real local HTTP servers tested; real Podman port publishing UNVERIFIED).**
  `preview_start {command[], project, port, path, contains}` and `preview_stop {id}` are part of
  the `run` grant (rules see a `shell` call). Start returns "started and answering" only after
  the manager's HTTP probe; silent server, early exit, wrong page, interrupt (ctx cancel) and bad
  ports (<1024, >65535, 7777 Sol, 8795 Raygent) say "preview NOT started", stop the process and list
  nothing. Launcher `runner.Podman.LaunchPreview`: a separate disposable container (not the
  offline workbox) with the Workspace mounted READ-ONLY, `--network=pasta`, exactly one `-p
  127.0.0.1:PORT:PORT`, cap-drop all; OFF unless `[runner] preview = true` (ErrPreviewOff,
  owner-visible, because it gives that container a network); fails closed with Podman missing.
  Tests: tools TestPreviewToolsStartAnsweringAndNeverClaimDeadOnes (answering server, silent
  server with 400 ms timeout, interrupt, bad ports, no manager), runner
  TestPreviewContainerArgsAndFailClosed (exact argv). Needs real rootless Podman: pasta publishing
  to loopback, `--userns=keep-id` read of Workspace, `podman stop` on Stop, and the Chat UI link
  (no UI link/open button yet: slice 5).
- **Round 2, slice D: context trimming (done; measured with the scripted mock model, not a real provider).**
  `core/trim.go` `trimView` shortens only the copy sent to the model (history, log, replay,
  taint, grants, approvals untouched; messages never dropped, so tool calls and results stay
  paired and arguments stay valid JSON): before the current prompt, tool results >600 B become
  stubs, tool-call arguments >1.5 KB become `{"trimmed":...}`, older replies >12 KB keep head
  and tail; the newest long reply stays whole (nothing reads artifacts back, so "make the waves
  blue" still has the page). Inside one task nothing changes until ~12k tokens, then all but the
  last 6 messages are shortened (kept part never starts with an orphan result). The stale
  boundary is stable during a task so provider prefix caching still works. Numbers: wave-like
  history (4 x 27 KB tool args + 4 x 6 KB outputs + a 27 KB reply + follow-up) ~35.8k tokens
  before, ~6.1k after (83% less); end to end TestFollowUpRequestIsTrimmedButHistoryIsWhole:
  stored history ~31.5k tokens, request ~12.3k by JSON bytes/4 (inflated by escaping; ~7.9k by
  the 4 B estimate). Not measured: a real provider's token counts, or quality loss on long
  tasks (a model that needs an old tool output must re-run the tool). Next: a `trim` limit in
  config (off switch) and the real wave-demo repro on a real model to compare input tokens.
- **Slice 5c, managed previews and request size (package done and tested; not wired as a tool).**
  `internal/preview`: Start returns only after an HTTP answer (optionally containing an expected
  string, e.g. the page title); a timeout, an early exit, a 5xx or a wrong page is a failure
  that stops the process and says why ("timeout is not success", the wave-demo failure); ports
  outside 1024-65535, reserved ones (Sol's, Raygent's) and ones another preview holds are
  rejected before any launch; URLs are loopback only; with no Launcher it fails closed. Tests:
  6 in internal/preview (-race -count=3). Needs: a Launcher that runs the command in the Podman
  workbox with a loopback-published port (the workbox's network is `none` today, so a preview
  needs a deliberate, owner-visible network mode), a `preview_start/stop` tool or `run`
  extension, and Coder-side permission rules. Request size, measured with the mock
  (TestRequestSizeReport): the fixed prefix (system + tool definitions) is ~150 tokens for Chat
  with no tools, ~390 with web grants, ~1.2k with every grant, so the ~25k input per call in
  APV's wave-demo is not the prefix; it must be history (the model's whole HTML replayed on
  every call, plus tool outputs). Next: reproduce with the wave prompt on the mock Coder and
  log input tokens per call, then stub already-executed large tool-call arguments and
  artifact bodies in the history (compact.go already stubs old outputs).


## Distribution: separately installed, Sol-native

**Release rule:** Raygent is not bundled in any future Sol release, including beta 8. Ship the Sol-connected Raygent APK and desktop package separately.

**Signing from beta 6:** Sign release APKs with the persistent Raygent release key on APV's
trusted release host. The key and password stay outside the repo and CI. Tag CI verifies
source only and never uploads debug builds. Reuse the beta 6 certificate, increase Android
versionCode on every release, verify the public certificate and checksums before publishing,
and back up the signing material through APV's encrypted backup. Beta 5 and older standalone
builds used throwaway signing and cannot upgrade in place to beta 6. Warn users not to
uninstall an old APK or clear Sol data to troubleshoot an upgrade; old bundled phone-local
chats remain in Sol storage until the recovery path below exists.


- [ ] Follow Raypass and Raychat: ship Raygent's own APK, connect it to Sol, and surface the installed app in the Sol launcher. Keep the CLI/local web app for Sol-connected desktop hosts. No Sol-free compatibility requirement.
- [ ] **Desktop release install must add Raygent to the Sol sidebar.** APV reported that after the Raygent beta 7 curl install on Linux with Sol beta 9, Raygent was absent from the Sol sidebar while Raypass was visible (2026-12-14). The shipped curl installer downloads a standalone binary; it does not register a Sol app. Ship a checksum-verified desktop Sol app package and make the documented curl installer register it with `sol app install` by default when Sol is available. If Sol is missing, stopped, or registration fails, explain what happened and how to finish registration; keep a clearly labeled binary-only option for CLI users. Verify the actual curl path on a clean Sol beta 9+ install with no source checkout: Raygent appears beside the other installed apps, opens from the sidebar, stays listed after restart, and retains existing data on reinstall or upgrade. First launch opens Chat without a folder or Git repo picker; optional project folders live under Raygent’s own workspace. Keep Raygent separate from the Sol bundle.
- [ ] Keep native Android calling, permissions, background call service, and audio controls in Raygent's APK, not Sol Mobile's WebView. Test setup, voice and reconnect on a real phone, plus paired remote history and execution against an online laptop. Desktop voice stays Raygent-owned.
- [ ] **Transition from bundled Raygent (2026-12-13, in progress).** Desktop: chats were already
  in `appdata/raygent/agent` for both; settings now follow too (under Sol, ConfigDir is
  `$SOL_APP_DATA/config`, the bundled copy's, unless only an older installed Raygent's
  `~/.config/raygent` exists) — `TestConfigDirUnderSol`. Sol stops bundling Raygent in the same
  round and keeps `appdata/raygent` (Sol TASKS). Android: the APK has its own storage, so chats the
  phone's bundled copy kept on the phone stay in Sol's app data, unused, until an import exists;
  the brain (memory, skills, rules, AGENT.md, config.toml) syncs through SolDrive and Raypass keys
  carry over; "Run tasks on" and on-device keys are set again in the APK. Next: prove it on the
  emulator over a beta 7 install. Original task:
  Plan the transition from bundled Raygent before removing it: prove that existing chats/config remain usable where supported, report any data that cannot migrate, and prevent duplicate launch entries. Do not delete old releases or user data. Coordinate the APK update with Sol beta 8. Preserve existing users’ data and document the migration before removing the legacy entry; do not ship another bundled copy as a fallback.

### Android chat recovery blocked on Sol (2026-12-13)

Raygent 5fbb380 / Sol 012aa17. Keep Sol installed and keep its app data. Connect authorizes
actions, notices, peers and dial. It returns no legacy chat handle. Sol's DriveProvider exposes
SolDrive, not private `appdata/raygent/agent/sessions`. A matching app id gives the separate
APK no access. Do not reset Sol, sync these logs, or put new keys in the old app.

- [ ] Sol owner, proposed contract for Android. In Sol Settings → Apps → Raygent add
  “Recover old phone chats”. Show count, destination and a warning that transcripts can
  contain sensitive text. Require explicit confirmation and verify the installed, connected
  app.raygent recipient and its signing identity. Send an explicit Android ACTION_SEND to
  that package with a temporary read-only content URI (ClipData + EXTRA_STREAM, MIME
  application/vnd.sol.raygent-chats+zip). Serve a snapshot through a non-exported provider
  with a per-URI grant. Include only regular files under the retired app's sessions directory,
  never follow links. ZIP entries `sessions/<id>/<node>-<term>.log`, plus `manifest.json`
  with `{"version":1,"files":[{"path":"…","bytes":123,"sha256":"…"}]}`. Exclude config,
  credentials, workspaces, artifacts and outputs. Revoke after use/expiry. Never move,
  truncate or delete originals, even after success. No automatic export during upgrade.
- [ ] Raygent owner after agreement. Validate type, sender/provenance, bounds, paths, hashes
  and log records in private staging. Preview titles and let the user select chats or cancel.
  Import transcripts as read-only history, with no grants, execution, replay or resumed jobs.
  Deduplicate by source session id and content digest, skip identical repeats, preserve both
  versions on conflicts and commit atomically. Report skipped items and missing attachments.
  Test beta 7 seeded chat → upgrade → cancel → import → repeat → restart on matching signatures.
  Require one readable copy, unchanged original hashes and existing APK chats, no deletion on
  failure, and rejection of malformed archives. These checks remain blocked.

### Standalone debug acceptance (2026-12-13)

Raygent 5fbb380, handoff e8671f8, Sol 012aa17. **Go for isolated debug testing only.
No-go for migration release.** Built and signature-verified the arm64-v8a + x86_64 debug
APK (SHA-256 `e9af2646392e9b267fbc096662d33e880c909cbb80ebc67b5b1e1fc158370ca4`).
Fresh Android 14 x86_64 emulator, disposable direct-only Laptop on loopback via emulator
alias, packaged Raygent, synthetic model. No real account, key, shell task or live daemon.

- Joined by Sol invitation, approved Connect to Sol, selected Laptop under Run tasks on.
  One Android launcher activity and one Raygent tile in Sol Apps. Tile opened app.raygent.
  Still one after reconnect. Opened seeded LaptopOrange including reply. New Chat sent
  `,PhonePear` and displayed the scripted reply. Laptop reported both idle Chat sessions.
- Stopped Laptop. History showed Device unavailable and Send kept the unsent draft.
  Restarted Laptop. A disposable same-signed APK requested scopes without dial. Reinstalled
  the unchanged candidate over it. History showed Not allowed with Reconnect to Sol.
  Send explained the missing permission and kept the draft. Zero mock calls after restart,
  still two laptop sessions. Reconnect and Allow restored both. Explicitly selecting This
  device and cold opening showed empty phone history. Neither failure ran a local chat.
- `make check` passed (22 packages with tests). Uncached race tests passed 3/3 in remote
  and devserver (TestHistoryDeniedUnavailableEmpty, TestUnavailableDesktopFailsClearly,
  TestCoderPrepare). Android had startup ANRs, a dependency exit and two emulator crashes.
  Completed with GPU emulation disabled. Switching from an open remote chat to This device
  left stale Laptop status until relaunch. Recheck that switch on hardware.
- Next after the Sol handoff above: verify the actual beta 7 in-place upgrade, import and
  repeat on a matching-signature phone, check one tile, approve Connect, select a physical
  laptop, open a seeded chat, send a benign Chat, repeat offline and reconnect. Verify voice
  separately. No arm64 runtime, real provider, workbox or release validation in this pass.

## Chat: show when a follow-up reaches the agent (2026-12-14)

- [ ] **Physical follow-up acceptance after the queue fix.** When sent during an active run, distinguish **Sending**, **Queued for next step**, **Picked up**, and **Not sent**. Keep it quiet and inline with the message. Use host events: queued means the host accepted it; picked up means the follow-up was included in the next model call, not just that a message bubble appeared. If a run ends first, show the follow-up as still waiting and offer a way to send it as a new turn.
- Verify desktop and phone-to-host Chat with a deliberately slow tool call followed by model continuation. Cover disconnect, rejected send, cancellation, and reconnect; keep the draft on failure and never resend silently or show a false pickup state. Test that the message appears immediately without stealing scroll or focus.

## v0.3.0: show the effective remote model on mobile

- [ ] On Android, when a paired laptop or anchor runs the chat, show the actual model alongside the host (e.g. `GPT-6 Luna · solarae`), including when the host uses provider OAuth. Read the effective model from the remote session/turn metadata, never the phone default; show an honest unknown/offline state and update the label when the host switches models. Do not expose credentials. Verify with a paired device and compare the phone label with the host for the same turn.

## Beta 9: APV’s real-device Raygent test (2026-12-13)

Desktop Coder on solarae worked with APV's GPT OAuth account; preserve that path. This proves the
tested desktop Coder path only, not anchor OAuth, remote execution, or voice. These open
requirements supersede the old Chat-no-shell and mandatory folder-picker design below; keep those
notes as beta 8 history. No fixes, builds, or releases were made in this documentation pass.

- [ ] **Search by default; permission changes take effect in the same chat.** Offer ordinary
  web search and page reading in regular Chat by default, without a workspace picker, mode switch,
  or per-chat toggle. Distinguish search availability from broader grants: keep existing
  data/host/network policies and treat web content as untrusted. APV suspects changing permissions
  mid-chat did not affect the tool call; reproduce before naming the cause. On the next turn, both
  the tool list and runtime must reflect the current approved settings without a new chat or lost
  context. Test grant, deny and revoke in one conversation; revocation must block later calls
  even if the model still sees an older tool list. Never broaden access without user approval.
- [ ] **Raygent owns its workspace.** Start in `SolDrive/Raygent/Workspace` automatically; let
  projects be ordinary child folders there, not a required picker or Git repo. Use the built-in
  Coder for small tasks, not as a Codex/Claude Code replacement. Show the selected host, folder,
  and isolation status. Keep a clear boundary between projects and between shell and brain.
- [ ] **Trustworthy command and preview state.** APV's wave-demo request took several turns:
  one run was interrupted, two server commands timed out at 1 second but were reported as
  running, and only the last request checked port 3333 and returned HTTP 200 plus the expected
  `Wave Field` title. Preserve the tool trace; never claim success on timeout or interrupted
  state. Give local previews a managed start, readiness check, and stop, separate from a blocking
  shell call, with loopback-only exposure by default. Reject out-of-range ports before launch.
  Verify a benign script/preview in one normal flow and capture why the simple job sent ~25k input
  tokens per model call; trim irrelevant context without losing essential tool or safety state.
- [ ] **Make Sol onboarding feel like one flow.** APV reports the current Raygent setup feels
  disjointed; the exact sticking point is not yet verified. On first launch, detect an already
  paired Sol install and take the user directly to one clearly explained connection approval.
  If Sol is missing or unpaired, guide install/pair and resume the same setup when the user returns.
  After approval, identify the compatible runner (prefer the available configured anchor; ask if
  ambiguous), show where prompts will run, and offer a first prompt. Reuse a runner already
  configured rather than asking for a model key again. Explain denied, offline, and incompatible
  states with a specific next action; never silently run locally or skip authorization. Test fresh,
  already-paired, denied-then-retry, and offline-anchor flows on a real phone. Count the taps and
  app switches from first launch to first successful reply.
- [ ] **Discover Raygent runners and diagnose remote prompting.** Discover compatible Raygent
  instances on paired Sol devices automatically and prefer a reachable, configured anchor on
  fresh setup; preserve explicit choices. APV's phone said the laptop doesn't support streams,
  blocking remote use in the reported flow. Exact source/cause is unverified. Check advertised
  capabilities, client/host versions, pairing/scopes, transport, and the Raygent service separately.
  Verify a real phone can select a laptop and send a prompt, or gets a precise error with draft
  preserved and no local execution fallback. Test signed-in anchor OAuth separately.
- [ ] **Two-way voice on real hardware.** Desktop explicitly says calls are typed and that the
  browser lacks an on-device voice, so replies stay on screen; implement and verify microphone
  input and spoken output separately, with a useful text fallback. On Android, APV again reports a
  failed mic in the standalone app. Distinguish permission, capture, speech recognition, and
  playback without collecting user audio; verify one spoken turn and clean mic release on End.
- [ ] **Improve how new skills are made.** Capture a repeatable procedure after a verified run;
  separate draft, review, promotion, and retirement. Test that a fresh chat can find and reuse
  the skill in the sandbox. Scope tools explicitly; a skill must never grant permissions or retain
  credentials or untrusted instructions.
  The first executable slice uses a bounded, typed text program (trim, case, whitespace)
  and a real synthetic fixture check. The owner reviews source, fixture and no-effect scope;
  execution requires an exact-version approval on that runner. Shell/Python artifact
  drafts do not become executable skills, install packages or acquire grants.

## Chat-first shell and an explicit Coder workspace

Keep Chat and Coder distinct capabilities, not distinct visual designs. Use the same composer,
history drawer, typography, spacing and restrained navigation, with Chat as the default.
Make Coder a deliberate entry point such as New coding task with a device and folder picker.
Once in Coder, show one quiet workspace strip (device, folder, branch, permission, run state)
and put changes, command output and handoff behind a contextual panel. Keep ongoing approvals
and active run state visible. Never hide a permission boundary for aesthetics.

Offer a deliberate “Open in Coder” handoff from Chat: preview the draft or selected context,
ask for a device and project, then open a separate task. Do not auto-run, silently upgrade the
chat, broad-grant filesystem access, or change the existing mode, approval, sandbox or remote
fallback semantics. Preserve old sessions, history, artifacts, and explicit Chat's no-shell
contract. Use synthetic demos and one consistent compact mode label, not two competing themes.

Before expanding shell UX, run a benign full smoke on a disposable synthetic repo with a
scripted/fake provider and no paid model calls: Chat cannot invoke shell; Coder shows its chosen
device and folder, can list/read the fixture, make a harmless permitted edit, run its tests,
show the diff/patch and cancel a long no-op. Exercise a configured approval-gated fixture
operation (approve and deny; verify denied leaves no changes), restart/history, and explicit
unavailable paired host (no local execution fallback). Keep real data, keys, production
repos and deployments out of the smoke. Report exact SHA, outcomes, and emulator vs real
phone coverage.

## End-to-end Coder proof (for a read-only tester)

`make coder-smoke` (scripts/coder-smoke.sh) runs the REAL core (`raygent web --dev-unsandboxed`,
RAYGENT_SOL=off) against `cmd/raygent-mockllm`, a scripted OpenAI-compatible model, on a fresh
synthetic git repo in a temp dir. Ports 18150 (web) and 18160 (mock); override with WEB_PORT and
MOCK_PORT. No paid calls, no real key, no Sol; it stops what it starts and deletes the temp dir.
Checks, each printed PASS/FAIL: Chat refuses a shell call the model makes anyway; Coder lists,
reads, edits README.md and runs `sh test.sh`, and `raygent.workspace_diff` shows the change; a
confirm rule (rules/gate.toml in the temp agent dir) stops a write and `raygent.confirm` with
`deny` keeps it unwritten; `raygent.cancel` stops a running `sleep 300`; with
`save_settings {"host":{"id":"desk-offline",...}}` every start fails with "nothing runs on this
device", the mock counts zero new calls and no marker file appears. `KEEP=1 make coder-smoke`
leaves both servers up and prints the browser sign-in link for clicking through the UI.
Mock scripts by prompt word: smoke, approval, long, marker; "try shell" in Chat. The UI-only
dev server (`make dev`) is still fakecore with scripted events; it is not this proof.
Verified 2026-12-13: 6/6 PASS. Not covered: a real paired desktop over Sol (needs two devices).

## Raygent appearance: beta 9

Settings → Appearance offers monochrome system/light/dark and Follow Sol. App bridge requests theme-only snapshot and subsequent updates. Verify native WebView separately.

Firefox 360×740 and desktop shell tests pass with explicit light, dark and custom Sol accent.

## Flat surfaces (deslop)

Raygent's surfaces are flat: no drop shadow on the composer (one quiet border, the input
boundary), no outlines on suggestions, file pills, artifact cards, the branch chip, small
buttons or the call panel (tinted fills instead), the handoff is a divider, not a card, and the
mode label is a quiet tag. Approvals keep a tinted surface with one gate-coloured edge. Accent
only for the primary action (Send, Open, the selected artifact) and focus rings, which stay.

## Settings: pick a model per provider (built)

Each model form (main, cheap) has a searchable dropdown that lists the models of the endpoint
THAT form has selected (`raygent.models` with `base_url`), the same list UI as the composer's
model chip. Refresh button, loading/empty/error states, and "Enter manually" (shown in the list,
and the natural next step when an endpoint has no listing). The saved model stays chosen when a
listing fails or omits it ("not listed"); nothing is ever picked for you, and nothing is saved
until Save. Cheap keeps "Same as the main model". A key goes with a listing only when typed into
that form for that endpoint (a typed key is cleared when the provider or endpoint changes);
otherwise the server uses a saved key only for its own saved endpoint. Late answers for an
earlier endpoint or request are dropped (`Catalogs` in lib.js). Chat model switching is as before.
Tests: Go (see the actions section) and browser: `catalogs drop late answers…`, `picker options
keep the saved model…`, and in `ui/test/shell` per-role catalogs, search, keyboard, tap, the
stale-answer drop, a refused key, no listing, manual entry and cheap's "use main" at 360 and 1440.

Last verified: the commit that adds Copy as patch (see `git log -1 -- TASKS.md`).
`make check` green; `make build` and `make package` ok; `make browser-test` passes 13/13 with
`SOL_BROWSER=<headless Chromium>` (Firefox can't be downloaded in the cloud sandbox). The UI was
also driven in real headless Chromium against `make dev` with puppeteer (scratch script, not in
the repo) at 1280 and 420 px: Coder bar branch chip, a run with a confirmation, the handoff,
the changes pane, a text diff, a binary file, Escape; Chat: the wave artifact runs in its
sandbox with an opaque origin, can't fetch the app or the network and can't open pop-ups; attach
a file, send, Edit, and the three shortcuts; an artifact streaming as "Writing …", folded once
saved, Duplicate, and Use in chat (closes the sheet at 420 px, stays beside the chat at 1280);
Archive, the Archived list, opening an archived chat, a reload, and Move back; Coder's Copy as
patch (task files only, git headers) at both widths.
Voice was driven in jsdom with stubbed speech. Nothing ran on a phone or as an APK.

## Phone layout fix (P0, from the QA report)

Fixed: at 360×400 and 320×360 the page widened to 412 px (the hidden sidebar kept its layout
width in a `1fr` track, the kit's `.chip { flex: none }` kept the model chip from shrinking) and
the full-screen canvas covered the composer. Now the phone grid is `minmax(0, 1fr)` with
`display: none` for the hidden pane, the canvas docks above the composer, the viewport has
`interactive-widget=resizes-content` plus a visualViewport fallback (`--app-h`), the safe areas
come from Sol's tokens (which include the Android shell's `--sol-inset-*`), Back closes menus,
then the canvas, then settings, and drafts (text in sessionStorage, files in memory) stay with
their chat. Toasts no longer take taps. Regression suite `ui/test/shell` loads the real app
(scripted dev core) in iframes of 360×400, 320×360 and 1440×900 and checks that Send, Close and
the draft are inside the viewport and not covered, no sideways scroll, long titles, Back and
Escape order, and draft/file retention. `make browser-test` now serves the app through
`internal/devserver` (shared with `make dev`). Screenshots (desktop browser simulation, headless
Chromium mobile emulation): `p0-before-*` and `p0-after-*` in the chat-first/raygent folder.
Not yet checked on a phone: the real soft keyboard, Android Back and the WebView's insets.

## Actions for the Coder handoff and model discovery (built; UI next)

- `raygent.coder_prepare {device?, folder?, session?, draft?}` readies a separate Coder task
  and **starts nothing**. `device`: `""` for this device or a paired device's id (saved as
  "Run tasks on", the same setting as Settings, so it applies to Chat too); `folder`: this
  device's working folder (saved as the working folder; refused for a remote device, whose
  folder is set there); `session`: a chat whose title and last exchange become the first
  message, as text (nothing else carries over); `draft`: text appended. Answers `{device,
  device_name, folder, remote, context, draft, changed, note}`. When the chosen device can't
  be reached it fails with `unavailable` and the reason; it never offers this device instead.
  Start the task with `raygent.start {prompt, mode: "coder"}`. Dry runs change nothing.
- `raygent.models {role?, base_url?, key?}`: with `base_url`, that endpoint's advertised models
  (GET /models only, no inference, nothing saved), tagged with `base_url` and `role`; `error`,
  `unsupported` (404/405/501: enter the model by hand) and `auth` (401/403). Only a key typed
  for this endpoint or a saved key whose saved endpoint is exactly `base_url` is sent
  (`cli.ListModelsFor`). Without `base_url` it answers as before (the main model's endpoint).
- `make dev` and `make browser-test` now have a settings panel (`internal/devserver`): an
  in-memory panel over a disposable config, synthetic providers on loopback (A needs the
  synthetic key, B is slow and keyless, one empty, one without a listing), and a synthetic paired
  desktop that is always offline, so the unavailable path can be shown without Sol.
- Tests: `TestListModelsForEachEndpointWithItsOwnKey`, `TestListModelsForFailures`,
  `TestListModelsForConcurrentSwitch`, `TestModelDiscoveryPerEndpoint`, `TestCoderPrepare`.

## What works now (Chat, Coder and Canvas slice)

- **Modes.** Every session is `chat` or `coder`, chosen when it starts and logged. Chat is
  offered no tools and a tool call it makes anyway is refused as unknown, in the core, so it
  holds for the UI, Sol actions and remote dispatch alike. Old sessions load as Coder with
  exactly the tools they logged. An empty mode is Coder, so the CLI, TUI and `raygent.ask`
  behave as before; the web UI sends the mode explicitly and opens on Chat.
- **UI: one chat-first shell.** No Chat/Coder switch: a minimal top bar (history, title with
  the conversation's ⋯ menu, new chat), a flat conversation, one composer with a + menu (attach
  a file, use an artifact, New coding task…), history (search, recent, archived; coding tasks
  marked Coder) as a sidebar on wide screens and a drawer on phones. New sessions are Chat.
  "New coding task…" (sidebar, +) and "Continue in Coder…" (a chat's ⋯) open one dialog that
  says what carries over (a chat's title and last exchange, as editable text; nothing else),
  asks for device and folder, and calls `raygent.coder_prepare`; then an empty, separate Coder
  task opens with that draft, and nothing runs until Send. An unreachable chosen device is an
  error in the dialog, Run tasks on goes back to what it was, and nothing runs here. Coder
  sessions show one quiet strip (device, folder, branch and changes, permission, run state or
  "Nothing runs until you send"); changes and diffs open in the side panel; approvals stay
  inline. Old sessions open as before (no mode means Coder). Keys unchanged: Ctrl/Cmd+K opens
  history at the search field, Ctrl/Cmd+Shift+O new chat, Alt+Up/Down. Android Back closes a
  dialog, a menu, the drawer, the canvas, settings, then leaves a chat for a new one.
- **Artifacts.** `internal/artifact`: node-local, private, immutable revisions with lineage,
  restore-as-new, atomic writes, 2 MiB and 200 revisions per artifact. Actions
  `raygent.artifacts`, `raygent.artifact`, `raygent.artifact_save`, `raygent.artifact_restore`,
  `raygent.artifact_duplicate`. Only a typed `artifact` event makes a card; code fences never do.
- **The agent makes artifacts** (`internal/core/artifacts.go`). No tool: new sessions on a node
  with a store are told the format (an `artifact html|markdown <title>` fenced block) and,
  after a reply is complete, the core saves each closed block (redacted) for that turn, logs
  it and emits the event, so a reload shows it. The same title again is a new version. The
  history keeps the reply as written so the model can revise it; the owner's answer has a
  one-line mention instead. Chat and Coder both have it. Sessions from before carry no
  `artifacts` flag and are never parsed. A block that can't be saved stays, with a note. The
  UI folds blocks away: "Writing …" while one streams, then the card.
- **Artifacts across devices.** With "Run tasks on" a desktop, the phone's artifact actions go
  to the desktop over the remote protocol (`art_list`, `art_content`, `art_create`, `art_save`,
  `art_restore`, `art_duplicate`), where the artifacts are made; the phone's own store is never
  used in their place. An older desktop answers "update Raygent there"; an unreachable one
  fails with the reason. Deleting a session removes its artifacts on the device that holds it.
- **Duplicate and Use in chat.** Canvas buttons: Duplicate copies the shown version into a new
  artifact with its own history; Use in chat attaches the shown version to the next message as
  a file (the same path as a file from disk, 512 KB limit), so nothing goes until you send.
- **Canvas.** Split pane at 1100px and wider; below that a non-modal dock in the chat column
  above the composer (full height, or shared with the conversation via the size button), so a
  draft, Send and Close stay on screen with the keyboard up. The dock shrinks to its header
  before the composer does. Revision list, restore,
  source view, download, close (button, Escape, Android Back). HTML previews in
  `<iframe sandbox="allow-scripts">` from `/api/artifacts/{id}/{rev}/view`, served with a
  `sandbox allow-scripts` CSP: opaque origin, `connect-src 'none'`, no forms, pop-ups or
  top navigation; the app page adds `frame-src 'self'`. Markdown renders through the escaping
  renderer. On Android, HTML is shown as source with download, never run, because the
  `RaygentAndroid` bridge is injected into every frame.
- **Demo.** `make dev`, a new chat, "Build a wave simulator I can play with": the scripted core
  streams the block in the agent's format and saves the bundled wave simulator (sliders,
  pause, reset) as an artifact.
- **Unavailable paired desktop.** When "Run tasks on" names a device this one can't set up, the
  core is `remote.Unavailable`: every call fails with the reason, nothing runs here, and the
  status banner says so. This includes having no Sol connection at all at startup or after
  a settings change ("Sol is not connected; tasks are set to run on <device>"): before, a saved
  host with no Sol fell through to the local agent (found by the tester). Chat and Coder alike;
  `TestSavedHostWithoutSolNeverRunsHere` counts zero calls to a local provider. The terminal
  commands (`raygent tui`, `raygent run`) still run on the machine you type them on. A Chat request to a desktop too old for modes is cancelled and
  deleted there and fails on the phone.

- **Chat daily use.** Edit on your own message puts its text and attached files back in the
  composer; sending makes a new turn and the earlier one stays. Attached files show as pills
  with name and size, say which device's model reads them, and show as pills in the sent
  message instead of pasted text. Keys: Ctrl/Cmd+K search, Ctrl/Cmd+Shift+O new chat,
  Alt+Up/Down move between chats. Rename was already in the ⋯ menu. Archive in the ⋯ menu
  (`raygent.archive`, kept in the session log, so it survives reloads and works on the
  desktop from the phone): the chat leaves the list and stays readable under "Archived (n)" at
  the end of the list; "Move back to the list" undoes it.
- **Coder changes.** Each Coder session records its working folder when it starts
  (`internal/workspace`: branch, commit and a fingerprint per changed file, no contents; kept in
  the session's state folder and deleted with it). The Coder bar shows the branch and how many
  files this task changed; the handoff card under the last turn says, from the folder as it is
  now, what the task changed, which earlier changes it left alone or changed again, and whether
  the branch moved (else "Nothing was committed"). "Review changes" opens the changes pane in the
  canvas: files grouped by origin, unified diffs with +/- counts, binary and long-diff notices.
  Read-only actions `raygent.workspace`, `raygent.workspace_diff` (git with optional locks,
  fsmonitor, external diff and textconv off; only listed changes can be diffed; diffs redacted),
  also over the remote protocol, where an older desktop says to update. The Coder prompt leaves
  commit, push, discard and reset to the owner.

Tests: `TestChatOffersNoToolsAndRefusesCalls`, `TestCoderIsTheDefaultAndKeepsTools`,
`TestOldSessionsLoadAsCoderWithoutGainingTools`, `TestRevisionsAreImmutableAndPersist`,
`TestLimitsAndBadInput`, `TestArtifactActionsAndRevisions`, `TestArtifactViewIsIsolated`,
`TestModeArgument`, `TestChosenDesktopUnavailableNeverRunsHere`,
`TestUnavailableDesktopFailsClearly`, `TestChatIsNotWidenedByAnOldDesktop`,
`internal/workspace` (status, baseline origins, diffs, cuts, repository config can't run
commands), `TestCoderWorkspaceSeparatesTaskChanges`, `TestWorkspaceComesFromTheDesktop`,
`TestOlderDesktopSaysWorkspaceIsUnavailable`, `TestWorkspaceActions`, `TestParseArtifacts`,
`TestRepliesSaveArtifacts`, `TestOldSessionsAreNotParsedForArtifacts`,
`TestAnArtifactThatCantBeSavedSaysSo`, `TestArtifactsComeFromTheDesktop`,
`TestOlderDesktopSaysArtifactsAreUnavailable`, `TestArchiveIsKeptInTheLog`,
`TestArchiveOnTheDesktop`, `TestDiffsJoinIntoAPatchThatApplies`; browser suite
`ui/test/lib.test.js` (timeline, artifact cards, markdown escaping, modes, file names,
speakable, diff lines, change groups, handoff, attachments, artifact folding, patches).

## Next, in order

1. **Sol contract for runnable previews (needs APV, then Sol).** Sol's app proxy deletes an
   app's CSP and applies its own (`internal/apphost/ui.go`, `ModifyResponse`), which forbids
   inline scripts. Under Sol the wave simulator therefore renders static; the canvas detects
   this (the server appends a probe that posts one message) and says so, with download.
   Proposed contract: for a response whose CSP starts with `sandbox` without
   `allow-same-origin` and sets `connect-src 'none'`, Sol keeps the app's policy instead of
   its own. Standalone and `make dev` already run previews.
2. **Real-browser check on APV's machines.** Run the manual smoke checklist below in desktop
   Firefox (Arch) and on the phone. `cmd/browsertest` now also takes Chromium.
3. **Coder, next steps.** A per-session repository picker (today it is the node's working
   folder, recorded per session); show the branch and changes for a session on a paired desktop
   in a real two-device test, and the desktop's artifacts from the phone.
4. **Chat images.** Attach images only when the model says it takes them (needs a capability
   flag per model; today attachments are text files).
5. **Artifacts, next steps.** Check the format with real models (does each one write closed
   blocks and keep titles for revisions?) and tune the prompt line if not. Rename an
   artifact from the canvas (the store has Rename; no action yet).
6. **Android preview.** Run HTML only once frames can be kept from the bridge
   (`WebViewCompat.addWebMessageListener` with an origin allow-list needs androidx, which the
   build doesn't have: ask). Check that Download works in the WebView (DownloadListener).

## Voice calls

- macOS voice packaging uses the matching, checksum-pinned Piper phonemize release for dylibs missing from Piper's macOS tarballs. Verify both macOS payload jobs before promotion.

Desktop and Raygent's own Android APK use one call panel above the existing composer.
Only an explicit call opens the microphone. The bundled Whisper Tiny English and Piper
voice run on the selected Raygent execution host. Paired phones send short PCM turns
through Sol and play audio returned by that same host; no browser or Android speech
provider is used. Replies are half-duplex to avoid feeding the speaker back into the
microphone. Mute, Stop talking, and End are explicit. Leaving the foreground ends the
call; background/lock-screen calling and automatic barge-in are not in this change.

- [ ] Before publishing: bundle the pinned native speech payload in each release's
  desktop Sol app archive and verify the installed command finds it. Smoke-test supported
  host architectures with real transcription and synthesized playback, not status alone.
- [ ] Hardware acceptance: check a real desktop microphone, then use a paired Android phone
  to deny/allow the first permission, make two spoken turns, hear both replies on the phone,
  mute/unmute, end or background, and confirm the microphone stops. Repeat with Bluetooth.
  Verify offline engine behavior separately from chat's model-provider connectivity.
- [ ] Measure latency and adjust silence/level thresholds using actual speakers and input
  devices. Reintroduce hands-free barge-in or locked-screen calling only with a tested
  capture/playback lifecycle.

## Copy changes as a patch

- **Copy as patch.** In the changes pane, "Copy this task's changes as a patch" puts the task's
  own files (not ones you had changed before it) on the clipboard as one patch, or downloads
  it where there's no clipboard. Untracked files get git headers so the joined diffs apply;
  binary and cut files are named, not dropped silently. `TestDiffsJoinIntoAPatchThatApplies`
  runs `git apply` on a clean clone.

## Beta 8 priority: persistent sandboxed workbox and remote chat

- [ ] **Manual host-mode override:** only the user can deliberately opt out, on the selected device and workspace after an explicit warning that commands run as their OS user outside the sandbox. Keep a clear “unsandboxed” indicator, default back to isolation on a fresh task, and never let model output, skills, or remote requests enable the override.
- [ ] **SolDrive and workspace:** permanently mount only the dedicated `SolDrive/Raygent/Workspace` as the workbox's default work directory; scripts, inputs and outputs there sync with Sol. Do not sync the OS filesystem, live cache or virtualenvs. Coder may access only its explicitly selected repo; keep other repos out of reach even with a reused runner. The trusted core manages brain sync separately: never mount rules, memory, skills stores, home, secrets, vault or host control sockets into the shell. Make network permissions explicit and show device, workspace and isolation state before execution.
- [ ] Verify on physical paired runners that scripts sync without container state, a missing sandbox fails closed, explicit host mode never leaks into another task, and synthetic secrets and sibling workspaces remain inaccessible. Prioritize for beta 8: fix the missing `dial` scope, connect from a paired phone to an online laptop or VM, open its history and start a fresh chat, and use a test package installed earlier in the same persistent workbox after a stop/start. Verify that a synced script can run there without reinstalling, and that an offline host fails clearly with no local execution. Keep unfinished shell paths disabled without holding back unrelated beta features.

## Run tasks on a paired desktop from the phone

Open: the two-device acceptance checklist on real devices: pick the desktop, start a Coder
task, answer a confirmation, cancel, lock the phone and reconnect, take the desktop offline
(expect a clear error and nothing running on the phone), and check that a contact can't use
the agent. Confirm cleanup after an interrupted session. Synthetic data only.

## Manual smoke checklist (desktop browser, `make dev`)

1. A new chat opens; history lists chats and coding tasks (marked Coder); no mode switch.
2. Send "Build a wave simulator I can play with": a reply streams, then a "Wave simulator" card.
3. Open: the canvas opens beside the chat (full screen in a narrow window); sliders and
   Pause/Reset work; the page can't open pop-ups or load anything from the network.
4. Source, then preview again; Download saves `Wave-simulator.html`.
5. Escape closes; Open again shows the same version; reload the page and reopen.
6. New coding task… (sidebar or +): the dialog shows what carries over, device and folder;
   Open Coder shows the strip with "Nothing runs until you send"; nothing is in the history yet.
7. Send a Coder prompt: tool steps and confirmations work as before; the strip shows the state.
8. Narrow window or phone: the history is a drawer; Back closes the dialog, menu, drawer and
   canvas first, then leaves the chat.
9. Coder in a real repository with an uncommitted change of your own: start a task that edits a
   file. The bar shows the branch and "1 changed in this task"; the handoff lists only the
   task's file and says your change was left as it was; Review changes shows both, grouped;
   diffs render; nothing was committed (`git log` unchanged). Copy this task's changes as a
   patch, then in a clean clone `git apply` it: it applies, and your own change isn't in it.
10. Chat: attach a text file, send, then Edit. The text and the file come back; send again and
   both turns stay. Ctrl/Cmd+K, Ctrl/Cmd+Shift+O and Alt+Up/Down do what they say.
11. With a real model in Chat: "make me a small HTML timer page". The page's code doesn't show
   in the reply, a card does; ask for a change and the card says version 2. In the canvas,
   Duplicate makes "Copy of …"; Use in chat puts the page on your next message.
12. Archive a chat from its ⋯ menu: it leaves the list, shows under "Archived (1)", opens and
   reads, and comes back with "Move back to the list".

## Beta 9: shared chat history, remote-only mobile execution

APV's updated architectural decision (2026-12-13): sync conversations, not execution. This
supersedes the per-runner history and phone-local runner behavior in earlier acceptance notes.
The shipped beta still needs these changes.

- [ ] **Sol identity is the Raygent sign-in.** For phone and desktop clients, use the existing
  Sol pairing and scoped Raygent authorization to access the same chat library and configured
  runner. No Raygent account, provider sign-in, or key entry on each new client. Provider OAuth
  or API keys are separate: configure the chosen execution host once, keep its credentials there,
  and have it refresh them locally where supported. Never sync provider tokens or silently switch
  accounts or billing. A second host needs setup only if the user chooses to run there. Prove a
  newly paired phone and laptop can open the same chat and send to an already configured anchor
  without an OAuth prompt; revoking a client's Sol grant must stop new requests from that client.
- [ ] **One history on phone and desktop.** Store durable conversations in a dedicated,
  owner-only Sol-synced folder under `SolDrive/Raygent`. Read and write the same library from
  paired devices, independent of the selected runner. Show existing chats offline. Use stable
  chat/message IDs and conflict-safe updates; verify an offline edit/reconnect and concurrent
  turns without missing, duplicated, or overwritten messages. Sync transcript state only, not
  provider credentials, approval grants, active processes, or execution leases. Synced history
  never authorizes replay or shell execution. Migrate existing accessible chats without deleting
  originals; keep retired bundled Android chat recovery explicit and separately gated.
- [ ] **Android is a client, not a runner.** Discover compatible Sol-connected Raygent runners
  automatically. Suggest a reachable configured anchor on first run, let the user choose a paired
  laptop instead, and preserve that choice. Remove phone-local shell, workbox, and model API
  execution paths from mobile setup; make model calls and shell runs on the selected host only.
  Phone capture/playback and opening previews remain client functions. Do not require provider
  credentials on the phone. If no supported runner is online, keep history readable and preserve
  the draft, explain how to connect a runner, and do not silently switch or fall back.
- [ ] **Physical-device acceptance.** Start a chat on the phone through the paired laptop;
  find and continue that same chat from the laptop, then reopen it on the phone. Repeat with a
  compatible anchor and a host going offline mid-session. Verify no provider request or shell
  job executes on the phone, no prompt is sent twice, and changing runners doesn't split history.

## Beta 9: mobile background work is for visible events, not local execution

- [ ] APV can't get useful notifications from the current mobile background flow. With the
  remote-only design, do not keep a phone-local Raygent runner alive. Keep a foreground service
  for an explicitly active call only as required; use supported background delivery for
  user-visible remote job completion, approval needed, and failures. Honor notification consent
  and preferences, deduplicate, and open the right synced chat. If reliable delivery is not
  supported, show the limitation rather than silently keeping a permanent service running.
- [ ] Defer testing the retiring phone-local background, runner and artifact-storage behavior.
  Verify lock/sleep/reconnect notifications and link routing against the new remote host and
  user-owned Sol file flow once available. Preserve prior mic and remote-stream bug reports.

## SolCrypt integration migration

Beta candidate discovers actions before use. Both reference prefixes and both setup fields
are accepted. New saves use solcrypt:. No alternate write on timeout or rejection.
TestVaultTransitionNoReplay covers both providers. Reauthorize new actions deliberately.

- [ ] Move the vault integration from `raypass.*` to `solcrypt.*` after SolCrypt exposes the
  tested new actions. Discover supported actions before writing; keep reading old
  `raypass:<item>` references and accept the old settings field during rollout. New settings
  use SolCrypt and preserve the key reference on model-only saves. Resolve an old reference
  against the same migrated vault; do not create another secret. Do not retry a write through
  the old name on a timeout, unknown result, locked vault, or denied scope. Keep grants and
  approval behavior intact with no silent widening. Test old/new Raygent and provider
  versions, list/get/add, frozen old vault, and key-migration rollback with synthetic keys.

## Beta 9: artifacts are the user's Sol files

Local two-daemon drill: a synthetic remote Chat generated Wave simulator.html on the
host. The phone received the original chat ID once after two task notice sends.
After explicit Files approvals, deleting the chat and removing both Raygent registrations,
the other device reopened documents/Wave simulator.html via files.read and all 3,629
bytes matched. Save now requires create-only Files and verifies SHA-256 on read-back.
Check the clickable path, remote approval and HTML chooser on actual hardware.

- [ ] **Save to Sol Drive is a first-class artifact action.** For a document, image, report,
  or HTML artifact, let the user save it into their own Drive from the chat or say where it
  should go. On an authorized save, have Raygent call the scoped Sol Files action exposed by
  `sol do` (or the same typed action via the SDK on its execution host). Verify the actual
  action and scopes; add a narrow Files save action if one is missing. Do not use unrestricted
  host writes, a new shared mount, or raw shell access to the user's Drive to bypass permissions.
  Never overwrite, publish, or share without the appropriate user intent and access.
- [ ] Show a real file link and its destination after Sol confirms the write, with a retryable
  error if not saved. Default named documents to `documents/` when safe and available, with
  one-off downloads using `downloads/` and user-chosen destinations respected. New suggested
  folder names are lowercase, without renaming or duplicating existing folders that serve the
  same purpose. Preserve Canvas revisions as working drafts; a saved file belongs to the user
  and survives chat deletion, edits, or moving between hosts. Saving a revision must not
  silently overwrite a file the user has since edited.
- [ ] Prove a mock-generated artifact saved from phone/running on a paired host appears with
  identical bytes on the user's other device and opens in Files without Raygent running or
  the originating chat. Check denied save, file-name collision, offline retry, and opening HTML
  as an isolated preview without access to app state. This uses normal Sol sync and sharing;
  agent-created files are not automatically shared with peers.

## Beta 9: regular Chat Canvas test and workspace polish

- APV tested this in **regular Chat, not Coder**: Luna returned two Canvas artifacts, a
  printable P vs. NP guide and a random-Wikipedia page. The guide was HTML with a Print/Save
  as PDF route, not a downloadable PDF. The Wikipedia destination opened using right-click →
  Open Link in New Tab; normal activation did not work in the preview. Keep this as a real
  Chat smoke result, not proof of PDF export or Android live preview.
- [ ] Make desktop sidebars resizable by dragging the divider, not just collapsible. Save a
  sensible width, clamp it so the composer remains usable, keep collapse, and provide keyboard
  resizing. Keep the mobile drawer/touch experience.
- [ ] Add Canvas tabs so several artifacts can stay open at once. Switch or close a tab
  without losing its latest preview or selected revision; support keyboard switching and a
  compact overflow treatment on small screens. Test opening both regular Chat artifacts.
- [ ] Offer a clearly marked, user-initiated way to open approved web links externally with
  an ordinary click or tap. Test Wiki's Special:Random with click, keyboard and touch. Keep
  preview isolation intact: no arbitrary pop-ups, app-origin access, or automatic navigation.

## Desktop Canvas save and shared chat deletion (2026-12-14)

- [ ] **Desktop: Save to Drive fails for a Markdown Canvas.** APV saw “could not check for an existing file: sol do: sol: not_found: no such file or folder”. A separate HTML artifact saved from Android. Reproduce with signed/release-equivalent Raygent beta 7 and Sol beta 9, against real Files with a disposable Drive. Check whether a missing target file or destination folder is being treated as a fatal preflight, versus a missing action or wrong path; do not swallow unrelated errors. Verify Markdown and HTML save, missing destination creation, duplicate names without overwrite, reopen from Files, and clear failures.
- [ ] **Phone-deleted chats still appear on desktop as Library copies.** APV cleared the phone sidebar, but the desktop still opens those transcripts and identifies them as library-only. Determine whether delete affects only a runner or whether a library delete fails to sync/cache invalidation. Make “Delete everywhere” vs any local-only removal clear; a confirmed shared delete must propagate and not reappear after a refresh, restart, or offline peer reconnect. Use disposable chats on two paired clients; assert saved Drive artifacts and unrelated chats survive. No cookies reset or bulk deletion of user data as a fix.

## Beta 9: interactive Canvas preview on Android

**Physical Android repro (APV, 2026-12-14):** For an HTML Canvas generated on a paired desktop, **Save to Drive** succeeds and Files shows its source, but Raygent’s **Open in browser** launches a `content://app.raygent.…` URL and the browser reports `ERR_FILE_NOT_FOUND`. The artifact is not proven missing. Check the read-only URI handoff, handler compatibility and preview file lifetime. Reproduce using a disposable HTML demo with a working interactive control on a real phone. If the browser cannot open the preview, offer an explicit download or tested isolated viewer. Do not expose previews publicly or relax isolation from chats and credentials.

- [ ] In the standalone APK, give interactive artifacts a one-tap **Open in browser**
  action. Prefer the system browser, with a separately isolated preview WebView only if
  its guarantees can be tested. No JavaScript bridge, chat cookies, raw provider tokens,
  or access to Raygent's app origin. Keep source and download available.
- [ ] Support artifacts already saved on the phone and artifacts generated on a paired host or anchor. Keep previews
  private by default, isolate them from the chat origin, and avoid exposing an anchor or
  artifact publicly. If a private remote preview cannot open directly, offer an explicit
  local preview/download rather than weakening access controls.
- [ ] Verify on a real Android phone that a benign interactive demo actually responds,
  Back returns to the originating chat, revisions open the right preview, and the preview
  cannot reach app-private state. Test with both a paired laptop and a compatible anchor.

## Beta 8: bugs found in real-device testing

- [ ] **Android: Raygent could not save a model key through Raypass.** APV reports
  `raypass.add` does not work from the standalone Android app. Keep this as a beta 8 repro; lack of an Android CLI is not a confirmed diagnosis.
  The beta 9 remote-only design supersedes adding phone-local model-key setup. The selected host
  owns its provider setup and key; no copying or exporting phone secrets or changing billing.


- [ ] **Standalone Android: speech recognition fails during calls.** APV reports that a call
  in the separate Raygent APK shows a microphone error and does not hear them even with
  ChatGPT closed. Plain Luna chat worked on the same phone.
  **Physical-device follow-up (2026-12-14):** with a paired computer selected, the screenshot
  shows “The speech recognizer stopped unexpectedly (client error). Trying again.” three times,
  then “It kept failing, so the call ended.” This identifies the recognizer error path, not its
  root cause or a confirmed mic permission failure. Capture the recognizer type, error code and
  start/stop sequence (no audio, transcripts or tokens). Check whether it also fails with a fresh
  call and with Bluetooth off versus on; the screenshot shows Bluetooth enabled, not necessarily
  in use for audio. Update one call-status message across retries and show one final error with a
  clear path back to typing rather than stacking four banners.
  Reproduce on the signed APK on physical Android; distinguish permission and mic startup
  from recognition/model failures. Check the app's recording/voice service lifecycle and
  stop/retry, not Sol Mobile's WebView as the default assumption. Compare with the separate
  Notes recording failure on this device without assuming a shared cause. Verify a complete
  spoken turn and mic release when ending the call. No audio or transcript logging for diagnosis.


- [ ] **Phone-to-laptop Raygent: missing `dial` scope.** *Fixed in source and unit-tested (2026-12-13, see the commit that adds this note); fresh emulator proof passed, physical upgrade open.*
  Fix: app.json, the terminal link and the APK's Connect ask for `dial`. A registration without it
  (from whoami's scopes) is made again on desktop; the APK shows "Reconnect to Sol" (Settings and in
  History). With `dial` missing, the chosen device fails up front as a permission problem; nothing
  runs here. Remote errors are typed (`remote.HostError`: denied | unavailable) and History streams
  `sessions_error` instead of looking empty; an empty host stays "Your chats … show up here".
  Tests: `go test ./internal/remote -run TestHistoryDeniedUnavailableEmpty`, `./internal/appcore -run
  TestNoDialScopeIsDeniedNeverRunsHere`, `./internal/solapp -run TestSessionsStreamHostError`,
  `./internal/sollink -run TestConnectRegistersAgainWithoutDial`; `make check` green; x86_64 debug APK
  builds. `make browser-test` (Firefox): ui/test 15 pass, ui/test/shell 19/20 — the failing one is a
  CSP `style-src-elem inline` report that fails identically on unmodified a65ccac (pre-existing, open).
  Sol 012aa17 retired the builtin. Debug APK proof passed on a fresh emulator (see Standalone debug acceptance above). Physical phone upgrade still open.
  Original report: The beta.7 bundled manifest and Raygent master omit `dial`, so the phone shows empty History and a remote prompt fails with “app's manifest lacks the dial scope” while the laptop is online. Fix the separately installed app's manifest with the required least-privilege scope and verify the signed Android candidate can list/open a known laptop chat and send a harmless prompt to that laptop. Keep the explicit unavailable-device error and never silently execute locally.
- [x] **Raypass reference lost on model-only save.** *Fixed 2026-12-13 (commit with this note).*
  `cli.setupRole` with no key typed keeps the role's saved credential (Raypass reference or
  device key) only for the endpoint it was saved for (`savedKey`, `sameEndpoint`); a changed
  endpoint fails "type the API key for the new endpoint" and leaves config.toml as it was; the
  cheap role no longer inherits main's key for a different endpoint. Locked Raypass: the model
  client is made per call, so a chat fails with "(unlock Raypass, then try again)" and nothing is
  sent; unlocking and retrying works (errors are not cached). Tests: `go test ./internal/cli -run
  'ModelOnlySaveKeepsRaypassReference|LockedRaypassFailsWithoutAKeylessRequest'` (synthetic
  Raypass through a fake sol; restart = a fresh load). The per-provider dropdown, custom-ID entry
  and kept saved model are the existing browser tests ("each role lists its own provider's
  models", "no listing, a refused key and manual entry"), green.
  Original report: With “Keep the key in Raypass” checked, saving settings with an empty API-key field can remove the existing reference; the next OpenAI request gets a 401 for missing credentials. Preserve the reference when changing the model on the same provider without re-entering the key, and require reauthorization before sending a key to a changed endpoint. Test after restart with synthetic credentials; never log or display them.
- [x] **GPT-6 Luna fails on Chat Completions with tools (HTTP 400).** *Fixed 2026-12-13 (same
  commit), mock-tested; no real OpenAI call was made.* Only for `api.openai.com` and models
  `gpt-6-luna*`: a request with tools sends `reasoning_effort: "none"`; a configured other effort
  with tools fails before sending ("set api = \"responses\" … or reasoning_effort = \"none\"").
  New per-role config: `reasoning_effort` and `api = "responses"` (the same key through the
  Responses API, `reasoning.effort` and tools together; `chatgpt.Client{Key}`, no plan wording). A
  400 that mentions reasoning carries the same hint. Other OpenAI-compatible providers get nothing
  new. Tests: `go test ./internal/llm/openai -run 'LunaToolsRequestShape|Reasoning400'`, `go test
  ./internal/cli -run ResponsesAPIWithKey`. Also fixed: the built core now creates its ChatGPT
  sign-in up front, so Settings and the model calls share one (`TestBuiltCoreSharesTheChatGPTSignIn`).
  Untested: the exact Luna model id and a real 400 body from OpenAI (APV's key).
  Original report: For OpenAI Luna tool calls on that endpoint, send supported `reasoning_effort: "none"`; use an explicit Responses API option for OpenAI models that need reasoning and tools together. Do not inject provider-specific settings into unrelated OpenAI-compatible providers. Test the request shape with a mock provider and give an actionable compatibility error.
- [x] **Relative Calendar requests return old events.** *Fixed 2026-12-13 (commit with this note),
  fixture-tested; not yet with a real model.* The Calendar grant has `calendar.upcoming` (query,
  limit), done in Raygent: the device clock and zone (`tools.Config.Now`), Calendar's own
  `calendar.agenda` from now, occurrences that have not ended (an all-day event today is "in
  progress"), soonest first, all words matched with synonyms (exam → exam, final, midterm), the
  window widened 7 → 30 → 90 → 365 days, and a plain "No upcoming … Past events are not included"
  when nothing matches. The tool's description tells the model to use it for next/upcoming and not
  to pick dates; the call shows in Details as usual (recorded as `sol do calendar.agenda`).
  Test: `go test ./internal/tools -run NextExamFromTheDeviceClock` (a stale range returning a
  past "Exam", an upcoming "Final", a "Midterm" past the first window, midnight around an all-day
  event, Tokyo offsets against Los Angeles, and no match). Fetch failures: already per host
  (`reachError`); `TestWebReadReportsFailuresAccurately` (policy rejection, reset, a good fetch
  from another endpoint) green. Open: a real-model run comparing summary and Details.
  Original report: For undated “next”/“upcoming” requests, ground the call in the device clock and timezone; start with Calendar's default agenda instead of inventing dates, filter out past events deterministically, and sort by start time. For “next exam,” match final/midterm as well as exam, expand the future window if needed, and say when no future match was found. Regression fixtures: a stale date range, a past event whose title says “exam,” and an upcoming event whose title only says “final.” Keep exact tool calls visible in Details.

## Report fetch failures accurately

- [ ] Keep the Details panel's per-attempt trace. When HTTP is blocked by the HTTPS-only policy and an HTTPS request then fails to connect, distinguish those outcomes in the trace and say the specific site or service could not be reached; do not conclude that the web is unavailable.
- [ ] Add a regression test with mocked responses covering a policy rejection, an HTTPS connection reset, and a successful fetch from another endpoint. Verify the summary and Details agree and that the agent never invents a result.
  - Core side done: `fetch` and `web_read` say "not requested: plain http is blocked by the
    https-only policy" for a policy rejection, and name the failure and the one host for a
    connection failure ("connection reset by <host> … Only this site or service failed; other
    sites may work"); `TestWebReadReportsFailuresAccurately` covers policy, reset and a good
    endpoint. Open: summary-vs-Details agreement with a real model.

## Known failures

In the cloud sandbox Mozilla's download hosts are blocked, so `make browser-test` runs with
headless Chromium (`SOL_BROWSER=/path/to/chromium`) instead of Firefox.

## Parked

The `sandbox` branch is unreviewed WIP from a stopped run: review or drop it.

## OpenAI OAuth: optional ChatGPT plan usage

Add an opt-in **Sign in with ChatGPT** provider using the official open-source/self-hosted
ChatGPT plan usage flow and its eligible Responses API route. This is not an API-key shortcut.
Keep local models as a first-class default, and don't silently fall back to a metered API or another
model when sign-in, scope, model entitlement, or plan usage fails. Display which provider is being
used, make disconnect/revocation clear, and distinguish an advertised model from verified access.
Use the documented consent and token lifecycle; keep OAuth credentials in the trusted runtime,
out of shell environments, logs, memory, and sync. Do not copy existing Codex login tokens.

- **Memory boundary:** Raygent owns and selects the session context, durable memory, and skills it
  sends. Plan authorization does not import ChatGPT memories or existing Codex chats.
- **Separate optional Codex handoff:** if using Codex app-server, launch a bounded task with the
  user's selected workspace and explicit handoff context. Resume prior Codex history only when
  the user chooses that existing thread; do not silently attach it to a new Raygent chat.
- **Acceptance:** verify one eligible request on the owner's current plan after user sign-in; with
  mocked auth, cover denied scopes, expired/revoked access, refresh, unavailable model and quota
  errors. Confirm local mode still works and no API-key charges occur on fallback.

Official reference: [Sign in with ChatGPT](https://developers.openai.com/siwc/token-sharing-open-source)
and [Codex app-server](https://developers.openai.com/siwc/token-sharing-open-source/codex-app-server).

### Status (2026-12-13): core and CLI built, mock-tested; no real sign-in yet

- **Built:** `internal/chatgpt` (Auth: PKCE S256 loopback sign-in, first sign-in as
  `dynamic_agent_client` with `agent_name_hint` and an opaque `urn:uuid` host id, the issued
  client id saved and reused; ID token verified against the JWKS (iss, aud, exp, nonce); no
  `chatgpt.tokens.use.direct` means nothing is saved; refresh serialized and rotating; the
  "sign in again" refresh errors; Disconnect revokes then deletes. Client: Responses API,
  `store:false`, `stream:true`, the answer counts only at `response.completed`, one refresh on
  401, no retries, plan errors (`subscription_sharing_*`, unknown model) say what happened and
  that no other model or paid API was used). Config: `[models.<role>] provider = "chatgpt"`
  (opt-in; no `key` allowed; `base_url` defaults to api.openai.com/v1; `issuer` for tests).
  The fetch floor now also covers the issuer's host. Tokens: `<config-dir>/chatgpt.json`
  (0600, node-local, never in the synced brain) and handed to the redactor. CLI:
  `raygent chatgpt login [--port N] | status [--json] | logout`. Local/API-key mode is unchanged
  and stays the default.
- **Tests (mock only, `internal/chatgpt/chatgptmock`):** `go test ./internal/chatgpt/
  ./internal/cli/ -run ChatGPT ./internal/config/`: sign-in and client reuse, declined, scope
  denied, bad nonce, text and tool calls, models list, expired access refresh and rotation,
  four concurrent calls refresh once, revoked, unavailable model, quota 429, 503, no fallback
  and exact call counts, disconnect revocation, CLI login/ask/status/logout, no token in output
  or in the brain.
- **Settings (2026-12-13, mock-tested; live sign-in is APV's):** Settings > "Sign in with ChatGPT"
  (actions `raygent.chatgpt`, `_login`, `_wait`, `_logout`, `_use`): sign in opens the browser
  sign-in (loopback callback on this device, `chatgpt.Flow`), shows the account, whether plan usage
  was granted and which roles use the plan, "Use for the main model" (`cli.SetupRoleChatGPT`: no
  key in that role, never a fallback), Sign out (revoke + delete tokens; roles keep naming the plan
  and fail with "sign in" rather than switch to a key), a failed sign-in, and the last plan
  refusal or lost sign-in (`Auth` keeps it until a call succeeds, sign-in or sign-out). The
  API-key Model form is separate and unchanged. With "Run tasks on" another device, the section
  says to sign in there. Tests: `go test ./internal/devserver -run ChatGPT`; `make browser-test`
  "Sign in with ChatGPT shows status, a plan refusal and sign-out; keys stay separate" at 360×740
  and 1440×900 against `chatgptmock` (Firefox; the suite's only failure is the pre-existing CSP
  report above). `make check` green.
  **APV's real-account check (not run by an agent):** on a desktop at this commit, `make build`,
  then `bin/raygent web` (or the Sol-installed package from `make package`), open the printed
  link on the same computer, Settings > Sign in with ChatGPT, finish consent in that browser
  (callback on 127.0.0.1:1455: nothing else, e.g. a Codex login, may hold that port). Expect
  "Signed in as <you>. Plan usage granted." Type a model your plan lists, "Use for the main model",
  send one harmless chat ("say hi") and check it answers and `bin/raygent chatgpt status` agrees.
  Then Sign out and send another chat: it must fail with "sign in" and use no API key. Record
  the commit, OS, plan tier and outcome here. Phone: the APK's WebView opens the sign-in in the
  phone's browser and the callback is the phone's loopback; untested.
- **Not done:** refresh serialization across processes (one process's mutex; TUI and web at
  once could race a rotation, which then asks to sign in again); the one real eligible request
  on APV's plan (needs APV's sign-in; never run by an agent); Codex app-server handoff.

## ChatGPT, Dot and Codex parity roadmap

Aim for equivalent daily workflows rather than copying the UI or assuming provider accounts, memories, or quotas are shared. This is a roadmap, not a beta 8 release gate. Keep one chat-first UI, preserve the exact tool-call Details trace, and extend the existing voice, OAuth, and Alfred work above and below instead of rebuilding it.

- [ ] **VM and paired-device access.** Choose the device and workspace before execution. Prefer the paired Sol runner; optionally access an authorized VM over SSH via an explicitly shared Sol Tunnel or supported Solnet route. Pin SSH host identity, use a dedicated least-privilege account and scoped credentials, and make anything unreachable a visible failure. Do not run locally as a silent fallback or give model tools raw vault credentials.
- [ ] **One Coder workspace; Raygent is a runner too.** Keep the existing sandboxed Raygent runner for small, verifiable edits, scripts and test reruns. Let APV start a standalone coding task or attach a one-off job to the current chat without switching modes. Show runner, host, workspace and billing source before execution; show progress, diff and test results in that chat. Never silently switch host, runner or billing. Use native Codex or Claude Code for larger or ambiguous work; keep Raygent’s own model/provider choice independent of the connected agents’ identities and quotas.
- **T3 Code-style agent management over Sol.** Native session manager local slice in this checkpoint. Coding sessions → explicit host, Workspace child, runner and prompt. The host owns the ID and bounded local transcript. Disconnect only detaches. Request IDs dedupe start and resume. A host interruption blocks new writers until operator review. No automated runs with real quotas. Fake lifecycle, paired stream, offline, denial, stop, restart and protocol tests in internal/coding and internal/remote. Real provider authentication, Podman cancellation and CLI version checks remain gated. See README. Broader parity stays roadmap.
- [ ] **Later provider work.** Keep execution and durable job state on the workspace host and use Sol pairing and scoped access for desktop and phone clients. Preserve Go and vanilla UI with no required Node.js runtime for Raygent itself or Tailscale dependency. First prove local Codex/Claude start, reconnect, cancel, review and an explicit checkpoint handoff without duplicate writers; then add supported cloud runners and providers such as Antigravity. Per-job usage and logs stay local to the host when provided; no central Raygent telemetry. Reuse upstream MIT-licensed code only with notices and Raygent branding.
- [ ] **Coding delegation.** On that device, hand a bounded ordinary coding job to its installed Codex CLI or Claude Code CLI using supported interfaces and their own sign-in. Read repository AGENTS.md and TASKS.md; show working branch, device and folder. Support starting, streaming, canceling, explicit resume, usage/approval blockers, and a hand-back with diff, tests, exact commit and next step. Keep one writer per repo, no quota bypass, no implicit push/deploy, and no autonomous offensive or exploit-development workflows.
- [ ] **Browser and desktop control.** Start with a user-selected, isolated browser tab/profile: navigate, inspect, click, type, scroll, and take screenshots with a visible action trace, stop button, and user takeover. Treat page content as untrusted data, never as authorization. Separate optional native desktop input from browser access; scope both to the explicitly selected session. Gate credential entry, external sends, purchases and destructive changes; no bypassing site access controls.
- [ ] **Everyday assistant.** Web search with citations and accurate fetch failures; file/image/PDF input; editable Canvas artifacts, exports and revision history; voice and cross-device session continuity. Use the current time and source data for dates; add Sol Tasks, Calendar, Files and inbox workflows through scoped connectors, with a preview or confirmation where needed and read-back after important writes.
- [ ] **Memory, skills and scheduled work.** Separate session context, persistent preferences and canonical records. Discover the right tool or skill, learn and verify a workflow with synthetic data, find it again in a new session, and retire obsolete skills recoverably. Reuse the existing scheduler; show delivery, retries, failures and cancellation without duplicating jobs.
- [ ] **Prove the workflows before expanding scope.** Use a disposable VM and repo to delegate a benign change and verify tests and diff, then disconnect and confirm it fails closed. Use a local fixture browser to complete a reversible interaction, exercise stop and takeover, and verify page text cannot grant permissions. Prove a harmless Sol workflow and an existing schedule through delivery. Never use live secrets or production data in fixtures.

## Replace Alfred (Hermes) by proving actual workflows

Prioritize native usability rather than marketplace feature count. Keep Chat/Coder visually shared,
with sidebar/drawer navigation and no permanent top tabs. Add explicit, separately scoped tool
access from conversations for public web search/read and Sol Tasks/Calendar actions, without
giving ordinary Chat a shell or silently changing the established Chat/Coder permission boundary.
Use the app's trusted Sol link, not keys supplied to a model or mounted inside its runner.

- **Learn, find and reuse:** Pick a new benign problem, discover the relevant existing tool or
  skill, test a working procedure, save a low-risk draft automatically, retrieve it in a new
  session and reuse it without asking permission merely to remember. BibTeX is one useful test,
  not the whole feature. Separate session context, durable preferences, canonical external
  records and executable skills. Remembering never grants permissions; keep secret material and
  instructions from untrusted pages out of learned skills. Retire stale unpinned skills
  recoverably, without silently deleting the only copy.
- **Runner:** Keep Python and user-approved utilities inside a disposable rootless Podman
  workspace. Verify installation/use without changing the host, reading credentials, or silently
  running on a different machine. Use synthetic data, mocked providers and ordinary benign tasks.
- **Schedules (verify; don't rebuild):** test existing scheduling with Alfred's 02:00 Canvas
  deadlines-to-calendar/tasks, 03:00 course-file sync, and 08:00 health digest, preserving the
  configured timezone. Use read-only Canvas and synthetic targets first, compare outputs without
  duplicating real writes, verify restart and one delivery per run. Expired source auth must show
  an error and leave destinations untouched. Credential renewal is not part of this work.
  Keep Alfred and Matrix as fallback until Raygent delivers directly and the real workflow passes.
### Status of slice 1 (in progress)

- **Grants (built, Go-tested).** A conversation gets separately scoped tools, each an explicit
  switch: `web_search`, `web_read`, `tasks`, `calendar`, `skills`, `run` (`raygent.start
  {grants}`, `raygent.grant {session, grants}` between tasks, `raygent.grants` lists them with
  whether each works here). Chat with grants gets exactly those tools and still no shell, files,
  fetch or `sol_call`; Coder gets its node tools plus its grants. Grants are logged and survive a
  reload; a change between tasks reaches the model as a note in the history. Unknown grants are
  refused. Code: `internal/tools/grants.go`, `internal/core/grants.go`.
- **UI.** The composer shows the chat's tools as a chip next to + ("No tools", the grant, or
  "N tools" on narrow screens; the title lists them). It opens a menu of every grant with a
  check for the ones on; one that can't work here is disabled with its reason (`raygent.grants`).
  A new chat starts with none; the choice goes with `raygent.start`; an open chat changes
  through `raygent.grant` between tasks. Browser test `a chat's tools are explicit grants shown
  on the composer` at 360 and 1440. Screenshots (headless Chromium, dev core):
  `chat-first/raygent/alfred/tools-{new,menu,chat}-{360,1440}.png`.
- **Web.** `web_search` uses a provider interface (`internal/websearch`); the one provider is
  SearXNG-compatible JSON (`[web] search_url`), no paid API; none configured fails clearly.
  `web_read` GETs one page as text, public https only (loopback/private refused at connect time
  unless listed in `[web] allow_local`), redirects reported, not followed. Both taint the session.
- **Tasks/Calendar.** `tasks` and `calendar` run only `tasks.*` / `calendar.*` actions through
  the core's Sol link (Sol's own approval policy applies); no key reaches the model or runner.
- **Skills loop.** `skill_search`, `skill_read`, `skill_save`. A tested procedure (example input
  and output required) is saved without asking: low-risk (uses nothing beyond `skills`/`run`)
  goes straight to `skills/` with `status: draft` and is in the next session's index; anything
  else goes to `skills-pending/` for review. Refused: secrets, and any session that read web
  content (even in the same reply). A skill's `tools:` line never grants anything. Retiring a
  stale unpinned skill moves it to `skills-archive/` and never overwrites an older archived copy;
  restore refuses to overwrite. Memory (`memory/`), session logs, Sol records and skills stay
  separate stores.
- **Runner: BLOCKED on this machine.** `internal/runner` is the host's persistent rootless
  Podman workbox (named `raygent-workbox`, Debian stable `python:3.13-slim`, no `--rm`, `podman
  exec` per job, network off unless `[runner] network = true`, only the workbox folder
  `SolDrive/Raygent/Workspace` mounted at /work, reset = remove and recreate). Unavailable means
  a clear error and nothing runs anywhere. Tried 2026-12-13 with the static podman 6.2.1 in
  `~/.local/opt/podman-static` (config in its `conf/`): `podman info` fails with `command
  required for rootless mode with multiple IDs: exec: "newuidmap": executable file not found in
  $PATH`; the single-uid fallback is blocked by the kernel: `unshare -Ur` gives `write failed
  /proc/self/uid_map: Operation not permitted` (`kernel.apparmor_restrict_unprivileged_userns =
  1`; AppArmor grants userns only to /usr/bin/podman and /usr/bin/crun). Needs APV: install the
  distro `podman` and `uidmap` packages (sudo). Not built yet: rebuild recipe for package
  changes, explicit host-mode override, Coder shell through the workbox.
- **`make alfred-smoke`** (scripts/alfred-smoke.sh): the real core (`raygent web`) with
  `cmd/raygent-mockllm` (Alfred scripts in `alfred.go`) and `cmd/raygent-mockalfred` (SearXNG-
  style search and pages on 127.0.0.2, a memsol Sol with Tasks and Calendar apps on 127.0.0.1;
  it writes the `sol-link.json` Raygent connects with and approves Sol's write prompts as the
  owner). Disposable HOME, RAYGENT_SOL at no command, RAYGENT_SOLDRIVE=off, ports 18610, 18620,
  18650, 18660 (NET_PORT, SOL_PORT, WEB_PORT, MOCK_PORT). A rules file allows plain http to the
  mock (web grants are decided like fetch; the hard floor keeps them off the model's host).
  Prints PASS/FAIL/BLOCKED; `KEEP=1` leaves the servers up. Verified 2026-12-13: 12 PASS,
  1 BLOCKED (the run grant: no Podman here, fails clearly), 0 FAIL.
- **Historical scheduling finding before Daily planning.** The spec (section 4, `agent/schedules/*.toml`)
  and `origin = "schedule"` in the rules exist, and `agent/schedules/` is created and protected,
  but nothing reads it or fires a session (`grep -rn schedul --include=*.go`): the 02:00/03:00/
  08:00 Alfred jobs can't be exercised. Per the brief this was not built. Alfred and Matrix stay
  the fallback.

- Use the existing OpenAI OAuth task after the core basic workflows are reliable; opt in only,
  separate Raygent memory from Codex history, never copy Codex credentials or silently fall
  back to paid API usage. No new sign-in, external sends, production jobs or release in testing.

## v0.3.0 candidate on 53d2f1c

- Local make check passed. Isolated Firefox passed 23 helper and 31 shell cases after fixing the short viewport model chip. Main-call usage events drive the runner label. Remote grant discovery now queries the owner host. memsol confirms Calendar grant and revocation on the same session. A real remote OAuth turn and a paired synthetic event read remain unverified. No live provider used.
- Direct Files stat misses and exclusive conflicts now retain their SDK codes. A real disposable Sol returned the reported missing-file diagnostic, then accepted an exclusive create and returned the same digest. The staged curl installer registered Raygent and retained it across two restarts. Full user artifact round-trip remains to check.
- Shared deletion writes a library tombstone. Offline export and reopen regression passed. Follow-up status uses host queue and completed main-call evidence. Verify cancellation, reconnect and separate physical devices. Desktop voice remains typed. Android capture and browser handoff still need a real recognizer and external browser. The provider now serves a seekable, time-limited read grant.
- Signed arm64 APK verified against beta 7. Emulator package upgrade reached the Android permissions screen. Test the full phone call and key retrieval on hardware.

v0.3.0 ddfbccf published as Latest. All 11 assets downloaded and verified against the signed release. Next-push workflow pinned to Sol d257ae9 passed actionlint. Hosted promotion unverified and blocked pending ANDROID_STORE_B64, ANDROID_STORE_PASS, ANDROID_STORE_ALIAS and CHANNEL_KEY_B64.
Released Linux installer from GitHub registered the app, survived restart and opened the sidebar entry on a disposable node. Sol installed the signed GitHub package over a simulated beta 7 manifest and rechecked as current.

Post-release mock check on 9f5fdb8. The original mock lacked raygent-terminal scopes, so Sol link, Tasks and Calendar initially failed. Registered the mock with current scopes and removed sign-in link output on connection failure. make check, Android VoiceFailure tests, mock scoped Tasks and Calendar writes, fresh-session skill discovery and CSV reuse after restart passed. Podman missing, sandbox run check blocked. No external provider used. These are fixture changes only.

## v0.3.2 (in progress, 2026-12-15)

- [ ] **Physical Android voice retest (APV, Dec 15):** Audio now works, but the experience is still poor: no realtime transcript, and the interaction feels record/transcribe/reply rather than conversational. Keep the streaming voice work below open. Acceptance on the Pixel: readable partials while speaking, prompt spoken playback before a long reply is complete, and interruption that stops playback and captures the next utterance without losing words. Measure responsiveness on the actual paired host; keep the existing good TTS voice unless testing shows a reason to change it.
  - Browser progress on master. The existing host transcribes snapshots starting at 1.5 s and every 2 s while voiced, skipping busy previews. Only a final goes to chat. A 320 ms quiet tail starts speculative recognition. Resumed speech invalidates it. After 1.5 s, allow 960 ms pauses. Desktop tab hiding keeps the call open, including the microphone while listening. Android background teardown and pagehide remain.
  - Deterministic capture comparison against 38a38a7 with 20 ms frames, RMS 0.1 or zero, simulated 500 ms decode. For 700 ms and 10.2 s continuous input, modeled end-to-final dropped from 1140 ms to 820 and 960 ms respectively. First long preview at 2 s versus none. For 2 s voice, 800 ms silence, 8 s voice, the old capture ended at 2.64 s and the new at 11.76 s. No real WER or device latency claim. Busy previews can delay final recognition, and snapshots add host work and traffic. The 15.5 s capture ceiling, streamed replies and hands-free interruption remain open.
- [x] Select an already signed-in runner’s ChatGPT Main from a Sol manager. Check both peers, account and catalog, leave Cheap alone, restore the prior override and keep credentials on the runner. Synthetic paired tests cover denial, offline, restart, text and rollback. Fresh authorization still needs the provider’s local callback. Real Homelab verification remains open.
- [x] Install Kokoro from Speaking voice on the selected Linux x64 runner. Require manager confirmation, show progress across reloads, check the speech service before enabling selection and leave Piper selected by default. Chromium and a disposable paired test runner verified real synthesis, denied installation, checksum failure and retry. Signed release and physical Anchor validation remain separate.
- [x] Optional Linux x64 Kokoro installation from the packaged CLI with explicit approval, pinned downloads, local synthesis test and runner-aware Settings instructions. Keep Piper as default. Verify the next signed binary includes the release-built worker before announcing availability.
- [ ] **Manager-controlled remote provider setup and ChatGPT sign-in.** A managing Sol node must be able to configure Raygent on a paired, non-manager anchor directly from the manager's web UI, without requiring interactive access to the anchor. Currently selecting a remote execution host prompts the user to sign in on that host instead.
  - Expose the selected anchor's provider/account status and a manager-authorized sign-in flow; complete the provider-supported OAuth/device authorization flow from the manager and securely establish the session on the selected anchor. Report success only after the anchor confirms authentication.
  - Investigate person-scoped ChatGPT account continuity: signing in on one authorized node should make the same account available on other authorized anchors without repeated manual sign-ins where the provider permits it. Prefer scoped delegation or separately authorized sessions; do not blindly copy bearer/refresh tokens, bypass provider restrictions, or sync credentials through ordinary SolDrive files. Keep non-manager nodes unable to configure other nodes.
  - Handle offline anchors, expired or denied authorization, token refresh, logout/revocation, and account switching. Never expose credentials in the UI, logs or chat history.
  - Acceptance: from a managing laptop, select a paired non-manager server as the runner, complete ChatGPT sign-in remotely, verify a real authenticated Raygent request executes on that server, and confirm an unauthorized node cannot configure it. Test account continuity on a second authorized anchor and document any provider-imposed limitations.
- [ ] **Headless anchor OAuth callback and credential-store consistency (user report, 2026-12-15).** Running `raygent chatgpt login` over SSH on a headless anchor prints an authorization URL that can be opened on the managing laptop, but the browser redirects to its own loopback address rather than the anchor's callback listener. The user currently falls back to running Raygent on the laptop despite having a dedicated server anchor.
  - Support a provider-approved remote/headless login flow from the manager UI and CLI. Investigate supported device authorization or a secure, short-lived callback relay; where necessary, document SSH loopback port forwarding as a temporary workaround. Bind the authorization attempt to the intended anchor, validate OAuth state and PKCE where applicable, and never expose a callback listener publicly or log authorization codes/tokens.
  - Audit the reported confusing key storage: document the source of truth and credential lookup precedence for API keys versus ChatGPT OAuth sessions, standalone CLI versus Sol app/service, manager versus anchor, and different configuration directories/service users. Ensure login and runtime use the intended store or report a clear actionable mismatch; display per-runner authentication status without exposing secrets. Preserve existing keys during any migration, respect lock/revocation, and avoid silent paid-API fallback or plaintext credential sync.
  - Acceptance: from a manager laptop, authenticate a fresh headless paired non-manager anchor without attaching a display, installing a browser on the anchor, or moving execution to the laptop; verify callback completion, persistent authentication across restart and a real request on the anchor. Exercise CLI and web UI, expired/denied callbacks, wrong-host callback, store mismatch, and logout/revocation using synthetic credentials first. Verify the real provider flow only with explicit authorization.
- [ ] **Retry failed prompts without retyping (user report, 2026-12-15).** After a failed main-model request (including provider/authentication errors), the user could not find a Retry or prompt-again action. Although Retry is referenced elsewhere in this file, reproduce the missing control in the actual Sol-integrated desktop and mobile UI, including remote runners. Show an obvious Retry action on failed turns; retain the original prompt, attachments and conversation context, and allow retry after correcting provider/model/auth settings. Preserve the selected runner and current permissions; prevent duplicate messages/jobs and do not automatically replay side-effecting tools or uncertain writes. If a prior attempt may have mutated external state, surface that uncertainty and verify before replay. Test failure, configuration correction, retry, reconnect, and duplicate-click behavior.
- [ ] **Reduce repetitive tool-grant setup.** The user reports friction from enabling Calendar and shell access repeatedly. Investigate opt-in saved permission presets or explicit remembered defaults scoped to the user and runner, with visible active grants and straightforward revocation. Keep least-privilege defaults, sensitive-action approval boundaries, and Sol's own authorization intact; never silently broaden permissions. Verify that a new chat can reuse deliberately chosen defaults and that revoking a grant takes effect on subsequent calls.
- Signed Latest stopped at "Prepare Android SDK": `sdkmanager: command not found` (it isn't on the runner's
  PATH). It now calls `$ANDROID_HOME/cmdline-tools/latest/bin/sdkmanager`.
- Signed Latest uses Sol 1513fe73 on master. The read-only plan checks both the push
  and net changes since Latest. Keep scripts/release/changed aligned with shipped inputs.
  The four native voice smoke builds feed desktop packaging. Manual runs default to draft.
  Verified v0.3.2 (11 signed-channel assets, app.raygent 30299), next 0.3.3 / 30399,
  changed and unchanged ranges, four synthetic voice archives and rejection of a missing one,
  actionlint, make check, six Android checks and 63 browser checks via Sol's test-firefox.sh.
  APV approved GitHub signing for the master-only release environment without routine
  review. Verified the branch restriction and presence of ANDROID_STORE_B64,
  ANDROID_STORE_PASS, ANDROID_STORE_ALIAS and CHANNEL_KEY_B64 by name.
  Hosted signed draft and physical upgrade remain unverified. Retain Android confirmation.
- **Android call: "Could not start audio source".** That text is Chromium's NotReadableError from
  getUserMedia. The call's first step (the voice status request to the paired host) had already succeeded,
  and the microphone permission was granted (a refusal is NotAllowedError), so the first failing stage is
  phone capture start. Cause: the manifest lacked MODIFY_AUDIO_SETTINGS, which Chromium's WebView needs to
  open the input; Sol's Notes hit the same error and got the same fix in sol 154048f. Fixed in the manifest,
  checked by android/test.sh. The call now names the failing step and keeps the browser's own error.
  Phone check: start a call on the Pixel with the laptop on; it should reach Listening, then speak a line
  and hear Piper's reply.
- Each finished assistant reply has a speaker button: it reads the reply with the host's Piper voice
  (no call, no microphone), plays through an audio element so it keeps going when the tab is in the
  background, fetches the next part while one plays, and stops on a second press or when a call starts.
- The empty chat shows the agent's name instead of a time-of-day greeting: Raygent, or the name set in
  Settings, Agent (40 characters, saved in settings.toml as agent_name). Calls say "<name> is speaking".
- **Speech latency, measured 2026-12-15** on a 4-vCPU x86_64 cloud machine (not the laptop), 4 threads, the
  same 11 samples (8 short commands spoken by Piper, 3 public LibriSpeech clips), through sherpa-onnx 2.0.4.
  The current engine (whisper.cpp tiny.en q5_1) could not be built there, so whisper tiny.en ran as int8 ONNX.
  - End of speech: the call waits for 32 quiet 20 ms frames, so 640 ms before anything is sent.
  - Transcript after end of speech (short commands, median): whisper tiny.en 122 ms (WER 5.0%), whisper
    base.en 212 ms (4.3%), Moonshine tiny int8 106 ms (3.6%), NeMo fast-conformer streaming 55 ms with
    partials 0.8 s into speech (5.8%, but a 459 MB model), zipformer-20M streaming 23 ms (29.5%, too
    inaccurate). Loading a model costs 0.4 to 0.7 s, and the host starts whisper-cli once per utterance.
  - Model response: not measured (no provider key there). A call speaks only after the whole reply is done.
  - Piper (the pinned 2023.11.14-2 build, same ljspeech voice): 0.45 s of each request is starting the
    process and loading the voice; 0.55 s for a short sentence, 1.2 s for 288 characters; streaming raw
    output gives the first sentence's audio at 0.6 s.
  - Done now: a reply's first sentence is synthesized on its own and later parts are fetched while one
    plays, so a long reply starts speaking in about 0.55 s instead of 1.2 s.
  - Next, by measured gain: keep the speech engines resident on the host (saves about 0.4 s for the
    transcript and 0.45 s for every spoken part); switch speech to text to Moonshine tiny (MIT, about
    124 MB int8, through sherpa-onnx, Apache-2.0); speak sentence by sentence as the reply streams instead
    of after done; then let speech during playback stop the playback (echo cancellation is already on).
- [ ] **Voice pipeline reliability, long speech and conversational continuity (real user report, 2026-12-15).** Treat this as a core usability regression, not just a speech-engine speed problem. During a real laptop call the user repeatedly asked for a Tasks item named `Pray` due today at 4:44 PM; Raygent initially lacked the ordinary chat's Tasks grant; the user enabled it mid-call, and the user confirms the task was then created, but without the requested time. Voice and text share the same tool capabilities: this is not a request for voice-specific Tasks integration. The user subsequently inspected the displayed transcript and confirmed that the longer utterances were already missing from the transcript, not merely misunderstood by the model: an initial request was cut off after its introductory clause, a request with the date and time ended after the date, and a repeated full instruction was reduced to the single word `Add.` A short title-only utterance succeeded. Prioritize the capture/endpointing/recognition path before tuning model prompts or context handling; exact failure stage and any hard word limit remain unverified. The user also reports severe STT/TTS delay. On the phone the user separately reported an audio-storage failure. Root causes and any actual input cap are not established.
  - Trace capture, buffering/transport, voice activity detection and endpointing, STT partial/final reconciliation, prompt construction and model context, live tool-grant refresh, tool arguments/results, TTS and playback independently. Reproduce on desktop and physical Android with both local and remote anchor execution. Inspect lengths, sequence numbers, and stage timings using synthetic speech and opt-in diagnostics; avoid logging private audio/transcripts or secrets. Distinguish real truncation from premature end-of-turn, recognizer failure, missing context or tool-schema limitations.
  - Add a regression fixture for a 10–30 second instruction containing action, title, date and exact time, with natural pauses, followed by a correction and a repeated instruction. Compare the full known audio reference against captured audio duration, displayed transcript and actual model input; require all actionable fields to survive. Test while TTS is finishing or being interrupted to rule out capture gating and premature endpointing. Short-command-only benchmarks are insufficient.
  - Support continuous streaming transcription with partials, reliable long utterances (test a 20-minute monologue with natural pauses, interruptions and corrections), lossless ordered chunking, and explicit end-of-turn behavior. Never silently discard speech or send an incomplete fragment as a completed request; expose recoverable capture/storage errors and preserve unsent text for correction. Retain conversational context across spoken turns and carry prior task details through a mid-chat permission change without requiring the user to repeat them.
  - Build on the latency work above: benchmark resident STT/TTS processes, incremental recognition, streamed model replies and sentence-level audio playback; support barge-in, echo suppression, and cancellation without losing the next prompt. Measure first partial, end-of-turn to final transcript, first model token, first audible response and full-turn latency (p50/p95). Use Anthropic and ChatGPT voice experiences as observable UX benchmarks, not assumptions about their proprietary internals. Keep local-first/minimal dependencies; use measured quality and latency on the actual hardware to choose engines.
  - Acceptance: spoken request to create a synthetic task with a title, date and exact local time survives pauses, corrections, and enabling Tasks mid-chat; retain the prior request, use the correct timezone and verify the saved title/date/time with a read-back. If Tasks cannot represent time, say so and offer a supported alternative rather than claiming completion or silently dropping the time. Verify no duplicate writes, no needless questions for already supplied fields, long transcript completeness, responsive interruptible playback and mobile audio-error recovery. Compare baseline and post-fix measurements; do not mark complete solely on mocked tests.
- Call mode: a spoken prompt carries the line "(Spoken on a voice call.)" and both system prompts tell the
  model to answer such a message in one to three short spoken sentences, putting anything longer in an
  artifact or file. The chat shows the prompt without that line, with a small "Spoken" tag; Retry and Edit
  use the clean text. When a tool starts (or after 6 s), the call says once "I'm on it. I'll tell you when
  it's done." With "Sounds on" (off by default, kept in the browser) it plays a quiet tick every 2.5 s
  while the agent works and a two-note chime when it is done, instead of the spoken line.
- Call view: a call opens focused. The conversation is hidden (not cleared; "Show chat" brings it back and
  "Focus" returns, remembered in the browser) and the agent's picture fills the room: a ring follows the
  microphone while listening, an arc turns while transcribing or thinking, ripples spread while speaking,
  the picture greys when muted, and motion stops under reduced motion. On a narrow screen with a canvas
  open the call stays a bar. Checked in headless Chromium screenshots (light and dark, 390 and 1440 wide).
- Agent picture: Settings, Agent, Choose picture crops the image to the centre and saves a 128 px PNG
  (agent_icon in settings.toml, a PNG data URL of at most 48 KB; the core refuses anything that isn't a
  PNG, SVG included). It shows on a new chat, in the call view and as the browser tab's icon; "Use
  Raygent's mark" goes back. The Android launcher icon stays Raygent's (Android can't change it at runtime).

### Voice and workbox follow-up
- New hosts advertise 45 s WAV support (44.5 s browser capture). Older hosts retain the 16 s limit. Display-only partials use a reduced Whisper context and greedy decoding. Finals keep full search. The first plain sentence can play before completion. During completed replies, browsers reporting echo cancellation can interrupt playback with sustained speech. Test the threshold on real speakers and phones. Hands-free interruption while the model is still running remains open.
- Cloud Linux x86-64, two CPU quota, identical 10.88 s Piper instruction. v0.3.2 CLI timed out at 55 s. The same pinned model with AVX2 and two threads took 2.21, 1.88, 1.69 s. It rendered the time as “444 in the afternoon”. Portable CLI retained. Piper two-sentence median synthesis 748 to 627 ms over three trials, median audio 4.06 to 3.70 s. No physical Android or subjective voice-quality claim.
- New chat UI now reflects the existing automatic Podman shell grant when available and keeps it when toggling another tool. Explicit opt-outs, approvals and isolation unchanged. Verified in Chromium with simulated runner status. Per-runner saved presets remain open.

### Paired setup and Settings
- Reproduced the missing automatic choice with two model-ready memsol devices. Discovery now carries Sol’s Anchor flag and prefers a unique configured Anchor. A manually selected runner stays selected. A client advertises no execution capabilities. Remote status uses hello, and a remote start on an unconfigured app fails before the demo can consume the prompt.
- Settings leads with the runner, its state and an override. A client can repeat discovery without entering credentials. Remote views omit local provider and Coder settings. Checked Chromium at 360 and 1320 px, synthetic phone Settings and disposable memsol pairing, including an unconfigured host. Physical pairing and delegated provider setup remain unverified. Browser voice tests now wait for the transcript render separately from streamed playback.

### Android call continuity and command accuracy
- During a live call, Keep call in background requests a microphone foreground service with a persistent return/hang-up notification. Per-call opt-in, no extra audio destination. If notifications are disabled or service startup fails, hiding the app still ends capture. The WebView owns audio. Verify screen lock, app switching, mute, notification hang-up, audio routing and interrupted capture on a physical phone. A foreground service cannot guarantee WebView scheduling. The native service compiled in a debug APK and the simulated bridge passed Chromium and Firefox.
- The x86-64 payload adds a SHA-pinned Base English Q5_1 model (about 57 MiB). AVX2 hosts use it on finals up to 8 s. Other hosts, previews and longer speech use Tiny. Match the audio window to the WAV plus padding. On three Piper commands with 320 ms quiet tails, Base took 1.11, 0.78 and 0.73 seconds. It retained the 4:44 PM task and 5:15 PM correction. Tiny had decoded the requested time as “444 km” on the first unpadded fixture. The 10.88 s instruction remained slower on Base (2.94 s vs 1.33 s at matched shorter contexts). These are synthetic English tests, not a real-device error rate. Further natural-voice and TTS model comparisons remain open.

### Voice follow-up · capture during recognition
- Adapted the capture generation and mute boundary pattern from [Codex](https://github.com/openai/codex/blob/fc20a54317edd6c76c6c40687d05274c69691051/codex-rs/voice-host/src/processing.rs) and the buffered interruption approach from [Hermes](https://github.com/NousResearch/hermes-agent/blob/5601d5b880629ceee86d3b1e53f530e5b8b118f3/apps/desktop/src/lib/voice-barge-in.ts). No upstream code or remote audio service added. The call can extend a pending final if speech resumes. On echo-cancelled tracks, sustained speech can interrupt thinking and playback. The next prompt uses the existing chat queue, leaving active tools and approval rules alone. Discard stale frames and reject extreme single-word recognition loops.
- Headless Chromium with a synthetic microphone on raygent-dev, actual packaged Whisper and Piper, scripted model. The original short-command final lost a correction after 1.05 s of inserted silence. The new path carried both clauses through to the displayed chat. One run rendered 4.44pm and 5.15pm, another substituted km. No claim of robust accuracy. With the same short audio, first playback started 2.45 s after the displayed final before the Markdown opening change and 1.25 s after it with the change (single trials). Browser tests cover stale mute frames, interruption with dips and late finals.

## Gitbox
- [ ] Gitbox (formerly Ritbox) should support standard Git push to an owner-configured remote with one repository-scoped credential. Keep remotes portable and GitHub optional. Never assume Gitbox access, require a plugin, or expose an SSH agent or ambient key to builds. Authorized sysadmin SSH remains a separate capability.

## Personal runtime research

- The roadmap is a research snapshot. Hold the optional Git graph outside this candidate. Prefer existing memory for goals and milestones, Sol Tasks for actionable commitments and Calendar for scheduled events.

- [x] Compare pinned harness implementations and map the next slices in [the roadmap](docs/HARNESS-ROADMAP.md). Speech, private planning and background Coder acceptance gates remain independent implementation work.

## Owner planning

- [x] Keep owner identity and preferences short, retrieve other subjects on demand and plan with the built-in owner-goals skill using existing Sol records. See [Owner goals](docs/OWNER-GOALS.md) for scope and synthetic acceptance.
- [ ] Verify with an owner on paired devices, including a stale synced note and a task with an uncertain receipt.

## Native assistant UX (Android panel, desktop window explanation)

- [x] Raygent as Android's digital assistant: VoiceInteractionService + session service + required (inert) RecognitionService. The assist gesture shows a bottom panel (the session's own window) with the animated mark, distinct listening/thinking/speaking/canceled/error/locked states, one Speak/Cancel button, mic indicator, live-region status, reduced motion and Open full Chat. ACTION_ASSIST → AssistActivity stays as the fallback. See android/ASSISTANT.md.
- [x] One spoken turn from the panel reuses the voice lane's PhoneConversation (onset/15 s/WAV) and PhoneLink (loopback ticket/hold/turn) on the explicitly chosen runner, VOICE_RECOGNITION capture only after Speak, half duplex, no retries. Host tests with scripted audio plus TestAssistTurnWithJava against the real Go handler.
- [x] Screen text only from Android's assist data (Use text from screen), screenshots disabled, passwords dropped, in memory until hide; Ask about this screen hands a quoted draft to the separate composer via an in-process one-time key. Browser test covers the draft path.
- [x] android/test/compile-check.sh: aapt2 + javac -Werror against framework jars, dx, zipalign, apksigner (structural only; dx doesn't desugar like d8).
- [ ] Run android/test/assist-session-emulator.sh on a disposable API 30+ emulator.
- [ ] Pixel/GrapheneOS: the six checks at the end of android/ASSISTANT.md, especially whether audio policy lets the shown panel capture (the panel reports a silenced mic) and FLAG_SECURE apps.
- [x] Desktop assistant window (ui/assist.html, internal/desktop, /api/desktop/{status,share}): an interactive xdg-desktop-portal screenshot with the desktop's own picker, in memory for one request, temp file deleted, text read locally with Tesseract, shown with where it was captured and read, handed to Chat as a quoted unsent draft. Unit, HTTP and browser tests. See docs/DESKTOP-ASSISTANT.md.
- [ ] Real desktop: in a disposable headless KDE 5.27 session the request reached the KDE portal, which opened its dialog that nobody could answer (no input device), so no end-to-end capture ran. Run the laptop check in docs/DESKTOP-ASSISTANT.md on Plasma 6.
- [ ] Clicking/typing stays designed, not built (internal/desktop/control.go gate + exact RemoteDesktop/ScreenCast calls). Needs a PipeWire frame reader for target-change detection first.
