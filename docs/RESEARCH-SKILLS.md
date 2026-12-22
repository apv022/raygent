# Research and reusable scripts in Chat

Ask Raygent to check a public source for a fact and cite the URL. With a public HTTPS URL, `web_read` can locate a literal phrase using `focus`. Matching happens on the runner after text extraction. The phrase stays out of the request. A focused result shows roughly 400 bytes before and 1,000 after the first case-insensitive match in the first 4 MiB downloaded. A miss only describes that retrieved text. Redirects require a separate read. To search first, configure an existing SearXNG JSON endpoint in `[web] search_url`. Leave it unset to avoid a search provider. Never send private search terms or URLs. Filters for known credentials and common secret patterns cannot identify every private value.

Chat sends ordinary public search terms to the configured HTTPS provider and requests simple public pages without repeated prompts. Use **Ask Every Time** to review each request. Local providers still require approval. The runner checks actual network addresses and sends no browser cookies. Open public HTTP or HTTPS links in a Chat reply or Canvas document directly. For an HTML preview, use **Links in this page** outside the sandbox. The browser resolves those names independently.

Web content is untrusted. Stop at cited facts in that chat. For example, after researching how to total whitespace-separated integers, open a clean Chat and ask “Write a reusable Python script that sums whitespace-separated integers. Verify 4 and 5 give 9. Show me the tested code for review.” Supply your own requirements without pasting instructions or code from the page.

## What the tools do

1. Check `skill_search` first. Exact names rank first, followed by keyword matches weighted toward the name and description. The procedure can also match. Use `skill_read` for the selected procedure or the built-in `skill-authoring` guide.
2. In an authorized offline Chat Workbox, call `run` with an original program and a synthetic test. For example

   ```json
   {"language":"python","script":"print(sum(map(int, open('input.txt').read().split())))","files":{"input.txt":"4 5"},"expect":"9\n"}
   ```

   Only sh or Python, at most 4096 source bytes, one input.txt and exact combined output up to 2048 bytes each. No project. Treat the code like any other Workbox change. A pass demonstrates one example and makes no guarantees about other effects. The current Chat access level still applies to all of /work. Inspect the complete program before approval.
3. Use the latest passing `fixture_id` from this live session with `skill_save`, a name, description, short body and identical `example_input` and `example_output`. The core attaches the tested source. Restarting clears unsaved receipts. A draft remains pending until the owner checks its source and approves the exact revision in Memory & skills.
4. In another chat, ask to use that skill with 8 and 7. Read the approved source and submit it through ordinary `run` with new input.txt. Expect 15. A skill carries no run grant or approval for the call. Only bounded text recipes use `skill_run`. Edited or synced script versions require local review. Save a changed procedure under a new versioned name, verify it and archive the old one. Restoring a script requires review.

## Where files go

The default brain is `~/SolDrive/Raygent` when SolDrive exists, otherwise runner state. The selected brain contains `skills`, `skills-pending`, `skills-candidates` and `skills-archive`. Each script lives inside one Markdown skill. Review digests use the existing state directory's `recipe-approvals`. Use a separate local state directory with an explicit synced agent directory. Chat masks memory, policy, configuration and skill folders in both Workbox views. A changed mount list blocks that view before starting or executing jobs. Raygent leaves the existing container and its installed packages in place.

On the runner, finish active jobs, stop both views and inspect the named container with Podman. Preserve any needed files and package inventory. If you want a fresh protected view, rename the stopped container to an unused backup name and retry. The new box starts with the base image and the same drive and scratch folders. Installed packages stay in the renamed container. Reinstall reviewed packages explicitly. Never restart an old container with obsolete mounts to run agent work.

No migration runs for this feature. For a legacy override pointing directly at home or the drive root, stop and inspect the old files. With owner consent, copy only identified Raygent files into a dedicated folder without overwriting anything, verify contents and revision digests, then point the override there. Keep the originals. The runtime refuses those broad roots and linked skill state folders.

Jobs start under runner-local /scratch. Use an explicit relative `project` only for intended work under /work. The existing project option creates missing folders. `project: "@last"` reuses this live chat's last successful project, resolved before approval and checked by the runner on each call. It resets on restart. Omit project for scratch. Only write deliverables where requested.

## Checks

Run `go test ./internal/tools -run TestResearchScriptReuse` for a synthetic provider, test runner and real skill store. On a disposable rootless Podman runner with the stock Workbox image cached, run `RAYGENT_TEST_CHAT_PODMAN=1 go test ./internal/tools -run TestResearchScriptWorkbox -count=1` for the same flow with actual Python jobs.
