#!/bin/sh
# Release builder only. Never ship the downloaded runtime.
set -eu
test "$(uname -sm)" = 'Linux x86_64'
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
rt=sherpa-onnx-v1.12.23-linux-x64-shared
fetch() {
  curl -fsSL --proto '=https' --retry 2 --max-time 300 "$1" -o "$tmp/$2"
  echo "$3  $tmp/$2" | sha256sum -c -
}
fetch "https://github.com/k2-fsa/sherpa-onnx/releases/download/v1.12.23/$rt.tar.bz2" runtime db01ace06659c1adb6706c8bf26d2e51d2af20b87a560d1368458bfdbe3989a9
fetch https://raw.githubusercontent.com/k2-fsa/sherpa-onnx/v1.12.23/LICENSE LICENSE cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30
tar -xjf "$tmp/runtime" -C "$tmp" "$rt/include" "$rt/lib"
cc -O2 -Wall -Werror -I "$tmp/$rt/include" scripts/voice/kokoro-worker.c -L "$tmp/$rt/lib" -lsherpa-onnx-c-api -o "$tmp/worker"
LD_LIBRARY_PATH="$tmp/$rt/lib" ldd -r "$tmp/worker" > "$tmp/deps"
if grep -E 'not found|undefined symbol' "$tmp/deps"; then exit 1; fi
cp "$tmp/worker" "$tmp/LICENSE" internal/voice/helper/
