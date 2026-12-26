package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/fakesol"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
)

type solRig struct {
	t    *testing.T
	w    *fakesol.World
	link *sollink.Link
	cfg  Config
	s    *Session
}

// newSolRig is a node connected to the fake Sol with no agent key and no sol command, as an
// app or a phone is.
func newSolRig(t *testing.T) *solRig {
	t.Helper()
	t.Setenv("RAYGENT_SOL_AGENT_KEY", "off")
	t.Setenv("RAYGENT_SOL", "/nonexistent/sol")
	w := fakesol.New()
	r := &solRig{t: t, w: w, link: sollink.FromAPI(w.API("raygent"), "raygent")}
	r.cfg = Config{Sol: r.link, AgentDir: t.TempDir(), StateDir: t.TempDir()}
	r.s = &Session{ID: "chat-1", LocalNow: func() time.Time { return time.Date(2026, 12, 25, 23, 30, 0, 0, time.FixedZone("PST", -8*3600)) }}
	return r
}

// key gives Raygent an agent key: a sol command that forwards `do` to the fake, as the owner
// of the scope.
func (r *solRig) key(scopes string) {
	d := r.t.TempDir()
	in, out := filepath.Join(d, "calls"), filepath.Join(d, "answers")
	_ = os.Mkdir(in, 0o700)
	_ = os.Mkdir(out, 0o700)
	key := filepath.Join(d, "raygent.key")
	_ = os.WriteFile(key, []byte(`{"name":"raygent","key":"SEED","cert":"Q0VSVA=="}`), 0o600)
	script := `#!/bin/sh
case "$1" in
agent) echo '[{"name":"raygent","scopes":[` + scopes + `],"expires":"2099-01-01T00:00:00Z","cert":"Q0VSVA=="}]';;
apps) echo '[]';;
do) n=$$; { echo "$2"; cat; } > "` + in + `/tmp-$n"; mv "` + in + `/tmp-$n" "` + in + `/$n.call"
 i=0; while [ ! -e "` + out + `/$n.ok" ] && [ ! -e "` + out + `/$n.err" ]; do sleep 0.01; i=$((i+1)); [ $i -gt 1000 ] && exit 9; done
 if [ -e "` + out + `/$n.err" ]; then cat "` + out + `/$n.err" >&2; rm "` + out + `/$n.err"; exit 1; fi
 cat "` + out + `/$n.ok"; rm "` + out + `/$n.ok";;
esac
`
	_ = os.WriteFile(filepath.Join(d, "sol"), []byte(script), 0o755)
	r.t.Setenv("RAYGENT_SOL", filepath.Join(d, "sol"))
	r.t.Setenv("RAYGENT_SOL_AGENT_KEY", key)
	stop := make(chan struct{})
	r.t.Cleanup(func() { close(stop) })
	go func() { // the daemon's side: run it as each app's own caller, which files no approval
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			files, _ := filepath.Glob(in + "/*.call")
			for _, f := range files {
				b, _ := os.ReadFile(f)
				_ = os.Remove(f)
				action, args, _ := strings.Cut(string(b), "\n")
				res, err := r.w.API(sollink.AppOf(action)).CallAction(context.Background(), sol.ActionCall{Action: action, Args: json.RawMessage(args)})
				name := filepath.Join(out, strings.TrimSuffix(filepath.Base(f), ".call"))
				if err != nil {
					_ = os.WriteFile(name+".t", []byte("sol do: "+err.Error()+"\n"), 0o600)
					_ = os.Rename(name+".t", name+".err")
					continue
				}
				_ = os.WriteFile(name+".t", res.Output, 0o600)
				_ = os.Rename(name+".t", name+".ok")
			}
		}
	}()
}

func (r *solRig) prep(tool Tool, args any) (*Prepared, error) {
	b, _ := json.Marshal(args)
	return tool.Prepare(r.s, string(b))
}

