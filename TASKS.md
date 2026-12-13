# TASKS.md

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

## Now: Chat, Coder and Canvas working slice

Done in the core (this commit): sessions have a mode, `chat` or `coder`. A Chat session is
offered no tools, its prompt says so, and a tool call it makes anyway is refused as unknown.
The mode is logged; old sessions load as Coder with exactly the tools they logged. An empty
mode is Coder, so the CLI, TUI and `raygent.ask` callers behave as before (review: should the
web UI default be Chat?). `raygent.ask`/`raygent.start` take `mode`. Artifacts
(`internal/artifact`) are node-local, private, immutable revisions with restore-as-new,
2 MiB / 200 revisions per artifact; actions `raygent.artifacts`, `raygent.artifact`,
`raygent.artifact_save`, `raygent.artifact_restore`; preview at
`/api/artifacts/{id}/{rev}/view` with `sandbox allow-scripts` CSP (opaque origin, no network,
no forms, no pop-ups) and the app page limited to `frame-src 'self'`. The demo core answers a
Chat prompt about a wave simulator with a bundled interactive artifact.

Next: the UI (Chat/Coder navigation, Coder header, artifact cards, Canvas pane with
revisions; Android shows source and download instead of running HTML, because the
`RaygentAndroid` bridge is injected into every frame).

Acceptance: `make check` green; `TestChatOffersNoToolsAndRefusesCalls`,
`TestOldSessionsLoadAsCoderWithoutGainingTools`, `TestArtifactViewIsIsolated`,
`TestRevisionsAreImmutableAndPersist` pass.

## Run tasks on a paired desktop from the phone

Done: when the chosen desktop can't be set up, the phone gets an `Unavailable` core whose
every call fails with the reason; it no longer falls back to running here. Status says when
the desktop is unreachable. A Chat request to a desktop too old for modes is cancelled and
deleted there and fails on the phone. Tests: `TestChosenDesktopUnavailableNeverRunsHere`,
`TestUnavailableDesktopFailsClearly`, `TestChatIsNotWidenedByAnOldDesktop`.

Open: write the two-device acceptance checklist; confirm owner-only access and cleanup after
an interrupted session on devices. Artifacts made on the desktop aren't visible from the
phone yet (they live in the desktop's store). Synthetic data; don't claim device verification
without devices.

## Known failures

`make browser-test` can't run in the cloud sandbox: no Firefox, and there are no
`*/test/index.html` suites yet. Installing a browser needs APV's yes.

## Parked

The `sandbox` branch is unreviewed WIP from a stopped run: review or drop it.
