# TASKS.md

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

Last verified: the commit that adds this file's "Chat, Coder and Canvas" section (see
`git log -1 -- TASKS.md`). `make check` green, 99 Go tests; `make build` and `make package` ok;
`make browser-test` not run (see Known failures). The UI flow was also driven in jsdom against
`make dev` (not a real browser): Chat/Coder tabs, the wave artifact card, canvas open, source
toggle, Back closes, reopen, restore, and the Android source-only path.

## What works now (Chat, Coder and Canvas slice)

- **Modes.** Every session is `chat` or `coder`, chosen when it starts and logged. Chat is
  offered no tools and a tool call it makes anyway is refused as unknown, in the core, so it
  holds for the UI, Sol actions and remote dispatch alike. Old sessions load as Coder with
  exactly the tools they logged. An empty mode is Coder, so the CLI, TUI and `raygent.ask`
  behave as before; the web UI sends the mode explicitly and opens on Chat.
- **UI.** Chat and Coder tabs filter the sidebar and choose the mode of a new session; opening
  a session switches to its tab. The header shows the mode; Coder adds a bar with device,
  working folder (when tasks run here), model, shell/auto permission and run state.
- **Artifacts.** `internal/artifact`: node-local, private, immutable revisions with lineage,
  restore-as-new, atomic writes, 2 MiB and 200 revisions per artifact. Actions
  `raygent.artifacts`, `raygent.artifact`, `raygent.artifact_save`, `raygent.artifact_restore`.
  Only a typed `artifact` event makes a card; code fences never do.
- **Canvas.** Split pane at 1100px and wider, full-screen sheet below. Revision list, restore,
  source view, download, close (button, Escape, Android Back). HTML previews in
  `<iframe sandbox="allow-scripts">` from `/api/artifacts/{id}/{rev}/view`, served with a
  `sandbox allow-scripts` CSP: opaque origin, `connect-src 'none'`, no forms, pop-ups or
  top navigation; the app page adds `frame-src 'self'`. Markdown renders through the escaping
  renderer. On Android, HTML is shown as source with download, never run, because the
  `RaygentAndroid` bridge is injected into every frame.
- **Demo.** `make dev`, Chat tab, "Build a wave simulator I can play with": the scripted core
  saves the bundled wave simulator (sliders, pause, reset) as an artifact.
- **Unavailable paired desktop.** When "Run tasks on" names a device this one can't set up, the
  core is `remote.Unavailable`: every call fails with the reason, nothing runs here, and the
  status banner says so. A Chat request to a desktop too old for modes is cancelled and
  deleted there and fails on the phone.

Tests: `TestChatOffersNoToolsAndRefusesCalls`, `TestCoderIsTheDefaultAndKeepsTools`,
`TestOldSessionsLoadAsCoderWithoutGainingTools`, `TestRevisionsAreImmutableAndPersist`,
`TestLimitsAndBadInput`, `TestArtifactActionsAndRevisions`, `TestArtifactViewIsIsolated`,
`TestModeArgument`, `TestChosenDesktopUnavailableNeverRunsHere`,
`TestUnavailableDesktopFailsClearly`, `TestChatIsNotWidenedByAnOldDesktop`; browser suite
`ui/test/lib.test.js` (timeline, artifact cards, markdown escaping, modes, file names).

## Next, in order

1. **Sol contract for runnable previews (needs APV, then Sol).** Sol's app proxy deletes an
   app's CSP and applies its own (`internal/apphost/ui.go`, `ModifyResponse`), which forbids
   inline scripts. Under Sol the wave simulator therefore renders static; the canvas detects
   this (the server appends a probe that posts one message) and says so, with download.
   Proposed contract: for a response whose CSP starts with `sandbox` without
   `allow-same-origin` and sets `connect-src 'none'`, Sol keeps the app's policy instead of
   its own. Standalone and `make dev` already run previews.
