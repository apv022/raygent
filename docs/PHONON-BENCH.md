# Raygent speech measurements

## What changes for the listener

For the warm quotation the Android hands-free route delivered its first
PCM block in a median of **113 ms** with Toby, versus **2,233 ms**
with the previous default Piper. Estimated first sound with playback
buffering moved from 2,233 ms to **330 ms**.
The browser route with Kokoro explicitly selected delivered the complete
reply in 7,064 ms. Toby delivered its first block in **111 ms**.
Estimated first sound moved from 7,494 ms to **337 ms**.

Piper finished the full quotation sooner than Toby on this host.
The median on the Android route went from 2,233 ms to
2,907 ms. Toby starts playback as the rest is generated.
Its short repeated replies had a median estimated first sound of
254 ms on Android and 254 ms in the browser.

The comparison uses one Linux cloud host. The time to first block was
measured at the consuming code. First sound is a playback estimate.
No speaker, microphone, Bluetooth stack, mobile network, transcription
or chat generation latency is included.

All timing and resource triples are **mean / median / p95**. Times
are milliseconds unless labeled otherwise. Percentiles use nearest rank.
Each row compares the same text, which the voices say at different speeds.

## Quotation

> Wait, really? Well, I thought you'd call on Friday, not today. I'm glad you did.

**Warm** means another request in a running Raygent process. The former
Piper path still launched a new process each time.

| Path | n | First PCM, ms | Onset, ms | Player, ms | RTF |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 40 | 2265 / 2233 / 2671 | 2267 / 2233 / 2681 | 2267 / 2233 / 2681 | 0.42 / 0.41 / 0.50 |
| Android path • Toby | 40 | 115 / 113 / 145 | 255 / 253 / 285 | 331 / 330 / 398 | 0.50 / 0.52 / 0.66 |
| Browser • Kokoro | 40 | 7313 / 7064 / 9565 | 7743 / 7494 / 9995 | 7743 / 7494 / 9995 | 0.85 / 0.82 / 1.11 |
| Browser • Toby | 40 | 134 / 111 / 253 | 282 / 251 / 411 | 364 / 337 / 545 | 0.52 / 0.54 / 0.65 |
| Native • Toby | 40 | 129 / 117 / 204 | 269 / 257 / 344 | 269 / 257 / 344 | 0.49 / 0.50 / 0.62 |

**Cold** includes starting the speech process and loading weights.
Raygent and its selected runner were already connected. The OS file
cache was intact. With ten observations the reported cold p95 is the
largest value in that row.

| Path | n | First PCM, ms | Onset, ms | Player, ms | RTF |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 10 | 2523 / 2618 / 2872 | 2526 / 2618 / 2892 | 2526 / 2618 / 2892 | 0.47 / 0.49 / 0.55 |
| Android path • Toby | 10 | 808 / 754 / 1171 | 976 / 946 / 1311 | 1085 / 1067 / 1419 | 0.62 / 0.60 / 0.77 |
| Browser • Kokoro | 10 | 13053 / 12680 / 16360 | 13483 / 13110 / 16790 | 13483 / 13110 / 16790 | 1.52 / 1.47 / 1.90 |
| Browser • Toby | 10 | 979 / 917 / 1630 | 1155 / 1119 / 1804 | 1274 / 1246 / 1947 | 0.69 / 0.70 / 0.82 |
| Native • Toby | 10 | 789 / 802 / 1140 | 990 / 1052 / 1356 | 990 / 1052 / 1356 | 0.64 / 0.66 / 0.77 |

**First PCM** measures the first block received, including quiet frames.
**Onset** estimates the first 10 ms interval at or above −50 dBFS RMS
with immediate playback and any starvation up to that point. **Player**
includes startup buffering on the Android and browser paths. The native
row is direct PCM consumption without a player. **RTF** is elapsed
synthesis and transport time divided by the audio duration. Below 1 means
the full clip arrived faster than it could play at normal speed.

The next table shows when the block containing that first audible interval
arrived, when PCM ended and when the request finished for the warm quotation.

| Path | n | First signal block, ms | Last PCM, ms | Full result, ms | Audio, s |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 40 | 2265 / 2233 / 2671 | 2265 / 2233 / 2671 | 2265 / 2233 / 2671 | 5.40 / 5.39 / 5.57 |
| Android path • Toby | 40 | 153 / 152 / 205 | 2812 / 2907 / 3676 | 2812 / 2907 / 3676 | 5.60 / 5.60 / 5.60 |
| Browser • Kokoro | 40 | 7313 / 7064 / 9565 | 7313 / 7064 / 9565 | 7314 / 7064 / 9565 | 8.61 / 8.61 / 8.62 |
| Browser • Toby | 40 | 180 / 148 / 351 | 2918 / 2998 / 3617 | 2918 / 2998 / 3617 | 5.60 / 5.60 / 5.60 |
| Native • Toby | 40 | 163 / 154 / 257 | 2754 / 2795 / 3455 | 2754 / 2795 / 3455 | 5.60 / 5.60 / 5.60 |