func (r *solRig) run(tool Tool, args any) Result {
	r.t.Helper()
	p, err := r.prep(tool, args)
	if err != nil {
		return Result{Output: err.Error(), IsError: true}
	}
	return p.Run(context.Background())
}

type m = map[string]any

func want(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("missing %q in:\n%s", p, got)
		}
	}
}

func TestSolFindSeesEveryApp(t *testing.T) {
	r := newSolRig(t)
	find := &solFindTool{r.cfg}
	all := r.run(find, m{}).Output
	want(t, all, "homelab", "laptop (reachable, hosts raycut-studio)", "pixel (offline)", "files", "gitbox", "thoth", "raycut", "coin", "zeta", "notes-api on homelab at homelab.sol:9090 (web)", "Contacts: 1")
	want(t, r.run(find, m{"query": "when do I water my plants"}).Output, "zeta.plants", "Input: {")
	want(t, r.run(find, m{"query": "add a reminder"}).Output, "tasks.add", "YYYY-MM-DD")
	want(t, r.run(find, m{"query": "grace"}).Output, "Person Grace", "(id ")
	want(t, r.run(find, m{"query": "laptop"}).Output, "Device laptop")
	want(t, r.run(find, m{"query": "physics labs"}).Output, "Folder School/Physics labs")
	want(t, r.run(find, m{"query": "read old philosophy books"}).Output, "thoth.")
	want(t, r.run(find, m{"app": "files"}).Output, "files.list", "files.write", "37 actions")
	want(t, r.run(find, m{"app": "raycut-studio"}).Output, "is on laptop, not on this device")
	want(t, r.run(find, m{"action": "zeta.add"}).Output, `"light":{"type":"string","enum":["sun","shade"]}`, "Sol Inbox")
	want(t, r.run(find, m{"action": "zeta.water"}).Output, "no action", "Closest", "zeta.")
	want(t, r.run(find, m{"query": "xylophone"}).Output, "Nothing in Sol matches", "zeta")
	want(t, r.run(find, m{"check": true}).Output, "Agent key: none", "pixel is offline", "sol command is not available")
	// An app installed mid-session is found without anything naming it.
	r.w.Install(`{"id":"omega","name":"Omega","version":"1","exec":"o","scopes":["actions"],"actions":[{"name":"omega.sing","description":"Sing a song","effect":"write"}]}`)
	want(t, r.run(find, m{"action": "omega.sing"}).Output+r.run(find, m{"check": true}).Output, "omega")
	want(t, r.run(find, m{"action": "omega.sing"}).Output, "Sing a song")
	r.w.Install(`{"id":"kiln","name":"Kiln","version":"1","exec":"k","scopes":["actions"],"actions":[{"name":"kiln.book","description":"Book a firing","effect":"write"}]}`)
	want(t, r.run(find, m{"query": "kiln"}).Output, "kiln.book")
	r.w.Install(`{"id":"loom","name":"Loom","version":"1","exec":"l","scopes":["actions"],"actions":[{"name":"loom.weave","description":"Weave","effect":"write"}]}`)
	want(t, r.run(find, m{"app": "loom"}).Output, "loom.weave")
}

