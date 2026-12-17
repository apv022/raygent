# Raygent speech payload

Raygent's signed application package includes separate, unmodified runtime
components to transcribe and synthesize English speech. These do not use a
browser-vendor service. The execution device needs no model/runtime downloads.

- [whisper.cpp v1.8.2](https://github.com/ggml-org/whisper.cpp/tree/v1.8.2), MIT.
  Its license is next to the CLI built from that tag. The [quantized Tiny and Base
  English models](https://huggingface.co/ggerganov/whisper.cpp) are derived from
  [OpenAI Whisper](https://github.com/openai/whisper), MIT.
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
