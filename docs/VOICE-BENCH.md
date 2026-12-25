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

## Longer English dictation on Linux x86-64

The AVX2 runner uses the bundled Base English Q5_1 model for final recordings through 11 seconds when four decoder threads are available. With fewer threads the limit stays at eight seconds. Longer recordings, previews and hosts without the accelerated binary or Base use Tiny English Q5_1. The cutoff counts the complete WAV including pauses. Load is sampled when the request arrives. The host still admits one Whisper or Piper job at a time and drops busy previews. A valid recording with all-zero PCM returns empty without launching Whisper. Even one nonzero sample still reaches the decoder.

The [pinned build](../scripts/vendor-voice.sh) and [licenses](VOICE-NOTICES.md) are unchanged. Both models use whisper.cpp v1.8.2 with English as the CLI default. Previews remain greedy. Finals use timestamps, the existing prompt and beam search. Browser capture averages source samples into mono 16 kHz PCM and native capture uses 16 kHz directly. No gain adjustment, endpoint timing, client protocol or name replacement changed.

Run with SoX, eSpeak NG and the benchmark executable above on an AVX2 machine with at least four available CPUs. Keep each comparison in one invocation to reuse identical audio. Piper can vary across syntheses. Use fresh output directories when changing scripts because the cache uses voice and utterance ID.

```sh
for corpus in dictation extended; do
  accent=""
  if [ "$corpus" = extended ]; then accent=-scottish; fi
  "$work/bench" -voice "$work/voice" -out "$work/$corpus" -dictation \
    -corpus "scripts/voice/bench/$corpus.tsv" $accent -conds clean,pink15 \
    -candidates base8,proposed-live
done
"$work/bench" -voice "$work/voice" -out "$work/noisy" -dictation \
  -corpus scripts/voice/bench/dictation.tsv -scottish -conds pink5 \
  -candidates base8,beam2,proposed-live
```

The base8 comparison runs the previous CLI arguments directly. proposed-live uses the current Go engine. Dictation submits one full recording including the synthetic lead and tail, bypassing call endpointing even for silence. Its final latency measures decoder wall time after Stop. Call timing uses a simulated capture clock with measured decoder durations. Word errors use the benchmark's existing punctuation, number and spacing normalization. Name recall counts whole names case-insensitively, once per reference occurrence, including names outside the prompt. Control errors are reported separately from emitted words.

### Measurements

Linux amd64 cloud host, nine visible CPUs, four decoder threads. Fixtures use Piper LJ Speech and eSpeak NG 1.52 US English, plus eSpeak Scottish English where indicated. No personal recordings were used. The synthetic voices and short scripts cannot establish handset or human accent performance.

- On the first ten original commands in clean and 15 dB pink noise, the isolated pre-change call baseline had 9.0% WER, 38/44 names, 0.86 s median first preview and 1.51 s median final after speech. No decoder errors or words on three non-speech controls. The full 104-utterance run overlapping other benchmarks had 10.0% WER and four decoder errors. Its tail timings are unsuitable for comparison.
- On eight dictations in clean and 15 dB noise, extending Base reduced errors from 30 to 20 in 636 words. The improvement concentrated in a time correction. Name recall fell from 32/32 to 30/32 because Base heard Priya as Prior twice. With all three voices at 5 dB, word error fell from 22.2% to 17.8% and names stayed at 19/24. Two beams at the old cutoff gave 30.6% and 16/24. These exploratory runs tested a 16-second ceiling but all scored recordings were under 11 seconds.
- Final comparison on six separate instructions in extended.tsv, three voices, clean and 15 dB noise, 36 matched recordings of 9.2–11.0 s. WER fell from 151/1002 (15.1%) to 88/1002 (8.8%). Piper errors fell from 18 to 14, US eSpeak from 32 to 19 and Scottish eSpeak from 101 to 55. Name recall rose from 23/42 to 29/42. The narrower fixed vocabulary stayed at 8/12. Thoth still matched only once in six. Median and p90 processing went from 0.85/1.37 s to 1.72/2.99 s. Mean CPU seconds rose from 2.81 to 5.65. No regular recording failed. The three controls returned zero words on both paths, with one repetition error on pure silence before the guard and none after. The nine longer interruption probes stayed on Tiny and retained 70% of the requested tail with one repetition error on each path.
- Three clean extended commands through the current loopback HTTP handler and in-memory paired Sol runner took 1.13 s and 1.07 s median. Automatic thread and model selection can differ from the fixed four-thread CLI. A Chromium synthetic microphone sent one bound 9.3 s recording through the draft button and local host, preserving both sides of the draft and inserting the complete SolDrive comparison request. Android host tests used synthetic PCM. Physical Pixel audio, foreground notification and actual network latency still need verification.

## Kokoro startup and contention

The optional 24 kHz Kokoro worker can prepend digital silence to each chunk. The runner now leaves 20 ms of leading zeros before the first nonzero sample when that sample arrives within 220 ms. It skips trimming longer pauses and silent chunks, preserves all later samples and writes the WAV header into the unused prefix. A comparison on five real worker outputs removed 175.6–186.5 ms of exact zeros per phrase. All remaining PCM bytes matched the original samples. Piper remains the default.

