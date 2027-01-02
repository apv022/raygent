#!/bin/sh
# Called by vendor-voice.sh. This step accepts only the pinned inputs.
set -eu
tmp=$1
inputs=$2
cd "$(dirname "$0")/../../third_party/phonon"
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum -c SHA256SUMS >"$tmp/verified"
else
  shasum -a 256 -c SHA256SUMS >"$tmp/verified"
fi

# Never use the packager's registry cache, targets or Cargo config.
export CARGO_HOME="$tmp/cargo" CARGO_TARGET_DIR="$tmp/target"
export CARGO_NET_OFFLINE=true
export RAYGENT_TOKENIZER="$inputs/31m-en/tokenizer.json"
XN_TEST_THREADS=1 cargo test --frozen --offline -p xn --lib
XN_TEST_THREADS=2 cargo test --frozen --offline -p xn -p ptts --lib
cargo test --frozen --offline --bin phonon
cargo build --frozen --offline --release
cp "$tmp/target/release/phonon" "$tmp/out/phonon"
(
  cd "$tmp/out"
  if command -v sha256sum >/dev/null 2>&1; then sha256sum phonon; else shasum -a 256 phonon; fi
) >"$tmp/out/phonon.sha256"

# Copy only the explicitly pinned files. Extras in a cache never enter a release.
"$tmp/pack" >"$tmp/pins"
mkdir -p "$tmp/out/31m-en/voices"
while read -r digest file _; do
  cp "$inputs/$file" "$tmp/out/$file"
  printf '%s  %s\n' "$digest" "$file"
done <"$tmp/pins" >"$tmp/out/31m-en.sha256"
"$tmp/pack" verify "$tmp/out"
licenses="$tmp/out/licenses"
cp Model-Apache-2.0 "$licenses/Phonon-model-and-voices-Apache-2.0"
cp ptts/LICENSE-APACHE "$licenses/ptts-Apache-2.0"
cp ptts/LICENSE-MIT "$licenses/ptts-MIT"
cp xn/LICENSE-APACHE "$licenses/xn-Apache-2.0"
cp xn/LICENSE-MIT "$licenses/xn-MIT"
"$tmp/pack" notices . >"$licenses/Phonon-dependencies.txt"
