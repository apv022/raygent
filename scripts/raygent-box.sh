#!/bin/sh
# Run Raygent with a real shell, inside a rootless Podman container.
#
#   scripts/raygent-box.sh PROJECT_DIR [prompt...]
#
# PROJECT_DIR is mounted read-write at /agent/workspace/<name>; nothing else of
# your home is visible to the agent. Its agent directory is
# ~/.local/share/raygent-box/agent and its secrets ~/.config/raygent-box, so
# sessions survive restarts. The shell has network access (the model call needs
# it too); the egress proxy that would filter it is part of the unfinished sandbox.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
img=localhost/raygent-box:latest
data=${RAYGENT_BOX_DATA:-$HOME/.local/share/raygent-box}
cfg=${RAYGENT_BOX_CONFIG:-$HOME/.config/raygent-box}

[ $# -ge 1 ] || { sed -n '2,10p' "$0"; exit 2; }
proj=$(cd "$1" && pwd); shift
name=$(basename "$proj")

mkdir -p "$cfg" "$data/agent/workspace/$name" "$here/bin"
chmod 700 "$cfg"
CGO_ENABLED=0 go -C "$here" build -trimpath -o bin/raygent-linux ./cmd/raygent
podman image exists "$img" || podman build -t "$img" -f "$here/scripts/box/Containerfile" "$here/scripts/box"

run() {
	podman run --rm -i $( [ -t 0 ] && echo -t ) \
		--userns=keep-id --security-opt label=disable \
		--cap-drop=all --security-opt no-new-privileges \
		--pids-limit=2048 --memory=8g \
		-v "$here/bin/raygent-linux:/usr/local/bin/raygent:ro" \
		-v "$data/agent:/agent" \
		-v "$cfg:/config" \
		-v "$proj:/agent/workspace/$name" \
		-w "/agent/workspace/$name" -e "RAYGENT_SHELL_DIR=/agent/workspace/$name" \
		${RAYGENT_BOX_PODMAN_ARGS:-} \
		"$img" "$@"
}

if ! grep -q '^\[models\.main\]' "$data/agent/config.toml" 2>/dev/null; then
	run init >/dev/null || true
	cat >&2 <<MSG
Raygent needs a model. Add to $data/agent/config.toml:

  [models.main]
  base_url = "https://api.openai.com/v1"   # any OpenAI-compatible endpoint
  model = "..."
  key = "main"

and to $cfg/secrets.toml:

  [keys]
  main = "sk-..."

then run this script again.
MSG
	exit 1
fi

run run --dev-unsandboxed "$@"
