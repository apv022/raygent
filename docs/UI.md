# The web UI

Plain JavaScript modules in `ui/`, no build step. The Android app shows the same files in a WebView. Every value reaches the page through `html` (escaped) and every reply through `markdown.js`, which escapes first. The policy forbids inline styles.

## Work on it

- `make dev` serves it on http://127.0.0.1:8795/ with a scripted core and made-up data, with one chat for each state. In any chat `demo:batch`, `build`, `edit`, `partial`, `blocked`, `paused`, `table`, `offer`, `error` or `ask` plays that state.
- `make browser-test` runs `ui/test` (functions) and `ui/test/shell` (the whole page at phone and desktop sizes) in a headless browser. Set `SOL_BROWSER` to choose it.
- The demo uses the real scheduler and the real learner over temporary folders, so Schedules and Memory behave as on a runner.

## Where things are

| Part | File |
|---|---|
| Events into chat items | `lib.js` (`Timeline`) |
| Conversation, tool cards, approvals, offers | `timeline.js`, `tools.js`, `diff.js`, `ansi.js` |
| Plan strip, Continue, messages waiting for the end | `plan.js` |
| The line under the message: device, location, access, project, model | `context.js`, `models.js`, `access.js` |
| Commands that go on running, full logs | `processes.js` |
| Schedules and reminders | `schedules.js`, `when.js` |
| Memory and skills | `memory.js` |
| Settings | `settings.js` and one file for each larger section |
| Pages, popovers, side pane | `pages.js`, `pop.js`, `canvas.js` |
| Calls and dictation | `voice.js`, `call-words.js`, `voice-audio.js`, `dictation.js`, `read-aloud.js` |
| Updating in place | `dom.js` (`patch`) |

Requests for processes, logs, offers and Continue are only in `api-live.js`, those for schedules only in `api-schedules.js`. A runner that lacks one answers 501 and the page leaves the control out.

The modules import each other in circles. That works as long as a module only calls another one after the page has loaded, never at its top level.

## Owner routes

Background commands are listed, read and stopped with the actions `raygent.processes`, `raygent.process_log` and `raygent.process_stop`. The rest are requests only the page can make:

| Route | Body | Answer |
|---|---|---|
| `POST /api/process-input` | `{session, id, input}`, a Ctrl+C byte interrupts | `ok` |
| `POST /api/tool-log` | `{session, call, after, max}` | `core.LogChunk` |
| `POST /api/resume` | `{session}` | `ok` |
| `POST /api/automations` | `jobs.Action` | `jobs.Automations` |

A paired phone reaches the same controls on its runner over the paired connection (`internal/remote/controls.go`).

## Look

`app.css` holds the colours and sizes. Order of the sheets: Sol's kit, a plain base, the UI kit (`ui/uikit`, styles only), then `app.css`, which always wins. Colour is for meaning: amber waits for the owner, red failed or destroys, green ran well. Controls are drawn at 32 px and take a 44 px touch. One filled button per card.
