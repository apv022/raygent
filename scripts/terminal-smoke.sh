#!/bin/sh
# A real Sol-managed app, packaged binary and PTY with a synthetic model and disposable HOME.
# No SSH keys, Podman, production contacts or live account.
set -eu
cd "$(dirname "$0")/.."
D=$(mktemp -d /tmp/rgcli.XXXXXX)
mockpid=
sol_started=
cleanup() {
  if [ -n "$sol_started" ]; then "$D/sol-bin" stop >/dev/null 2>&1 || true; fi
  if [ -n "$mockpid" ]; then
    kill "$mockpid" 2>/dev/null || true
    wait "$mockpid" 2>/dev/null || true
  fi
  rm -rf "$D"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
if [ -n "${RAYGENT_TEST_PACKAGE:-}" ]; then
  pkg=$RAYGENT_TEST_PACKAGE
  test -x "$pkg/voice/phonon"
  version=0.0.0
else
  version=0.0.0-terminal-smoke
  make package VERSION="$version"
  pkg="$PWD/build/raygent-app"
fi
go build -o "$D/mock" ./cmd/raygent-mockllm
if [ -n "${RAYGENT_TEST_SOL_BIN:-}" ]; then
  cp "$RAYGENT_TEST_SOL_BIN" "$D/sol-bin"
else
  go mod download github.com/apv022/sol
  src=$(go list -m -f '{{.Dir}}' github.com/apv022/sol)
  (cd "$src" && go build -buildvcs=false -o "$D/sol-bin" ./cmd/sol)
fi
mkdir -p "$D/home/.local/bin" "$D/home/.config"
export SOL_NOTIFY=off SOL_NO_BROWSER=1
export HOME="$D/home" XDG_CONFIG_HOME="$D/home/.config" XDG_DATA_HOME="$D/home/.local/share"
export SOL_DIR="$D/sol" RAYGENT_SOL="$D/no-sol" RAYGENT_SOLDRIVE=off RAYGENT_NODE=terminal-smoke TERM=xterm
export PATH="$HOME/.local/bin:$PATH" NO_PROXY=127.0.0.1 no_proxy=127.0.0.1
unset SOL_API SOL_APP_TOKEN SOL_APP_DATA RAYGENT_AGENT_DIR RAYGENT_STATE_DIR RAYGENT_CONFIG_DIR RAYGENT_SECRETS RAYGENT_UI_SECRET
unset RAYGENT_AUTO RAYGENT_DEV_UNSANDBOXED RAYGENT_CLIENT_ONLY
ports=$(python3 - <<'PY'
import socket
with socket.socket() as a, socket.socket() as b:
    a.bind(("127.0.0.1", 0))
    b.bind(("127.0.0.1", 0))
    print(a.getsockname()[1], b.getsockname()[1])
PY
)
mock=${ports% *}
port=${ports#* }
data="$SOL_DIR/appdata/raygent"
SOL_APP_DATA="$data" "$pkg/raygent" init >/dev/null
cat >>"$data/agent/config.toml" <<CONFIG

[models.main]
base_url = "http://127.0.0.1:$mock/v1"
model = "mock-terminal"
key = "smoke"
CONFIG
printf 'smoke = "synthetic-not-a-key"\n' >>"$data/config/secrets.toml"
"$D/mock" -listen "127.0.0.1:$mock" >"$D/model.log" 2>&1 &
mockpid=$!
"$D/sol-bin" init --name Fixture --device fixture --files "$D/drive" --ui "127.0.0.1:$port" \
  --listen 127.0.0.1:0 --transport clearnet >"$D/sol-init.log"
sol_started=1
"$D/sol-bin" start >"$D/sol-start.log"
"$D/sol-bin" app install "$pkg"
for _ in $(seq 100); do
  if test -x "$HOME/.local/bin/raygent" && test -S "$XDG_CONFIG_HOME/raygent-terminal/managed.sock"; then break; fi
  sleep .1
done
test -S "$XDG_CONFIG_HOME/raygent-terminal/managed.sock"
managed="$SOL_DIR/apps/raygent/raygent"
test "$(readlink "$HOME/.local/bin/raygent")" = "$managed"
test ! -e "$HOME/.local/bin/agent"
test ! -L "$HOME/.local/bin/agent"
test "$(raygent --version)" = "raygent $version"
test "$(raygent --version)" = "$("$managed" --version)"
"$D/sol-bin" "do" raygent.status --json >"$D/status.json"
grep -Fq "$version" "$D/status.json"
if [ -n "${RAYGENT_TEST_PACKAGE:-}" ]; then
  # SSH must control this Sol app, not a second standalone configuration.
  raygent voice list >"$D/voices"
  grep -F '* dME3IWyZBvmh1n1q' "$D/voices"
  raygent voice sample "Good morning." >"$D/toby"
  raygent voice set Brooklyn
  grep -Fq 'D6COLz20Hw7uh3UK' "$data/config/speech.json"
  test ! -e "$XDG_CONFIG_HOME/raygent/speech.json"
  raygent voice list >"$D/voices"
  grep -F '* D6COLz20Hw7uh3UK' "$D/voices"
  raygent voice sample "Good morning." >"$D/brooklyn"
  test -s "$D/toby"
  test -s "$D/brooklyn"
  if cmp -s "$D/toby" "$D/brooklyn"; then exit 1; fi
  printf '%s\n' 'PASS: managed voice selection, same app settings, distinct streamed samples'
fi
raygent run "Headless script fixture" </dev/null | grep -q 'mock model'
python3 - <<'PY'
import errno
import fcntl
import os
import pty
import select
import struct
import subprocess
import termios
import time

master, slave = pty.openpty()
fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 36, 120, 0, 0))
p = subprocess.Popen(["raygent", "tui", "Terminal PTY fixture"], stdin=slave, stdout=slave, stderr=slave)
os.close(slave)
try:
    output = b""
    deadline = time.monotonic() + 20
    asked = False
    while b"mock model" not in output:
        if not asked and b"Allow this?" in output:  # on Host, Always Ask asks before the fixture's edit
            os.write(master, b"d")
            asked = True
        if time.monotonic() > deadline or p.poll() is not None:
            raise AssertionError(output[-3000:].decode(errors="replace"))
        if not select.select([master], [], [], 0.1)[0]:
            continue
        try:
            output += os.read(master, 65536)
        except OSError as exc:
            if exc.errno == errno.EIO:
                raise AssertionError(output[-3000:].decode(errors="replace")) from exc
            raise
    os.write(master, b"/exit\r")
    # Each keystroke can redraw the screen. Keep draining the PTY so a
    # full output buffer cannot block the TUI before it handles Enter.
    deadline = time.monotonic() + 8
    while p.poll() is None:
        remaining = deadline - time.monotonic()
        if remaining <= 0 or not select.select([master], [], [], remaining)[0]:
            break
        try:
            if not os.read(master, 65536):
                break
        except OSError as exc:
            if exc.errno != errno.EIO:
                raise
            break
    assert p.wait(timeout=max(0, deadline - time.monotonic())) == 0
finally:
    if p.poll() is None:
        p.kill()
        p.wait()
    os.close(master)
PY
"$D/sol-bin" "do" raygent.sessions --json >"$D/sessions.json"
grep -qi 'Terminal PTY fixture' "$D/sessions.json"
grep -qi 'Headless script fixture' "$D/sessions.json"
printf '%s\n' 'PASS: one package, same version, real PTY, noninteractive CLI, shared web history'
