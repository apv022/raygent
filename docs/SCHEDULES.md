# Schedules and local hooks

## Ask in the conversation

In your existing Chat or dedicated Coder task, try this single prompt.

> Start the long scrape in the background. Set up a one-time completion hook first, save its log and exit status, and end this turn once it starts. When it finishes, verify the result and report counts and any failures here. Leave everything for my review. Do not submit anything.

If the process is already running, say **“Watch the existing process using its
status file. Don't restart it. Report here once it finishes or fails.”** An
existing process needs an observable completion condition. A log that merely
stops growing cannot establish success.

Other examples

* “Remind me in 20 minutes to check the build.”
* “At 7 am Vancouver time every weekday for the next five runs, summarize this project's changes here.”
* “Every 15 minutes, up to eight times, check with the shell whether the export is ready. Stay quiet until it is, then report here once and stop.”
* “List this chat's schedules.” “Move the morning summary to 8 am for five runs.” “Pause the export check.” “Delete the build reminder.”

Raygent offers the model the native **follow_up** tool on an eligible owner
turn. One ordinary approval authorizes the exact proposed job, even on Full
Access. Review the trigger, runner, instructions and total starts. A paired
administrator can approve remotely. No ID copying, Raychat, system cron or
Settings setup is needed. Shell calls still follow that conversation's current
policy. Declining activation leaves the job unarmed.

Timers count from activation. Repeat and conditional runs accept intervals of
at least one minute or five-field cron in an IANA zone. Each in-chat authorization
covers 1–24 total starts, default one. Updating a schedule authorizes a fresh
total. Scheduled turns cannot create, edit or extend jobs. During a condition
check the model can end the check with **wait_for_next_check**. This records
the check without an unread alert. A final answer, error or exhausted limit
ends the watch. Even a quiet check can spend credits. For long processes,
prefer the single completion signal.

### How a background command reports

A command started with `shell` and `background: true` wakes its chat by itself when it ends ([SHELL.md](SHELL.md)). The completion signal below is for work that something else runs.

The completion tool returns a random, one-use signal name valid for 48 hours.
The agent uses the normal shell to run a detached command, redirect its streams
and create the empty success or failure file only at exit. Coder uses the
selected project mount at /work. Chat uses its runner-local /scratch mount
and needs the run grant. The scheduler only checks the two exact names for a
zero-byte regular file. It never opens the file, follows a signal symlink,
runs the command on the host or exposes a host socket. The signal is untrusted.
Anyone with write access and the signal name can trigger this one preapproved
turn. Verify the actual log and exit status before claiming success.
A synthetic signal digest identifies this completion, not an application pass.
Use the producing command's own recorded ID for any exact pass lookup.

The signal can outlive the original turn and a runner app restart. Keep the
workbox running. Rebooting, resetting it or revoking access can stop the
underlying process. Pausing or deleting a hook prevents future delivery but
does not kill an independent process. Empty signal files can be removed after
delivery. Delivery is deduplicated. A crash during an already claimed turn
requires review and may prevent a reply. See recovery below.

## Optional owner controls and external producers

Open the existing Chat or dedicated Coder task on the intended Sol runner.
In **Settings → Schedules & hooks**, check the title and runner. Enter fixed
instructions, an IANA time zone, a daily starts limit and exactly one trigger.
Save disabled. Check the model, runner, project, prompt and budget before
selecting **Enable paid or local runs**. That one action authorizes
the fixed instructions to run with the conversation's current permissions.
Upgrade both ends first. Schedules enabled under v0.3.30 pause once on
upgrade for review. Pending work is cleared and prior event receipts stay
recorded. Check the log before deciding whether to start a missed task. A remote controller must be a paired
Sol administrator. A switched runner never takes over the job. Return to
the original runner to pause it. Pause stops outstanding work and prevents
future runs. Cancel affects only pending or active work. To edit, pause first.
Refresh status for the next occurrence and up to 20 lifecycle entries.

* For a morning report use `0 7 * * *` and your own zone. Five numeric
  fields represent minute, hour, day, month and weekday (Sunday 0).
  Lists, ranges, wildcards and steps are supported. Local clock changes
  can skip or repeat an hour. Each real occurrence counts toward the cap.
  Alternatively use an elapsed interval such as `6h` or a future RFC3339
  instant with an explicit offset.
