# Chat files and Coder projects

## Access levels

There are three levels, and they mean the same everywhere: Chat, Coder, voice, a paired phone and scheduled runs. One function decides every call (`decidePolicy` in `internal/core/policy.go`), and its test lists the whole table.

| | Ask Every Time | Ask Before Changes | Full Access |
| --- | --- | --- | --- |
| Read a file, list, search, look something up | Ask | Allow | Allow |
| Edit files, run commands, install, commit | Ask | Ask | Allow |
| Change your own Sol tasks and calendar | Ask | Ask | Allow |
| Reminders and one line of Raygent's notes | Ask | Allow | Allow |
| Set up a schedule that will run tools | Ask | Ask once | Allow |
| Look at the list of schedules, the plan, the clock | Allow | Allow | Allow |
| Push, publish, upload, invite, message someone, act on another machine | Ask | Ask | Ask |
| Send something that looks like a password or key | Ask | Ask | Ask |

* Ask Before Changes is the default for Chat, on a SolDrive too, so every chat has its shell from the start. Until you choose a level there, reading files on a SolDrive asks as well. Choosing one stops that. A choice you made before stays, also when you revoked access. A Coder task without a choice has Full Access to its own project.
* A question names the kind of call. You can answer **once**, for **this task**, for good (**always**) or **no**. An "always" counts in that place, at that level and wider ones, for that kind of call only. A question about a possible secret can only be answered once.
* Your own rules come first. A rule that denies is final at every level, and a rule that asks also asks at Full Access. An "always" given before that rule existed does not answer it.
* A command that cannot be recognised as a read counts as a change.
* Revoking (**Details**) stops shell, files and previews. Calendar, Tasks and the other tools then follow Ask Before Changes.

Going to a wider level answers open questions by the new level and stops nothing. Going to a narrower one refuses open questions and stops calls that have not started. Revoking also forgets every "always". The runner is asked to stop running Workbox jobs and says so if it could not confirm that. Use **Details → Retry revocation** then. What was already changed or sent stays.

### When you are away

A scheduled run never waits for an answer. A step that needs you is skipped, the run goes on with the rest and says what is waiting. The question stays in the chat, also across a restart. Your yes makes the chat do that step. See [Schedules](SCHEDULES.md).

### Where the level is set

Open the access button beside the composer. It shows the runner, the folder and the level. In Chat the level counts for all chats on that runner, in Coder for that one task. Only your own interface can set it: no tool, web page, file or Sol agent can. It is stored on the runner, outside anything the agent can reach. The model provider receives what is used in a conversation, file contents included.

### Storage and boundaries

* Rootless Podman mounts the selected root at `/work`. The Chat container and separate read-only view are offline even when Coder has internet. Preview publishing is disabled here. The read view uses a stock image and read-only mounts. A command outside the narrow read list is a change.
* Raygent's brain and Shared are mounted read-only. Raygent/Workspace remains writable in the change view. Sol state, vault directories and recognized private paths are masked. Symbols such as .env and .ssh are recognized by name. Keep other credentials outside the selected tree. Names ending in example, sample or template are not masked. Metadata checks cannot identify every secret or prevent all concurrent host edits.
* [SHELL.md](SHELL.md) describes the shell, its processes and the file tools. Caches and home stay on the runner. Work files persist on disk. Installed tools survive stop and start of the same container. Changed masks block the affected view and preserve the old container. See [reviewing protected mounts](RESEARCH-SKILLS.md#where-files-go) before starting a fresh view. The old v1 container stays separate.
* Granted web tools run outside the box. Ordinary public HTTPS searches and page reads count as reads, including with files off. Full Access grants no host sudo and no internet connection inside Chat. Offline installs can use local packages.

## Coder

Choose a runner and one existing project, or use **New folder**. Pick an existing parent offered by that runner, type one name and check the displayed path. **Create and select** authorizes that single directory creation. For a typed path, **Open Coder** checks the selected runner first. If the folder is missing and its parent exists, **Create and select** creates only that folder. Files, linked paths and protected folders are not eligible. A missing path never creates a folder at task start. Send a prompt to start the task.

The access button sets the level of this task on this runner, before the first prompt or later. The table above applies. Manual and scheduled turns use the same level. Other tasks keep their own, also on the same folder. Narrowing the level ends the running commands of that chat or task. Repeat protection and hard denials apply at every level. Update both ends before using the selector from another device.

Each task mounts only its project at `/work`. It has a dedicated container and uses Coder shell rules, independent of Chat levels. Standard new projects have curl and outbound internet via rootless pasta. No ports are forwarded automatically. No host proxy environment or credential stores are passed through. Package installation is still a shell action. Special recipe validation stays offline.

An explicit `[runner]` setting of `network = false` keeps new projects offline and blocks opening an online project under the restriction. An omitted setting defaults to internet for new Coder projects only. Existing tasks keep their recorded policy. Older tasks without that record inspect the existing container. If the policy cannot be verified, execution fails closed. For an old offline task, finish or cancel work first, start a new task on the same folder and reinstall trusted tools there. The project files persist and the original task keeps its private container. Avoid concurrent edits in both tasks.

Internet access can reach destinations permitted by the host network. This is not a public-only firewall. Raygent requests approval for recognized upload and publication commands. A shell command or package with network access can transmit project data in ways a command classifier cannot detect. Use offline Coder for sensitive code and keep private data out of networked projects.

### Archive and delete

Finish or cancel a running task first. Archive keeps the task and its container. Delete removes the selected task history, session artifacts and shared Library entry after sync. It leaves the project, AGENTS.md, private container and its binding in place. A running container can stay running. Use Archive if you want to reopen the task.

The optional cleanup checkbox requests removal of that task’s **stopped** container and its installed packages as well. A container must have a full ID recorded at creation and still match the original task, label and project mount. If verification fails, history stays. Older tasks without an ID support history removal only. The runner never removes project files. Reload history after a runner restart before confirming.

The owner action `raygent.delete` takes `session`, the Coder session’s `stream_epoch` as `project_epoch`, and optionally `cleanup: true`. Project requests use the versioned paired RPC. Upgrade both ends before using it. The existing Chat and Library deletion actions keep their own semantics.

## Verification

Use isolated disposable storage and synthetic fixtures. Run `make check`, `make browser-test`, `make alfred-smoke`, `make coder-smoke` and `android/test.sh`. The Podman tests are opt-in. They require rootless Podman and the project images. Set `RAYGENT_TEST_CHAT_PODMAN=1` and `RAYGENT_TEST_CODER_PODMAN=1` for the integration tests. The separate `RAYGENT_TEST_CODER_DOWNLOAD=1` downloads a pinned public package, verifies its SHA-256, and never executes it.