The [speech pack benchmark](VOICE-NOTICES.md#optional-english-kokoro-voice) measures synthesis plus the first sample over 1% full scale. The lead field separates that sample's offset from synthesis time. These cloud trials used the same pinned local engines as the recognition comparison. Each row has one new process and two repeats for the short sentence. Piper starts a process for each request. The loaded test runs a separate two-thread Tiny CLI continuously on the synthetic SolDrive question.

| Engine and run | Idle onset cold / repeats (s) | Loaded onset cold / repeats (s) | Loaded four-chunk estimated gaps (s) | Loaded cancellation overhead after 100 ms, cold / warm (ms) |
|---|---|---|---|---|
| Piper baseline | 0.71 / 0.64–0.81 | 0.86 / 0.85–1.29 | 0, 0, 0 | 7 / 13 |
| Kokoro baseline | 5.37 / 2.06–2.51 | 4.67 / 2.12–2.28 | 0, 5.29, 0 | 21 / 25 |
| Kokoro trimmed | 3.90 / 2.00–2.14 | 3.98 / 2.28–2.49 | 0, 0, 0 | 13 / 37 |

System load varied. One loaded cold four-chunk onset still took 6.52 s after trimming. A separate baseline probe started a real runner transcription immediately before synthesis. Piper waited on the shared slot and first signal took 1.10 s versus 0.60 s alone. Warm Kokoro used its own slot and first signal took 2.09 s, but the next 83-character chunk took 4.62 s, exceeding the preceding audio duration by 2.29 s. Silence trimming reduces the time available for prefetch. These trials cannot establish a reduction in computation or speaker dropouts. Check end-to-end playback on the actual runner before adjusting lookahead or thread counts.

## Choosing a runner profile

Leave the eight-logical-CPU Anchor on automatic selection for everyday use, particularly for names, dates and corrections. The decoder uses at most four threads and reduces that count under load. Start with automatic selection on a laptop too. To test a latency tradeoff on that laptop, set `RAYGENT_STT=tiny` in the **runner process** environment and restarting Raygent. This keeps acceleration when available and uses the bundled Tiny English model for every final, including dictation and paired phone calls. Unset the variable or set it to `auto` to return to automatic selection. Unknown values also select automatic mode. A missing Base model or unavailable acceleration falls back to Tiny. No client can specify an executable, send a model path or redirect audio. No extra model or service is needed.

The browser replaces provisional text from successive audio snapshots. Only the final can start a Chat turn. The [Android foreground service](../android/VOICE-LIFECYCLE.md) still waits for one second of quiet and sends one complete recording to the selected Anchor. It has no live preview. Test a new Chat on a paired phone separately from a browser call.

Use the executable, payload and fresh work directory from [Reproduce](#reproduce). These commands compare the same inputs with four decoder threads on hosts with at least four visible CPUs. The stage run uses the runner's normal load adjustments for HTTP and paired calls.

```sh
"$work/bench" -voice "$work/voice" -out "$work/pause" -limit 6 -conds clean,pink15 \
  -candidates before-pause,tiny-live,proposed-live
"$work/bench" -voice "$work/voice" -out "$work/pause" -limit 6 -conds clean -stages 3
```

The simulator cancels obsolete results on its capture clock. It runs the actual decoder to completion for measurement, so CPU totals include discarded work and wall estimates omit cancellation and transport overhead. With a deterministic six-second preview, a one-second final and two seconds of speech, the regression test reduces post-speech delay from 1.96 to 1.32 seconds. The saving depends on a preview blocking the pause.

### Synthetic pause comparison

Linux x86-64 cloud VM with five visible CPUs, four CPUs of quota and four decoder threads. The verified v0.3.27 Linux payload supplied Piper and whisper.cpp. Each profile used the same six commands in clean and 15 dB pink noise. The table shows seconds from speech onset to first displayed text and from speech end to final text. Each profile ran once in sequence. Host load, decoder variability and the short corpus limit the comparison.

| Profile | First partial p50 / p90 | Final p50 / p90 | Word error | Names |
|---|---|---|---|---|
| Automatic, busy preview blocks pause | 1.46 / 2.03 | 4.35 / 5.10 | 1.9% | 12/12 |
| Tiny only, pause takes priority | 1.28 / 1.70 | 2.13 / 12.20 | 10.6% | 10/12 |
| Automatic, pause takes priority | 1.33 / 1.69 | 2.58 / 3.67 | 1.9% | 12/12 |

All profiles reached every endpoint, retained 93% of the second request's words in three interruption probes and emitted no words on three non-speech controls. Tiny misheard Raypass in noise and took over twelve seconds twice. Check these cases before enabling it. On three clean commands the automatic profile took a median 1.91 s through loopback HTTP and 2.06 s through in-memory paired Sol. Model loading took 134 ms with a warm file cache, compared with 1.69 s total process wall time. Keeping this decoder resident alone would leave most processing time intact. No real microphone, network, phone or eight-thread Anchor was measured.