* For a hook leave the time blank and enter an exact event name such as
  `pass_complete`. On that runner use its installed Raygent launcher under
  the Sol app's OS account. The app must be running. There is no public HTTP listener. This CLI route is separate from in-chat completion. The private terminal socket checks
  both ends' OS identity. Use the matching app version.

```sh
raygent jobs list
# Replace SCHEDULE_ID with the ID displayed in Settings.
echo '{"event":{"id":"trial-1","kind":"pass_complete","data":{"new":"4","failures":"1"}}}' |
  raygent jobs dry SCHEDULE_ID
```

Dry checks the binding and event without storing a receipt, running a model
or changing the schedule. To deliver after enabling, replace `dry` with
`emit`. An accepted event can spend credits. Give each actual pass one
stable ID and retry with that same ID only. Duplicate is success. Retry
busy or unavailable deliveries with bounded backoff. Use a trusted worker
and absolute launcher path outside the writable project. A producer running
under the owner's OS identity is trusted host code. Never mount a socket,
runner configuration or hook credentials in a project container.

Input is at most 8192 bytes. Event IDs use 1–128 ASCII letters, digits,
period, underscore, colon or hyphen. Raygent stores their digests. The
model receives `event_sha256` (lowercase SHA-256 hex of the complete ID)
and a `counts` object as explicitly untrusted data. Use random opaque IDs.
An application can look up that digest locally for exact event membership.
Never substitute the newest event if a match is missing. Supply up to twelve
decimal strings (0–1000000000) under count, total, ok, failed, failures,
errors, new, updated, closed, filtered, duplicates, skipped, pending,
completed or warnings. No free text, command, prompt or target is accepted
from event data. Other envelope metadata is discarded.

## What runs

The same conversation receives a scheduled notice, an assistant answer
and a per-browser unread indicator. Enable existing Inbox notifications
for generic completion, failure or approval alerts. Delivery depends on
Sol connectivity. No alternate identity or user message is created.
Model requests can include conversation history and tool outputs. Choose
a local model for private work or authorize that disclosure to your provider.
Keep secrets out of prompts.

The runner starts the usual conversation turn. Chat uses its existing
Workbox and grants. Dedicated Coder uses the same project, shell, access
level and network as a manual turn. Changing those permissions affects
scheduled work too. Enabling a schedule grants no additional tool or host
access. Explicit schedule restrictions still apply. A new turn starts with
fresh per-task approvals. If a command normally needs approval, it waits
and can time out. The owner can revoke access or pause the job.

A hook reports as soon as the turn finishes. For a separate morning recap
use a second daily schedule asking for the previous results. Instructions
such as “draft only” guide the model. They cannot prevent a tool already
authorized by the owner from making changes.

## Recovery and limits

Keep the runner app running. A stopped machine cannot wake itself. Missed
runs are eligible within half a period (2 minutes to 2 hours, 2 hours for
a one-off or event). Older occurrences are collapsed. Enabling starts a new
clock. Clocks advance and leases are synced before dispatch. An interrupted
claim disables that schedule for review. No model call is retried after
dispatch. Busy chats have up to six admission attempts. One scheduled run
can be active per runner. Accepted events wait five seconds and a hook
admits at most one pending pass, with at least one minute between starts.
The runner keeps at most 32 jobs and 4096 event IDs per hook. Replace a
full hook with a new ID and point the producer at it for future events.

Node-local state lives in schedules/jobs.json under the private state
directory. It is intentionally separate from editable, synchronized brain
files. The owner chooses 1–24 starts per UTC day per job. Each run has at
most six model requests, 4096 requested output tokens per response, a
48000-token usage and context check and a ten-minute model inactivity
timer. Runner limits still apply. Token estimates and provider reporting
are not a billing guarantee. Set provider-side spend limits as well.

## Which clock is used?

Raygent takes the instant from the runner and the time zone from your browser
or phone. The terminal uses TZ or the local zoneinfo link. Each conversation
remembers the last valid zone across restarts. A schedule uses its own saved
zone even while you travel. Without a known zone the clock is labelled UTC.
Ask “What time is it in Moscow?” for a local conversion. No time service is
needed. Ordinary model usage still applies.

For Sol Tasks, Raygent converts structured due values of yesterday, today
and tomorrow to calendar dates in the turn's zone. It asks the model to
supply structured fields if a quick entry could use the Sol host's date.
Existing tasks are unchanged.
