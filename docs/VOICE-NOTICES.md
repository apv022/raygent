# Raygent speech payload

The separately built voice payload uses these upstreams:

- [whisper.cpp v1.8.2](https://github.com/ggml-org/whisper.cpp/tree/v1.8.2), MIT. Its license is included alongside the compiled CLI. The bundled quantized Tiny English model is distributed by [whisper.cpp](https://huggingface.co/ggerganov/whisper.cpp) and is derived from [OpenAI Whisper](https://github.com/openai/whisper), MIT.
- [Piper 2023.11.14-2](https://github.com/rhasspy/piper/releases/tag/2023.11.14-2), MIT for Piper, with transitive ONNX Runtime and eSpeak NG components. The bundle preserves the upstream distribution and its notices. See [Piper source](https://github.com/rhasspy/piper/tree/2023.11.14-2), [piper-phonemize sources](https://github.com/rhasspy/piper-phonemize), and [eSpeak NG sources](https://github.com/espeak-ng/espeak-ng).
- [LJ Speech English medium](https://huggingface.co/rhasspy/piper-voices/tree/main/en/en_US/ljspeech/medium): contains its own upstream model card; the training corpus is public domain.

Model byte hashes and release archives are pinned in `scripts/vendor-voice.sh`.
This build redistributes no tokens or end-user recordings. Before any public packaging release, verify the exact corresponding sources and distribution conditions for bundled transitive libraries and include required license notices/source delivery with the release.
