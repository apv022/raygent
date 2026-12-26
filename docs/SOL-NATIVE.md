# Raygent and the owner's Sol

Every Chat and Coder session on a runner with Sol can use every app of the owner's Sol through two tools. Nothing in them names an app, so an app installed tomorrow works the same day.

## What a session is told

`core/environment.go` adds a short section to the prompt: the runner, what `/work` is, the access level, and from Sol the owner's devices and which are reachable, the apps with their purpose and number of reads and changes, shared services, and what could not be read and why. It is read live (`sollink/env.go`), kept for five minutes and refreshed in the background. A new session waits at most 1.5 seconds for it. Ids, keys, tokens and names of contacts are left out.

`raygent doctor` prints the same facts with the reason for each missing one. The agent gets them with `sol_find {"check":true}`, and the UI with the `raygent.sol` action.

## The tools

- `sol_find`: search in everyday words, list one app, or show one action's schema. It also finds devices, contacts, services and SolDrive folders.
- `sol_do`: run an action. Arguments are checked against the action's schema first, so a wrong guess costs no approval. `items` runs up to 2,000 calls. A ledger in the runner's private state (`sol-batches/`) records each item before and after it runs. An interrupted batch continues with its `request` id and never repeats a finished item. An item with no answer is reported as unknown, to be checked first. A date the app returned that differs from the one asked for is pointed out.

Secrets stay out: an action that returns one is refused, and so is a secret argument.

The old `tasks`, `calendar`, `sol_actions` and `sol_call` tools remain for old sessions and for a host without the new ones. New chats get the `apps` grant. The Files app cannot change anything in Raygent's own folder except its Workspace, at any level, because the settings there can start programs.

## Who is asked

`sollink/class.go` reads what an action can do from its own declaration. `Link.Route` then picks the way:

| Action | Way | Question |
|---|---|---|
| Read | app token | per access level |
| Everyday change, agent key covers it | agent key | per access level |
| Everyday change in Auto mode, no key | as the owner | none |
| Shares, sends, invites, pays, or deletes without its own approval, key covers it | agent key | always in Raygent, with the exact call |
| The app asks for approval itself, a secret, Sol's settings, a vault, or no key | app token | Sol Inbox, per call |
| A contact's app | app token | always in Raygent |

In a Coder project, changes to apps ask unless the task has full access, because its shell runs untrusted packages.

One goroutine reads the Inbox for every waiting call (`sollink/waiter.go`), because Sol hands an approved result over once. An answer that comes after the ten minute wait is collected with `sol_do {"request":"in-..."}`. It is never filed twice. More than 25 calls that would each ask are refused with the reason.

The raw `sol` command tool can no longer answer the Inbox, make agent keys, run `sol do`, install apps or open signed-in links. Those are the owner's.

## The agent key

Raygent never makes one. The owner runs this on the runner, with the apps they want (`raygent doctor` prints it with their own apps):

    sol agent new raygent --scope 'files.*' --scope 'tasks.*' --person self --days 90

Raygent finds the key where Sol writes it (`RAYGENT_SOL_AGENT_KEY` names another file, `off` ignores it). Sol renews it while it is used, writes every call to its activity log, and ends it at once with `sol agent revoke raygent`. If a key is expired, revoked or readable by other users, Raygent says so and Sol asks per change again.

## Which runner

`raygent.status` has `runner`: `id`, `name`, `local`, `choice` (owner, automatic, none), `state` (ready, offline, no_app, not_running, denied, old, setup), `reason`, and `changed` when an automatic choice moved. A chosen runner that is offline fails with its name and the reason. Nothing runs elsewhere instead. Sessions on another device use that device's Sol and tools.

## Checked

`internal/fakesol` holds the 92 real declarations of Files, Notes, Tasks, Calendar and Photos, plus small GitBox, Thoth, RayCut, Coin, vault and unknown apps. It is modelled on a real daemon (Sol fc2f4f4, two devices in throwaway homes). To run the tools against such a daemon:

    HOME=<throwaway home> RAYGENT_LIVE_SOL=<sol binary> go test ./internal/tools -run TestLiveSol -v

Seen there: `GET /v1/actions` lists only installed apps. `sol.*` reads work but are not listed. Sol files an approval even for arguments that cannot work. `sol.apps.hosted` lists only apps that allow a paired window, never the built-in ones. 622 `tasks.add` calls through a key took 16 seconds.

## What Sol would have to change

1. `/v1/actions`: list `sol.*`, and give app name, purpose and running state, as the admin door does.
2. A device field on action calls. Today an app on another device can be used only from a chat whose runner is that device.
3. One approval for a stated number of calls.
4. Check arguments before filing an approval.
5. A way to read an agent key's scopes and its approved results without the admin door.
6. Shared services for apps while Solnet is off.
