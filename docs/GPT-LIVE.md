# Optional OpenAI Live calls

Local Whisper and Piper or optional Kokoro remain the default. Dictation, read-aloud and the separate Android background phone service keep using their existing paths. Live uses the foreground browser or WebView and requires microphone permission, HTTPS or localhost, WebRTC audio, and access to OpenAI. There is no camera or hosted shell.

## Start a call

1. On the selected Raygent runner, configure **Settings → Model → main** for an OpenAI API model with endpoint `https://api.openai.com/v1` and a key with Live write access. Use the existing key setup and unlock Raypass if needed. Keep the main model set to a normal text model. Raygent selects `gpt-live-1.2` for calls separately. A ChatGPT sign-in, a key for a proxy or the cheap role will not work. For Android or a remote runner, update both ends, select the paired runner and verify its name in the cost dialog. Paid setup from another device requires Sol administrator rights on the calling device. The main API key stays on the runner. Changing the main provider also affects normal Raygent work.
2. Choose **Settings → Voice calls → OpenAI · GPT-Live 1.2**. This saves only the provider preference on this device. Pick Local to switch back. No paid session opens at selection or page load.
3. For project work, open an existing active owner Chat on the desired runner. Start a normal Chat first if needed. A new conversation without an existing Chat is voice-only. Use a new parent Chat for a second Coder task. The existing one-child-per-Chat rule still applies.
4. Tap the handset. Check the scope and cost notice, then **Start paid call** or **Use local once**. Allow the microphone. Start speaking when Live shows Listening. Talk over the assistant to interrupt. **Mute** stops sending microphone content and keeps the paid connection open.
5. Ask for a project task, then tap **Review in Coder**. The editable draft contains up to the latest 7,000 characters of caller speech, which can include earlier requests and transcript errors. Remove unrelated text and secrets. Select an existing project, **Check project**, verify the canonical directory, runner and network disclosure, then **Approve and start**. Normal Coder approval and isolation rules apply. No spoken instruction, caption or provider event grants permission. Only the approved task goes into Coder history.
6. Keep speaking. Coder progress appears separately. The assistant receives fixed lifecycle updates, including completion, failure or cancellation. Completion alone does not establish that tests passed. End the call and open **Coder** to inspect actual output, review changes, or answer approval prompts. To stop the linked task, say “stop that job” and press **Confirm · cancel Coder task**. You can also press **Cancel Coder task** directly. Only a verified cancelled state counts as cancellation. Interrupting speech or appending an instruction cannot cancel a job. **End call** never requests cancellation.
7. Switching chats, opening Settings, hiding the page or losing the connection ends Live. Reconnect explicitly from the same Chat to follow the linked task. Each connection starts fresh without replaying speech, approvals or jobs. Settings shows the last call's timestamped fragments on this page until the next Live call or reload. The UI does not save audio, send Chat history, or write the Live transcript to disk.

## Cost and failure behavior

[GPT-Live 1.2 audio](https://developers.openai.com/api/docs/models/gpt-live-1.2) is $0.05 per active minute, including muted time. [WebRTC setup](https://developers.openai.com/api/docs/guides/voice-latency-cost?api=live) bills 15 seconds ($0.0125) at initialization and credits those seconds toward the running duration. Failed setup can cost money. Normal backend model and tool costs are separate and may continue after hang-up.

The foreground page starts a five-minute timer before sending the offer (about $0.25 in voice at current rates). This is a client cutoff, not a provider spending cap. Suspended timers, network loss or delayed finalization can affect billing. The owner endpoint allows at most one negotiation attempt per 30 seconds per app instance. No prewarming, paid retries or automatic redial. Setup times out after 30 seconds. End stops capture and playback immediately, sends `session.close` when possible, and waits up to 15 seconds for `session.closed`. Check provider usage if finalization is unconfirmed.

Live also closes after 90 seconds without detected activity, with a warning during the last 20 seconds. The timer observes captions, WebRTC audio levels where available, mute changes and task updates. Quiet speech can be missed and background noise can keep it active. A running task survives idle closure.

## Suggested ten-minute pilot after approval

Use a disposable project, an API key with Live write access, and audio only. Try two five-minute calls in the same owner Chat. At the published rates, ten active minutes cost about **US$0.50** before separate backend model and tool charges. Standby is **US$0.02/min** if used. Raygent closes idle sessions instead of switching to standby. Muting is active time. Check the actual usage dashboard after the pilot. A project budget can be advisory unless enforcement is enabled, and billing or enforcement can lag.

1. Start the first call, request a harmless check in the disposable project, inspect the draft and approve it. Talk over a reply, ask for status, then hang up while the job runs. Verify one continuing Coder job.
2. Reconnect explicitly, verify the same job, say “stop that job” and confirm on screen. Check the runner history before trusting the spoken receipt. Verify idle close, microphone release and usage. Stop early on echo, unexpected charges or unexplained task state.

## Boundaries and verification

The [WebRTC flow](https://developers.openai.com/api/docs/guides/voice-webrtc?api=live) uses a same-origin owner-only POST to `/api/voice/live`. For a remote choice the paired RPC verifies the selected device before forwarding SDP and checks the owner's administrator status again on the runner. There is no automatic fallback to another account. The runner exchanges a bounded audio/data SDP offer at the fixed OpenAI Live endpoint. It sets `store: false`, refuses redirects and returns only the answer SDP. Microphone audio flows directly to OpenAI. Provider data policies still apply. API keys stay in existing server-side storage. There is no new Sol action or dependency.

[Client delegation](https://developers.openai.com/api/docs/guides/live-delegation) supplies an opaque ID without task text. [Transcript deltas](https://developers.openai.com/api/docs/guides/live-conversations) can overlap and arrive late. Review snapshots caller text only. The existing owner project check and idempotent Chat-to-Coder admission handle authorization. Only fixed status messages cross back to Live, never project paths, tool output, titles or model-generated commands. Reconnecting uses the durable linked session. Losing the data channel cannot submit or repeat a task.

Run locally with a Chromium executable and the normal Go and Java toolchains:

```sh
make check
make browser-test
bash android/test.sh
SOL_BROWSER=/path/to/chromium RAYGENT_TEST_LIVE_BROWSER=1 go test -count=1 -v ./internal/appcore -run '^TestProjectStartAction$'
```

The browser suite uses synthetic media, a browser-generated SDP offer and mocked ICE and provider events. The paired test uses a disposable project and real Raygent agent, session history and paired runner protocol with an in-memory Sol network, mocked Live events, scripted inference and simulated Podman setup. It checks owner review, one admission, overlapping captions, hang-up, rejoin and explicit cancellation. It does not execute a generated shell command on the host. A paid OpenAI call, real Podman project execution, physical Android audio routing and mobile network transitions still require separate verification.