func TestSolDoReadsAndSortsEffects(t *testing.T) {
	r := newSolRig(t)
	do := &solDoTool{r.cfg}
	for _, tc := range []struct {
		args    m
		effect  Effect
		confirm bool
	}{
		{m{"action": "zeta.plants"}, EffectRead, false},
		{m{"action": "tasks.list"}, EffectRead, false},
		{m{"action": "sol.devices.list"}, EffectRead, false},
		{m{"action": "zeta.add", "args": m{"name": "fern"}}, EffectChange, false},
		{m{"action": "files.delete", "args": m{"paths": []string{"a"}}}, EffectChange, false},
		{m{"action": "calendar.invite", "args": m{"id": "e", "people": []string{"Grace"}}}, EffectExternal, false}, // Sol asks
		{m{"action": "coin.send", "args": m{"to": "x", "amount": 1}}, EffectExternal, false},
		{m{"action": "zeta.add", "args": m{"name": "fern"}, "person": "grace"}, EffectExternal, true}, // Sol would not ask here
	} {
		p, err := r.prep(do, tc.args)
		if err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		if p.Effect != tc.effect || (p.ConfirmOnce != "") != tc.confirm || p.Rule.Tool != "sol" || p.Rule.Cmd[1] != tc.args["action"] {
			t.Errorf("%v: %v confirm %q rule %v", tc.args, p.Effect, p.ConfirmOnce, p.Rule)
		}
	}
	if n := len(r.w.Calls("zeta.add")); n != 0 {
		t.Fatal("preparing ran something")
	}
	want(t, r.run(do, m{"action": "coin.balance"}).Output, `"balance":21`)
	for _, a := range []string{"solcrypt.get", "coin.seed"} {
		res := r.run(do, m{"action": a, "args": map[bool]m{true: {"id": "s1"}, false: {}}[a == "solcrypt.get"]})
		if !res.IsError || strings.Contains(res.Output, "SECRET") || r.w.Approvals() != 0 {
			t.Errorf("%s: %+v", a, res)
		}
	}
	if res := r.run(do, m{"action": "solcrypt.add", "args": m{"name": "x", "pass": "hunter2"}}); !res.IsError || strings.Contains(res.Output, "hunter2") {
		t.Error(res)
	}
}

func TestSolDoChecksArgumentsFirst(t *testing.T) {
	r := newSolRig(t)
	do := &solDoTool{r.cfg}
	res := r.run(do, m{"action": "zeta.add", "args": m{"title": "fern"}})
	want(t, res.Output, `missing "name"`, `no input "title"`, "Nothing was run", "Usage: zeta.add name", `light is one of ["sun","shade"]`)
	want(t, r.run(do, m{"action": "zeta.add", "args": m{"name": "x", "light": "dark"}}).Output, "light", "allowed values")
	want(t, r.run(do, m{"action": "zeta.add", "items": []m{{"name": "a"}, {"nam": "b"}}}).Output, "item 2", "Nothing was run")
	if r.w.Approvals() != 0 || len(r.w.Calls("")) != 0 {
		t.Fatal("a call that cannot work reached Sol")
	}
	// Obvious slips are repaired, and "today" is the conversation's day, not the device's.
	stop := r.w.Approve(true)
	defer stop()
	res = r.run(do, m{"action": "zeta.add", "args": `{"name":"fern","pots":"3","water_on":"tomorrow"}`})
	if res.IsError {
		t.Fatal(res.Output)
	}
	want(t, string(r.w.Calls("zeta.add")[0].Args), `"pots":3`, `"water_on":"2026-12-26"`)
}

func TestSolDoNoticesAWrongDate(t *testing.T) {
	for _, tc := range []struct{ args, out, want string }{
		{`{"title":"x","due":"2026-12-30"}`, `{"task":{"due":"2026-12-30"}}`, ""},
		{`{"title":"x","due":"2026-12-30"}`, `{"task":{"due":"2026-12-31"}}`, "due was asked as 2026-12-30 but is 2026-12-31"},
		{`{"start":"2026-12-30T10:00","zone":"America/New_York"}`, `{"event":{"start":"2026-12-30T15:00:00Z","tz":"America/New_York"}}`, ""},
		{`{"start":"2026-12-30T10:00","zone":"America/New_York"}`, `{"event":{"start":"2026-12-30T10:00:00Z","tz":"UTC"}}`, "start was asked"},
		{`{"start":"2026-12-30"}`, `{"event":{"start":"2026-12-30","all_day":true}}`, ""},
		{`{"name":"x"}`, `[1,2]`, ""},
	} {
		got := dateNote([]byte(tc.args), []byte(tc.out))
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s -> %s: %q", tc.args, tc.out, got)
		}
	}
}

