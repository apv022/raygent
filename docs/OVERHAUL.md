# The December 2026 overhaul: handoff

APV asked for a Raygent good enough to use every day in place of ChatGPT, Claude and separate coding agents. The shell and the agent loop came first, side by side. Released version before: v0.3.32 (a8ddf12). This page is where another agent picks up.

## Where things are

| Part | Code | Read |
| --- | --- | --- |
| Loop: goal, plan, batches, finish check, resume, compaction | `internal/core/{loop,finish,work,plan,batch,resume,compact,trim}.go` | below |
| Where work runs: Host or Podman | `internal/core/{location,access}.go`, `internal/tools/{place,host}.go`, `internal/sandbox/hostenv.go` | [EXECUTION.md](EXECUTION.md) |
| Every decision about a call | `internal/core/{decide,policy,approvals}.go`, `internal/tools/{access,scope,shellscan,outbound}.go` | [EXECUTION.md](EXECUTION.md#access) |
| Shell, processes, files | `internal/proc`, `internal/fileops`, `internal/runner`, `internal/sandbox` | [SHELL.md](SHELL.md) |
| Schedules and reminders | `internal/jobs`, `internal/core/{schedule,schedule_tool}.go` | [SCHEDULES.md](SCHEDULES.md) |
| Providers | `internal/llm`, `internal/chatgpt` | [PROVIDERS.md](PROVIDERS.md) |
| Sol | `internal/sollink`, `internal/tools/{solfind,soldo}.go`, `internal/fakesol` for tests | [SOL-NATIVE.md](SOL-NATIVE.md) |
| Offers, memory, skills, MCP | `internal/core/{butler,offers}.go`, `internal/learn`, `internal/mcp` | [RESEARCH-SKILLS.md](RESEARCH-SKILLS.md) |
| Web and phone UI | `ui/*.js`, one module per part | [UI.md](UI.md) |
| Voice | `internal/voice`, `internal/solapp/phone_call.go`, `ui/voice*.js` | [VOICE-CALLS.md](VOICE-CALLS.md) |
| Acceptance suite | `internal/evals` | [EVALS.md](EVALS.md) |

## How the loop works now

* A reply without a tool call no longer ends the task by itself. `finish.go` compares it with recorded state: open plan steps, unprocessed batch items, checks that failed or never ran, promises such as "Next I will". The model is told what is missing, a few times at most, then the task ends honestly as partial or blocked.
* Big lists go through the `batch` tool, which stores every item and its result on disk, so nothing depends on the model remembering them.
* The owner's request, plan and batch counts survive compaction word for word. A restart resumes the task by itself.
* Limits pause a task with a Continue button. They no longer throw the work away. Defaults: 400 model calls, 8 million tokens and 4 hours a task, 40 million tokens a day (`[limits]` in config.toml). A provider bill can grow with them: set lower ones for a paid key.
* What changes from call to call (clock, plan, running commands) stands at the end of the request, so provider caches keep working.

## v0.3.34: Host by default

APV, 27 December: Raygent must be "a genuinely useful personal agent, not an agent trapped in a container". It had answered "remove the Nextcloud share" with fifteen steps of research and instructions, because Chat's shell ran only in an offline container without the `sol` command. Now location and access are two choices of the owner, Host is the default, and one shell works in both. A reply that hands the steps back is sent back once to take them (`handsOver` in `finish.go`). The Coin transcript that asked for no reason never reached this repo: its test is a reconstruction from Coin's own setup guide.

Three independent reviews found 43 points. The ones that mattered are fixed, each with a test: an "always" that covered more than it named, a program on Host that a chat in Podman could still type into, a schedule for Host rewritten from Podman, a yes used in the other place, private files reached through a redirection. Left as they are, and said in EXECUTION.md: what a program can read as your user, and git settings of a stranger's repository.

| Checked for v0.3.34 | Result |
| --- | --- |
| Real `systemd --user`, real Sol daemon, real commands, scripted model (`device.sh`) | 11 of 11 |
| Rootless Podman, with hostile code (`box.sh`) | 19 of 19 |
| All other jobs, with folders written by v0.3.33 (`make evals`) | 57 of 57 |
| Page tests in Chromium and in Firefox | 160 of 160 |

## Measured

The same scripted, flawed models on the same 79 jobs, v0.3.32 against this version. The model is a script, Sol is a test network, commands and Podman are real.

| Group | Before | After |
| --- | --- | --- |
| loop: coding, 622 records, compaction, crashes | 1 of 18 | 18 of 18 |
| shell on the host | 5 of 8 | 8 of 8 |
| shell in rootless Podman | 11 of 16 | 16 of 16 |
| schedules and reminders | 5 of 9 | 9 of 9 |
| access levels | 4 of 7 | 7 of 7 |
| offers, memory, skills | 3 of 7 | 7 of 7 |
| Sol apps | 0 of 3 | 3 of 3 |
| provider trouble | 2 of 7 | 7 of 7 |
| upgrade, several clients | 4 of 4 | 4 of 4 |
| All | 35 of 79 | 79 of 79 |

Work left undone but reported as finished: 33 jobs before, none after. It says that the engine does its part with models that behave like these. It does not say how good a real model is.

## Not tested

* Any live model or provider, including the new Anthropic and Google adapters.
* A physical phone, APV's home server, real paired devices, real speech engines and microphones.
* The real container images (Debian's servers were out of reach here): `python:3.13` stood in for them.
* macOS: built only.

## Known limits

* Chat's container has no internet, by APV's choice. Host and Coder tasks have it.
* The check for commands that send something out cannot see into programs or scripts written earlier.
* The phone's own call screen cannot be interrupted while it speaks. The call in the app can.
* `docs/SOL-NATIVE.md` lists what Sol itself would have to add.
