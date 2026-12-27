# Schedules

Reminders and automations live in a conversation. You say what you want, Raygent sets it up with its **schedule** tool, and the result arrives in the same chat.

* "Remind me at 5 to call Sam."
* "Every weekday at 8 check the backup log. Tell me only if something is wrong."
* "Watch the price on that page and tell me when it changes."
* "When that build ends, run the tests."
* "Every 15 minutes until the export is there, then load it."
* "What is scheduled?" "Move the morning check to 9." "Pause it until I say so." "Delete the build reminder."

## Two kinds

| Kind | What happens | Cost |
| --- | --- | --- |
| reminder | Your words appear in the chat at the time | None, no model is called |
| work | Raygent does the task in the chat, in the place and at the access level the chat had when it was made | One ordinary turn |

## What can start one

| Trigger | Example | Notes |
| --- | --- | --- |
| `at`, `in` | `tomorrow at 9`, `20 minutes` | Once |
| `every` | `15 minutes`, `weekday at 8`, `month on the 1st at 9` | At most once a minute |
| `cron` | `30 7 * * 1-5` | Five fields |
| `when` | `test -f export.csv` | A shell command, checked until it exits 0. Then once |
| `when_changed` | `curl -s example.com/price` | A shell command. Each time its output differs from the last look. The first look only saves the output |
| `when_ask` | `the parcel has arrived` | The model checks and stays quiet until it is true. Then once |
| `on` | `process:ID`, `task:CHAT`, `file:PATH`, `sol:answer`, `sol:person`, `event:NAME` | Something happened. `process` and `task` happen once. `sol:answer`: you answered one of Raygent's requests in the Sol inbox. `sol:person`: a contact changed |

Commands are checked every 5 minutes unless `check_every` says otherwise. They run where the schedule runs, need no model and have 50 seconds. A finished background command starts its schedule at once, with the exit code and the end of its output.

Options: `quiet` (a run with nothing to report leaves no message), `until`, `runs` (total), `per_day` (default 288 starts), `tokens_per_day` (default 4,000,000 model tokens), `zone`.

A run can leave a note for the next one, such as the values it saw. That is how "only if it changed" also works for things that need judgement.

## Permission

Setting a reminder, pausing, cancelling and deleting do not ask. Work that will use tools asks once in Always Ask, with a summary of when, where and what. Full Access does not ask, Read Only refuses. A schedule keeps the location and access its chat had when it was made; edits, pauses and restarts change neither. Narrow the chat and the runs are narrower too, widen it and they are not. **Use the chat's** on the Schedules page, or `raygent schedules place ID`, takes over what the chat has now. One from before v0.3.34 stays in its container at the chat's level.

