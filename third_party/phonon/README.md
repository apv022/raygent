# Raygent's Phonon worker

A single executable on the speech runner. Raygent owns the stdin/stdout
adapter in `src/main.rs`, the tokenizer and the [Go supervisor](../../internal/voice/tts.go).
The supervisor verifies the executable and pinned inputs before use, then
launches `phonon en` in the local pack with xn’s own two-thread CPU pool. It
serializes synthesis, cancels active work, stops a stalled process and
expires an unused worker after three minutes. Switching a voice loads a
catalog embedding in the same process. Switching the model unloads the old
worker. A crash can retry before any audio leaves the slot. Later failures
cut the stream. Private input text is never a command-line argument.

## Source review

* `ptts/` is a modified subset of [xn-ptts 0.10.2](https://github.com/gradium-ai/xn-ptts/tree/17250de1522f56e047f6ea9517011ab74c2481f8/ptts),
  MIT OR Apache-2.0. Keep the language preprocessing, planning, q8 loader,
  flow model, Mimi decoder, native seeded generation, speaker projection,
  prompt cache and stream. Use the native inline decoder so the model
  hands over each frame before generating the next. The one cached prompt
  changes on voice selection. A direct callback and one cancellation
  reader replace the parallel decoder, batch queues and other APIs. Raygent supplies a local tokenizer and makes
  generation use the seeded path. No hub, CLI, C or Python binding, model
  downloader, server, cloning, speech recognition or GPU backend is built.
  The model is loaded from a path. The worker offers no interface for
  changing the seed, modifying audio or providing a reference recording.
* `xn/` is a modified CPU-only subset of [xn 0.2.16](https://crates.io/crates/xn/0.2.16),
  MIT OR Apache-2.0. The original crate has SHA-256
  `25332be49bbb515c77ceedc1958c921aae733b2d4a4a8893c6387cf68518fe61`,
  source revision `e26180d6c55fd9745ab07e899a51f05091502605`.
  Retain the tensor, quantization and matrix kernels. Omit the upstream
  build script, optional accelerators, model zoo, tracing and the fallback
  Rayon pool. The native pool has one compute worker plus the calling thread.
  It uses serial dispatch if the worker cannot start. Each builder runs the
  kernel tests once per width in separate processes. The x86-64
  path checks instruction support at runtime. Retain the portable fallback
  and AArch64 NEON path. Keep the GGUF loader and read the catalog's
  fixed 128-byte safetensors header and 1 × 512 × 125 floats directly.
  Validate the tensor metadata and projection. This avoids a generic model
  serializer, memory mapping and the lifetime-management crates that went
  with it. The transformer tests now use an in-memory GGUF fixture. Never compile a release with `target-cpu=native`.
* `src/tokenizer.rs` implements only the supplied Unigram, Metaspace and
  byte-fallback profile. Unknown profiles fail. This avoids pulling in a
  general tokenizer registry, regex engine and its native build chain.
  Golden examples run against the shipped tokenizer on every native build.
  The optional differential test reads lines of `[text, token IDs, decoded]`
  via `RAYGENT_TOKENIZER_REFERENCE`. Development comparison used 5,812
  cases from tokenizers 0.23.1. The reference implementation is test-only.
* Registry versions and checksums follow the ptts lock at that revision,
  with one change. Pin `serde_json` to 1.0.158 (SHA-256
  `32677bed4724cf5acfc0a6e253be59bdf934239bd35e0e5f7c67966db69bf39a`
  from the crates.io index). The upstream 1.0.149 is in the affected
  ranges for [RUSTSEC-2026-0649](https://rustsec.org/advisories/RUSTSEC-2026-0649.html),
  [0650](https://rustsec.org/advisories/RUSTSEC-2026-0650.html) and
  [0659](https://rustsec.org/advisories/RUSTSEC-2026-0659.html).
  This patch update adds no enabled dependency or feature. Check the lock
  against the [RustSec snapshot](https://github.com/RustSec/advisory-db/tree/4aa6f0f063d6bc82de71ffb96c2e6ac5477029e2).
  One maintenance warning remains. `xn-gemm` and `pulp` use the
  [unmaintained paste 1.0.15 macro](https://rustsec.org/advisories/RUSTSEC-2024-0436.html)
  only during compilation. Keep its reviewed pin until these crates migrate.
* `vendor/index` contains only the pinned records.
  `vendor/` holds 55 original compressed crate sources for the supported
  targets (3,541,522 bytes). The normal Linux tree uses 45 registry crates
  and macOS uses 51. Cargo fetch for the four targets also resolves four
  optional/platform source archives. Four other entries are index metadata needed for
  resolution only (`crunchy`, `winapi-util`, `windows-link` and `windows-sys`).
  Cargo verifies the archives against the lock. `dependencies.tsv` lists
  the redistributed versions, declared licenses and source repositories.
  The packager extracts license and notice texts without unpacking files
  to disk. The missing pulp-wasm-simd-flag license is supplied separately
  from the upstream source at `28ba9b9a75da773d9426f18019fed63eff0e591f`. Retain the Unicode, Zlib and other dependency
  notices alongside the runtime and model licenses.
* The executable uses the OS runtime libraries. There are no bundled
  dynamic inference libraries. Go uses its existing dependencies.

## Native binary checksums

The release build uses a private, empty Cargo home. After the tests
have compiled the pinned dependencies, use the single local registry
directory under that home to remap absolute crate paths to `vendor/`
in the executable. This keeps the machine path, random build directory
and Cargo registry cache key out of panic messages. The package smoke
test rejects an embedded scratch directory name. The release invocation
sets its own rustc flags. The compiler, linker and platform can still
change the binary. Generate and verify the checksum on each builder.

## Build-time code

The local crates have no build scripts. The following are the 14 scripts
in the pinned dependencies. This review is scoped to the four supported
release targets and the default build flags.

| Crates | Work at build time |
| --- | --- |
| libc, libm | Target, compiler, architecture and atomic capability configuration. libc also contains probes specific to FreeBSD and Emscripten. |
| num-traits, paste, quote, zerocopy, zmij | Compiler version or feature probes, including autocfg. zerocopy reads its packaged manifest. |
| proc-macro2, thiserror 1 and 2 | Compile small feature probes with rustc. Version 2 also generates a private module in Cargo's output directory. |
| serde, serde_core | Compiler checks and generated private modules in the output directory. |
| serde_json | Use target architecture and pointer width to select arithmetic. Write two private module files in Cargo's output directory. |
| pulp | Generate architecture-specific SIMD load/store code in the output directory. |

These scripts need local toolchain and source files. None needs network
access, a package installer or downloaded executable. The review covers the sources and build path. It does not prove every numerical kernel correct.
Recheck the list and scripts before changing any pin.

## Rebuild

Use Go from `go.mod`, a Rust 2024 toolchain with Cargo, a native linker,
gzip and sha256sum or shasum. The toolchain itself must already be present.
The native builders target Linux amd64/arm64 and macOS amd64/arm64.
The Go module cache is needed to build the full Raygent app. The standalone
payload builder uses the Go standard library and local packages.

On a connected build machine, run from the repository root

```sh
sh scripts/voice/fetch.sh /path/to/new-inputs
go run ./scripts/voice/pack verify /path/to/new-inputs
```

The script downloads only exact revision URLs, verifies each digest before
moving the file, and fails on existing names. It also obtains the two
unchanged TinyASR inputs using their existing pins. The checkpoint and
catalog pins live in [catalog.go](../../internal/voice/phonon/catalog.go).
The builder copies only the enumerated English assets. Model binaries are
release inputs and stay out of Git.

Move that directory to an offline builder. Use a fresh output directory.

```sh
export RAYGENT_VOICE_INPUTS=/path/to/new-inputs
scripts/vendor-voice.sh /path/to/new-app/voice
go run ./scripts/voice/pack verify /path/to/new-app/voice
RAYGENT_VOICE_PAYLOAD=/path/to/new-app/voice go test -count=1 ./internal/voice -run '^TestReal'
```

`make package-voice` builds the app and uses the same script. Providing
`RAYGENT_VOICE_INPUTS` is the explicit offline mode. If unset, only the
build machine runs the fetch step. Runtime code has no fetch path.
The TTS build uses fresh Cargo home and target directories, `--frozen
--offline`, `.cargo/config.toml` and the checked-in registry. It runs the
Rust tests and verifies the copied assets. The release jobs run the
helper through the app before creating the four archives. The pinned Sol
packager independently checks the helper digests, speech inputs and
notices. Keep `docs/VOICE-NOTICES.md` with the package.

For a reviewed source update regenerate the integrity manifest from here

```sh
LC_ALL=C find .cargo vendor src xn ptts Cargo.* dependencies.tsv Model-Apache-2.0 \
  pulp-wasm-simd-flag-LICENSE -type f | LC_ALL=C sort | xargs sha256sum > SHA256SUMS
```

## Private stream

A request is a little-endian u32 length, a 16-byte catalog ID and up to
1,800 UTF-8 bytes. An ID without text validates the local speaker. A
zero-length request cancels the last job. Each response block is a
little-endian u32 byte count followed by no more than 1,920 mono i16
samples at 24 kHz. A final zero releases the slot. The worker flushes each
block directly. A closed pipe before the final zero is an error. When the
caller goes away the parent drains the cancellation marker, killing a
wedged child after 750 ms. No utterance-sized output file is needed.
