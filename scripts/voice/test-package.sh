#!/bin/sh
# Exercise a packaged CLI, not a test-only speech frontend. Keep even an
# explicitly configured user directory out of this clean/upgrade fixture.
set -eu
test "$#" -eq 1
app=$(CDPATH='' cd -- "$1" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
export HOME="$tmp/home" RAYGENT_NODE=voice-test XDG_CONFIG_HOME="$tmp/home/.config"
export RAYGENT_CONFIG_DIR="$tmp/home/.config/raygent"
mkdir -p "$HOME"
if LC_ALL=C grep -aFq '.voice-build.' "$app/voice/phonon"; then
  echo "Phonon contains a temporary builder path" >&2
  exit 1
fi
run() {
  if [ "$(uname -s)" = Linux ] && command -v strace >/dev/null 2>&1; then
    status=0
    strace --seccomp-bpf -f -qq -e trace=network -e inject=socket:error=ENETDOWN \
      -o "$tmp/network" "$app/raygent" voice "$@" || status=$?
    if grep -E 'socket\(|connect\(' "$tmp/network" >&2; then exit 1; fi
    return "$status"
  else
    "$app/raygent" voice "$@"
  fi
}
check() {
  run list >"$tmp/voices"
  grep -F "* $1" "$tmp/voices"
  test "$(wc -l <"$tmp/voices")" -eq 43
}
sentence='Raygent voice release smoke test.'
check dME3IWyZBvmh1n1q
run sample "$sentence" >"$tmp/toby"
test -s "$tmp/toby"
test ! -e "$RAYGENT_CONFIG_DIR/speech.json"
mkdir -p "$RAYGENT_CONFIG_DIR/kokoro-v1" "$HOME/SolDrive/Raygent"
echo preserved >"$tmp/original"
for p in "$RAYGENT_CONFIG_DIR/settings.toml" "$RAYGENT_CONFIG_DIR/kokoro-v1/worker" "$HOME/SolDrive/Raygent/config.toml"; do
  cp "$tmp/original" "$p"
done
check dME3IWyZBvmh1n1q
run set 31m-en D6COLz20Hw7uh3UK
check D6COLz20Hw7uh3UK
run sample "$sentence" >"$tmp/brooklyn"
test -s "$tmp/brooklyn"
if cmp -s "$tmp/toby" "$tmp/brooklyn"; then exit 1; fi
if run set 40m-fr Brooklyn; then exit 1; fi
check D6COLz20Hw7uh3UK
for p in "$RAYGENT_CONFIG_DIR/settings.toml" "$RAYGENT_CONFIG_DIR/kokoro-v1/worker" "$HOME/SolDrive/Raygent/config.toml"; do
  cmp "$tmp/original" "$p"
done
