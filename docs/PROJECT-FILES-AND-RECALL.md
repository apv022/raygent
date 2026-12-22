# Project files and conversation recall

## Check or change one project file

In a dedicated Coder task, ask “Read lines 15–35 of notes.txt. Preview an exact replacement of Thursday with Friday. Show the diff before applying.” The existing shell tool accepts a structured file request instead of a command. All operations run inside that task’s project container. They use the same binding, shell rules and timeout controls as Coder. Ordinary Chat, host runners and legacy shared shells do not get this option.

Example sequence, with each revision supplied by the prior result

```json
{"file":{"action":"read","path":"notes.txt","start":15,"count":21}}
{"file":{"action":"preview","path":"notes.txt","revision":"<original SHA256>","old":"Thursday","new":"Friday"}}
{"file":{"action":"apply","path":"notes.txt","revision":"<original SHA256>"}}
{"file":{"action":"undo","path":"notes.txt","revision":"<result SHA256>"}}
```

- Use paths relative to /work. Hidden components, symlinks and multiply linked files are excluded. Reads cover UTF-8 text up to 1 MiB and return at most 100 lines and 4096 characters. The preview includes the first affected file line and a unified diff relative to that block. Use enough surrounding text for one exact match. Empty replacement deletes the match.
- Apply and undo require individual approvals. Only the latest preview and one reverse edit survive in the live session. Restart clears both. A changed revision fails closed. Writes lock the open file, recheck identity and content, preserve permission bits and rename a sibling temporary file. An unrelated writer can still race the final rename. Extended attributes and ACLs are not copied. Use Git for durable recovery. Multi-file transactions and host-side Git inspection remain out of scope.
- Operations use the Python already in the managed Coder image. No runtime installation or additional mount occurs. The task container and its installed software must be trusted for the result. Read content is untrusted data.

## Inspect a selected image area or PDF page

Ask Coder “Check page 2 of proof.pdf for the totals” or “Sample the top-left 80 by 40 pixels of chart.png.” Supply a previous revision to reject changed files.

```json
{"file":{"action":"inspect","path":"proof.pdf","start":2}}
{"file":{"action":"inspect","path":"chart.png","region":[0,0,80,40]}}
```

Inputs are capped at 8 MiB. Optional system Pillow samples PNG, JPEG or WebP up to 12 megapixels as a 4×4 grid of averaged RGBA values. Without it, whole PNG inspection reports header dimensions only. Optional system Poppler extracts up to 4096 bytes of text from one page. Missing tools produce an explicit limitation. Coder’s existing network policy applies. No pixels are routed to a vision provider. Returned text and sample values can reach the current model. These checks cannot verify layout, legibility or the meaning of an image. OCR, rasterization and video review are deferred.

## Find an earlier discussion

In a clean owner Chat with Skills enabled, ask “Find the previous conversation about the orchid fixture and cite its date.” The memory tool accepts `{"action":"history","subject":"orchid fixture"}`. Each request needs one-time approval to show excerpts to this model. Use ordinary memory search for current facts first. Matching historical text marks the conversation untrusted and blocks further private memory access and learning there.

Search uses case-insensitive literal matching on redacted owner prompts and final answers. Results include the runner-local session ID, UTC timestamp and speaker. It scans existing events, including those omitted from compacted model context. It creates no second index. Only other idle, unarchived, untainted local client Chats with Skills still enabled and allowed source log reads qualify. No Coder, scheduled, delegated, transferred, remote or deleted sessions. Revoking Skills on a source hides it from future searches. Already returned excerpts remain in the receiving chat.

Search considers up to 100 eligible chats in creation order, newest first, up to 20,000 events and roughly 2 MiB of recent text. Each source contributes at most 4000 recent events and roughly 256 KiB. Individual messages above 64 KiB are skipped. Return at most six excerpts. No match does not establish absence.

## Repeat the checks

Run `make check` and `make browser-test`. On Linux with bubblewrap, unshare, system Python and Poppler, run `RAYGENT_TEST_ISOLATED_FILES=1 go test -race ./internal/tools -run TestProjectFile -v` to execute the embedded helper in an offline disposable fixture. Pillow enables the region check. This test adapter never ships in the application.