2. **Real-browser check.** Install a browser for `make browser-test` (needs APV's yes) and run
   the manual smoke checklist below on desktop Firefox/Chromium.
3. **Coder daily use.** Git branch and dirty state in the Coder bar (needs a small read-only
   status action); diff view (old/new, hunks, binary) that separates pre-existing changes;
   handoff summary at the end of a run; never auto-commit, discard or push.
4. **Chat daily use.** Edit and resend without losing the prior turn; rename/archive in the
   menu; keyboard navigation; attachments that show name, type, size and where they go
   (today: text files up to 512 KB, inlined into the prompt); images gated on the model.
5. **Typed artifact creation by the real agent.** A Chat-safe way for the model to save an
   artifact (a typed reply format the core parses, not a tool with side effects), plus
   export/duplicate and an explicit "Send to Raygent".
6. **Artifacts across devices.** On the phone with "Run tasks on" a desktop, the desktop's
   artifacts aren't reachable yet: add `artifacts`/`artifact` to the remote protocol.
7. **Android preview.** Run HTML only once frames can be kept from the bridge
   (`WebViewCompat.addWebMessageListener` with an origin allow-list needs androidx, which the
   build doesn't have: ask). Check that Download works in the WebView (DownloadListener).

## Voice chat (milestone after the slice)

APV asked for voice chat like the Claude and ChatGPT mobile apps: it stays on like a phone
call, with feature parity between desktop and Android. Limits: speech starts only when the
person starts it, explicit microphone permission, no background recording, no cloud speech
service required, no new dependency or model download without asking.

Plan: a call screen (start, mute, end, live transcript) in the shared UI; turns go through the
same session as typed ones, in the current mode. Android: a foreground service of type
`microphone` with an ongoing call-style notification (end and mute buttons) that keeps the
call alive with the screen locked; system `SpeechRecognizer` (prefer offline) and
`TextToSpeech`. Desktop: the same screen; speech recognition needs a local engine because
Firefox has no Web Speech recognition and Chromium's sends audio to Google.

Needs APV's decision before work starts:
- Android permissions to add: `RECORD_AUDIO` (runtime prompt) and
  `FOREGROUND_SERVICE_MICROPHONE`. `Notification.CallStyle` needs API 31+; minSdk is 26, so
  older phones get a plain ongoing notification. Optional: a self-managed `ConnectionService`
  (`MANAGE_OWN_CALLS`) so it behaves like a real call (Bluetooth headset, audio focus).
- Desktop speech-to-text: a local engine (for example whisper.cpp with a model download) or
  typed fallback only. Either way, parity means the same call screen and controls.

Acceptance: the call starts only from a button; the notification is visible the whole time
the mic is open; locking the screen keeps the call; ending the call or the notification's
End stops the mic at once; no audio is stored or sent anywhere but the local recognizer;
transcripts appear as normal turns; Chat calls still have no tools.

On-device checklist: grant and deny the mic permission; call with the screen locked for five
minutes; Bluetooth headset; incoming phone call during a voice call; airplane mode (offline
recognition); kill the app from recents (the mic must stop).

## Run tasks on a paired desktop from the phone

Open: the two-device acceptance checklist on real devices: pick the desktop, start a Coder
task, answer a confirmation, cancel, lock the phone and reconnect, take the desktop offline
(expect a clear error and nothing running on the phone), and check that a contact can't use
the agent. Confirm cleanup after an interrupted session. Synthetic data only.

## Manual smoke checklist (desktop browser, `make dev`)

1. Chat tab is selected; only chats are listed; "New chat".
2. Send "Build a wave simulator I can play with": a reply streams, then a "Wave simulator" card.
3. Open: the canvas opens beside the chat (full screen in a narrow window); sliders and
   Pause/Reset work; the page can't open pop-ups or load anything from the network.
4. Source, then preview again; Download saves `Wave-simulator.html`.
5. Escape closes; Open again shows the same version; reload the page and reopen.
6. Coder tab: only Coder tasks; the Coder bar shows device, folder, model, permission.
7. Start a Coder task: tool steps and confirmations work as before.
8. Narrow window or phone: Back closes the canvas first, then the chat.

## Known failures

`make browser-test` can't run in the cloud sandbox: no Firefox (installing one needs APV's
yes). `ui/test/` is the first suite; it was checked under Node with a shim, not a browser.

## Parked

The `sandbox` branch is unreviewed WIP from a stopped run: review or drop it.
