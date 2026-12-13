#!/bin/sh
# coder-smoke.sh: the end-to-end Coder proof against the REAL core, with a scripted mock model
# (cmd/raygent-mockllm), a synthetic fixture repo and disposable dirs. No paid calls, no real
# key, no Sol, nothing outside the temp dir. Ports: MOCK_PORT (18160) and WEB_PORT (18150).
#
#   scripts/coder-smoke.sh          # run every check, print PASS/FAIL, stop everything
#   KEEP=1 scripts/coder-smoke.sh   # leave the servers up and print the sign-in link
#
# Checks: Chat refuses a shell call; Coder lists, reads, edits, tests and diffs the fixture;
# a confirm rule stops a write and "deny" keeps it unwritten; cancel kills a running command;
# an offline "Run tasks on" device fails every start with zero model calls and nothing local.
set -eu
cd "$(dirname "$0")/.."
MOCK_PORT=${MOCK_PORT:-18160}
WEB_PORT=${WEB_PORT:-18150}
D=$(mktemp -d "${TMPDIR:-/tmp}/raygent-smoke.XXXXXX")
export SOL_NO_BROWSER=1 RAYGENT_SOL=off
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
cat >"$D/agent/rules/gate.toml" <<'R'
[[rule]]
name   = "smoke-gate"
tool   = "write"
match  = { path = ["/**/APPROVAL_GATE.txt"] }
action = "confirm"
reason = "Smoke test: the owner approves this write."
R

"$D/mockllm" -listen "127.0.0.1:$MOCK_PORT" >"$D/mock.log" 2>&1 &
pids="$pids $!"
(cd "$D/fixture" && exec "$D/raygent" --agent-dir "$D/agent" --config-dir "$D/cfg" web --dev-unsandboxed --listen "127.0.0.1:$WEB_PORT") >"$D/web.log" 2>&1 &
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

# 1. Chat: the model asks for a shell anyway; the core refuses and nothing is touched.
s=$(act raygent.start '{"prompt":"try shell please","mode":"chat"}' | sid)
waitfor "$s" '"state":"idle"' && [ ! -e "$D/fixture/CHAT_MARKER" ] && ok "chat has no shell" || bad "chat has no shell"

# 2. Coder: list, read, edit, run the tests, then the diff shows the change.
s=$(act raygent.start '{"prompt":"Run the fixture smoke","mode":"coder"}' | sid)
if waitfor "$s" '"state":"idle"' && events "$s" | grep -q 'fixture tests: ok' && grep -q '^status: checked' "$D/fixture/README.md"; then ok "coder read/edit/test"; else bad "coder read/edit/test"; fi
act raygent.workspace_diff "{\"session\":\"$s\",\"path\":\"README.md\"}" | grep -q '+status: checked' && ok "diff" || bad "diff"

# 3. Approval: the confirm rule stops the write; deny keeps the file unwritten.
s=$(act raygent.start '{"prompt":"approval please","mode":"coder"}' | sid)
if waitfor "$s" '"type":"confirm"'; then
  id=$(events "$s" | grep -o '"confirm":{"id":"[^"]*"' | head -1 | sed 's/.*"id":"//; s/"//')
  act raygent.confirm "{\"session\":\"$s\",\"id\":\"$id\",\"answer\":\"deny\"}" >/dev/null
  waitfor "$s" '"tool_denied"' && waitfor "$s" '"state":"idle"' && [ ! -e "$D/fixture/APPROVAL_GATE.txt" ] && ok "approval deny" || bad "approval deny"
else bad "approval asked"; fi

# 4. Cancel: a running `sleep 300` is stopped.
s=$(act raygent.start '{"prompt":"long run","mode":"coder"}' | sid)
waitfor "$s" '"tool_start"' || true
sleep 0.5
act raygent.cancel "{\"session\":\"$s\"}" >/dev/null
waitfor "$s" '"state":"failed"\|"state":"idle"' && events "$s" | grep -q '"canceled"' && ok "cancel" || bad "cancel"

# 5. Offline runner: every start fails, no model call, nothing runs here.
before=$(calls)
act raygent.save_settings '{"host":{"id":"desk-offline","name":"Desk (offline)"}}' >/dev/null
c=$(act raygent.start '{"prompt":"marker","mode":"coder"}')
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
