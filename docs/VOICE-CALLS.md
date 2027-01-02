# Voice calls

## How a call works

A call is the open chat with a microphone. It uses the same session, tools, access level, memory and engine as typing. The prompt asks for a short spoken answer and for the whole job behind it. TinyASR recognizes speech and [Phonon](PHONON.md) synthesizes it on the selected runner.

- **The microphone stays open while Raygent works.** While it speaks, the page listens only if the browser cancels echo. The phone's own call does not listen while it speaks.
- **Speech during a task joins that task.** Raygent says that it got it. If the task ends first, the next one answers the message, and the call keeps waiting for that.
- **Nothing pending is lost to a noise.** A cough, an empty transcript or a failed one goes back to what was being said or worked on. Only understood words replace it.
- **Some words are for the call itself.** They count only when they are the whole utterance. No message goes to the chat.

| Said | What happens |
|---|---|
| "stop", "cancel", "never mind" | The task is cancelled. When only an answer was being read, the reading stops |
| "how's it going", "are you done" | Answered from the recorded plan, counted progress, step in hand and running commands |
| "continue" | Paused work goes on. On the phone it also reads the rest of a long reply |
| "no" at an approval | The step is denied |
| "yes" at an approval | Nothing is allowed. Raygent repeats what waits and asks for a tap |

- **Replies are spoken sentence by sentence as they are written**, also between tool calls. Code, tables, links and artifacts are named and stay on the screen. The page reads 2400 characters of one reply, the phone 3000 at a time.
- **Pauses, blocks, retries and approvals are said in words**, with what they are about.

The rules for these words are in `ui/call-words.js` and `ui/lib.js` for the page, and in `internal/voice/words.go` and `internal/solapp/phone_words.go` for the phone. `ui/test/speech.json` holds the examples both sides must pass.

### The phone's own call

The Android service captures speech and posts each utterance to `turn`, which answers as soon as it was understood and passed on. Everything Raygent says comes over the held response as frames: a sign of life each second, speech as 24 kHz mono PCM, playback drain and interrupt markers, and the phase to show. So a task can take as long as it needs. A call ends after four hours at the latest, on End, when the connection is lost, or when the runner restarts. A request longer than the runner accepts (45 seconds) is sent at the limit and the rest follows as the next message. Delivery that failed is reported aloud and never repeated.

### Speech engines

Recognition and synthesis have separate slots. Each runner keeps one Phonon
model resident across requests. A voice change loads a new speaker embedding.
Both the WebView and hands-free service use the choice saved on that phone.
The browser cancels a pending synthesis and clears queued audio when a
confirmed interruption arrives. The native service pauses capture during
playback. Tap **Stop speaking** to cut a reply without ending the call.
A connection lost after partial audio never causes the whole reply to replay.

## Capture details

Tap the handset to start a call. Only the selected runner recognizes speech. A draft recording still waits for Stop or explicit confirmation and never becomes a Chat submission. Calls can show provisional text. Only the final text goes to Chat and potentially to its configured provider. There is no new service, permission, background listener, downloaded model, analytics event or setting.

- **Getting a preview.** A 20 ms gap at the first deadline used to skip the entire first second of feedback. After 40 captured frames, try once on the next voiced frame through frame 54. Keep subsequent deadlines fixed. A busy preview can still be dropped. The 12-frame lead-in means the first request can occur less than 800 ms after speech onset.
- **Correcting a request.** A 320 ms pause can start a speculative final. Two consecutive voiced frames during the pause, or three after endpointing, confirm a continuation. Cancel the obsolete HTTP request, detach its pending promise and invalidate its callbacks. The same capture keeps both clauses. Do not retry the cancelled decode. The host has one slot for recognition and the paired transport closes the outstanding connection on cancellation. The existing 640/960 ms endpoint thresholds, maximum recording length, runner binding, single bounded retry for a failed final and prohibition on Chat replay remain intact.
- **Talking over a reply.** A playback interruption still requires echo cancellation and eight qualifying frames out of ten. Each frame must now also clear the tracked room floor. This prevents a steady fan at 0.04 RMS from interrupting a call once the floor is established. A newly started noise source can still trigger. In loud rooms a soft voice may need the manual stop-speaking button. Keep the 18-frame pre-roll.
- **Playback and Android.** Web Audio starts after three 80 ms frames arrive (or an earlier end marker), schedules them with a 10 ms lead and limits queued sound to about a second. AudioTrack requests at least three frames, subject to the platform minimum. A fast worker fills this buffer sooner than 240 ms. Native playback checks the outstanding samples and uses a playback generation to flush on stop. The browser uses the input context rate and averages samples into 16 kHz mono PCM. Native capture already arrives at 16 kHz. Browser calls and foreground WebView calls share the changed JavaScript. The phone's own call never retries a turn. There is no automatic mic reopening after permission loss or a disconnected call.

