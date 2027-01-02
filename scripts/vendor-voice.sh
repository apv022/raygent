#!/bin/sh
# Assemble a fresh, self-contained speech payload for this native target.
set -eu
[ "$#" = 1 ] || { echo "usage: $0 destination/voice" >&2; exit 2; }
dst=$1
case "$(uname -s)/$(uname -m)" in
  Linux/x86_64|Linux/aarch64|Linux/arm64|Darwin/arm64|Darwin/x86_64) ;;
  *) echo "No bundled speech build for this host" >&2; exit 1;;
esac
if [ -e "$dst" ] || [ -L "$dst" ]; then
  echo "Use a fresh destination to avoid mixing speech releases: $dst" >&2
  exit 1
fi
mkdir -p "$(dirname "$dst")"
dst=$(CDPATH='' cd -- "$(dirname "$dst")" && pwd)/$(basename "$dst")
tmp=$(mktemp -d "$(dirname "$dst")/.voice-build.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
inputs=${RAYGENT_VOICE_INPUTS:-}
if [ -z "$inputs" ]; then
  inputs="$tmp/inputs"
  sh "$(dirname "$0")/voice/fetch.sh" "$inputs"
fi
# No downloads or fallback after this point, including on verification failure.
inputs=$(CDPATH='' cd -- "$inputs" && pwd)
export GOPROXY=off GOTOOLCHAIN=local GOWORK=off
cd "$(dirname "$0")/.."
cp "$inputs/asr.gz" "$inputs/vad.gz" "$tmp/"
go build -o "$tmp/pack" ./scripts/voice/pack
"$tmp/pack" verify "$inputs"
sh scripts/voice/build-stt.sh "$tmp"
sh scripts/voice/build-tts.sh "$tmp" "$inputs"
cp docs/VOICE-NOTICES.md "$tmp/out/NOTICE.md"
mv "$tmp/out" "$dst"
