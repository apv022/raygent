# Project files and conversation recall

## Check or change project files

Chat and Coder read, search and change files with the tools in [SHELL.md](SHELL.md). `read` takes a page of a PDF as `offset` and a part of an image as `region` (x, y, width, height). Extracting PDF text needs Poppler in the box. No pixels are sent to a vision provider, so these checks cannot judge a layout.

## Find an earlier discussion

In a clean owner Chat with Skills enabled, ask “Find the previous conversation about the orchid fixture and cite its date.” The memory tool accepts `{"action":"history","subject":"orchid fixture"}`. Each request needs one-time approval to show excerpts to this model. Use ordinary memory search for current facts first. Matching historical text marks the conversation untrusted and blocks further private memory access and learning there.

Search uses case-insensitive literal matching on redacted owner prompts and final answers. Results include the runner-local session ID, UTC timestamp and speaker. It scans existing events, including those omitted from compacted model context. It creates no second index. Only other idle, unarchived, untainted local client Chats with Skills still enabled and allowed source log reads qualify. No Coder, scheduled, delegated, transferred, remote or deleted sessions. Revoking Skills on a source hides it from future searches. Already returned excerpts remain in the receiving chat.

Search considers up to 100 eligible chats in creation order, newest first, up to 20,000 events and roughly 2 MiB of recent text. Each source contributes at most 4000 recent events and roughly 256 KiB. Individual messages above 64 KiB are skipped. Return at most six excerpts. No match does not establish absence.

## Repeat the checks

Run `make check` and `make browser-test`.