// 622 records through an agent key: all of them, once each, with no approval, and a stop in
// the middle continues where it was.
func TestSolDoBatchOf622(t *testing.T) {
	r := newSolRig(t)
	items := make([]m, 622)
	for i := range items {
		items[i] = m{"name": fmt.Sprintf("plant %d", i)}
	}
	do := &solDoTool{r.cfg}
	res := r.run(do, m{"action": "zeta.add", "items": items})
	if !res.IsError || r.w.Approvals() != 0 {
		t.Fatalf("without a key: %d approvals, %s", r.w.Approvals(), res.Output)
	}
	want(t, res.Output, "would ask the owner 622 times", "nothing was run")

	r.key(`"zeta.*","person:` + r.w.Me.ID + `"`)
	r.link = sollink.FromAPI(r.w.API("raygent"), "raygent")
	r.cfg.Sol = r.link
	do = &solDoTool{r.cfg}
	r.w.Fail("zeta.add", func(n int) error {
		if n == 40 {
			return sol.Errorf("conflict", "a plant like that exists")
		}
		return nil
	})
	args := m{"action": "zeta.add", "items": items}
	p, err := r.prep(do, args)
	if err != nil {
		t.Fatal(err)
	}
	want(t, strings.Join(p.Rule.Cmd, " "), "(622 items)")
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	go func() {
		for len(r.w.Calls("zeta.add")) < 100 {
			time.Sleep(time.Millisecond)
		}
		once.Do(cancel)
	}()
	res = p.Run(ctx)
	cancel()
	want(t, res.Output, "not run", "1 failed", "Continue what was not run", "it was stopped")
	id := res.Output[strings.Index(res.Output, "b-"):][:14]
	// Revoked access stops the next item.
	p, err = r.prep(do, m{"request": id})
	if err != nil {
		t.Fatal(err)
	}
	n := len(r.w.Calls("zeta.add"))
	res = p.Run(runner.WithAccessCheck(context.Background(), func() error { return fmt.Errorf("revoked") }))
	if len(r.w.Calls("zeta.add")) != n || !strings.Contains(res.Output, "revoked") {
		t.Fatal("ran after access was revoked")
	}
	// The same request again (as after a crash) continues it; so does the id.
	res = r.run(do, args)
	have := map[string]int{}
	for _, row := range r.w.Rows("zeta") {
		have[row["name"].(string)]++
	}
	for name, k := range have {
		if k != 1 {
			t.Errorf("%s was added %d times", name, k)
		}
	}
	unknown := strings.Count(res.Output, "stopped before the answer") + strings.Count(res.Output, "context canceled") + strings.Count(res.Output, "signal: killed")
	if len(have) < 620 || r.w.Approvals() != 0 {
		t.Fatalf("%d rows, %d unknown, %d approvals\n%s", len(have), unknown, r.w.Approvals(), res.Output)
	}
	want(t, res.Output, "a plant like that exists", "of 622 done")
	// The failed one runs again only when asked for by its number.
	res = r.run(do, m{"request": id, "retry": []int{40}})
	want(t, fmt.Sprint(len(r.w.Rows("zeta"))), fmt.Sprint(len(have)+1))
	if _, err := r.prep(do, m{"request": id, "retry": []int{1}}); err == nil {
		t.Error("a finished item can be repeated")
	}
}

