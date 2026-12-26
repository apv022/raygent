# Overhaul handoff (started 26 December 2026 UTC)

APV's brief: make Raygent the daily agent and coding harness. The shell and the agent loop come first, side by side.
Work happens on `validation/raygent-overhaul` (CI, no release) and lands on `master` when every check passes, because a push to `master` publishes a signed release.

## Contracts shared by all parts

- `core/api.go`: events `plan`, `tool_output`, `process`, `continue`, `retry`, `notice`, `offer`; `StatePaused`; `Outcome`; `PlanInfo`; `ProcessInfo`; `Notifier`; `Resumer`.
- `tools.WithOutput/Output`: live output of a running call.
- `llm.Error` kinds, `llm.Finish*`, `llm.Message.State` (opaque reasoning), `llm.Request.CacheKey`.
- `core/decide.go`: the whole decision path of a tool call. `core/loop.go`: the loop.
- `core/prompt_parts.go`: prompt sections owned by other parts.

## Ownership while lanes run in parallel

| Lane | Owns |
|---|---|
| loop | internal/core/{loop,agent,session,load,log,compact,trim,prompt,api,plan,finish,batch,limits}.go, config limits, coder prompts |
| shell | internal/proc (new), internal/sandbox, internal/runner, internal/tools/{shell,files,project*,paths,stream,search,patch}.go, the `run` tool in grants.go, core `shellPrompt` |
| providers | internal/llm/**, internal/chatgpt/**, model parts of internal/config and internal/cli |
| access + automation | internal/rules, internal/tools/access.go, core/{decide,access,project_access,schedule,followup}.go, internal/jobs, internal/planning |
| sol | internal/sollink, internal/tools/{sol,solactions}.go, internal/drive, core `environmentPrompt` |
| butler | internal/learn, internal/agentdir, builtin, internal/chatlib, internal/tools/memory.go, skill tools in grants.go, core `butlerPrompt`, core/{recall,offers}.go |
| ui | ui/**, internal/fakecore, internal/devserver, android theme and layout |
| evals | internal/evals |

A lane that needs a change elsewhere makes the smallest one and lists it in its report.
