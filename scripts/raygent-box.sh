#!/bin/sh
# Run Raygent on a project, in a rootless Podman container, with a real shell.
#
#   scripts/raygent-box.sh PROJECT_DIR [prompt...]     in this terminal
#   scripts/raygent-box.sh --web PROJECT_DIR           web UI on http://127.0.0.1:8795
#
# Inside the box there are two users. The agent (the core) runs as the container's root and
# holds the API key, the rules, the sessions and memory. Every shell command runs as the
# unprivileged user "agent", with no capabilities, which can change PROJECT_DIR and nothing
# else of yours: it cannot read the key (a Podman secret only root can read), the core's
# environment or memory, the rules or the sessions. The core's own file tools act as "agent"
# inside the project, so a symlink planted there cannot redirect them.
#
# Your files on the host:
#   ~/.config/raygent-box/config.toml    the model ([models.main]); mounted read-only
#   ~/.config/raygent-box/secrets.toml   the key ([keys] main = "..."); handed over as a secret
# Everything else (rules, sessions, memory, skills) lives in the Podman volume raygent-agent.
#
# Auto mode is on: confirmations are allowed without asking; denies still apply.
# RAYGENT_BOX_AUTO=0 asks instead. The shell has network access.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
img=localhost/raygent-box:latest
cfg=${RAYGENT_BOX_CONFIG:-$HOME/.config/raygent-box}
vol=${RAYGENT_BOX_VOLUME:-raygent-agent}

web=
if [ "${1:-}" = "--web" ]; then web=1; shift; fi
[ $# -ge 1 ] || { sed -n '2,22p' "$0"; exit 2; }
proj=$(cd "$1" && pwd); shift
name=$(basename "$proj")

mkdir -p "$cfg" "$here/bin"
chmod 700 "$cfg"
if [ ! -f "$cfg/config.toml" ]; then
	cat > "$cfg/config.toml" <<'EOF'
# Raygent in the box. Any OpenAI-compatible endpoint works.
[models.main]
base_url = "https://openrouter.ai/api/v1"
model = ""   # e.g. qwen/qwen3-coder:free
key = "main"

[limits]
max_iterations = 80
max_task_seconds = 3600
EOF
fi
if [ ! -f "$cfg/secrets.toml" ]; then
	umask 077
	printf '[keys]\nmain = ""\n' > "$cfg/secrets.toml"
fi
chmod 600 "$cfg/secrets.toml"
if grep -q '^model = ""' "$cfg/config.toml" || grep -q '^main = ""' "$cfg/secrets.toml"; then
	cat >&2 <<MSG
Raygent needs a model. Fill in:
  $cfg/config.toml    model = "..."   (base_url is OpenRouter; change it for another provider)
  $cfg/secrets.toml   main = "your API key"
then run this again.
MSG
	exit 1
fi

CGO_ENABLED=0 go -C "$here" build -trimpath -o bin/raygent-linux ./cmd/raygent
podman image exists "$img" || podman build -t "$img" -f "$here/scripts/box/Containerfile" "$here/scripts/box"
podman volume exists "$vol" || podman volume create "$vol" >/dev/null
podman secret create --replace raygent-box-secrets "$cfg/secrets.toml" >/dev/null

auto=--auto
[ "${RAYGENT_BOX_AUTO:-1}" = 0 ] && auto=
ports=
if [ -n "$web" ]; then ports="-p 127.0.0.1:${RAYGENT_BOX_PORT:-8795}:8795"; fi

run() {
	podman run --rm -i $( [ -t 0 ] && echo -t ) \
		--user 0:0 --userns=keep-id:uid=1000,gid=1000 \
		--cap-drop=all --cap-add=CHOWN,DAC_OVERRIDE,FOWNER,SETUID,SETGID \
		--security-opt no-new-privileges --security-opt label=disable \
		--pids-limit=2048 --memory=8g $ports \
		--secret raygent-box-secrets,type=mount,target=/run/secrets/raygent,uid=0,gid=0,mode=0400 \
		-e RAYGENT_SECRETS=/run/secrets/raygent -e RAYGENT_CONFIG_DIR=/agent/.node \
		-e RAYGENT_SHELL_UID=1000 -e RAYGENT_SHELL_GID=1000 -e RAYGENT_SHELL_HOME=/home/agent \
		-e RAYGENT_SHELL_DIR="/agent/workspace/$name" \
		-v "$here/bin/raygent-linux:/usr/local/bin/raygent:ro" \
		-v "$vol:/agent" \
		-v "$cfg/config.toml:/agent/config.toml:ro" \
		-v "$proj:/agent/workspace/$name" \
		-w "/agent/workspace/$name" \
		${RAYGENT_BOX_PODMAN_ARGS:-} \
		"$img" "$@"
}

run init >/dev/null
if [ -n "$web" ]; then
	run web --dev-unsandboxed $auto --listen 0.0.0.0:8795 --public "127.0.0.1:${RAYGENT_BOX_PORT:-8795}"
else
	run run --dev-unsandboxed $auto "$@"
fi
