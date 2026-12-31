# TinyASR source audit and update boundary

[Telegram Messenger](https://huggingface.co/TelegramMessenger/TinyASR) links
[dkaraush/tinyasr](https://github.com/dkaraush/tinyasr/tree/c2e03f26442ab2e4b9e14c3919a85eede2f86d84).
This snapshot is Rust API 10, Apache-2.0. Silero VAD is MIT. All included
src/*.rs files are from that revision. The only edit replaces the
`pub mod lid;` declaration in lib.rs with a comment. The optional language
identifier, C ABI, no-std allocator, browser and training code, upstream
scripts, manifests and extra models are omitted. Shared modules for model
formats and paragraph handling remain linked as needed by the native API.
No paragraph weights are loaded.

Build with native rustc (tested with 1.101.0), edition 2024, std only.
There are no crates, procedural macros, build.rs, Cargo resolution,
CMake, dynamic packages, telemetry or network calls in the recognition
path. scripts/voice/build-stt.sh passes two verified absolute paths to
include_bytes! and builds one executable. The package builder fetches
only pinned speech assets for STT. Both gzip and raw bytes are checked.
Recheck scripts/vendor-voice.sh and scripts/voice/build-stt.sh together
when updating hashes. Keep the signed release and license checks intact.

Review scope includes filesystem, subprocess, environment, network and
unsafe interfaces. The active Rust code uses unsafe SIMD kernels and
parallel work scheduling, including runtime CPU feature detection and
Linux CPU topology reads. The parent supplies an empty child environment
so upstream debug and kernel override variables do not select code paths.
The helper uses the in-memory model parser. No user-supplied ONNX, code,
paths or URLs are accepted. The child takes a bounded thread count and
reads bounded PCM and vocabulary from its parent. The audit is a source
review, not a formal safety proof of vector kernels or the training data.