Nobody waits for an answer during a run. A step that needs you is skipped, the rest is done, and the question stays in the chat ([Access](EXECUTION.md#access)). A scheduled run cannot make or change schedules. On a paired device only an administrator can approve one.

## Time zones

A schedule keeps the zone you were in when you made it, also while you travel. "Every day at 8" stays at 8 when the clocks change. A time that is skipped in spring runs right after the gap. One that comes twice in autumn runs the first time. An interval such as `6h` counts real hours.

## Restarts, limits and failures

* Schedules run inside the Raygent app on the runner. State is saved before anything starts, so one due time never starts twice.
* After downtime the newest missed run happens once, says that it is late and how many it stands for. A late reminder says when it was due.
* A run that was cut off by a restart gets one second attempt, which looks at what the first one did. If that is cut off too, the chat says so.
* A busy chat makes a run wait. Runs that pile up meanwhile become one.
* At most three runs work at the same time. A run that would start while the last one still goes is skipped.
* A day's starts and tokens are limited per schedule. When a limit is reached the chat says so once, and it goes on the next day. A run that uses up the tokens stops with a note of where it is.
* After a failure a repeating schedule rests for 1, 5, 15, then 30 minutes. After 5 failures in a row it pauses and says why.
* A deleted or archived chat pauses its schedules.
* The runner keeps 200 schedules and 50 runs of each. Finished ones make room for new ones.

Set a spending limit with your provider as well. Token counts are what the provider reports.

## For interfaces: the owner API

`core.Automator` has one method, `Automations(ctx, jobs.Action) (jobs.Automations, error)`. The app, a paired device, the terminal and Sol all end there. The types are in `internal/jobs/automation.go`.

| Way in | How |
| --- | --- |
| Web UI | `POST /api/automations` with a `jobs.Action`, returns `jobs.Automations`. Same headers as the other settings calls. Errors are 409 with a plain sentence |
| Paired device | method `automations` in `internal/remote`, client `(*remote.Client).Automations`. Administrators only |
| Sol, reading | action `raygent.schedules` `{id?, session?}`. With an id, its history |
| Sol, changing | action `raygent.schedule` `{op, id}` with `pause`, `resume`, `run`, `cancel` or `delete` |
| Terminal | `raygent schedules`, `raygent schedules history\|pause\|resume\|run\|cancel\|delete ID`, `--json` for all fields |

Request:

```json
{"op": "list", "session": "", "device": ""}
{"op": "create", "session": "CHAT", "spec": {"kind": "reminder", "text": "Water the plants", "every": "day at 7:00", "zone": "Europe/Berlin"}}
{"op": "update", "id": "ab12", "spec": {"every": "day at 8:00"}}
{"op": "pause", "id": "ab12"}
{"op": "history", "id": "ab12", "limit": 20}
```

`op` is `list`, `create`, `update`, `pause`, `resume`, `run`, `cancel`, `delete` or `history`. `run` starts it now as well, `cancel` stops the run in progress and keeps the schedule. `list` without `session` covers all chats. `spec` takes the triggers and options above plus `title`, exactly one trigger on create, and on update only what changes. `device` is empty for the runner in use.

Answer:

```json
{"id": "ab12", "note": "Scheduled.", "automations": [{
  "id": "ab12", "title": "Water the plants", "session": "CHAT", "session_title": "Home", "node": "desk", "mode": "chat",
  "kind": "reminder", "text": "Water the plants",
  "trigger": {"type": "cron", "label": "every day at 07:00", "cron": "0 7 * * *", "zone": "Europe/Berlin"},
  "state": "active", "next": "2027-01-05T07:00:00+01:00", "starts": 3, "today": 1, "per_day": 288, "tokens": 0, "tokens_per_day": 4000000,
  "last": {"id": "ab12/...", "status": "done", "due": "...", "started": "...", "ended": "..."}}],
 "runs": []}
```

* `state`: `active`, `running`, `waiting` (due, the chat is busy), `paused`, `done`. `reason` says why it is paused or done, empty for your own pause.
* `trigger.type`: `at`, `every`, `cron`, `when`, `when_ask`, `when_changed`, `process`, `task`, `file`, `sol`, `event`, `completion` (from older versions). Show `label`.
* Run `status`: `claimed`, `running`, `done`, `quiet`, `failed`, `cancelled`, `interrupted`, `skipped`. `why` explains it, `missed` counts older runs it stands for, `tokens` what it used.
* In the chat a run opens with the event `scheduled` and ends with `schedule_notice`. A reminder is `scheduled`, `text`, `done`, `schedule_notice`. During a running task it is a `notice` with kind `schedule`. Quiet runs have no `schedule_notice`.

## For the engine: saying that something happened

`(*core.Agent).Happened(chat, what, key, at, data)` tells the schedules of a chat, or of all with an empty id. `what` is `process:ID`, `task:CHAT`, `event:NAME` or `sol:WHAT`, and `key` names the one occurrence. Do not hold a session lock. `core.Notifier.Notify` with kind `process` and the process id as `Source` calls it by itself. If a schedule waited for that process, it takes the turn and the notice goes in front of it, so there is one turn and not two. The end of any chat's task calls it too, and `internal/appcore` passes on Sol's own events while a schedule waits for them. Sol tells an app about its own inbox items and about contacts only. For news in another app, such as a new message, use `every` or `when_ask` and let Raygent look with its Sol tools.

## Outside producers

A program under your own OS account on the runner can set off a schedule with `on: event:NAME`.

```sh
raygent schedules
echo '{"event":{"id":"trial-1","kind":"pass_complete","data":{"new":"4","failures":"1"}}}' |
  raygent jobs dry ID
```

`dry` checks the event and runs nothing. `emit` delivers it. Give each real event one stable id. "duplicate" is success, retry "busy" later with the same id. There is no public listener.

Input is at most 8192 bytes. Ids use up to 128 letters, digits, `.`, `_`, `:` or `-`. `data` holds up to twelve counts under count, total, ok, failed, failures, errors, new, updated, closed, filtered, duplicates, skipped, pending, completed or warnings. Anything else is refused or dropped, so a producer cannot send words to the model. The model gets the SHA-256 of the id and the counts, marked as untrusted.

## Files from older versions

State is in `schedules/jobs.json` in the runner's private state folder, not in the synced brain. Jobs of the earlier `follow_up` tool and of **Settings → Schedules & hooks** load as they are and keep their history, limits and one-time completion signals. The **Schedules** page of the web UI uses `POST /api/automations` with a `jobs.Action`; `POST /api/schedules` with a `jobs.Request` stays for events and older callers. Schedules enabled before v0.3.31 pause once for review.

## Which clock is used?

The time comes from the runner, the zone from your browser, phone or terminal. A conversation remembers the last zone. Without one the runner's own zone counts. "What time is it in Moscow?" needs no web request.

For Sol Tasks, Raygent turns due values of yesterday, today and tomorrow into dates in the turn's zone.
