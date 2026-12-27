# Where work runs, and how freely

Two choices, always apart from each other. Both are shown before anything starts and can be changed at any time, in the line under the message, on a call, and in the terminal.

| Choice | Values | New work starts with |
| --- | --- | --- |
| Device | one of your Sol devices with Raygent (**Run tasks on**) | this device |
| Location | **Host**: the device itself, as your normal user. **Podman**: a rootless container apart from it | Host |
| Access | **Read Only**, **Always Ask**, **Full Access** | Always Ask, until you press **Start all new work like this** on another choice |

The tools are the same in both locations: one `shell`, `process` for what goes on in the background, and `read`, `search`, `edit`, `write`, `patch`. There is no tool of its own for services, Sol shares or any app. The model uses their commands: `systemctl --user`, `sol`, `git`, `podman`.

## Location

**Host** is what a terminal gives you on that device: your account, files, PATH and installed tools, `systemctl --user`, the `sol` command, services on 127.0.0.1 and the internet. Commands start in your home folder, or in the project of a Coder task. Raygent never runs them as root. Where Raygent itself runs as root there is no Host, and the control says why.

**Podman** is for code you don't know yet, downloads and dependency experiments. A Coder task gets a container of its own with only the project in it and internet access. Ordinary chats share an offline one with SolDrive at `/work`. [CHAT-ACCESS.md](CHAT-ACCESS.md) has what is mounted and hidden.

* Nothing moves by itself. A session stays where you put it. When its place is not available, the command fails with the reason and does not run in the other one.
* You move a chat or task with the location button while nothing runs in it. Files don't move with it. A program left running stays where it is: the chat can read and stop it, but not type into it.
* A command in Podman that needs the device's systemd or its Sol is not asked about: the answer says that this needs Host and where to switch.
* A Coder task that a chat hands over, and work that another app or agent starts through Sol, always runs in a container. The approval says so. They cannot give work to a chat on Host.

## Access

One function decides every call at every level, in both places and on every surface: `decidePolicy` in `internal/core/policy.go`. Its test lists the whole table.

| | Read Only | Always Ask | Full Access |
| --- | --- | --- | --- |
| Read a file, list, search, `systemctl status`, `sol service list`, look something up | Runs | Runs | Runs |
| Edit files, run commands, build, test, commit, install for your user, manage your services, set up Sol apps, requests to this device itself | Refused | Asks | Runs |
| Your own Sol tasks and calendar, a schedule that will run tools | Refused | Asks | Runs |
| Reminders and one line of Raygent's notes | Runs | Runs | Runs |
| Push, publish, upload, share with a person, message someone, act on another machine | Refused | Asks | Asks |
| Send something that looks like a password or key off the device | Refused | Asks | Asks |
| Administrator rights: `sudo`, `systemctl` for the whole system, and the like | Refused | Asks | Asks |

* Read Only refuses, it never asks. On Linux such commands also run without the right to write (Landlock).
* A question names the kind of call and where it runs. Answer **once**, **for this chat**, **always** or **no**. "Always" counts for that kind of call in that place, and never for something else in the same command: a push with `sudo` beside it asks for both.
* Your own rules come first: one that denies is final, one that asks also asks at Full Access.
* **Turn files and shell off here** is under Details. It also forgets every "always" of that place.
* Your yes to `sudo` does not give a password: a command that needs one fails and says so. A Raygent that Sol's own service started usually cannot use `sudo` at all.

What is not outward: anything to 127.0.0.1 or a local socket, also with a token, also through a variable, and writing a script that would send something. What is: the same script when it runs, if it names another host. A command Raygent cannot read counts as a change.

## Schedules

A schedule keeps the location and access its chat had when it was made. Moving the chat does not move it. It never has more access than the chat has now. **Schedules** shows what a run may really do and has **Use the chat's**, and `raygent schedules place ID` does the same. Nobody waits at night: a step that needs a yes is skipped, stays in the chat, and the rest is done. That yes holds for the place the step was meant for. A chat that moved to Podman cannot rewrite a schedule that runs in Host.

## What Host is not

Host is your own account. That is its use, and its risk:

* A program you let run can read what you can read, Raygent's own keys included. The file tools and plain commands refuse Raygent's and Sol's private folders, but a program can get around that check.
* The check of what leaves the device reads the command. It cannot see into a program, a script written earlier or an address put together in pieces.
* What Raygent reads (a web page, a mail, a repository's README) can try to steer it. Under Full Access nothing asks before an ordinary command, so a successful trick acts as you. Use Podman, or Always Ask, for things you don't trust.
* `git status` and `git diff` in a repository from someone else can start a program that its own settings name. Look at those in Podman.
* A Read Only command on a system without Landlock (old kernels, macOS) is held back only by the reading of the command.
* Background commands end when Sol's whole service is stopped.

## From v0.3.33 and older

Nothing gains access by updating.

| Before | After |
| --- | --- |
| An existing chat or Coder task | stays in Podman until you move it |
| Ask Every Time | shown as Always Ask, and still asks before reads until you choose again |
| Ask Before Changes | Always Ask |
| Full Access | Full Access, in Podman |
| Files off | Files and shell off |
| A schedule | stays in Podman, at its chat's level |
| An "always" answer | counts in Podman only |

Update every device. An older app can open and use chats but cannot change location or access, and what it starts runs in Podman. An older runner has no Host: the control says that it needs an update.

## In the code

`internal/core/location.go` (where), `access.go` and `policy.go` (how freely), `internal/tools/place.go` (one shell, two places), `host.go` (what stays private, what needs the device), `outbound.go` (what leaves), `internal/sandbox/hostenv.go` (your environment). Tests: `internal/core/location_test.go`, `review_test.go`, `internal/tools/boundary_test.go`, `policy_test.go`, and `internal/evals/device.sh`, which works on a real systemd and a real Sol ([EVALS.md](EVALS.md)).
