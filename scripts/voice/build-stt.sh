#!/bin/sh
# Called by vendor-voice.sh after pinned downloads. No Cargo, build scripts or native dependencies.
set -eu
tmp=$1
root=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
src=$root/third_party/tinyasr
check() {
  if command -v sha256sum >/dev/null 2>&1; then sum=$(sha256sum "$1"); else sum=$(shasum -a 256 "$1"); fi
  [ "${sum%% *}" = "$2" ] || { echo "Invalid TinyASR asset: $1" >&2; exit 1; }
}
check "$tmp/asr.gz" 5215d4e6c90b9c119f1267862d83833ba5b6ea9c28c5df4ebefe4265e26f2f53
check "$tmp/vad.gz" 4f4fd094f7d05a852d037c5c190c91fd2c0b87047f4f788da63ad7322e7fbc13
gzip -dc "$tmp/asr.gz" > "$tmp/asr"
gzip -dc "$tmp/vad.gz" > "$tmp/vad"
check "$tmp/asr" 78ab8bfdf294829dcc804ec9403283bb9ce4e69483ea59812c49ea5934b7ee69
check "$tmp/vad" f6f4407b41e05e277e7f5cfd9b9ae957b1dfe763c6076a934734c0b448e09b31
mkdir -p "$tmp/out/licenses"
cp "$src/LICENSE" "$tmp/out/licenses/TinyASR-Apache-2.0"
cp "$src/Silero-MIT" "$tmp/out/licenses/"
rustc --edition=2024 --crate-type rlib --crate-name tinyasr --cfg 'feature="std"' -C panic=abort -O "$src/src/lib.rs" -o "$tmp/libtinyasr.rlib"
RAYGENT_ASR="$tmp/asr" RAYGENT_VAD="$tmp/vad" rustc --edition=2024 --crate-name raygent_stt --extern tinyasr="$tmp/libtinyasr.rlib" -C panic=abort -C strip=symbols -C lto=thin -O "$root/scripts/voice/tinyasr.rs" -o "$tmp/out/tinyasr"
(
  cd "$tmp/out"
  if command -v sha256sum >/dev/null 2>&1; then sha256sum tinyasr; else shasum -a 256 tinyasr; fi
) > "$tmp/out/tinyasr.sha256"
