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
- [Gradium Phonon 31M English](https://huggingface.co/gradium/phonon-31m-en/blob/a924866d9e6e2ad91fc3c797d3ef28587f021026/README.md#license),
  Apache License 2.0. The bundled files are the unchanged q8 GGUF,
  configuration and tokenizer at that revision.
- [Gradium Phonon voices](https://huggingface.co/gradium/phonon-voices/blob/6eb682034a8b7ddf8b0cc14664975b93f1bcb403/README.md),
  Apache License 2.0. Raygent uses the 42 English catalog embeddings unchanged
  and includes a subset of the catalog metadata. The default is Toby
  (`dME3IWyZBvmh1n1q`). The recordings on the catalog page are not bundled.
  The model and voice license accompanies the app at
  `licenses/Phonon-model-and-voices-Apache-2.0`.
- [Gradium ptts 0.10.2](https://github.com/gradium-ai/xn-ptts/tree/17250de1522f56e047f6ea9517011ab74c2481f8)
  and [xn 0.2.16](https://crates.io/crates/xn/0.2.16), each MIT OR Apache-2.0.
  Raygent uses modified CPU-only sources, a local tokenizer and a private
  streaming worker. The code omits model retrieval, voice cloning, server
  entry points and accelerators. See `licenses/ptts-MIT`, `licenses/ptts-Apache-2.0`,
  `licenses/xn-MIT` and `licenses/xn-Apache-2.0`. Dependency versions, origins,
  license terms and notices are in `licenses/Phonon-dependencies.txt`.
  The source review is in `third_party/phonon/README.md` in the Raygent repository.

The [Apache 2.0 redistribution terms](https://www.apache.org/licenses/LICENSE-2.0#redistribution)
allow commercial distribution subject to their conditions. Keep these notices
and licenses with the files. Other checkpoints have separate terms. In
particular, the 40M checkpoints identified by this build are CC BY-NC 4.0
and may require accepting the publisher's access conditions. Raygent ships
none of those weights. Check the terms for any local files you supply.
