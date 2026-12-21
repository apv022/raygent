#!/bin/sh
# Installs Raygent on Linux or macOS:
#
#   curl -fsSL https://raw.githubusercontent.com/apv022/raygent/master/install.sh | sh
#
# It downloads the release binary for this OS and CPU, checks it against the release's
# SHA256SUMS, installs it as ~/.local/bin/raygent (or $RAYGENT_BIN_DIR) and adds that folder
# to PATH in your shell's startup files if it isn't there. No sudo; nothing else is touched.
#
#   RAYGENT_BINARY_ONLY=1   skip Sol sidebar registration
#   RAYGENT_VERSION=v0.1.0   install that release instead of the newest
#   RAYGENT_BIN_DIR=/path    install there instead of ~/.local/bin
#   RAYGENT_NO_PATH=1        leave your shell startup files alone
set -eu

repo=${RAYGENT_REPO:-apv022/raygent}
say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
command -v curl >/dev/null 2>&1 || die "this needs curl"

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) die "no build for $(uname -s); see https://github.com/$repo/releases" ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) die "no build for $(uname -m) CPUs" ;;
esac
asset="raygent-$os-$arch"

tag=${RAYGENT_VERSION:-}
if [ -z "$tag" ]; then
  # Use GitHub Latest only.
  tag=$(curl -fsSL "https://api.github.com/repos/$repo/releases/latest" 2>/dev/null \
    | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1) || tag=
  [ -n "$tag" ] || die "can't find a release of $repo (GitHub may be rate-limiting this IP; set RAYGENT_VERSION=<tag>)"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
get() { curl -fsSL -o "$tmp/$1" "https://github.com/$repo/releases/download/$tag/$1" || die "no $1 in release $tag"; }

say "Downloading Raygent $tag for $os/$arch..."
get "$asset"
get SHA256SUMS
verify() {
asset=$1
want=$(awk -v f="$asset" '$2 == f || $2 == "*"f { print $1 }' "$tmp/SHA256SUMS")
[ -n "$want" ] || die "$asset is not listed in SHA256SUMS"
if command -v sha256sum >/dev/null 2>&1; then got=$(sha256sum "$tmp/$asset" | cut -d' ' -f1)
else got=$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1); fi
[ "$want" = "$got" ] || die "checksum mismatch for $asset: the download is damaged or was tampered with"

}
verify "$asset"
dir=${RAYGENT_BIN_DIR:-$HOME/.local/bin}
mkdir -p "$dir"
cp "$tmp/$asset" "$dir/.raygent.new" && chmod 755 "$dir/.raygent.new" && mv -f "$dir/.raygent.new" "$dir/raygent"
say "Installed $dir/raygent"
if [ ! -e "$dir/agent" ] && [ ! -L "$dir/agent" ] && ! command -v agent >/dev/null 2>&1; then
  ln -s raygent "$dir/agent" 2>/dev/null || :
fi

case ":$PATH:" in *":$dir:"*) on_path=1 ;; *) on_path= ;; esac
if [ -z "$on_path" ] && [ -z "${RAYGENT_NO_PATH:-}" ]; then
  line="export PATH=\"$dir:\$PATH\"  # added by the Raygent installer"
  for rc in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc"; do
    case $rc in */.profile) ;; *) [ -f "$rc" ] || continue ;; esac
    grep -qs "added by the Raygent installer" "$rc" || printf '\n%s\n' "$line" >> "$rc"
  done
  say "Added $dir to PATH for new terminals."
fi

say ""
if [ "${RAYGENT_BINARY_ONLY:-0}" = 1 ]; then
  say "Binary only. Run raygent for the terminal UI."
  exit 0
fi
package=raygent-app-$os-$arch.tar.gz
if ! command -v sol >/dev/null 2>&1; then
  say "Sol is missing. Install and start Sol, then rerun the Raygent installer to add Chat to the sidebar."
  exit 0
fi
if ! sol status >/dev/null 2>&1; then
  say "Sol is stopped. Run sol start, then rerun this installer to register Raygent."
  exit 0
fi
get "$package"
verify "$package"
tar -xzf "$tmp/$package" -C "$tmp" raygent-app
if ! sol app install "$tmp/raygent-app"; then
  die "Sol could not register Raygent. Check sol status, then rerun the installer."
fi
# The executable lives at a stable path across Sol's own updates. Point the
# terminal at that executable so the installer and updater cannot drift apart.
case "$os" in
  linux) sol_dir=${SOL_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/sol} ;;
  darwin) sol_dir=${SOL_DIR:-$HOME/Library/Application Support/Sol} ;;
esac
managed="$sol_dir/apps/raygent/raygent"
if [ -x "$managed" ]; then
  rm -f "$dir/.raygent.new"
  ln -s "$managed" "$dir/.raygent.new"
  mv -f "$dir/.raygent.new" "$dir/raygent"
fi
say "Open Raygent in Sol’s sidebar or run raygent over SSH."
