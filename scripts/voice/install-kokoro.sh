#!/usr/bin/env bash
# Optional runner-only install. Supply both pinned archives to install offline.
set -euo pipefail
umask 077
[[ $(uname -sm) == 'Linux x86_64' && ( $# == 0 || $# == 2 ) ]] || exit 2
root=${XDG_CONFIG_HOME:-$HOME/.config}/raygent
dest=$root/kokoro-v1
[[ $root == /* && ! -e $dest ]] || { echo "Expected an absolute config path and no existing $dest" >&2; exit 1; }
mkdir -p "$root"
tmp=$(mktemp -d "$root/.install.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
base=https://github.com/k2-fsa/sherpa-onnx/releases/download
rt=sherpa-onnx-v1.12.23-linux-x64-shared
model=kokoro-en-v0_19
if (( $# == 0 )); then
  set -- "$tmp/model" "$tmp/runtime"
  curl -fLsS --proto '=https' "$base/tts-models/$model.tar.bz2" -o "$1"
  curl -fLsS --proto '=https' "$base/v1.12.23/$rt.tar.bz2" -o "$2"
fi
check() { [[ $(sha256sum < "$1") == "$2  -" ]] || { echo 'Speech pack checksum mismatch' >&2; exit 1; }; }
check "$1" 912804855a04745fa77a30be545b3f9a5d15c4d66db00b88cbcd4921df605ac7
check "$2" db01ace06659c1adb6706c8bf26d2e51d2af20b87a560d1368458bfdbe3989a9
tar -xjf "$2" -C "$tmp"
cc -O2 -I "$tmp/$rt/include" "$(dirname "$0")/kokoro-worker.c" -L "$tmp/$rt/lib" -lsherpa-onnx-c-api -o "$tmp/worker"
tar -xjf "$1" -C "$tmp"
mv "$tmp/worker" "$tmp/$rt/lib" "$tmp/$model/"
mv -T "$tmp/$model" "$dest"
echo "Installed $dest. Choose Kokoro in Raygent Settings."