## Short reply

> Wait, really?

Fresh process on the first request

| Path | n | First PCM, ms | Onset, ms | Player, ms | RTF |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 10 | 1412 / 1316 / 1904 | 1415 / 1321 / 1904 | 1415 / 1321 / 1904 | 1.63 / 1.51 / 2.35 |
| Android path • Toby | 10 | 810 / 791 / 1236 | 970 / 931 / 1434 | 1084 / 1042 / 1545 | 1.05 / 1.00 / 1.54 |
| Browser • Kokoro | 10 | 7966 / 8000 / 10378 | 8396 / 8430 / 10808 | 8396 / 8430 / 10808 | 3.86 / 3.88 / 5.03 |
| Browser • Toby | 10 | 857 / 877 / 1144 | 1064 / 1125 / 1380 | 1182 / 1249 / 1515 | 1.09 / 1.06 / 1.38 |
| Native • Toby | 10 | 749 / 754 / 925 | 934 / 923 / 1137 | 934 / 923 / 1137 | 0.98 / 0.99 / 1.20 |

Repeated 25 times in a single session per path after one warm-up

| Path | n | First PCM, ms | Onset, ms | Player, ms | RTF |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 25 | 1169 / 1222 / 1348 | 1172 / 1222 / 1348 | 1172 / 1222 / 1348 | 1.33 / 1.33 / 1.57 |
| Android path • Toby | 25 | 55 / 46 / 107 | 195 / 186 / 247 | 266 / 254 / 328 | 0.46 / 0.44 / 0.63 |
| Browser • Kokoro | 25 | 1469 / 1437 / 1565 | 1899 / 1867 / 1995 | 1899 / 1867 / 1995 | 0.71 / 0.70 / 0.76 |
| Browser • Toby | 25 | 46 / 45 / 52 | 186 / 185 / 192 | 259 / 254 / 293 | 0.40 / 0.39 / 0.45 |
| Native • Toby | 25 | 89 / 64 / 224 | 235 / 204 / 379 | 235 / 204 / 379 | 0.58 / 0.57 / 0.95 |

## Continuity

Each entry counts utterances with a modeled stall. The worst duration
uses the player startup policy and sums all stalls in a single utterance.
Early and late arrivals come from actual PCM timestamps. The legacy
paths already held the entire waveform when playback could start.

| Path | Immediate | With startup buffer | Worst stall, ms | Warm quotation | Repeated short |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 0/156 | 0/156 | 0.0 | 0/40 | 0/25 |
| Android path • Toby | 14/156 | 0/156 | 0.0 | 0/40 | 0/25 |
| Browser • Kokoro | 0/156 | 0/156 | 0.0 | 0/40 | 0/25 |
| Browser • Toby | 20/156 | 0/156 | 0.0 | 0/40 | 0/25 |

The first three codec frames contain 240 ms of audio. A fast runner
produces them in less time. The Android estimate starts at frame three,
assuming the device minimum fits in the requested buffer. The Web Audio
estimate adds 10 ms and restores that reserve after a stall. Very short
streams can start at the last frame. A larger Android minimum, scheduling,
real transport, packet loss and speaker hardware can change these results.
The measured stream ran into a ready consumer, so these estimates exclude
client backpressure and transitions between separate sentences.

A preliminary run before removing the fallback Rayon pool had
0/156 Android and 1/156 browser
stalls with these buffers. The longest lasted 213 ms.
That run used a 3,440,608-byte helper. Its timings are separate from the
2,877,296-byte build measured above. Scheduling varies between trials.

### Web Audio scheduling

In a separate check, Chromium scheduled a 74-block, 5.92-second Brooklyn
preview using the actual Settings interface. Three runs each at 380 and
1,200 CSS pixels had no scheduling gaps. The browser kept at most
1.08 seconds of speech queued. With compilation, packaging and Android
software emulation running concurrently, one additional run at 380 pixels
had seven gaps. The companion 1,200-pixel run had none. This was an
uncontrolled stress test. The browser clock measures scheduling only.

## Resource costs

Warm quotation. CPU time counts the speech child, including all of its
threads. 100% equals one fully occupied logical CPU. The Go test process
is measured separately. Full-result time can be longer even when a
stream starts much sooner. Median RTF was 0.41 with Piper and
0.52 with Toby on the phone path. Median helper CPU fell from
6.27 s to 4.49 s on that path and from 14.10 s to 4.71 s
in the browser comparison.