func TestSolDoFinishedBatchIsNotRepeated(t *testing.T) {
	r := newSolRig(t)
	stop := r.w.Approve(true)
	defer stop()
	do := &solDoTool{r.cfg}
	args := m{"action": "tasks.add", "args": m{"due": "2026-12-30"}, "items": []m{{"title": "a"}, {"title": "b"}, {"title": "c"}}}
	res := r.run(do, args)
	if res.IsError || len(r.w.Rows("tasks")) != 3 || r.w.Rows("tasks")[1]["due"] != "2026-12-30" {
		t.Fatal(res.Output, r.w.Rows("tasks"))
	}
	want(t, r.run(do, args).Output, "already did all 3")
	if len(r.w.Rows("tasks")) != 3 {
		t.Fatal("ran twice")
	}
	args["again"] = true
	if res := r.run(do, args); res.IsError || len(r.w.Rows("tasks")) != 6 {
		t.Fatal(res.Output)
	}
}

func TestSolDoStopsAHopelessBatch(t *testing.T) {
	r := newSolRig(t)
	r.key(`"*"`)
	r.w.Fail("zeta.add", func(int) error { return sol.Errorf("bad_request", "no garden yet") })
	items := make([]m, 30)
	for i := range items {
		items[i] = m{"name": fmt.Sprint(i)}
	}
	res := r.run(&solDoTool{r.cfg}, m{"action": "zeta.add", "items": items})
	want(t, res.Output, "the first 5 all failed the same way", "25 not run")
	if n := len(r.w.Calls("zeta.add")); n != 5 {
		t.Fatal(n)
	}
}

// With a key the owner's yes in Raygent is the only question for sharing, and Raygent asks it
// with the exact call.
func TestSolDoAsksForWhatReachesOthers(t *testing.T) {
	r := newSolRig(t)
	r.key(`"*"`)
	do := &solDoTool{r.cfg}
	p, err := r.prep(do, m{"action": "coin.send", "args": m{"to": "abc", "amount": 5}})
	if err != nil {
		t.Fatal(err)
	}
	want(t, p.ConfirmOnce, "spend or move money", `"amount":5`, `"to":"abc"`)
	if res := p.Run(context.Background()); res.IsError || r.w.Approvals() != 0 || len(r.w.Calls("coin.send")) != 1 {
		t.Fatal(res.Output)
	}
	if p, _ := r.prep(do, m{"action": "zeta.remove", "args": m{"ids": []string{"z1"}}}); p == nil || p.ConfirmOnce == "" {
		t.Fatal("a deletion Sol will not ask about needs a yes")
	}
	if p, _ := r.prep(do, m{"action": "gitbox.delete_repo", "args": m{"name": "x"}}); p == nil || p.ConfirmOnce != "" {
		t.Fatal("Sol asks about this one itself")
	}
}

func TestSolDoShowsBigAnswersInParts(t *testing.T) {
	r := newSolRig(t)
	stop := r.w.Approve(true)
	defer stop()
	do := &solDoTool{r.cfg}
	items := make([]m, 25)
	for i := range items {
		items[i] = m{"title": fmt.Sprintf("t%02d", i), "notes": strings.Repeat("long ", 400)}
	}
	if res := r.run(do, m{"action": "tasks.add", "items": items}); res.IsError {
		t.Fatal(res.Output)
	}
	res := r.run(do, m{"action": "tasks.list"})
	want(t, res.Output, "of 25; the rest: offset")
	if len(res.Output) > maxShow+4096 {
		t.Fatal(len(res.Output))
	}
	res = r.run(do, m{"action": "tasks.list", "fields": []string{"title"}})
	want(t, res.Output, `{"title":"t24"}`, "(25 tasks, all shown)")
	want(t, r.run(do, m{"action": "tasks.list", "fields": []string{"title"}, "offset": 23, "limit": 1}).Output, "24 to 24 of 25")
	want(t, r.run(do, m{"action": "files.search", "items": []m{{"query": "lab"}, {"query": "school"}}}).Output, "2 of 2 answered", "1: ", "Physics")
}

