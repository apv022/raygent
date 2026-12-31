#!/bin/sh
# Build the speech payload for this machine; only the build step uses the network.
set -eu
[ "$#" = 1 ] || { echo "usage: $0 destination/voice" >&2; exit 2; }
dst=$1
case "$(uname -s)/$(uname -m)" in
  Linux/x86_64) p=piper_linux_x86_64; hash=a50cb45f355b7af1f6d758c1b360717877ba0a398cc8cbe6d2a7a3a26e225992;;
  Linux/aarch64|Linux/arm64) p=piper_linux_aarch64; hash=fea0fd2d87c54dbc7078d0f878289f404bd4d6eea6e7444a77835d1537ab88eb;;
  Darwin/arm64) p=piper_macos_aarch64; hash=6b1eb03b3735946cb35216e063e7eebcc33a6bbf5dd96ec0217959bf1cdcb0cc;;
  Darwin/x86_64) p=piper_macos_x64; hash=ced85c0a3df13945b1e623b878a48fdc2854d5c485b4b67f62857cf551deaf8b;;
  *) echo "No bundled speech build for this host" >&2; exit 1;;
esac
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
dl() {
  curl -fLsS --retry 2 --connect-timeout 15 --max-time 300 "$1" -o "$2"
  if command -v sha256sum >/dev/null 2>&1; then want=$(sha256sum "$2"); else want=$(shasum -a 256 "$2"); fi
  [ "${want%% *}" = "$3" ] || { echo "Hash mismatch: $1" >&2; exit 1; }
}
base=https://raw.githubusercontent.com/dkaraush/tinyasr/c2e03f26442ab2e4b9e14c3919a85eede2f86d84/models
dl "$base/en-ru-uk.tzf.gz" "$tmp/asr.gz" 5215d4e6c90b9c119f1267862d83833ba5b6ea9c28c5df4ebefe4265e26f2f53
dl "$base/silero_vad.onnx.gz" "$tmp/vad.gz" 4f4fd094f7d05a852d037c5c190c91fd2c0b87047f4f788da63ad7322e7fbc13
sh "$(dirname "$0")/voice/build-stt.sh" "$tmp"
dl "https://github.com/rhasspy/piper/releases/download/2023.11.14-2/$p.tar.gz" "$tmp/piper.tar.gz" "$hash"
tar -xzf "$tmp/piper.tar.gz" -C "$tmp/out"
[ -x "$tmp/out/piper/piper" ]
if [ "$(uname -s)" = Darwin ]; then
  # The Piper macOS archives omit the runtime dylibs. The matching phonemize
  # release is built from the revision pinned in vendor-voice-source.sh.
  case "$p" in
    *_aarch64) phonemize_hash=78a9c28b3c94baf6e9526b2e386ce547909abaec4f31aadd7e16b01fbfe5f322;;
    *_x64) phonemize_hash=9ec6e300c0d012a663758bc45a097b47ee759761a3b91c7742de042af789d84b;;
  esac
  dl "https://github.com/rhasspy/piper-phonemize/releases/download/2023.11.14-4/piper-phonemize_${p#piper_}.tar.gz" "$tmp/phonemize.tar.gz" "$phonemize_hash"
  tar -xzf "$tmp/phonemize.tar.gz" -C "$tmp"
  cp -P "$tmp"/piper-phonemize/lib/*.dylib "$tmp/out/piper/"
  # Piper's historical Mach-O names @rpath libraries without a relocatable
  # rpath. Resolve only the adjacent, pinned dylibs for this child process.
  mv "$tmp/out/piper/piper" "$tmp/out/piper/piper-bin"
  cat > "$tmp/out/piper/piper" <<'WRAPPER'
#!/bin/sh
set -eu
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
export DYLD_LIBRARY_PATH="$here"
exec "$here/piper-bin" "$@"
WRAPPER
  chmod 755 "$tmp/out/piper/piper"
fi
base=https://huggingface.co/rhasspy/piper-voices/resolve/main/en/en_US/ljspeech/medium
dl "$base/en_US-ljspeech-medium.onnx?download=true" "$tmp/out/voice.onnx" 6f52a751e2349abe7a76735eb09dc1875298c77ea2342ffd2fef79ff81b87f22
dl "$base/en_US-ljspeech-medium.onnx.json" "$tmp/out/voice.onnx.json" 141d612cc0a95ed7efc1ca936b845c2364967f2e9217c5dbfcf69fc4d6c65860
dl "$base/MODEL_CARD" "$tmp/out/VOICE_MODEL_CARD" fbee1529c89d36b3fe76d7e9f3f832dce17f44900a52d76a9bda735654766b4d
dl https://raw.githubusercontent.com/rhasspy/piper/2023.11.14-2/LICENSE.md "$tmp/out/licenses/Piper-MIT" 4cd71dece7037f1d6d93cce7570c57ab75ea9ac566fd4990be2f3ab08d15b47f
dl https://raw.githubusercontent.com/microsoft/onnxruntime/v1.14.1/LICENSE "$tmp/out/licenses/ONNXRuntime-MIT" 2f07c72751aed99790b8a4869cf2311df85a860b22ded05fa22803587a48922c
dl https://raw.githubusercontent.com/microsoft/onnxruntime/v1.14.1/ThirdPartyNotices.txt "$tmp/out/licenses/ONNXRuntime-ThirdPartyNotices.txt" cc63920441c5681cfb1663caf1de1858349b517fc1bed9ca669a85bc526cd13e
dl https://raw.githubusercontent.com/espeak-ng/espeak-ng/1.52.0/COPYING "$tmp/out/licenses/eSpeakNG-GPL" 8ceb4b9ee5adedde47b31e975c1d90c73ad27b6b165a1dcd80c7c545eb65b903
"$(dirname "$0")/vendor-voice-source.sh" "$tmp/out"
mkdir -p "$dst"
# Sol app install rejects symlinks. Materialize versioned runtime library aliases.
cp -RL "$tmp/out/." "$dst/"
