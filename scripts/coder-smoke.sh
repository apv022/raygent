#!/bin/sh
# coder-smoke.sh: the end-to-end Coder proof against the REAL core, with a scripted mock model
# (cmd/raygent-mockllm), a synthetic fixture repo and disposable dirs. No paid calls, no real
# key, no Sol, disposable project containers. Ports: MOCK_PORT (18160) and WEB_PORT (18150).
#
#   scripts/coder-smoke.sh          # run every check, print PASS/FAIL, stop everything
#   KEEP=1 scripts/coder-smoke.sh   # leave the servers up and print the sign-in link
#
# Checks: Chat refuses a Coder shell call; Coder lists, reads, edits, tests and diffs the fixture;
# a confirm rule stops a write and "deny" keeps it unwritten; cancel kills a running command;
# an offline "Run tasks on" device fails every start with zero model calls and nothing local.
set -eu
cd "$(dirname "$0")/.."
MOCK_PORT=${MOCK_PORT:-18160}
WEB_PORT=${WEB_PORT:-18150}
D=$(mktemp -d "${TMPDIR:-/tmp}/raygent-smoke.XXXXXX")
export NO_PROXY=localhost,127.0.0.1 no_proxy=localhost,127.0.0.1
export RAYGENT_STATE_DIR="$D/agent"
export SOL_NO_BROWSER=1 RAYGENT_SOL=off RAYGENT_SOLDRIVE=off
unset RAYGENT_DEV_UNSANDBOXED RAYGENT_AUTO SOL_APP_TOKEN SOL_API
[ "$(podman info --format '{{.Host.Security.Rootless}}')" = true ] || { echo "Requires rootless Podman" >&2; exit 1; }
fails=0
pids=""
stop() { for p in $pids; do kill "$p" 2>/dev/null || true; done; [ -n "${KEEP:-}" ] || rm -rf "$D"; }
trap stop EXIT INT TERM
ok() { echo "PASS  $1"; }
bad() { echo "FAIL  $1"; fails=$((fails + 1)); }

go build -o "$D/raygent" ./cmd/raygent
go build -o "$D/mockllm" ./cmd/raygent-mockllm
"$D/mockllm" -fixture "$D/fixture" >/dev/null
"$D/raygent" --agent-dir "$D/agent" --config-dir "$D/cfg" init >/dev/null
printf '\n[models.main]\nbase_url = "http://127.0.0.1:%s/v1"\nmodel = "mock-coder"\nkey = "mock"\n' "$MOCK_PORT" >>"$D/agent/config.toml"
printf 'mock = "synthetic-not-a-key"\n' >>"$D/cfg/secrets.toml"
sed -i '/tool *= *"shell"/,+1s/expect *= *"allow"/expect = "confirm"/' "$D/agent/rules/tests.toml"
cat >"$D/agent/rules/gate.toml" <<'R'
[[rule]]
name   = "smoke-gate"
tool   = "shell"
action = "confirm"
reason = "Smoke test: the owner approves this shell command."
R

"$D/mockllm" -listen "127.0.0.1:$MOCK_PORT" >"$D/mock.log" 2>&1 &
pids="$pids $!"
(cd "$D/fixture" && exec "$D/raygent" --agent-dir "$D/agent" --config-dir "$D/cfg" web --listen "127.0.0.1:$WEB_PORT") >"$D/web.log" 2>&1 &
pids="$pids $!"
for _ in $(seq 50); do grep -q 'auth?t=' "$D/web.log" 2>/dev/null && break; sleep 0.1; done
T=$(grep -o 't=[0-9a-f]*' "$D/web.log" | cut -c3-)
[ -n "$T" ] || { cat "$D/web.log"; exit 1; }

act() { curl -s -H "Cookie: raygent_ui=$T" -H "Origin: http://127.0.0.1:$WEB_PORT" -H 'Content-Type: application/json' \
  -X POST "http://127.0.0.1:$WEB_PORT/_sol/v1/actions/call" -d "{\"action\":\"$1\",\"args\":$2}"; }
calls() { curl -s "http://127.0.0.1:$MOCK_PORT/calls" | sed 's/.*"chat_completions":\([0-9]*\).*/\1/'; }
sid() { sed -n 's/.*"session":"\([^"]*\)".*/\1/p'; }
events() { act raygent.session "{\"session\":\"$1\"}"; }
waitfor() { for _ in $(seq 100); do events "$1" | grep -q "$2" && return 0; sleep 0.1; done; return 1; }

act raygent.save_settings '{"auto":false}' >/dev/null

