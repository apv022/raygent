# Owner goals and daily planning

Enable Skills and ask “Remember my long-term goal of opening a studio for local
artists. This month I need to secure space. Samples now take priority over
lighting. Keep the oak decision.” Review the proposed replacement before
approving. In a new Chat ask “Plan my day around my current priority.” Enable
Tasks and Calendar for live information. The built-in skill is `owner-goals`.

Raygent keeps the short, owner-reviewed note in the existing
`~/SolDrive/Raygent/memory/goals.md` or the configured brain. No setup,
migration, extra database or background publisher is required. Keep the
brain private. Use dated corrections and retain important earlier decisions
and reasons. Optional Sol IDs point to live records. Only Sol owns tasks and
events. The skill calls for checking current outstanding items, calendar
availability, time zone, existing matches and receipts before proposing
changes. Missing access should be disclosed and any plan labeled tentative.
The skill grants no Sol permissions. Duplicate checking is procedural and
does not provide exactly-once delivery after an uncertain write.

## What a new conversation sees

Only identity.md and preferences.md enter the default memory block, at most
384 bytes per subject. AGENT.md remains the owner's standing instructions.
Older notes stay available through Memory. The Skills grant adds a memory
tool on runners with a learner. Requests use existing read/write rules.

- Search scans up to 256 recent subject files for a case-insensitive substring
  and returns up to three 320-character excerpts. Try a project slug or keyword.
- Read returns one subject by slug, file modification time and current revision.
  File dates describe the file, not when an owner made a decision.
- Upsert replaces the whole body with one line under the existing heading.
  Goals are limited to 1,200 bytes and subjects to 4 KiB. Read before changing
  an existing note. Keep unaffected facts. Stale changes fail.
- Forget deletes a whole subject from the synced brain. Both changes require
  one-time review and the current revision for an existing note. This does
  not erase history, other copies, or context already in a conversation.

The tool refuses tainted sessions. Never include credentials, transcripts or
others' private information. Secret detection is best effort. Retrieved facts
can reach the selected model and conversation history. Automatic learning skips
transcripts containing memory tool calls to avoid relearning rejected or
forgotten facts. It cannot edit goals.md. Search uses the runner's current
brain files. Verify sync on that device when a correction appears stale.

## Disposable acceptance

Run `go test -race ./internal/core -run 'TestMemoryOnDemand|TestOwnerDayAcrossRestarts|TestRequestSizeReport' -v`.
The synthetic ls fixture compares the previous memory formatting for the same
subjects against today's prefix. The block fell from 7,486 to 107 bytes
(about 1,871 to 26 tokens at four bytes per token). This measures only the
memory block. A scripted model and mock Sol exercise separate core instances,
a refused change, a priority correction and a plan using an existing task and
an upcoming event. No live account is involved.