| Path | Finish, ms | Audio, s | Helper CPU, s | % of one core | CPU s / audio s |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 2265 / 2233 / 2671 | 5.40 / 5.39 / 5.57 | 6.46 / 6.27 / 7.69 | 285 / 287 / 305 | 1.20 / 1.16 / 1.42 |
| Android path • Toby | 2812 / 2907 / 3676 | 5.60 / 5.60 / 5.60 | 4.39 / 4.49 / 5.89 | 156 / 154 / 170 | 0.78 / 0.80 / 1.05 |
| Browser • Kokoro | 7314 / 7064 / 9565 | 8.61 / 8.61 / 8.62 | 14.60 / 14.10 / 19.11 | 200 / 200 / 200 | 1.69 / 1.64 / 2.22 |
| Browser • Toby | 2918 / 2998 / 3617 | 5.60 / 5.60 / 5.60 | 4.59 / 4.71 / 5.48 | 157 / 156 / 169 | 0.82 / 0.84 / 0.98 |
| Native • Toby | 2754 / 2795 / 3455 | 5.60 / 5.60 / 5.60 | 4.38 / 4.44 / 5.77 | 159 / 156 / 172 | 0.78 / 0.79 / 1.03 |

Per-session peak resident memory. High is the maximum over the 20
primary sessions. The driver includes the isolated Go test harness
and in-memory pairing. Browser, Android and full Raygent UI memory
are outside these figures.

| Path | Sessions | Helper MiB | High, MiB | Driver MiB | High, MiB |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android path • Piper | 20 | 176.9 / 177.4 / 181.4 | 181.6 | 26.3 / 26.3 / 27.0 | 27.1 |
| Android path • Toby | 20 | 169.2 / 169.2 / 169.5 | 169.5 | 25.4 / 25.5 / 26.1 | 26.5 |
| Browser • Kokoro | 20 | 731.2 / 731.2 / 731.4 | 731.4 | 28.6 / 28.5 / 29.9 | 30.1 |
| Browser • Toby | 20 | 169.2 / 169.2 / 169.5 | 169.5 | 26.2 / 26.2 / 27.1 | 27.2 |
| Native • Toby | 20 | 169.2 / 169.2 / 169.5 | 169.5 | 25.4 / 25.4 / 25.8 | 26.1 |

### Linux amd64 installed size

| Runtime | Model, voice and config bytes | Worker bytes | Bundled libraries and support data | Runtime bytes | With notices and accompanying files |
| --- | ---: | ---: | ---: | ---: | ---: |
| Piper | 63,536,351 | 4,999,768 | 67,531,699 | 136,067,818 | 189,283,748 |
| Kokoro add-on | 351,312,473 | 16,568 | 46,907,844 | 398,236,885 | 398,259,736 |
| Phonon | 75,552,665 | 2,877,296 | 0 | 78,429,961 | 78,919,487 |

Uncompressed logical file sizes. The old package included Piper
source and redistribution files. Kokoro was an additional install.
The bundled shared libraries account for 38,123,784 bytes for Piper
and 28,916,193 for Kokoro. The local Phonon binary links only system
libc, libm and libgcc_s. OS libraries are excluded for every path.
Including TinyASR, the complete voice folder is 120,782,826 bytes,
versus 231,155,727 in v0.3.36 or 629,415,463 with Kokoro installed.
A Toby-only data set needs 65,051,089 bytes. The other 41 voices
add 10,501,576 bytes. Compilers and target architectures affect binary
sizes.

## Method

* Debian Linux amd64 cloud VM, Intel Xeon Platinum 8573C, KVM, five
  visible CPUs with a four-CPU quota and 16 GiB memory. CPU only.
  No simultaneous timed jobs. The machine is shared.
* The comparison baseline is v0.3.36 (`bc613251`), its distributed
  Linux amd64 payload and the optional add-on installed by that version.
  Android used `phoneTalk.sound` through the paired speech path. Piper
  2023.11.14-2 returned LJ Speech English medium converted to 16 kHz.
  The browser explicitly requested Kokoro through `/api/voice/speak`
  with the stock two-thread worker, voice index 0 and speed 1.
* The new paths call the same Go entry points with Phonon 31M English
  q8 and Toby. The Android host consumes 24 kHz PCM at the speech
  callback before the call's real-time throttle. The browser reads
  the HTTP response incrementally. Both use the in-memory Sol transport.
  A fifth driver calls `voice.Local` directly. Unmodified inference
  binaries sit beside each compiled driver. No speech is mocked.
* Measurements taken on 2 January 2027 with the locally packaged Linux
  helper (Rust 1.101.0,
  SHA-256 `a233d6898b5d13b3d223de5cd60fe164f03a54eb7f8b513f57f17f00777f0d1f`).
  This build preceded the source path normalization in the packager.
  The original v0.3.36 app archive has SHA-256
  `932ddfdcb0ce261c195cb2b3bc5d81a48cc4cc0f238770983b7b5d41ceddc532`.
* Twenty rounds rotate the five routes and alternate the first prompt.
  Together they yield 10 cold and 40 warm observations of each headline
  prompt per route and 10 warm observations each of three other prompts.
  Another fresh session per route has one cold and 25 consecutive warm
  short replies. Total 780 requests across 105 sessions.
* Arrival and completion use Go monotonic time. Per-child CPU comes
  from Linux process counters at 100 ticks per second for resident
  workers or child resource usage for Piper. Memory uses VmHWM or
  peak child RSS. The same helper PID served each resident session.
  Every native quotation produced the same 5.60 seconds of PCM on
  this machine across all three paths.
