#!/bin/sh
# The acceptance scenarios that need rootless Podman, in an image store of their own.
#   internal/evals/box.sh                      all of them
#   internal/evals/box.sh -run access-shell    some of them, with any flag of ./internal/evals/run
# Started by root (a CI container, a throwaway machine), it uses the account RAYGENT_EVALS_USER,
# default evalbox, and makes it when it is missing, since rootless Podman needs a normal one.
# The first run pulls one public image, docker.io/library/python:3.13.
set -eu
cd "$(dirname "$0")/../.."
[ $# -gt 0 ] || set -- -run shell-box,access-box
if [ "$(id -u)" != 0 ]; then
	CGO_ENABLED=0 exec "${GO:-go}" run ./internal/evals/run -box "$@"
fi
user=${RAYGENT_EVALS_USER:-evalbox}
id "$user" >/dev/null 2>&1 || useradd -m -s /bin/sh "$user"
home=$(getent passwd "$user" | cut -d: -f6)
conf=$home/.config/containers/containers.conf
if [ ! -e "$conf" ]; then
	# No systemd session here, so no systemd cgroups.
	mkdir -p "$(dirname "$conf")"
	printf '[engine]\ncgroup_manager = "cgroupfs"\nevents_logger = "file"\n' >"$conf"
	! command -v runc >/dev/null || printf 'runtime = "runc"\n' >>"$conf"
	chown -R "$user" "$home/.config"
fi
bin=$(mktemp -d)
tun=
trap 'rm -rf "$bin"; [ -z "$tun" ] || { chown "${tun% *}" /dev/net/tun; chmod "${tun#* }" /dev/net/tun; }' EXIT
if ! runuser -u "$user" -- sh -c ': <>/dev/net/tun' 2>/dev/null; then
	# Containers with a network need it. Only this account gets it, and only for this run.
	tun=$(stat -c '%u:%g %a' /dev/net/tun)
	chown ":$(id -g "$user")" /dev/net/tun
	chmod 660 /dev/net/tun
fi
chmod 755 "$bin"
CGO_ENABLED=0 "${GO:-go}" build -o "$bin/evals" ./internal/evals/run
run=/tmp/raygent-evals-run-$(id -u "$user")
mkdir -p "$run" && chown "$user" "$run" && chmod 700 "$run"
cd "$home"
runuser -u "$user" -- env HOME="$home" USER="$user" LOGNAME="$user" XDG_RUNTIME_DIR="$run" PATH="$PATH" "$bin/evals" -box "$@"
