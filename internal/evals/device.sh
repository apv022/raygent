#!/bin/sh
# The acceptance scenarios that work on a device itself: an account of its own with a real
# systemd --user and a real Sol, both thrown away afterwards. Run it as root on a machine that is
# itself disposable (a CI container, a cloud box), with a sol binary:
#   SOL_BIN=/path/to/sol internal/evals/device.sh              all of them
#   SOL_BIN=... internal/evals/device.sh -run device-coin      some, with any flag of ./internal/evals/run
#   RAYGENT_EVALS_COIN=/path/to/coin ...                       Coin's setup on its real source
set -eu
cd "$(dirname "$0")/../.."
[ "$(id -u)" = 0 ] || { echo "run it as root on a throwaway machine" >&2; exit 2; }
[ -x "${SOL_BIN:-}" ] || { echo "SOL_BIN must be a sol binary" >&2; exit 2; }
[ $# -gt 0 ] || set -- -run device
user=${RAYGENT_EVALS_DEVICE_USER:-evaldev}
if [ -z "${RAYGENT_EVALS_NS:-}" ]; then # systemd --user wants a machine that systemd booted
	RAYGENT_EVALS_NS=1 exec unshare -m -- "$0" "$@"
fi
mount --make-rprivate /
if [ ! -d /run/systemd/system ]; then
	mkdir -p /run/systemd && mount -t tmpfs tmpfs /run/systemd && mkdir /run/systemd/system
fi
id "$user" >/dev/null 2>&1 || useradd -m -s /bin/bash "$user"
base=$(mktemp -d /tmp/raygent-device-XXXXXX)
home=$base/home run=$base/run bin=$base/bin
mkdir "$home" "$run" "$bin"
CGO_ENABLED=0 "${GO:-go}" build -o "$bin/evals" ./internal/evals/run
install -m 755 "$SOL_BIN" "$bin/sol"
if [ -n "${RAYGENT_EVALS_COIN:-}" ]; then
	cp -r "$RAYGENT_EVALS_COIN" "$base/coin"
fi
chown -R "$user" "$base" && chmod 755 "$base" "$bin" && chmod 700 "$run"
cg=
for c in systemd unified .; do # a cgroup of its own, as a login session has
	d=/sys/fs/cgroup/$c/raygent-device-$$
	mkdir "$d" 2>/dev/null || continue
	chown -R "$user" "$d" && cg="$cg $d"
done
as() { runuser -u "$user" -- env -i TERM=dumb LANG=C.UTF-8 HOME="$home" USER="$user" LOGNAME="$user" SHELL=/bin/bash XDG_RUNTIME_DIR="$run" \
	PATH="$bin:$(dirname "$(command -v "${GO:-go}")"):/usr/local/bin:/usr/bin:/bin" SOL_NOTIFY=off GOFLAGS=-mod=mod GOPROXY=off GOTOOLCHAIN=local \
	RAYGENT_EVALS_DEVICE=1 RAYGENT_EVALS_COIN="${RAYGENT_EVALS_COIN:+$base/coin}" "$@"; }
cleanup() {
	as sol stop >/dev/null 2>&1 || true
	[ -z "${manager:-}" ] || kill "$manager" 2>/dev/null || true
	sleep 1
	pkill -KILL -u "$user" 2>/dev/null || true
	sleep 1
	for d in $cg; do find "$d" -depth -type d -exec rmdir {} \; 2>/dev/null || true; done
	rm -rf "$base"
}
trap cleanup EXIT
(
	for d in $cg; do sh -c 'echo $PPID' >"$d/cgroup.procs" 2>/dev/null || true; done
	as /usr/lib/systemd/systemd --user >"$base/systemd.log" 2>&1
) &
manager=$!
i=0
until as systemctl --user list-units >/dev/null 2>&1; do
	i=$((i + 1)) && [ $i -lt 50 ] || { echo "systemd --user did not start:" >&2; cat "$base/systemd.log" >&2; exit 2; }
	sleep 0.2
done
as sol init --name owner --device lab --listen 127.0.0.1:0 --ui 127.0.0.1:0 >/dev/null
as sol start >/dev/null
echo "device: $user, $(as systemctl --user --version | head -1), systemd --user $(as systemctl --user is-system-running || true), Sol $(as sol version | head -1)"
cd "$home"
as "$bin/evals" "$@"
