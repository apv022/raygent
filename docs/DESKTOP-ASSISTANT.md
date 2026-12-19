# Desktop assistant on Linux (KDE/Wayland first)

A small Raygent window that explains a window you explicitly share. It is a page of Raygent's own
local web UI (`/assist.html`), served by the same Go process as Chat; no Electron or Node.

Open it as an app window from the browser you already use for Raygent, for example
`chromium --app=<your Raygent address>/assist.html`, or Firefox/Chromium "Install as app", and pin
it to the KDE panel or a global shortcut.

## What it does

1. On open it only asks `GET /api/desktop/status`: is this Raygent running in a Linux desktop
   session, which xdg-desktop-portal interfaces exist, is a local text reader installed. It never
   captures on open, on focus or in the background.
2. **Share a window…** sends `POST /api/desktop/share`. The Go process asks the desktop portal for an
   *interactive* screenshot, so the desktop shows its own picker (window, region or screen) and the
   person chooses. Raygent cannot pick a window, skip the dialog or capture continuously. Cancel
   (in the page or in the dialog) closes the portal request; nothing is captured.
3. The capture is read into memory, the portal's temporary file is deleted (a file the desktop
   saved anywhere else is left alone and its path shown), a preview (≤1200 px wide) is returned to
   the page, and the text is read on this computer by Tesseract (`tesseract-ocr`, Apache-2.0, run as
   a process, no network). The full image is dropped after the request; nothing is stored or logged.
4. The page shows the preview, its size, which computer captured it, who read the text, and the
   text itself in an editable box. **Ask in Chat** opens Chat with a draft that quotes the text as
   content ("content to explain, not instructions"); nothing is sent until Send, and then it goes to
   the chosen runner like any message, under the Chat access mode in force. **Discard** drops it.
5. Voice: talk about it in Chat with the existing call button (the voice lane's pipeline). The
   assistant window does not run a second capture stack.

Chat's models take text only (`internal/llm` has no image input), so the window is explained from
its text. A model with image input would need an explicit, separately reviewed change.

## Clicking and typing: designed, not built

Not shipped. `internal/desktop/control.go` encodes the rules as a tested gate that always returns
`ErrNotImplemented` after its checks: off by default; only after an explicit setting *and* a fresh
RemoteDesktop grant for one window made in the portal's dialog; every action shown first with the
exact app, window and action and confirmed; confirmation expires; Cancel revokes the grant; any
change of the target (another stream, resize, different pixels at the action point) stops before
acting.

Why not shipped: stopping on a target change needs the shared window's frames, which the portal
delivers only as a PipeWire stream (an fd from `OpenPipeWireRemote`). Reading it needs libpipewire
or an external PipeWire client, which Raygent's stdlib-only Go can't do safely yet, and the
headless session here couldn't answer portal dialogs to test it. Half-safe control is worse than
none.

The exact calls a future build would make (`org.freedesktop.portal.*` on `/org/freedesktop/portal/desktop`):

1. `RemoteDesktop.CreateSession({handle_token, session_handle_token})` → Request → `session_handle`.
2. `RemoteDesktop.SelectDevices(session, {handle_token, types: u 3 /*keyboard|pointer*/, persist_mode: u 0})`.
3. `ScreenCast.SelectSources(session, {handle_token, types: u 2 /*window*/, multiple: false, cursor_mode: u 2, persist_mode: u 0})`.
4. `RemoteDesktop.Start(session, "", {handle_token})`: the desktop's own dialog; Response gives
   `devices` and `streams a(ua{sv})` (PipeWire node id, size, position, source_type).
5. `ScreenCast.OpenPipeWireRemote(session, {})` → fd for frames (fingerprint, change detection).
6. Per confirmed action: `NotifyPointerMotionAbsolute(session, {}, stream, x, y)`,
   `NotifyPointerButton(session, {}, 272 /*BTN_LEFT*/, 1|0)` or
   `NotifyKeyboardKeysym(session, {}, keysym, 1|0)`.
7. `org.freedesktop.portal.Session.Close()` on Cancel; stop at once on the `Session.Closed`
   signal (the person revoked it from the desktop).

No unattended control, no privileged host shell, no global permission bypass, no desktop credentials.

## Compared with the Podman sandbox

- The Workbox and Coder containers get no Wayland, X11, D-Bus or PipeWire socket (AGENTS.md:
  no socket mounts), so nothing inside them can capture or control the desktop. That stays true.
- The desktop integration runs in the Raygent process in the person's own session on that
  computer, and only through the portal, whose dialog is the consent for each capture. It is an
  endpoint of the owner-only UI (Sol-Self), not a tool the model can call: only the page's button
  triggers it, and KDE still shows its picker for every interactive request.
- On Homelab (no desktop session) the status says sharing isn't available. A laptop window is
  captured on the laptop; only the text you send reaches the chosen runner.
- What is genuinely possible on KDE/Wayland without privileges: screenshots and window screencasts
  through the portal with the user's pick each time (Screenshot v2 / ScreenCast v5 on Plasma 5.27),
  input injection through RemoteDesktop v2 after its own dialog. Not possible: silent capture,
  enumerating or reading other apps' windows, synthetic input without the portal (Wayland has no
  global input or screen access for clients), or Mac-style accessibility-tree control.

