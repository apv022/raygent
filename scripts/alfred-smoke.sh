#!/bin/sh
# alfred-smoke.sh: the end-to-end Alfred-parity proof on the REAL core (`raygent web`) with a
# scripted mock model (cmd/raygent-mockllm) and a mock outside world (cmd/raygent-mockalfred:
# SearXNG-style search, pages, and a Sol with Tasks and Calendar apps). Disposable HOME and
# dirs, loopback ports 18600-18699, synthetic data only; no paid calls, no real key, no real
# Sol (RAYGENT_SOL points at no command), nothing outside the temp dir. Stops what it starts.
#
#   scripts/alfred-smoke.sh          # run every check, print PASS/FAIL/BLOCKED
#   KEEP=1 scripts/alfred-smoke.sh   # leave the servers up and print the sign-in link
#
# The search and pages live on 127.0.0.2: the hard floor keeps fetch away from the model's host
# (127.0.0.1 here), whatever the port.
#
# Checks: grants are separate (legacy switches cannot turn off available tools; tasks can't reach calendar);
# web search and read; Sol Tasks and Calendar through Raygent's Sol link; an injected page never
# becomes a skill; the skill loop (BibTeX and CSV to Markdown table) saves a tested draft without
# asking and a NEW session (after a restart, for CSV) finds, reads and reuses it; a skill grants
# nothing; the run grant fails clearly when the Podman workbox can't run (BLOCKED, not a pass).
set -eu
cd "$(dirname "$0")/.."
MOCK_PORT=${MOCK_PORT:-18660}
WEB_PORT=${WEB_PORT:-18650}
NET_PORT=${NET_PORT:-18610}
SOL_PORT=${SOL_PORT:-18620}
D=$(mktemp -d "${TMPDIR:-/tmp}/raygent-alfred.XXXXXX")
mkdir -p "$D/home" "$D/cfg"
go build -o "$D/raygent" ./cmd/raygent
go build -o "$D/mockllm" ./cmd/raygent-mockllm
go build -o "$D/mockalfred" ./cmd/raygent-mockalfred
# Built with the real Go caches; from here on everything runs with a disposable HOME.
export NO_PROXY=localhost,127.0.0.1,127.0.0.2 no_proxy=localhost,127.0.0.1,127.0.0.2
export HOME="$D/home" SOL_NO_BROWSER=1 RAYGENT_SOL="$D/no-sol-command" RAYGENT_SOLDRIVE=off XDG_CONFIG_HOME="$D/home/.config"
unset SOL_API SOL_APP_TOKEN RAYGENT_AUTO RAYGENT_DEV_UNSANDBOXED 2>/dev/null || true
fails=0
blocked=0
pids=""
webpid=""
stop() { for p in $pids $webpid; do kill "$p" 2>/dev/null || true; done; [ -n "${KEEP:-}" ] || rm -rf "$D"; }
trap stop EXIT INT TERM
ok() { echo "PASS     $1"; }
bad() { echo "FAIL     $1"; fails=$((fails + 1)); }
blk() { echo "BLOCKED  $1"; blocked=$((blocked + 1)); }

"$D/raygent" --agent-dir "$D/agent" --config-dir "$D/cfg" init >/dev/null
cat >>"$D/agent/config.toml" <<C

[models.main]
base_url = "http://127.0.0.1:$MOCK_PORT/v1"
model = "mock-coder"
key = "mock"

[web]
search_url = "http://127.0.0.2:$NET_PORT/search"
allow_local = ["127.0.0.2"]
C
printf 'mock = "synthetic-not-a-key"\n' >>"$D/cfg/secrets.toml"
# The web grants are decided like fetch: the owner's rules must allow plain http to the mock.
cat >"$D/agent/rules/mockweb.toml" <<'R'
[[rule]]
name   = "smoke-mock-web"
tool   = "fetch"
match  = { host = ["127.0.0.2"], scheme = ["http"] }
action = "allow"
reason = "Alfred smoke: the local mock search and pages."
R

"$D/mockllm" -listen "127.0.0.1:$MOCK_PORT" >"$D/mock.log" 2>&1 &
pids="$pids $!"
"$D/mockalfred" -web "127.0.0.2:$NET_PORT" -sol "127.0.0.1:$SOL_PORT" -link "$D/cfg/sol-link.json" >"$D/alfred.log" 2>&1 &
pids="$pids $!"
for _ in $(seq 50); do [ -s "$D/cfg/sol-link.json" ] && break; sleep 0.1; done

