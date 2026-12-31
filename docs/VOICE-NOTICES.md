# Raygent speech payload

Raygent's signed application package includes separate runtime
components to transcribe and synthesize English speech. These do not use a
browser-vendor service. The execution device needs no model/runtime downloads.

- [Telegram TinyASR](https://github.com/dkaraush/tinyasr/tree/c2e03f26442ab2e4b9e14c3919a85eede2f86d84),
  including its en-ru-uk INT4 weights, Apache 2.0. Raygent omits the optional
  language identifier and provides its own native executable. See
  licenses/TinyASR-Apache-2.0 and licenses/Silero-MIT for the bundled
  [Silero VAD](https://github.com/snakers4/silero-vad) by the Silero Team.
  The upstream card credits [YODAS v3](https://huggingface.co/datasets/espnet/yodas3)
  (ESPnet, CC BY 3.0) as the primary training corpus.
- [Piper 2023.11.14-2](https://github.com/rhasspy/piper/releases/tag/2023.11.14-2),
  its [phonemizer snapshot](https://github.com/rhasspy/piper-phonemize/tree/fccd4f335aa68ac0b72600822f34d84363daa2bf)
  and [the eSpeak NG fork](https://github.com/rhasspy/espeak-ng/tree/0f65aa301e0d6bae5e172cc74197d32a6182200f).
  Piper and piper-phonemize have MIT notices; eSpeak NG is GPLv3-or-later, and
  its source includes additional component notices. Source archives with the
  original build workflows, headers, phoneme data, and build/configuration
  scripts are in the bundled `source/` directory, and notices are in `licenses/`.
  The original Piper release workflow builds from the Piper tag and fetches
  phonemizer and eSpeak branch snapshots; the supplied commit snapshots are
  the branch revisions dated to that release. fmt 10.0.0 and spdlog v1.12.0
  (including their notices) are also included. [ONNX Runtime 1.14.1 source](https://github.com/microsoft/onnxruntime/tree/v1.14.1)
  is available from its upstream; the MIT license and third-party notices are
  bundled with its shared library.
- [LJ Speech English medium](https://huggingface.co/rhasspy/piper-voices/tree/main/en/en_US/ljspeech/medium)
  includes the upstream model card; the training corpus is public domain.

The Piper payload is redistributed as a separate program; Raygent invokes its
executable and exchanges plaintext and WAV audio. Raygent does not link the
Piper or eSpeak libraries. The dependency notices do not change Raygent's own
license. All release/archive and model inputs are content-pinned by SHA-256 in
the adjacent Raygent release source's `scripts/vendor-voice*.sh`.

## Optional English Kokoro voice

Piper remains the default. Use **Settings → Speaking voice** on a Sol
manager to install on the selected Linux x64 runner. Confirm the runner name
and size before approving. That runner downloads about 333 MiB from GitHub.
Settings shows progress and offers a retry if verification fails. Closing
Settings leaves the approved download running. Reopen to check its progress.
No terminal is needed. The optional CLI uses the same installer.
It verifies each pinned SHA-256 before extracting files into private staging,
then synthesizes a short test phrase locally before publishing the directory.
No compiler, source checkout or administrator access is needed on the runner.
Allow about 800 MiB free during installation and 382 MiB afterward. Keep
the install outside SolDrive and the Workbox. Reopen Settings on the
client, check the selected runner and choose **Speaking voice → Kokoro**.
That browser remembers the choice for calls and read-aloud. If another
runner lacks the pack, choose Piper or install the pack there.

The client never runs the model. A private worker on the runner receives
one line of text per request and returns mono 24 kHz PCM over pipes. No
network service or Python runtime is needed. It exits after three idle
minutes. Cancellation during synthesis terminates the worker and discards
the pending chunk. The next request starts cold. To uninstall, select
Piper, stop Raygent, and remove only the installed
`raygent/kokoro-v1` directory under the runner's XDG config directory
(default `~/.config`). The installer refuses to overwrite an existing pack.

The Linux x64 release builder runs `sh scripts/voice/build-helper.sh`
before compiling Raygent. It builds this repository's `kokoro-worker.c`
against the digest-pinned sherpa-onnx headers and shared libraries. The
binary embeds the worker and the upstream Apache 2.0 license. The libraries,
model and voices are downloaded directly by the runner only after approval.
Local source builds without that build step report the installer unavailable.
The legacy source installer remains available for offline archive use.

- [sherpa-onnx 1.12.23](https://github.com/k2-fsa/sherpa-onnx/releases/tag/v1.12.23)
  uses Apache 2.0. Its shared runtime includes [ONNX Runtime](https://github.com/microsoft/onnxruntime),
  MIT, and uses [eSpeak NG](https://github.com/espeak-ng/espeak-ng), GPL v3 or later.
- [kokoro-en-v0_19](https://github.com/k2-fsa/sherpa-onnx/releases/tag/tts-models)
  ships a model LICENSE under Apache 2.0. The installer keeps the model
  README, license, voices and eSpeak data together. See the
  [model card](https://huggingface.co/hexgrad/Kokoro-82M). This trial uses
  voice index 0. Separate permission to redistribute all voice assets
  has not been established.

### Fixture measurements

Linux x86-64, AMD EPYC 9V74 with a two-CPU cgroup quota. Both engines
used the same Raygent Local speech path and prompts. The load test ran
the bundled Whisper Tiny AVX2 CLI continuously on a fixture with two
threads. Cold means first call with a new process and cached files. Piper
starts a fresh process for every chunk. Repeat ranges cover two further
calls. Onset adds WAV generation time to the offset of the first sample
above 1% full scale. This excludes transport, decoding, output hardware
and the model's time to produce a sentence.

| Load and engine | Short onset cold / repeat (s) | Four chunks onset cold / repeat (s) | Four chunks RTF cold / repeat | Estimated gap cold / repeats (s) |
|---|---|---|---|---|
| Idle Piper | 1.09 / 0.68–0.70 | 0.68 / 0.62–0.81 | 0.39 / 0.36–0.37 | 0 / 0, 0 |
| Idle Kokoro | 3.07 / 1.84–1.87 | 2.83 / 1.86–2.20 | 0.54 / 0.49–0.51 | 0 / 0, 0 |
| Whisper + Piper | 1.18 / 1.35–1.40 | 1.46 / 1.00–1.06 | 0.66 / 0.57–0.59 | 0 / 0, 0 |
| Whisper + Kokoro | 5.76 / 2.42–2.79 | 4.74 / 2.52–2.75 | 1.06 / 0.80–0.88 | 0.70 / 1.06, 0 |

RTF is synthesis time divided by generated duration. Estimated starvation
sums the time each next chunk exceeded the previous chunk's playback
duration with one chunk prefetched. Real speaker dropouts remain unmeasured.
After a 100 ms interrupt, cold / repeat cancellation overhead was 3 / 4 ms
for Piper and 3 / 16 ms for Kokoro at idle. Under load it was 3 / 6 ms
and 10 / 21 ms respectively. A separate paired memsol cancellation
completed in 105 ms including the 100 ms delay and a fresh reply succeeded.

To reproduce, compile the internal/voice and internal/remote Go tests
with `go test -c` alongside the release's voice directory. Run the
binaries with `RAYGENT_TEST_SPEECH=1` and `-test.run SpeechPack -test.v`.
For the loaded benchmark set `RAYGENT_STT_LOAD` to the path of a
16 kHz mono PCM speech WAV.
