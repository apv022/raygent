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
make package       # the Sol app package
make apk           # Raygent's separately installed, Sol-connected Android APK
```

## Rules

1. **Dependencies: stdlib + TOML + the Sol SDK, nothing else.** Justify any new one to APV first.
2. **The Podman box is the sandbox** (`scripts/raygent-box.sh`). The core runs as container root
   and holds the API key, rules, sessions and memory. The shell runs as uid 1000 with no
   capabilities and can change only the mounted project. Keep it leak-free: the key and the rules
   must never be reachable from the shell. The `sandbox` branch on GitHub (an egress proxy and
   seccomp filter, unfinished and unreviewed) is parked: don't block features on it, and don't
   merge it without APV's go-ahead.
3. **Priorities:** Build for Sol. Standalone use without Sol is not a requirement. Skills and memory are the main feature. Auto mode is the default; permission UX
   matters less. The UI must look better than Raychat's.
4. **The brain syncs, the rest stays local.** AGENT.md, memory/, skills/, rules/ and config.toml
   live in `~/SolDrive/Raygent`. Session logs, metrics, outputs, secrets and settings stay on the
   node. Ignore SolDrive conflict copies ("name (conflict from X date).md"). Never share that folder.
5. **Keys in Raypass,** encrypted and on every device. Never logged.
6. Releases: Raygent publishes its own tested APK and desktop builds; coordinate releases with Sol when needed. Raygent must not be bundled, vendored or pinned into Sol releases. Preserve historical downloads and prove discovery, pairing and data continuity for the transition. CI must be green first.

## Status (2026-12-13)

v0.1.0-beta.5 released 2026-12-07: brain in SolDrive, Sol actions as typed tools, inbox notices,
APK "Connect to Sol", and "Run tasks on" another device over Sol. On master since: Chat and
Coder modes enforced in the core, versioned artifacts with a sandboxed canvas preview, and a
chosen desktop that can't be reached fails clearly instead of running on the phone, and voice
calls (Android call notification and microphone service; typed on desktop for now), and the
Coder changes view (branch, the task's changes apart from earlier ones, diffs, handoff), Chat
edit-and-resend with file pills and keys, and artifacts the agent writes in its replies (saved
by the core, no tool). The phone→desktop path still needs checking on real paired devices.
TASKS.md has the order.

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

Ordinary Chat shares one persistent rootless Workbox per execution device (v2: the runner's SolDrive root at /work, Raygent's brain read-only except Workspace, Sol state and vaults hidden, home and job scripts runner-local), with explicit networking kept separate. Chat tool calls follow the owner's runner-local access level, enforced in the core: see [docs/CHAT-ACCESS.md](docs/CHAT-ACCESS.md). Every new UI Coder task requires an explicit project directory on the selected runner. Bind only that canonical project read/write at /work in a dedicated rootless Podman container. Reuse it across turns and reconnects of that task alone. Use pinned official Debian slim with basic development tools. No shared dependency cache, host fallback, stale host-shell opt-in, parent mount, implicit credential or socket mount. Project selection never changes the owner's shared memory or identity.
