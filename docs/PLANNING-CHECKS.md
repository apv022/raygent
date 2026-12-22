# Planning checks and review skills

In Settings select the runner, then open **Planning checks**. Choose Every day
or a weekday, time and IANA zone. For example, Monday at 08:00 in America/Denver
covers Monday through Sunday. Use **Schedule check**. A daily check covers one
local date. Only one check can be enabled on each runner. Cancel before replacing
it or moving devices. Switching runners leaves the original check in place.

**Refresh** shows next run, last scheduled slot, outcome, open tasks due within
the window, earlier overdue tasks and Calendar occurrence count. Tasks without
due dates are outside these counts. Sol notices default off and need existing
runner notification settings. A successful check supplies counts to new owner
Chats that day. With Skills, Tasks and Calendar enabled, ask “Use weekly-goals
to review this week against my priorities.” The interactive skill reads the
[existing goals note](OWNER-GOALS.md) and current Sol data. The scheduled job
only reads counts and never calls a model or changes the note.

## Recovery

The Linux or macOS runner must be open. It checks on startup and every 30 seconds.
A skipped clock minute skips that occurrence. A repeated minute runs once.
After downtime the latest eligible slot runs within four hours on the same
local date. Older slots do not generate a backlog. A read gets one automatic
retry for unavailability within a shared 25 second deadline.

After failure or interruption, refresh and select **Retry this check once**
within that window. The runner saves the request against the observed revision
and exact slot. The next poll attempts one fresh read under current permissions.
Restart preserves queued work. Once claimed, a crash marks it interrupted.
Cancellation removes the schedule and counts. It cannot retract a notice
already sent. An uncertain send stays unconfirmed and cannot be replayed.
Use current clients and runners together. Older runners refuse weekly creation
and cannot load active weekly schedules. Cancel before downgrading.

## Two on-demand reviews

* Ask for `coder-verification` in the originating Chat. The `coder_task`
  result reports the linked session and aggregate tool receipts since the
  latest prompt, capped at 1,024 recent events. Partial means the prompt
  fell outside that view or is absent. Open the task for actual changes
  and test exits. Supply independently trusted build, CI and signed release
  evidence for the exact candidate. No automatic release access is added.
* Ask for `server-check` to interpret operator-provided evidence. Only the
  owner runs the optional source checkout helper on a trusted workstation.
  It requires Python 3, OpenSSH, a dedicated read-only account already
  approved for these probes, its public identity backed by a local agent
  and an independently verified host key already in known_hosts. Review
  the script first. Never provide keys, agent sockets or logs to Chat.

Example syntax with a fictitious host and units follows. Passing the target
explicitly authorizes one connection. Use only an approved destination.

```sh
python3 scripts/server-check.py --approve-read-only audit@fixture.invalid \
  --public-key /example/audit.pub --backup-unit backup.service \
  --verification-unit verify.service
```

The fixed Linux probes use systemctl is-system-running, df for / and systemctl
show on the two named services. They require systemd with Unix timestamp
support. The helper disables SSH config, forwarding, connection sharing and
interactive prompts. It caps stdout at 4 KiB and limits SSH to 15 seconds.
Review the numeric summary before sharing. Clocks must agree. Missing or
unloaded units, unsupported output and failed connections can leave evidence
unknown. Successful exits cannot establish which snapshot was covered.
Require independent snapshot, integrity and restore records. The helper
never reads backup contents, starts units or attempts recovery.

## Disposable verification

```sh
make check
SOL_BROWSER=/path/to/chromium RAYGENT_TEST_PLANNING_BROWSER=1 \
  go test -race -count=1 ./internal/appcore -run 'TestPaired(Daily|WeeklyRetry)' -v
python3 scripts/test-server-check.py
```

The browser fixture uses Python Playwright and in-memory paired Sol devices.
The server fixture mocks process launch and makes no connection.
