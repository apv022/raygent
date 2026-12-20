# Hands-free calls on Android

Choose a paired computer explicitly under **Run tasks on**. In a new Chat,
tap the phone button and confirm **Start call** in the Android dialog.
If Android asks for microphone access, grant it and tap Call again.
Notifications and the call channel must be enabled. Assistant invocation
alone never starts this flow. Existing chats and Coder retain the previous
renderer-dependent call path.

The foreground service owns a PhoneWorker, the recorder, playback and the
wake lock. It retains no activity or renderer. The native client holds an
authenticated loopback response for up to 30 minutes. The server pins one
configured remote client and checks speech readiness before capture.
Changing the runner or rebuilding the client ends the call. A missing
heartbeat, transport failure, revoked audio or notification access, task
removal or process loss must never restart recording.

Use short turns. The service listens between replies and waits for one
second of quiet. Quiet is measured against the room: a frame counts as
speech only above a fixed level and above 2.5 times the quietest frame of
the last three seconds (capped), and a lone loud frame does not restart
the pause, so a fan or hum cannot hold a turn open. After each reply the
first 160 ms of microphone input are dropped so the room's echo of the
reply is not taken as the next turn. The 15-second capture limit includes onset and trailing
silence. Excess input ends the call without submitting a partial command.
The selected runner transcribes the WAV, runs an ordinary Chat turn and
synthesizes the reply with Piper. The service plays mono PCM at 16 kHz.
There is no simultaneous listening during playback. No automatic retries.

Return through the notification or reopen Raygent. The authenticated page
reads the current generation and offers Show chat and End call. Reconnect
only refreshes status. End stops capture and playback, cancels outstanding
speech work and discards late replies. A Chat task already accepted by the
runner may continue. Check the chat before repeating an uncertain command.

## Evidence and device checks

Run `make check`, `android/test.sh` and `make browser-test`. The Java test
uses the production PhoneConversation and PhoneLink with synthetic PCM
and the real authenticated Go handler. Speech is a local fixture and Chat
requests use paired in-memory Sol devices with scripted answers. It checks
two turns, status rejoin, End and cancellation during transcription. Browser
tests simulate the Android bridge and replace the entire renderer.

On an authorized disposable emulator, verify the chooser, permission denial,
foreground notification, Home, renderer loss, rejoin and exact Stop.
On a physical phone separately verify lock, Doze, audio route changes,
other recorders, channel revocation, task removal and process death. Check
the microphone indicator and verify that neither capture nor the last
prompt returns after termination. Host tests cannot establish OS behavior,
speech accuracy or real-device latency.
