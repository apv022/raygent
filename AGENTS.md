# AGENTS.md

Raygent is APV's Sol-native personal AI agent (Go), distributed as a separate Sol-connected app like Raypass and Raychat. Raygent owns its Android APK and native features; on desktop the CLI/local web app connects to Sol. A Sol-free end-user product is not a compatibility target.
Read [docs/SPEC.md](docs/SPEC.md) (the design) and [docs/BUILD-PLAN.md](docs/BUILD-PLAN.md) first.
Default branch: `master`. The `m0-skeleton` branch name is old; everything on it is merged.

## Commands

```sh
make check         # gofmt + go vet + go test -race ./... ; must pass before you say done
make build         # bin/raygent
make dev           # local dev server
make browser-test  # UI tests in a headless browser
make evals         # acceptance scenarios with flawed mock models (internal/evals)
make package       # the Sol app package
make apk           # Raygent's separately installed, Sol-connected Android APK
```

## Rules

1. **Dependencies: stdlib + TOML + the Sol SDK, nothing else.** Justify any new one to APV first.
2. **Location and access are two separate choices of the owner** ([docs/EXECUTION.md](docs/EXECUTION.md)).
   Host, the selected device as its normal user, is the default; Podman is for code that is not
   trusted. Both have the same shell. Never run work as root, never move it from one place to the
   other by yourself, never let an update widen what a chat or schedule may do. Don't add a tool,
   prompt or permission layer for one app or command: the shell and the existing command line
   tools do it. A question about ordinary local work under Full Access is a bug.
3. **Priorities:** Build for Sol. Standalone use without Sol is not a requirement. Skills and memory are the main feature. Auto mode is the default; permission UX
   matters less. The UI must look better than Raychat's.
4. **The brain syncs, the rest stays local.** AGENT.md, memory/, skills/, rules/ and config.toml
   live in `~/SolDrive/Raygent`. Session logs, metrics, outputs, secrets and settings stay on the
   node. Ignore SolDrive conflict copies ("name (conflict from X date).md"). Never share that folder.
5. **Keys in Raypass,** encrypted and on every device. Never logged.
6. Releases: Raygent publishes its own tested APK and desktop builds; coordinate releases with Sol when needed. Raygent must not be bundled, vendored or pinned into Sol releases. Preserve historical downloads and prove discovery, pairing and data continuity for the transition. CI must be green first.

## Status (2026-12-27)

The overhaul of the loop, shell, access, schedules, providers, Sol, UI and voice is on master.
[docs/OVERHAUL.md](docs/OVERHAUL.md) is the handoff: where each part lives, what was measured and
what nobody has tested yet. Since v0.3.34 work runs on Host or in Podman, by choice
([docs/EXECUTION.md](docs/EXECUTION.md)); `internal/evals/device.sh` tests it on a real systemd and Sol. TASKS.md has the open work. Run `make evals` before and after any
change to the loop, tools or prompts, and compare.

## Working here (Claude Code, Codex, several agents at once)

This file is the single source of rules for every agent (`CLAUDE.md` just imports it). Several
agents may be working on this repo at the same time, possibly on different machines.

- **One task, one worktree, one branch.** `git fetch`, then
  `git worktree add ../<repo>-<task> -b <task> origin/<default-branch>`. Never edit a checkout
  another agent is using, and never leave work uncommitted in the main checkout.
- **Stay in your lane.** Touch only the files your task needs. If you have to change a shared
  contract (an API, a format, these rules), say so in your report.
- **Small green commits.** Run the checks above before every commit. Before merging, rebase on
  the latest default branch and run them again.
- **Authorship is APV's alone.** No `Co-Authored-By`, `Claude-Session`, "Generated with …" or
  similar lines in commits, PRs, tags or release notes.
- **Ask before anything outward-facing**, unless APV asked for it in this task: pushing to the
  default branch, force-pushing, tagging, releasing, deploying, opening public issues.
- **Write down what lasts.** Decisions and status go in this file or in the repo's docs, not in a
  tool's private memory. Other agents and other machines can't see that memory.
- **No machine-specific paths.** Don't assume `/home/apv`. Sibling repos are clones next to this
  one (`../sol`, `../raypass`). Secrets live outside git and are never committed or logged.

## Branches

Default branch only (APV, 2026-12-12): no feature branches, worktrees or PRs. Pull, small green commit, push; revert on the default branch if needed. Two files are canonical in every repo: AGENTS.md (rules; this file) and TASKS.md (open work, briefs, handoffs). Read both before starting; update TASKS.md in the same commit as the work.

## Runner isolation

A Coder task needs a project folder on the selected runner. On Host it works in that folder. In Podman bind only that canonical project read/write at /work in a rootless container of the task's own, reused across its turns alone; ordinary chats share one offline Workbox. Use pinned official Debian slim with basic development tools. No shared dependency cache, no fallback to Host, no parent mount, no implicit credential or socket mount in a container. Tasks handed over by a chat, and work started by other apps through Sol, always run in a container. Project selection never changes the owner's shared memory or identity.