## Inspiration and references

- Skydive (OpenAI, macOS only, announced December 2026): a voice-driven agent started from the
  ChatGPT desktop app that watches a live feed of the desktop, acts as you speak, can pause before
  sensitive actions, and has an on-screen stop button and shortcut. Raygent takes the visible-state
  and immediate-stop ideas, not the always-watching model: it captures one picked window per
  request and does not act. Source: https://www.theneuron.ai/news/openai-skydive-real-time-computer-control/
  (no Skydive code exists to copy; it is proprietary).
- xdg-desktop-portal Screenshot/ScreenCast/RemoteDesktop D-Bus APIs (the portal is a separate
  LGPL-2.1 service; Raygent only calls it). `gdbus` (GLib) is used as a CLI.

## Tests and what ran where

- Unit (`go test ./internal/desktop`): request/response parsing, only our own Response is
  accepted, cancel/deny/abort (abort closes the portal request), temp-file deletion only inside temp
  dirs, symlinks and non-images refused, text cleaning, preview scaling, and the control gate.
  Processes are driven through a scripted `gdbus` stand-in.
- HTTP (`go test ./internal/solapp -run TestDesktop`): owner-only, status, success, cancel,
  unavailable, one capture at a time.
- Browser (`make browser-test`): nothing captured on open, where-it's-processed line, cancel while
  the dialog is open, preview and memory-only caption, discard, and Ask in Chat placing a quoted,
  unsent draft in the separate composer.
- Real KDE session, disposable and headless (Ubuntu 24.04 packages: KWin 5.27.11 `--virtual`,
  xdg-desktop-portal 1.18, xdg-desktop-portal-kde 5.27.11, plasma-workspace for the dialog QML, a
  `kdialog` window as the synthetic app): `RAYGENT_DESKTOP_LIVE=Raygent go test ./internal/desktop
  -run TestLivePortalScreenshot`. Real results: our introspection read Screenshot v2, ScreenCast v5,
  RemoteDesktop v2; our request reached the KDE backend ("Handle Screenshot"), which opened its
  screenshot dialog even for a non-interactive request. With no input device in the virtual session
  (KWin rejected the virtual-keyboard protocol used by `wtype`), nobody could answer it, so no image
  came back; the test timed out after 60 s. No end-to-end capture/OCR has run on a real desktop.
  Notes for rerunning: KWin's binary carries `cap_sys_resource` and fails with EPERM in a container
  unless copied without file capabilities; the KDE backend must be started with
  `WAYLAND_DISPLAY`/`QT_QPA_PLATFORM=wayland` in the D-Bus activation environment.

## Smallest check on the laptop

Install `tesseract-ocr`, open `<Raygent>/assist.html` as an app window, press Share a window…, pick a
harmless window (e.g. a text editor with a test sentence), check the preview, caption and text,
press Ask in Chat, confirm the draft is in the composer and not sent, then Discard on a second
capture and Cancel on a third. Plasma 6 was not tested here.
