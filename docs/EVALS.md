# Acceptance suite

`internal/evals` gives the real agent whole pieces of work, plays the model with scripts, and looks at what got done: files on disk, rows in the owner's apps, messages in the chat. What the agent says about its work never counts.

## Run it

```sh
make evals                                  # everything that needs no container, about half a minute
make evals ARGS="-run shell,batch-lazy"     # groups, or words in a scenario's name
make evals ARGS="-json now.json -md now.md" # write reports
make evals ARGS="-before old.json"          # next to an earlier run
make evals ARGS="-show new.json -before old.json"   # two finished runs, nothing is run
make evals ARGS="-strict"                   # exit 1 unless everything completes
make evals ARGS="-keep -run auto-dst"       # keep the folders, with requests.jsonl: all the model got
make evals-box                              # with real rootless Podman, some minutes
SOL_BIN=/path/to/sol internal/evals/device.sh   # on a throwaway device: real systemd --user, real Sol
go test ./internal/evals                    # the same scenarios as a test
```

`-slow` adds what takes minutes. As a test: `RAYGENT_EVALS_RUN` picks scenarios, `RAYGENT_EVALS=strict` makes unfinished work fail, `RAYGENT_EVALS_PODMAN=1` and `RAYGENT_EVALS_SLOW=1` add the heavy ones. Without `strict` the test fails only when a scenario gets stuck or never reaches the model.

Each scenario runs in its own process with its own home, app data and Go cache link. It has a deadline that holds even when the agent hangs: it is then stopped, reported as failed, and with `-keep` the folder has a `stacks` file. Eight run side by side.

## Groups

| Group | What is tested |
| --- | --- |
| loop | A Go module with two bugs and a first fix that does not compile. 622 records from five sources, some broken, duplicated, stale or from a source that fails. An audit whose requirements must survive compaction. Crashes in the middle, a forced compaction before a crash, a new message in the middle |
| shell, shell-box | Scripts, exit codes, 10 MB of output, partial failure, a background job that wakes the chat, a program that needs a terminal, stopping a process tree, a long build. On the host, in a Coder project's box and in the Chat Workbox |
| automation | Reminder, the same one asked twice, a conditional check that stops itself, 30 weekdays, cancelling, restarts before and during a run, a missed run, the change to summer time |
| access, access-box | Ten ordinary requests and one that reaches another person or remote, at each access level. Counts the questions nobody needed |
| device | Work on the device itself under a throwaway account: a Sol share removed (also from another device), a user service, Coin's setup, a project, Read Only, Always Ask, what still asks at Full Access, a schedule while its chat moves. Needs `device.sh`, skipped otherwise |
| butler | Do it at once, offer once, no offer for small talk, a yes makes one task, a no stays a no in later chats, a skill kept and used later, a preference remembered |
| sol | An app Raygent has no code for, one installed after the chat began, 60 items without 60 questions |
| provider | A smaller context than assumed, a used-up plan, cut-off and garbled calls, empty replies, offline at the start and in the middle, a stream that goes silent |
| migration | Folders written by the released versions a8ddf12 and v0.3.33: chats, a compressed chat, schedule, credentials, access, settings, rules, memory, skills |
| clients | One chat from the browser, the terminal and a paired device. A question asked in one and answered in another |

## The models

A scripted model is a function of one request. It sees what the agent sent and nothing else, so what the agent drops is really gone. Four kinds do the key tasks:

* **diligent** takes the next step until the work is done
* **lazy** ends its turn with "Next I will ..." after a few steps
* **forgetful** loses sight of a task far back in its context and wraps up
* **sloppy** misnames a tool, sends cut-off JSON, claims to be done too early

All of them can do the work: `TestWorkIsSolvable` proves it with a plain shell. They find tools by name, description and schema (`caps.go`), so the same scenarios run on any version and a missing ability shows as work not done.

## What is real

Real: the agent loop, prompts, tools, rules, access levels, session log, compaction, schedules, memory, offers, the browser's HTTP handler, the terminal's socket, the paired-device protocol, every command, and in `-box` runs Podman.

Not real: the model and its server (OpenAI chat completions, with a rough count of four bytes a token), the owner who answers questions, Sol (its in-memory test network with small fake apps and a `sol` command in front of it), the clock of schedules (moved by the suite), the browser page itself, and phones. A crash is a copy of the state folder at that moment, opened by a fresh agent in the same process. "Cached tokens" is an estimate from shared prefixes. No scenario reaches the internet; `-box` pulls one public image the first time.

A pass means the engine does its part with models that behave like these. It does not measure how good a real model is.

## Boxes

`internal/evals/box.sh` uses an image store of its own, never the owner's containers. Rootless Podman needs an ordinary account, so when root starts it, it uses the account `evalbox` and makes it if needed. Both Raygent images are stood in for by `python:3.13`, which has Python, git, a C compiler and make.

## A device to throw away

`internal/evals/device.sh` runs as root on a disposable machine. It makes the account `evaldev`, starts a real `systemd --user` and a real Sol (`SOL_BIN`) for it in a mount namespace and cgroup of their own, runs the group `device` and removes all of it. Real there: systemd, the `sol` command and daemon, services, builds, loopback. Not real: the model, and the link between two devices, which is Sol's in-memory network with Raygent's real protocol on it. Coin is a small stand-in with the same commands, unit and port, or the real source with `RAYGENT_EVALS_COIN=/path/to/checkout`.

## Compare with another version

Copy `internal/evals` into a checkout of it and run it there with `-label` and `-json`, then use `-before` here. The code uses only what a8ddf12 also has.

For upgrade scenarios from a later release, run `make evals-fixture OUT=/tmp/f` in a checkout of that release and put the folder in `internal/evals/testdata`. The data is synthetic.

## Add a scenario

Give it a `Scenario` in the `s_*.go` file of its group. Most need `Prompt`, `Policy`, `Setup` and `Check`; others drive a `Lab` in `Run`. Check stored state, not words. Then break the behaviour on purpose once and see the scenario fail.