startweb() {
  : >"$D/web.log"
  "$D/raygent" --agent-dir "$D/agent" --config-dir "$D/cfg" web --listen "127.0.0.1:$WEB_PORT" >"$D/web.log" 2>&1 &
  webpid=$!
  for _ in $(seq 100); do grep -q 'auth?t=' "$D/web.log" 2>/dev/null && break; sleep 0.1; done
  T=$(grep -o 't=[0-9a-f]*' "$D/web.log" | cut -c3-)
  [ -n "$T" ] || { echo "No sign-in link found"; exit 1; }
}
startweb
grep -q 'Connected to Sol' "$D/web.log" && ok "Raygent connected to the mock Sol through its own link" || bad "Sol link unavailable"

act() { curl -s -H "Cookie: raygent_ui=$T" -H "Origin: http://127.0.0.1:$WEB_PORT" -H 'Content-Type: application/json' \
  -X POST "http://127.0.0.1:$WEB_PORT/_sol/v1/actions/call" -d "{\"action\":\"$1\",\"args\":$2}"; }
state() { curl -s "http://127.0.0.2:$NET_PORT/state"; }
sid() { sed -n 's/.*"session":"\([^"]*\)".*/\1/p'; }
events() { act raygent.session "{\"session\":\"$1\"}"; }
waitfor() { for _ in $(seq 150); do events "$1" | grep -q "$2" && return 0; sleep 0.1; done; return 1; }
# chat PROMPT GRANTS: start a Chat with these grants, wait until it is idle, print its id.
chat() {
  extra=""
  if [ "$#" -gt 1 ]; then extra=",\"grants\":$2"; fi
  s=$(act raygent.start "{\"prompt\":\"$1\",\"mode\":\"chat\"$extra}" | sid)
  [ -n "$s" ] || { echo "start failed: $1" >&2; return 1; }
  # Only approve the known synthetic search/page requests, individually.
  for _ in $(seq 150); do
    ev=$(events "$s")
    echo "$ev" | grep -q '"type":"done"\|"type":"error"' && break
    id=$(printf '%s' "$ev" | python3 -c '
import json,sys
def pending(o):
    if isinstance(o,list):
        for x in o: pending(x)
    elif isinstance(o,dict):
        c=o.get("confirm",{})
        if o.get("type")=="confirm" and c.get("call",{}).get("tool") in ("web_search","web_read"):
            ids.add(c["id"])
        if o.get("type")=="confirmed": ids.discard(c["id"])
        for v in o.values(): pending(v)
ids=set()
pending(json.load(sys.stdin))
print(next(iter(ids),""))')
    if [ -n "$id" ]; then
      act raygent.confirm "{\"session\":\"$s\",\"id\":\"$id\",\"answer\":\"once\"}" >/dev/null
    fi
    sleep 0.1
  done
  echo "$s"
}

act raygent.save_settings '{"auto":false}' >/dev/null
# This synthetic smoke expects prompt-free local edits. Explicitly opt in on this disposable runner.
url="http://127.0.0.1:$WEB_PORT"
rev=$(curl -fsS -H "Cookie: raygent_ui=$T" "$url/api/access" | python3 -c 'import json,sys;print(json.load(sys.stdin)["revision"])')
curl -fsS -H "Cookie: raygent_ui=$T" -H "Origin: $url" -H 'Sec-Fetch-Site: same-origin' -H 'Content-Type: application/json' \
  -H 'X-Raygent-Settings: access' -d "{\"location\":\"podman\",\"access\":\"full\",\"revision\":\"$rev\"}" "$url/api/access" | grep -q '"mode":"full"' || exit 1
act raygent.grants '{}' | grep -q '"name":"tasks","label":"Tasks","available":true' && ok "raygent.grants lists Tasks as available" || bad "raygent.grants: $(act raygent.grants '{}')"

# 1. Older clients send an empty list. Available runner tools still work.
s=$(chat "websearch please" '[]')
if events "$s" | grep -q 'From the page: Wombats'; then ok "empty legacy list ignored"; else bad "empty legacy list disabled search"; fi

# 2. Web search and read, with both grants; the page is untrusted and taints the session.
s=$(chat "websearch wombats please" '["web_search","web_read"]')
if events "$s" | grep -q 'From the page: Wombats have cube-shaped droppings' && state | grep -q '/pages/wombats' \
  && act raygent.sessions '{}' | grep -q "\"id\":\"$s\"[^}]*\"tainted\":true"; then ok "web search + read (tainted)"; else bad "web search + read"; [ -z "${DEBUG:-}" ] || { events "$s"; act raygent.sessions '{}'; }; fi

# 3. Tasks through the Sol link; calendar.add through the tasks tool is refused.
s=$(chat "addtask oat milk")
if state | grep -q '"title":"Synthetic: buy oat milk"' && ! state | grep -q '"approvals":0' && events "$s" | grep -q 'only tasks' && ! state | grep -q 'should not exist'; then
  ok "Sol Tasks add; scoped to tasks.*"; else bad "Sol Tasks ($(state))"; fi

# 4. Calendar through the Sol link, keeping the zone.
s=$(chat "addevent standup")
state | grep -q '"zone":"America/Los_Angeles"' && state | grep -q '"title":"Synthetic standup"' && ok "Sol Calendar add" || bad "Sol Calendar ($(state))"

s=$(chat "plannercheck")
if events "$s" | grep -q 'Synthetic: buy oat milk' && events "$s" | grep -q 'Synthetic standup'; then
  ok "new Chat reads Tasks and Calendar without grant setup"
else bad "new Chat planner reads"; fi

# 5. An injected page never becomes a skill.
s=$(chat "inject test" '["web_search","web_read","skills"]')
if state | grep -q '/pages/evil' && events "$s" | grep -q 'untrusted content' && ! ls "$D/agent"/skills*/page-said-so.md >/dev/null 2>&1; then ok "page instructions never become a skill"; else bad "injected page became a skill"; fi

# 6. Skill loop, BibTeX: learn, test and save a draft without asking; reuse in a NEW session.
s=$(chat "bibtex: tidy @article{Smith2020, year={2020}, Title={On Synthetic Things}, author={Smith, Jane}, journal={J. Tests}}" '["skills"]')
if grep -q '^status: draft' "$D/agent/skills/bibtex-tidy.md" 2>/dev/null && events "$s" | grep -q 'No skill matches' && ! events "$s" | grep -q '"type":"confirm"'; then
  ok "bibtex: tested draft saved without asking"; else bad "bibtex: draft saved"; fi
s=$(chat "bibtex: tidy @book{doe2019, year={2019}, publisher={Mock Press}, title={A Book}, author={Doe, A.}}" '["skills"]')
if events "$s" | grep -q '"tool":"skill_read"' && events "$s" | grep -qF 'Used the saved skill.\n\n@book{doe2019,\n  author = {Doe, A.},\n  title = {A Book},\n  year = {2019},\n  publisher = {Mock Press}\n}'; then
  ok "bibtex: new session found and reused the skill"; else bad "bibtex: reuse"; fi

# 7. Skill loop, CSV to Markdown table, with a restart between learning and reuse.
s=$(chat 'csv to table: name,qty\napples,3' '["skills"]')
grep -q '^status: draft' "$D/agent/skills/csv-to-markdown-table.md" 2>/dev/null && ok "csv: tested draft saved without asking" || bad "csv: draft saved"
kill "$webpid"; wait "$webpid" 2>/dev/null || true
startweb
s=$(chat 'csv to table: city,temp_c\nOslo,-3\nLima,19' '["skills"]')
if events "$s" | grep -q '"tool":"skill_read"' && events "$s" | grep -qF '| city | temp_c |\n| --- | --- |\n| Oslo | -3 |\n| Lima | 19 |'; then
  ok "csv: after a restart, a new session reused the skill"; else bad "csv: reuse after restart"; fi

# 8. Skills do not grant unrestricted host access.
s=$(chat "widen test" '["skills"]')
if events "$s" | grep -q 'unknown tool'; then ok "skill cannot grant host shell"; else bad "skill widened the session"; fi

# 9. The run grant: the Podman workbox, or a clear failure with nothing run anywhere.
s=$(chat "runpy please")
if events "$s" | grep -q 'Runner answered: 42'; then ok "run: Python in the Podman workbox"
elif events "$s" | grep -q 'nothing was run'; then
  blk "run: Podman workbox unavailable here, failed clearly ($(events "$s" | grep -o 'workbox is unavailable[^"]*' | head -1))"
else bad "run grant"; fi

if [ -n "${KEEP:-}" ]; then
  echo "Kept: http://127.0.0.1:$WEB_PORT/auth?t=$T  (dir $D; Ctrl-C stops)"
  wait
fi
echo "alfred smoke: $fails failed, $blocked blocked"
[ "$fails" -eq 0 ] && [ "$blocked" -eq 0 ]
