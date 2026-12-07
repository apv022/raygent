#!/usr/bin/env bash
# Two throwaway Sol nodes of one person, for testing Raygent end to end without
# touching your own Sol identity: "desk" and "phone", paired over clearnet on loopback.
#
#   scripts/dev-sol.sh up [DIR]       create, start and pair (default DIR: ./build/solnet)
#   scripts/dev-sol.sh down [DIR]     stop both nodes
#   scripts/dev-sol.sh env desk|phone [DIR]   print `--dir` for sol commands on that node
#
# Then: sol app install build/raygent-app --dir DIR/desk
#       desk UI http://localhost:7781/, phone UI http://localhost:7782/
set -euo pipefail
cmd=${1:-up}
DIR=$(realpath -m "${3:-${2:-build/solnet}}")
[ "$cmd" = env ] && DIR=$(realpath -m "${3:-build/solnet}")

wait_up() { for _ in $(seq 1 30); do sol status --dir "$1" >/dev/null 2>&1 && return 0; sleep 0.5; done; echo "sol at $1 did not start" >&2; return 1; }

case $cmd in
up)
  mkdir -p "$DIR"
  if [ ! -d "$DIR/desk" ]; then
    sol init --dir "$DIR/desk" --name Dev --device desk --transport clearnet \
      --listen 127.0.0.1:7791 --ui 127.0.0.1:7781 --files "$DIR/desk-files" >/dev/null
    sol init --dir "$DIR/phone" --join --device phone --transport clearnet \
      --listen 127.0.0.1:7792 --ui 127.0.0.1:7782 --files "$DIR/phone-files" >/dev/null
    fresh=1
  fi
  sol start --dir "$DIR/desk" >/dev/null; sol start --dir "$DIR/phone" >/dev/null
  wait_up "$DIR/desk"; wait_up "$DIR/phone"
  if [ -n "${fresh:-}" ]; then
    link=$(sol invite --join --dir "$DIR/desk" | grep -o 'sol://[^ ]*' | head -1)
    sol pair "$link" --dir "$DIR/phone" >/dev/null
  fi
  echo "desk:  sol --dir $DIR/desk   UI http://localhost:7781/"
  echo "phone: sol --dir $DIR/phone  UI http://localhost:7782/"
  ;;
down)
  sol stop --dir "$DIR/desk" 2>/dev/null || true
  sol stop --dir "$DIR/phone" 2>/dev/null || true
  ;;
env)
  echo "--dir $DIR/$2"
  ;;
*)
  echo "usage: $0 up|down [DIR] | env desk|phone [DIR]" >&2; exit 2 ;;
esac