func TestOldSolToolsStayForOldSessions(t *testing.T) {
	r := newSolRig(t)
	set := NewSet(r.cfg)
	names := map[string]bool{}
	for _, x := range set.Available() {
		names[x.Def().Name] = true
	}
	if !names["sol_find"] || !names["sol_do"] || names["sol_call"] || names["sol_actions"] {
		t.Fatal(names)
	}
	for _, n := range []string{"sol_call", "sol_actions", "tasks", "calendar", "sol_do"} {
		if set.Lookup(n, false) == nil {
			t.Errorf("%s is gone for old sessions", n)
		}
	}
	got := strings.Join(DefaultGrants(set.GrantStatus(context.Background())), ",")
	if !strings.Contains(got, "apps") || strings.Contains(got, "tasks") {
		t.Fatal(got)
	}
	var offered []string
	for _, x := range set.ForGrants([]string{"apps", "tasks", "calendar"}) {
		offered = append(offered, x.Def().Name)
	}
	if strings.Join(offered, ",") != "sol_find,sol_do" {
		t.Fatal(offered)
	}
	if len(set.ForGrants([]string{"tasks"})) != 1 {
		t.Fatal("an old chat lost its tool")
	}
}

func TestRawSolToolCannotAnswerForTheOwner(t *testing.T) {
	tool := &solTool{Config{SolPath: "/bin/echo", SolTimeout: time.Second}}
	for _, bad := range []string{"inbox approve in-1", "inbox --json approve in-1", "--dir /x inbox approve in-1", "agent new raygent --scope *", "agent renew raygent",
		"app install /x", "do files.delete --args -", "do solcrypt.get --id 1", "reset --confirm Ada", "backup words", "open --print files", "people set Grace --buddy", "pair sol://x", "stop"} {
		b, _ := json.Marshal(m{"args": strings.Fields(bad)})
		if _, err := tool.Prepare(nil, string(b)); err == nil {
			t.Errorf("sol %s was let through", bad)
		}
	}
	for _, ok := range []string{"status --json", "inbox --json", "agent list", "service list", "do --help files", "people", "anchor status", "version"} {
		b, _ := json.Marshal(m{"args": strings.Fields(ok)})
		if _, err := tool.Prepare(nil, string(b)); err != nil {
			t.Errorf("sol %s: %v", ok, err)
		}
	}
}

// The Files app must not be the way around the folders no tool may write: the rules, the
// instructions, and config.toml, which names programs that run as the owner.
func TestFilesAppCannotChangeRaygentsOwnFolder(t *testing.T) {
	r := newSolRig(t)
	drive := t.TempDir()
	t.Setenv("RAYGENT_SOLDRIVE", drive)
	r.cfg.AgentDir = filepath.Join(drive, "Brain")
	r.key(`"files.*"`)
	do := &solDoTool{r.cfg}
	old := &solCallTool{r.cfg}
	for _, c := range []struct {
		action string
		args   m
	}{
		{"files.write", m{"path": "Raygent/rules/open.toml", "text": "x"}},
		{"files.write", m{"path": "/raygent/../Raygent/config.toml", "text": "x"}},
		{"files.write", m{"path": "Brain/AGENT.md", "text": "x"}},
		{"files.write", m{"path": drive + "/Raygent/config.toml", "text": "x"}},
		{"files.move", m{"from": "notes/config.toml", "to": "Raygent/config.toml"}},
		{"files.move", m{"from": "Raygent", "to": "Old"}},
		{"files.delete", m{"paths": []string{"a", "Raygent/rules"}}},
	} {
		for _, tool := range []Tool{do, old} {
			if _, err := r.prep(tool, m{"action": c.action, "args": c.args}); err == nil || !strings.Contains(err.Error(), "own folder") {
				t.Errorf("%s %v through %s: %v", c.action, c.args, tool.Def().Name, err)
			}
		}
	}
	for _, args := range []m{{"path": "Raygent/Workspace/a.md", "text": "Raygent/rules"}, {"path": "Raygent notes/a.md", "text": "x"}} {
		if _, err := r.prep(do, m{"action": "files.write", "args": args}); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}
