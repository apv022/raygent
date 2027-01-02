# Speaking with Phonon

Select the computer under **Settings → Run tasks on**. In **Settings → Voice →
Speaking voice**, choose the model and language, then the voice. **Preview**
synthesizes a short sample on the selected runner without changing the
saved voice. **Save voice** checks the actual model and speaker projection
before writing either ID. The preference is local to the device you use.
Each call keeps the same voice until it ends. Read-aloud and new calls
pick up a saved change. An Android phone uses its own preference for both
hands-free and WebView calls.

The default is **Toby**, British English, ID `dME3IWyZBvmh1n1q`, on
Phonon 31M English q8. The two English accents and 12 character presets
are voices within that model. Changing the accent keeps the language,
tokenizer and resident weights. There is no pitch adjustment, reference
recording or voice cloning. For a different language, choose a compatible
local checkpoint. This does not translate the text or change dictation.

For Linux measurements of startup time, continuity, CPU and memory, see
[the native speech comparison](PHONON-BENCH.md).

## From the terminal

Use the executable next to the complete `voice/` directory. A bare
development build or a phone APK alone does not contain the payload.

```sh
raygent voice list
raygent voice set Brooklyn
raygent voice set 31m-en dME3IWyZBvmh1n1q
raygent voice sample "Good morning." > greeting.pcm
```

An asterisk marks the active preset. A unique name or exact catalog ID
works. The model defaults to `31m-en` for `set`. The sample is raw
signed little-endian 16-bit mono at 24,000 Hz. If available, play it with
`ffplay -autoexit -nodisp -f s16le -ar 24000 -ch_layout mono greeting.pcm`.
With Raygent running, the CLI uses the same user's private terminal socket.
It shares Settings, the selected runner and the resident model, even over SSH.
Start the managed app first if you installed it through Sol. A standalone app
without a running service uses the payload beside its executable. Passing
`--config-dir` or setting `RAYGENT_CONFIG_DIR` explicitly selects that local
directory and the adjacent payload.
Changing a pairing never copies preferences or weights to another device.

## Upgrades and rollback

Upgrade both ends of a pair. Install a fresh complete app directory and
restart the runner. A client rejects a runner missing the streaming
capability before hands-free microphone capture. Old browser choices
(Piper and Kokoro) and clean installs start with Toby. Older HTTP engine
names map to Toby for speech requests. Clients must understand the new
streaming response. There is no installer endpoint or fallback to an older
engine. Old settings, downloaded voice files and personal data stay in
place. Keep the previous complete app directory for rollback.

The two IDs are saved together in `speech.json` under Raygent's node-local
config directory using a private temporary file and rename. Unknown IDs
or a missing saved preset resolve to Toby without rewriting that file.
Reconnecting the original runner restores a valid choice. A corrupt
checkpoint, digest mismatch or explicit unknown selection fails closed.

## Bundled files and optional packs

| Component | Bytes |
| --- | ---: |
| `model.q8.gguf` | 64,512,352 |
| `config.json` and `tokenizer.json` | 282,601 |
| 42 English presets at 256,136 bytes each | 10,757,712 |
| Combined English data | 75,552,665 |

Only the [31M checkpoint](https://huggingface.co/gradium/phonon-31m-en/tree/a924866d9e6e2ad91fc3c797d3ef28587f021026)
and the 42 English embeddings from the [catalog](https://huggingface.co/gradium/phonon-voices/tree/6eb682034a8b7ddf8b0cc14664975b93f1bcb403)
are bundled. See the [file pins and catalog IDs](../internal/voice/phonon/catalog.go)
and [notices](VOICE-NOTICES.md).

This build also recognizes specific single-language 40M q8 revisions for
`ar de en es fi fr hi it ja ko nl no pl pt sv`. The publisher marks
these checkpoints **CC BY-NC 4.0** and controls access. Only supply files
you are entitled to use. None is included or fetched. The catalog license
does not change the checkpoint's terms. A revision in the allowlist is a
candidate for local validation. The gated checkpoints have not been
tested with their actual weights here.

On the selected runner, put the exact files in the OS user config folder,
under `raygent/phonon/<pack-id>`. Usually this is `~/.config` on Linux
(`XDG_CONFIG_HOME` when set) or `~/Library/Application Support` on macOS.
Use the OS config folder even when Sol stores Raygent preferences elsewhere.
For a French pack the layout under that folder is

```text
raygent/phonon/40m-fr/
    config.json
    tokenizer.json
    model.q8.gguf
    voices/<French-catalog-ID>.safetensors
```

Use `gradium/phonon-40m-fr` at the revision in the `40m-fr` entry and
one or more French embeddings at the catalog revision. Reopen the settings
or run `raygent voice list`. Choose a listed ID with
`raygent voice set 40m-fr VOICE_ID`. Paths, URLs, arbitrary GGUF files,
multilingual checkpoints, cross-language embeddings and closed speaker
banks are unsupported. Discovery checks filenames and sizes. Use verifies
the hashes, tokenizer profile, supported language, format `ba7a5a45@300`,
24 kHz mono codec, tensors and embedding projection. Save and preview give
an error if these checks fail. Switching models replaces the one resident
worker. A failed preview leaves the saved setting in place.

## Sol and HTTP clients

Use Raygent's existing authenticated same-origin session. `GET /api/voice/status`
returns `ready`, `playback` (`pcm16le-24000-v1`), `binding`, `packs` and
`selection`. Set `X-Raygent-Voice-Binding` to that binding on requests to
pin the runner. After a runner change, refresh status and start a fresh call.
Use `Content-Type: application/json` on both requests below.

* `POST /api/voice/speak` accepts `{"text":"Good morning."}`. To preview,
  add `"model":"31m-en","voice":"D6COLz20Hw7uh3UK"`. The response is
  `application/vnd.raygent.pcm` with `X-Raygent-Sample-Rate: 24000`.
  Each unsigned 32-bit little-endian byte count precedes up to 3,840 even
  bytes of PCM16LE. A zero after audio is the only successful end marker.
  Read across arbitrary HTTP chunk boundaries. Abort to interrupt.
* `POST /api/voice/select` accepts `{"model":"31m-en","voice":"D6COLz20Hw7uh3UK"}`.
  It requires the binding, owner device, same origin and
  `X-Raygent-Settings: model`. Check the returned selection and binding.
  A stale binding fails with HTTP 409 before playback or save.

Paired calls use a distinct `speech-pcm-v1` Sol request. The client and
server cancel on disconnect. The Android service uses the existing
authenticated loopback call with playback-rate negotiation, big-endian
audio lengths and explicit drain and cut frames. Both clients apply
backpressure. A partial response is never replayed. TinyASR has its own
queue and unchanged 16 kHz WAV input. See [call behavior](VOICE-CALLS.md)
and the [offline build and audit](../third_party/phonon/README.md).