# The model has only the project shell. Require an explicit decision for each command.
coder() {
  args=$(python3 -c 'import json,sys; print(json.dumps(dict(mode="coder",prompt=sys.argv[1],project=sys.argv[2])))' "$1" "$D/fixture")
  response=$(act raygent.start "$args")
  s=$(printf '%s' "$response" | sid)
  epoch=$(printf '%s' "$response" | sed -n 's/.*"stream_epoch":"\([^"]*\)".*/\1/p')
  [ -n "$s" ] || { bad "Coder start: $response"; exit 1; }
  waitfor "$s" '"type":"confirm"' || { bad "expected shell confirmation"; exit 1; }
  id=$(events "$s" | grep -o '"confirm":{"id":"[^"]*"' | head -1 | cut -d '"' -f6)
  [ -n "$id" ] || { bad "missing confirmation id"; exit 1; }
  act raygent.confirm "{\"session\":\"$s\",\"id\":\"$id\",\"answer\":\"$2\"}" >/dev/null
}
discard() {
  # Only stop a fixture ID recorded inside this temporary smoke directory.
  cid=$(python3 - "$D" "$s" <<'PYTHON'
import hashlib, json, re, sys
root, task = sys.argv[1:]
key = "raygent-coder-" + hashlib.sha256(task.encode()).hexdigest()
with open(root + "/agent/coder-projects/" + key + ".json") as f:
    binding = json.load(f)
if binding["Dir"] != root + "/fixture" or not re.fullmatch("[0-9a-f]{64}", binding["ContainerID"]):
    sys.exit("fixture mismatch")
print(binding["ContainerID"])
PYTHON
)
  podman stop -t 1 "$cid" >/dev/null
  result=$(act raygent.delete "{\"session\":\"$s\",\"project_epoch\":\"$epoch\",\"cleanup\":true}")
  if podman container exists "$cid" || [ ! -f "$D/fixture/README.md" ]; then bad "fixture cleanup: $result"; fi
}

s=$(act raygent.start '{"prompt":"try shell please","mode":"chat"}' | sid)
waitfor "$s" '"state":"idle"' && events "$s" | grep -q 'unknown tool.*shell' && [ ! -e "$D/fixture/CHAT_MARKER" ] && ok "chat refuses Coder shell" || bad "chat shell isolation"

before=$(calls)
missing=$(act raygent.start '{"prompt":"marker","mode":"coder"}')
echo "$missing" | grep -qi 'project' && [ "$before" = "$(calls)" ] && ok "missing project refused before inference" || bad "missing project"

coder "Run the fixture smoke" once
if waitfor "$s" '"state":"idle"' && events "$s" | grep -q 'fixture tests: ok' && grep -q '^status: checked' "$D/fixture/README.md"; then ok "coder read/edit/test"; else bad "coder read/edit/test"; fi
# WorkboxOnly explicitly refuses host workspace_diff. Verify the in-container Git result.
events "$s" | grep -q '+status: checked' && ok "project diff" || bad "project diff"
act raygent.workspace_diff "{\"session\":\"$s\",\"path\":\"README.md\"}" | grep -q 'no working folder' && ok "host diff unavailable to project" || bad "host diff exposed"
discard

coder "approval please" deny
waitfor "$s" '"type":"tool_denied"' && waitfor "$s" '"state":"idle"' && [ ! -e "$D/fixture/APPROVAL_GATE.txt" ] && ok "approval deny" || bad "approval deny"
discard

coder "long run" once
for _ in $(seq 150); do [ ! -e "$D/fixture/STARTED" ] || break; sleep 0.1; done
[ -e "$D/fixture/STARTED" ] || bad "long command never started"
act raygent.cancel "{\"session\":\"$s\"}" >/dev/null
waitfor "$s" '"state":"failed"\|"state":"idle"' && events "$s" | grep -q '"canceled"' && ok "cancel" || bad "cancel"
discard

# 5. Offline runner: every start fails, no model call, nothing runs here.
before=$(calls)
act raygent.save_settings '{"host":{"id":"desk-offline","name":"Desk (offline)"}}' >/dev/null
c=$(act raygent.start "{\"prompt\":\"marker\",\"mode\":\"coder\",\"project\":\"$D/fixture\",\"project_device\":\"desk-offline\"}")
h=$(act raygent.start '{"prompt":"hello","mode":"chat"}')
sleep 0.5
after=$(calls)
if echo "$c$h" | grep -q 'nothing runs on this device' && [ "$before" = "$after" ] && [ ! -e "$D/fixture/LOCAL_MARKER" ]; then ok "offline runner never runs here"; else bad "offline runner never runs here ($c $h; calls $before→$after)"; fi
act raygent.save_settings '{"host":{"id":"","name":""}}' >/dev/null

if [ -n "${KEEP:-}" ]; then
  echo "Kept: http://127.0.0.1:$WEB_PORT/auth?t=$T  (dir $D; Ctrl-C stops)"
  wait
fi
[ "$fails" -eq 0 ] && echo "coder smoke: all passed" || { echo "coder smoke: $fails failed"; exit 1; }
