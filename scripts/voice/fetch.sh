#!/bin/sh
# The only network step. Build machines can cache this directory, transport
# it offline, and pass it as RAYGENT_VOICE_INPUTS to vendor-voice.sh.
set -eu
[ "$#" = 1 ] || { echo "usage: $0 input-directory" >&2; exit 2; }
mkdir -p "$1"
dst=$(CDPATH='' cd -- "$1" && pwd)
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
export GOPROXY=off GOTOOLCHAIN=local GOWORK=off
go run ./scripts/voice/pack >"$tmp/pins"
base=https://raw.githubusercontent.com/dkaraush/tinyasr/c2e03f26442ab2e4b9e14c3919a85eede2f86d84/models
cat >>"$tmp/pins" <<PINS
5215d4e6c90b9c119f1267862d83833ba5b6ea9c28c5df4ebefe4265e26f2f53  asr.gz  $base/en-ru-uk.tzf.gz
4f4fd094f7d05a852d037c5c190c91fd2c0b87047f4f788da63ad7322e7fbc13  vad.gz  $base/silero_vad.onnx.gz
PINS
while read -r digest name url; do
  mkdir -p "$dst/$(dirname "$name")"
  # Never replace someone else's file when populating a cache.
  if [ -e "$dst/$name" ] || [ -L "$dst/$name" ]; then
    echo "Input already exists: $name. Use a fresh directory." >&2
    exit 1
  fi
  curl --proto '=https' -fLsS --retry 3 --connect-timeout 15 --max-time 300 "$url" -o "$tmp/file"
  if command -v sha256sum >/dev/null 2>&1; then sum=$(sha256sum "$tmp/file"); else sum=$(shasum -a 256 "$tmp/file"); fi
  [ "${sum%% *}" = "$digest" ] || { echo "Hash mismatch: $name" >&2; exit 1; }
  mv "$tmp/file" "$dst/$name"
done <"$tmp/pins"