## What other systems do

The source links pin the code inspected. Timing constants describe decisions or windows, not measured end-to-end response times. Frameworks do not have one universal model size, latency or offline guarantee. No code or model from this survey was imported.

| Project and license | Relevant mechanism | Download, hardware, latency and local use | Decision for Raygent |
|---|---|---|---|
| [Home Assistant Assist](https://github.com/home-assistant/core/blob/fd00255652e17a1190f0640a37bef93029c5a75d/homeassistant/components/assist_pipeline/vad.py#L80) · Apache-2.0 | Tracks speech, silence and timeout separately. The detector defaults include 700 ms of silence and a 15 s timeout. | [Local setup guide](https://www.home-assistant.io/voice_control/voice_remote_local_assistant/) reports Whisper around 8 s on Pi 4 and under one second on NUC. Restricted Speech-to-Phrase can run below a second on Pi 4. Both need the chosen local engines and language assets. | Preserve separate endpoint and safety limits. Restricted command grammars cannot cover free-form Coder requests. |
| [Wyoming](https://github.com/OHF-Voice/wyoming/blob/25b6a6286ab829c2530e7a1ef2bda811ec1c183d/README.md#L210) · MIT | PCM chunks, optional external VAD, replacement transcript updates and separate synthesis events. | Protocol requires no model. Local engine services still need a process, transport, compute and assets. PCM16 mono at 16 kHz is 32 kB/s before framing. | Replace partials and keep the existing owner-bound Sol connection. Avoid a second visible service or port. |
| [OpenVoiceOS listener](https://github.com/OpenVoiceOS/ovos-dinkum-listener/blob/c91780c128da96a4ca3f90dfd7913980581013af/ovos_dinkum_listener/voice_loop/voice_loop.py#L141) · Apache-2.0 | Plugin-driven listening loop with rewind buffers and independent speech and silence settings of 300 and 700 ms. | Python listener plus chosen VAD, wake and speech plugins. Weight size, CPU needs and offline use depend on those choices. | Keep short pre-roll. Skip wake words and continuous listening. |
| [LiveKit Agents](https://github.com/livekit/agents/blob/4d39fd3fb996246eaa21d0ca7d4f0500b59dad38/livekit-agents/livekit/agents/voice/agent_activity.py#L2104) · Apache-2.0 | Cancels invalid preemptive generation and tracks interruption state. | Python agent and real-time transport infrastructure. Models and compute depend on providers. Local deployment requires the supporting services. No transferable latency figure. | Apply cancellation to provisional recognition only. Never launch a tool on provisional speech. |
| [Pipecat](https://github.com/pipecat-ai/pipecat/blob/ae2f25c39c92b0af1a11d0392d1068853786c6b9/src/pipecat/audio/vad/vad_analyzer.py#L26) · BSD-2-Clause | The VAD analyzer combines confidence, volume and time gates. Defaults here are 200 ms for start and stop. | Python processing pipeline plus selected models and transport. The analyzer itself supplies no speech model. Local operation needs local plugins. | Combine existing energy gates for interruption. Keep the longer conversational pause window. |
| [whisper.cpp v1.8.2](https://github.com/ggml-org/whisper.cpp/blob/4979e04f5dcaccb36057e059bbaed8a2f5288315/examples/stream/stream.cpp#L20) · MIT | Stream example has 3 s steps, a 10 s window, 200 ms retained audio and a separate VAD mode. | Local CPU. Raygent already has 31 MiB Tiny and 57 MiB Base English Q5_1 on AVX2. Each CLI launch reloads weights. | Keep bounded greedy previews, prompted timestamped finals and automatic model selection. No new speech downloads. |
| [sherpa-onnx 1.12.23](https://github.com/k2-fsa/sherpa-onnx/blob/7e227a529be6c383134a358c5744d0eb1cb5ae1f/sherpa-onnx/csrc/endpoint.cc#L15) · Apache-2.0 | Online endpoint rules consider nonsilence, trailing silence and total length. | Online recognition needs its own compatible model and runtime. Optional local Kokoro uses this runtime on Linux x64. Its [pinned model and licenses](VOICE-NOTICES.md#optional-english-kokoro-voice) require about 333 MiB download and 382 MiB installed. | Do not require this optional pack for speech input. Keep its worker and cancellation path. |
| [Media Capture](https://www.w3.org/TR/2025/CRD-mediacapture-streams-20251009/) and [Web Audio](https://www.w3.org/TR/2021/REC-webaudio-20210617/) · browser APIs | Request mono capture, inspect granted echo cancellation and move sample handling to AudioWorklet. | Existing browser or WebView, no extra speech assets. Device processing and buffer sizes vary. Requires an allowed capture origin and microphone permission. | Use actual track settings. No browser cloud recognition. Preserve [Android foreground microphone requirements](https://developer.android.com/develop/background-work/services/fgs/service-types#microphone). |

## Reproduce

Start with the [speech checks](VOICE-BENCH.md#reproduce), including the executable beside the extracted voice directory. Install eSpeak NG for US and Scottish English. Use a fresh working directory so cached audio corresponds to these scripts. Use only synthetic audio. For a comparable timing run, keep other speech jobs idle.

```sh
"$work/bench" -voice "$work/voice" -out "$work/compare" -scottish \
  -conds clean,pink15 -candidates prior-live,proposed-live
RAYGENT_TEST_PREVIEW_CORPUS="$work/compare" go test -count=1 -v ./scripts/voice/bench -run '^TestPreviewPairs$'
go test -c -o "$work/browser.test" ./internal/appcore
SOL_BROWSER=/path/to/chromium \
  RAYGENT_TEST_CALL_WAV="$work/compare/audio/phonon/soldrive.wav" \
  "$work/browser.test" -test.run '^TestPairedVoiceBrowser$' -test.v -test.count=3
```

The corpus simulator measures real CLI decodes on a simulated capture clock. It does not model the cancellation of an already running child, capture after the first endpoint, real audio drivers or transport. The separate browser test enters through the handset button and feeds synthetic PCM through a Web Audio stream with echo cancellation reported as available. The real worklet, WAV conversion, HTTP handlers, runner binding, in-memory Sol pairing, TinyASR and Phonon are exercised. Chat is scripted. Timings start at clip injection. First reply signal is the Web Audio start request plus the offset of the first sample above 1% full scale. Interruption ends at the stop request. Physical output buffers and acoustic echo are outside this test.

## Results against ac883ed8

Historical Whisper measurements before the TinyASR migration. Linux amd64, nine visible CPUs, AVX2, four Whisper threads, existing quantized models. The two builds used the same cached synthetic Piper, US and Scottish eSpeak NG audio with clean and 15 dB pink noise conditions. These are synthetic voices and repeats of the same prompts. They cannot establish accuracy on a particular speaker or accent.

| Measurement | Integrated | Candidate |
|---|---:|---:|
| Commands with a preview by 1.2 s | 115/156 | 138/156 |
| First preview p50 / p90, seconds (154 previews each) | 0.82 / 1.87 | 0.84 / 1.22 |
| Final after speech p50 / p90, seconds | 1.15 / 1.75 | 1.32 / 2.22 |
| Command decodes | 536 | 552 |
| CPU seconds per command | 4.34 | 5.76 |
| Word errors | 217/1260 | 217/1260 |
| Project names recalled | 85/114 | 85/114 |
| Second request words kept across 15 interruptions | 90% | 90% |
| Words on three non-speech controls | 0 | 0 |

Both runs gave 13.7% clean and 20.8% noisy WER. Both saw two looping previews on “thanks” with correct finals and a rejected noisy Scottish “stop”. The sequential runs saw different host loads. Budget for extra preview work and possible final delays on a busy machine.

To reduce order effects, a second run alternated which build's policy ran first on the 24 commands whose first request moved earlier. The median request advance was 0.94 s. First preview p50/p90 fell from 1.90/2.90 to 0.93/1.02 s. Final p50/p90 was 1.23/1.75 then 1.19/1.75 s. CPU cost rose from 3.77 to 4.23 seconds per command. Both gave 16.7% WER and recalled 11/15 names. No endpoint moved in the simulator. This subset measures the benefit when the first deadline was missed. It overstates the benefit to a typical call.

Three interleaved Chromium calls per build recognized “How many folders are in my SolDrive?” once per call. The table shows median times in milliseconds.

| Synthetic call interval | Integrated | Candidate |
|---|---:|---:|
| Injection to preview | 896 | 1214 |
| File end to final | 848 | 1064 |
| Injection to estimated first reply signal | 4641 | 5249 |
| Interrupt input to playback stop request | 206 | 214 |

The single browser prompt showed slower medians and substantial run-to-run variation. The evidence supports recovering missed previews and cancelling obsolete work. It does not establish faster replies or improved transcription accuracy. Recheck resource limits on the target host before rollout.

## Remaining work

1. Repeat the same tests on a physical Pixel with built-in speaker, headset and Bluetooth, including microphone denial, revocation, lock screen, service notification, rejoin, mute and End. Verify the microphone indicator turns off. Measure actual speaker onset and cutoff over a paired network with an external audio reference before changing native buffering.
2. Stress the selected runner with simultaneous TinyASR and Phonon, including a long correction and connection loss during a final. Count missed prefetch deadlines, not just synthesis speed. A replacement driver should keep only one prefetched chunk and stop immediately on cancellation.
3. Investigate a resident decoder or streaming ASR only if model loading still dominates on target hardware. Compare name errors, clipped onsets and short commands on permission-cleared human accents first. Require an offline license and size review before adding weights. Keep the existing fallback.
