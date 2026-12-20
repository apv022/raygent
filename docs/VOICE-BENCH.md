# Local speech checks

## Dictating a draft

In Chat or Coder, put the caret in the message and tap the microphone beside Send. Tap Stop to transcribe. The selected runner receives one recording for recognition. Pauses stay in the recording. At the runner's limit (up to 45 seconds), capture stops and the check mark lets you confirm transcription. The text appears at the current caret, keeping the surrounding draft and any selected text. Review it and press Send when ready. Dictation never submits a turn or speaks a reply. The handset in the header starts a full call.

Cancel, Escape, Android Back, leaving the foreground or switching chats discards the recording or pending result. A recording already submitted for recognition may have reached the runner. A changed runner cannot receive a retry. Test with a disposable draft on the phone, including a permission denial, a pause, an edit while waiting and a switch to another chat. Check that the microphone indicator turns off and the other draft remains intact.

## What a call does

A call uses the selected runner's bundled speech engines. Audio goes to that runner for recognition. The final text sent to Chat can reach its configured model provider. Live previews are display-only. The final decode uses a short fixed vocabulary and the sanitized agent display name. It can correct spacing in names such as Sol Drive, but never replaces ordinary words such as “salt drive” based on sound alone. Review consequential requests in the transcript.

In the browser, previews can begin after 40 captured 20 ms frames and repeat roughly once a second for a short turn. A busy preview is dropped. The host makes a bounded wait for a final or a spoken reply. A speculative decode can start during a pause. Resumed speech invalidates the pending result. Only the completed turn goes to Chat. If the final transcription request fails in transit or the service is temporarily unavailable, the browser can retry recognition once with the same audio. Changing the selected runner invalidates the binding. Muting or ending cancels a pending retry. An uncertain Chat submission is never replayed by this retry.

The Android foreground service has its own [call lifecycle](../android/VOICE-LIFECYCLE.md). It waits for a reply before recording more speech. It never retries a failed turn. Browser interruption requires echo cancellation. Brief noise is ignored and speech that triggers an interruption stays in the recording. No voice feature changes Chat or Coder permissions.

## Reproduce

Use a disposable directory and an extracted Linux x86-64 app package with its bundled Piper and whisper.cpp engines. Install SoX for corpus conversion. The optional second synthetic voice uses espeak-ng. The scripts make no external audio requests. The stages test uses a loopback HTTP server and an in-memory pair of owner devices.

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

The benchmark synthesizes the fixed corpus, adds controlled noise and overlapping speech, and measures the actual decoder on simulated capture timing. The report includes word error rate, names, partial and final latency, interruptions, silent clips and errors. The stages test separately measures process time, local HTTP and paired requests. Load and the CPU instruction set affect latency. Results on generated speech cannot establish phone microphone accuracy.

In a five-command Piper smoke run on Linux x86-64, the final SolDrive question appeared once with the correct spelling in both clean and 15 dB pink-noise input. The early partial sometimes had different words. All three non-speech controls produced no words. Repeat on the target phone, including the notification, interruptions, backgrounding, status rejoin, Stop and the microphone indicator.
