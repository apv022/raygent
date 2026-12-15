#!/bin/sh
# Materialize the corresponding source distributed alongside the Piper native
# payload. VOICE_SOURCE_CACHE is an optional cache of the files below, still
# checked against the same content hashes before a byte enters the package.
set -eu
[ "$#" -eq 1 ] || { echo "usage: $0 destination/voice" >&2; exit 2; }
dest=$1
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
fetch() {
  name=$1 url=$2 hash=$3
  if [ -n "${VOICE_SOURCE_CACHE:-}" ] && [ -f "$VOICE_SOURCE_CACHE/$name" ]; then
    cp "$VOICE_SOURCE_CACHE/$name" "$tmp/$name"
  else
    curl -fLsS --retry 2 --connect-timeout 15 --max-time 300 "$url" -o "$tmp/$name"
  fi
  if command -v sha256sum >/dev/null 2>&1; then check=$(sha256sum "$tmp/$name"); else check=$(shasum -a 256 "$tmp/$name"); fi
  [ "${check%% *}" = "$hash" ] || { echo "Corresponding source hash mismatch: $name" >&2; exit 1; }
}
fetch piper.tar.gz https://codeload.github.com/rhasspy/piper/tar.gz/refs/tags/2023.11.14-2 8b684e102cfe23af097830db9555a8641f17735725853c531a1daeb34b6ed1a8
fetch phonemize-release.tar.gz https://codeload.github.com/rhasspy/piper-phonemize/tar.gz/fccd4f335aa68ac0b72600822f34d84363daa2bf 625cc8f76b3ba2c0e0e7c7e47c1c5aaaf163df9b8296fcf42b9628231f3e264a
fetch espeak.tar.gz https://codeload.github.com/rhasspy/espeak-ng/tar.gz/0f65aa301e0d6bae5e172cc74197d32a6182200f 37ebbabb010200be8ec26c61b770e93f964f4503a329d7d74c239a1a40051e43
fetch fmt.tar.gz https://codeload.github.com/fmtlib/fmt/tar.gz/refs/tags/10.0.0 ede1b6b42188163a3f2e0f25ad5c0637eca564bd8df74d02e31a311dd6b37ad8
fetch spdlog.tar.gz https://codeload.github.com/gabime/spdlog/tar.gz/refs/tags/v1.12.0 4dccf2d10f410c1e2feaff89966bfc49a1abb29ef6f08246335b110e001e09a9
mkdir -p "$dest/source" "$dest/licenses"
cp "$tmp/"*.tar.gz "$dest/source/"
# Notices must accompany the binaries, not be discoverable only on the network.
tar -xOzf "$tmp/phonemize-release.tar.gz" piper-phonemize-fccd4f335aa68ac0b72600822f34d84363daa2bf/LICENSE.md > "$dest/licenses/PiperPhonemize-MIT"
tar -xOzf "$tmp/phonemize-release.tar.gz" piper-phonemize-fccd4f335aa68ac0b72600822f34d84363daa2bf/licenses/uni-algo/LICENSE.md > "$dest/licenses/PiperPhonemize-uni-algo"
for doc in COPYING COPYING.APACHE COPYING.BSD2 COPYING.UCD; do
  tar -xOzf "$tmp/espeak.tar.gz" "espeak-ng-0f65aa301e0d6bae5e172cc74197d32a6182200f/$doc" > "$dest/licenses/eSpeak-$doc"
done
tar -xOzf "$tmp/fmt.tar.gz" fmt-10.0.0/LICENSE.rst > "$dest/licenses/fmt-MIT"
tar -xOzf "$tmp/spdlog.tar.gz" spdlog-1.12.0/LICENSE > "$dest/licenses/spdlog-MIT"
cp "$(dirname "$0")/../docs/VOICE-NOTICES.md" "$dest/NOTICE.md"
