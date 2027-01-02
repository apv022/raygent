# Local speech checks

## Dictating a draft

In Chat or Coder, put the caret in the message and tap the microphone beside Send. Tap Stop to transcribe. The selected runner receives one recording for recognition. Pauses stay in the recording. At the runner's limit (up to 45 seconds), capture stops and the check mark lets you confirm transcription. The text appears at the current caret, keeping the surrounding draft and any selected text. Review it and press Send when ready. Dictation never submits a turn or speaks a reply. The handset in the header starts a full call.

Cancel, Escape, Android Back, leaving the foreground or switching chats discards the recording or pending result. A recording already submitted for recognition may have reached the runner. A changed runner cannot receive a retry. Test with a disposable draft on the phone, including a permission denial, a pause, an edit while waiting and a switch to another chat. Check that the microphone indicator turns off and the other draft remains intact.

## What a call does

See [local call timing, implementation comparisons and the paired Chromium test](VOICE-CALLS.md).

A call uses the selected runner's bundled speech engines. Audio goes to that runner for recognition. The final text sent to Chat can reach its configured model provider. Live previews are display-only. The final decode uses a short fixed vocabulary and the sanitized agent display name. It can correct spacing in names such as Sol Drive, but never replaces ordinary words such as “salt drive” based on sound alone. Review consequential requests in the transcript.

In the browser, previews can begin after 40 captured 20 ms frames and repeat roughly once a second for a short turn. A busy preview is dropped. The host makes a bounded wait for a final or a spoken reply. At 320 ms of quiet, a speculative full decode can replace a running preview. The browser still waits for 640 ms of quiet on short turns or 960 ms on longer ones before accepting the result. Confirmed resumed speech cancels the obsolete decode and keeps both clauses in the recording. Late results are discarded. Only the completed turn goes to Chat. If the final transcription request fails in transit or the service is temporarily unavailable, the browser can retry recognition once with the same audio. Changing the selected runner invalidates the binding. Muting or ending cancels a pending retry. An uncertain Chat submission is never replayed by this retry.

The Android foreground service has its own [call lifecycle](../android/VOICE-LIFECYCLE.md). It waits for a reply before recording more speech. It never retries a failed turn. Browser interruption requires echo cancellation. Brief noise is ignored and speech that triggers an interruption stays in the recording. No voice feature changes Chat or Coder permissions.

## Reproduce

Use a disposable directory and an extracted Linux x86-64 app package with its bundled Phonon and TinyASR engines. Install SoX for corpus conversion. The optional second synthetic voice uses espeak-ng. The scripts make no external audio requests. The stages test uses a loopback HTTP server and an in-memory pair of owner devices.

```sh
export RAYGENT_VOICE_PAYLOAD=/path/to/extracted/raygent-app/voice
make check
make browser-test
bash android/test.sh
go test -race -count=1 -v ./internal/voice -run TestRealEngineSolDrive
work=$(mktemp -d)
ln -s "$RAYGENT_VOICE_PAYLOAD" "$work/voice"
go build -o "$work/bench" ./scripts/voice/bench
"$work/bench" -voice "$work/voice" -out "$work/corpus" -candidates proposed-live
"$work/bench" -voice "$work/voice" -out "$work/corpus" -conds clean -stages 3
```

The benchmark synthesizes the fixed corpus, adds controlled noise and overlapping speech, and measures the actual decoder on simulated capture timing. The report includes word error rate, names, partial and final latency, interruptions, silent clips and errors. The stages test separately measures local HTTP and paired requests. Load and the CPU instruction set affect latency. Results on generated speech cannot establish phone microphone accuracy.

## TinyASR deployment and migration

Build a fresh package with make package-voice on a native Linux or macOS
builder with Rust installed. Keep an earlier signed package intact.
Install the complete new directory and restart the runner. Never overlay
individual binaries or delete old model files. No settings migration is
needed. Legacy RAYGENT_STT=tiny and auto both use TinyASR. An old-only
payload reports missing speech tools until upgraded. For rollback select
the previous signed package with its matching voice directory and restart.
No installer runs at recognition time. See [source review](../third_party/tinyasr/README.md).

The one English helper embeds a 38,257,705-byte en-ru-uk pack plus
2,204,103-byte Silero VAD. Their combined gzip downloads are 35,337,796
bytes. The initial stripped Linux x86-64 executable measured 41,864,744 bytes
including weights. The previous two model files alone were 91,887,166
bytes. [Phonon synthesis](PHONON.md) has a separate process and queue.

A runner starts the helper on demand and expires it after 30 idle seconds.
One to four threads are selected at startup. Previews keep sending regular
WAV snapshots over the existing protocol. A matching longer PCM prefix
lets the runner push just the new suffix into the live decoder. Changed
audio resets it. Finals always use full-context recognition. Neither the
browser nor the Android client runs the model locally when paired to a
desktop runner. No audio is written by the STT helper.

An initial comparison at 8feeecb on a shared Xeon Platinum 8573C used 20 synthetic US/UK English clips
(108.54 s, 284 words) over loopback HTTP. The v0.3.35 and TinyASR runs
scored 7.39% vs 6.34% WER, 3.26% vs 3.50% CER, and 5/8 vs 4/8 exact
clean commands. Six noisy copies at 10 dB scored 11.43% vs 4.29% WER.
Median warm final request time was 2.40 vs 0.179 s and aggregate RTF
was 0.570 vs 0.053. Cloud load varied. These numbers are neither a
hardware forecast nor evidence of general accuracy gains.

Finals use explicit vocabulary phrases with a 3.5 beam-search bonus,
including the spoken spacing variants Sol Drive and Ray Gent. This
adjustment followed a missed SolDrive on a macOS ARM64 Piper recording.
The initial figures above predate that change. The prompt is still
limited to the built-in vocabulary and sanitized display name. No
phonetic substitutions are applied to the returned transcript.
