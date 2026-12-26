# Chat files and Coder projects

## Chat

Open the access button beside the composer. The picker shows the selected runner and current level. Choose a different level to review the exact folder and approval rules before confirming. Open **Details** to check protected paths, container settings or revoke file access. SolDrive starts with file access off. Choose **Ask Before Changes** for normal file work. On a runner without SolDrive, the default is Ask Before Changes on its local workbox folder. Changing runners never imports files from the client.

| Level | Known reads | Changes and unclassified commands | External actions |
| --- | --- | --- | --- |
| Ask Every Time | Ask | Ask | Ask |
| Ask Before Changes | Allow | Ask | Ask |
| Full Access (confirm separately) | Allow | Allow | Ask |

The level applies across Chat sessions on that runner. Denials, scoped tool grants and stricter rules still apply. Each access prompt authorizes one invocation with those arguments. Programs it runs can do anything available inside that invocation. Review scripts before approving them. Use Coder for unfamiliar projects and installers.

Revoke disables Workbox tools. Calendar and Tasks retain their scoped APIs. The model provider can receive content used in a conversation, including file reads. Changing access cancels pending approvals. Narrowing or revoking attempts to stop running Workbox jobs and reports any unconfirmed stop. If the runner saved the revocation but could not confirm a stop, check the runner again and use **Details → Retry revocation**. Changes already made and requests already sent cannot be rolled back.

The owner settings endpoint uses the runner's current revision. It changes when the process, root identity or stored choice changes. Reload before retrying an old form. The setting is local and bound to the root. Web pages, tool results and instructions in files cannot change it.

### Storage and boundaries

* Rootless Podman mounts the selected root at `/work`. The Chat container and separate read-only view are offline even when Coder has internet. Preview publishing is disabled here. The read view uses a stock image and read-only mounts. A command outside the narrow read list is a change.
* Raygent's brain and Shared are mounted read-only. Raygent/Workspace remains writable in the change view. Sol state, vault directories and recognized private paths are masked. Symbols such as .env and .ssh are recognized by name. Keep other credentials outside the selected tree. Names ending in example, sample or template are not masked. Metadata checks cannot identify every secret or prevent all concurrent host edits.
* [SHELL.md](SHELL.md) describes the shell, its processes and the file tools. Caches and home stay on the runner. Work files persist on disk. Installed tools survive stop and start of the same container. Changed masks block the affected view and preserve the old container. See [reviewing protected mounts](RESEARCH-SKILLS.md#where-files-go) before starting a fresh view. The old v1 container stays separate.
* Granted web tools run outside the box. Ordinary public HTTPS searches and simple page reads count as reads, including with files off. Ask Every Time still prompts. Local exceptions, custom ports, unrecognized URL parameters and possible sensitive data still require review or are blocked. Stricter rules always win. Full Access grants no host sudo, no publishing permission and no internet connection inside Chat. Offline installs can use local packages.

## Coder

Choose a runner and one existing project, or use **New folder**. Pick an existing parent offered by that runner, type one name and check the displayed path. **Create and select** authorizes that single directory creation. For a typed path, **Open Coder** checks the selected runner first. If the folder is missing and its parent exists, **Create and select** creates only that folder. Files, linked paths and protected folders are not eligible. A missing path never creates a folder at task start. Send a prompt to start the task.

The composer access button controls the **project shell for this task**
on this runner. Pick a level before the first prompt or change it later.
**Project rules** means no extra level has been selected. This preserves
existing shell policy and file patch confirmations. The three choices use
the table above. **Ask Every Time** asks on every shell invocation.
**Ask Before Changes** runs recognized reads and prompts for changes or
unclassified commands. It uses a command classifier inside the existing
writable container. Programs, configuration and hooks can have side effects.
**Full Access** permits routine project commands and file patches without
access prompts. Explicit rules, recognized external actions, repeat
protection and hard denials still apply. Other tools retain their own rules.

Narrowing ends the running commands of that chat or task before its container stops. Changes persist in the task log and cancel the current turn and pending
approvals. Narrowing access or choosing **Details → Revoke shell access**
also requests a container stop. Check any unconfirmed stop on that runner.
Completed changes remain. Both manual and scheduled turns use the selected
level. Other tasks, including other tasks on the same path, keep their
own levels. Update both ends before using the selector remotely.

Each task mounts only its project at `/work`. It has a dedicated container and uses Coder shell rules, independent of Chat levels. Standard new projects have curl and outbound internet via rootless pasta. No ports are forwarded automatically. No host proxy environment or credential stores are passed through. Package installation is still a shell action. Special recipe validation stays offline.

An explicit `[runner]` setting of `network = false` keeps new projects offline and blocks opening an online project under the restriction. An omitted setting defaults to internet for new Coder projects only. Existing tasks keep their recorded policy. Older tasks without that record inspect the existing container. If the policy cannot be verified, execution fails closed. For an old offline task, finish or cancel work first, start a new task on the same folder and reinstall trusted tools there. The project files persist and the original task keeps its private container. Avoid concurrent edits in both tasks.

Internet access can reach destinations permitted by the host network. This is not a public-only firewall. Raygent requests approval for recognized upload and publication commands. A shell command or package with network access can transmit project data in ways a command classifier cannot detect. Use offline Coder for sensitive code and keep private data out of networked projects.

### Archive and delete

Finish or cancel a running task first. Archive keeps the task and its container. Delete removes the selected task history, session artifacts and shared Library entry after sync. It leaves the project, AGENTS.md, private container and its binding in place. A running container can stay running. Use Archive if you want to reopen the task.

The optional cleanup checkbox requests removal of that task’s **stopped** container and its installed packages as well. A container must have a full ID recorded at creation and still match the original task, label and project mount. If verification fails, history stays. Older tasks without an ID support history removal only. The runner never removes project files. Reload history after a runner restart before confirming.

The owner action `raygent.delete` takes `session`, the Coder session’s `stream_epoch` as `project_epoch`, and optionally `cleanup: true`. Project requests use the versioned paired RPC. Upgrade both ends before using it. The existing Chat and Library deletion actions keep their own semantics.

## Verification

Use isolated disposable storage and synthetic fixtures. Run `make check`, `make browser-test`, `make alfred-smoke`, `make coder-smoke` and `android/test.sh`. The Podman tests are opt-in. They require rootless Podman and the project images. Set `RAYGENT_TEST_CHAT_PODMAN=1` and `RAYGENT_TEST_CODER_PODMAN=1` for the integration tests and build them with `CGO_ENABLED=0`. The separate `RAYGENT_TEST_CODER_DOWNLOAD=1` downloads a pinned public package, verifies its SHA-256, and never executes it.
