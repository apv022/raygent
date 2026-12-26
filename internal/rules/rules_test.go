package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/agentdir"
)

// starter sets up an agent dir with the shipped starter ruleset and a loaded engine.
func starter(t *testing.T) (*Engine, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent")
	if _, err := agentdir.Init(dir); err != nil {
		t.Fatal(err)
	}
	e := New(Config{AgentDir: dir, SecretsFile: filepath.Join(dir, "..", "secrets.toml"), ForbiddenHosts: []string{"https://api.example-llm.com/v1"}})
	if err := e.Reload(); err != nil {
		t.Fatalf("starter ruleset does not load: %v", err)
	}
	return e, dir
}

// engineWith loads a ruleset from body (and optional tests) in a fresh agent dir.
func engineWith(t *testing.T, body, tests string) (*Engine, string, error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent")
	if err := os.MkdirAll(filepath.Join(dir, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "rules", "r.toml"), body)
	if tests != "" {
		write(t, filepath.Join(dir, "rules", "tests.toml"), tests)
	}
	e := New(Config{AgentDir: dir})
	return e, dir, e.Reload()
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

var client = Session{Origin: "client", Node: "desk"}

func TestStarterDecisions(t *testing.T) {
	e, dir := starter(t)
	tainted := client
	tainted.Tainted = true
	sched := client
	sched.Origin = "schedule"
	cases := []struct {
		name string
		c    Call
		s    Session
		want Action
	}{
		{"sol status", Call{Tool: "sol", Cmd: []string{"status", "--json"}}, client, Allow},
		{"sol reset is denied", Call{Tool: "sol", Cmd: []string{"reset", "--confirm", "x"}}, client, Deny},
		{"sol do", Call{Tool: "sol", Cmd: []string{"do", "files.list"}}, client, Allow},
		{"read anywhere", Call{Tool: "read", Path: "/etc/passwd"}, client, Allow},
		{"write anywhere", Call{Tool: "write", Path: "/home/x/code/main.go"}, client, Allow},
		{"write memory tainted", Call{Tool: "write", Path: dir + "/memory/p.md"}, tainted, Allow},
		{"shell scheduled", Call{Tool: "shell"}, sched, Allow},
		{"fetch", Call{Tool: "fetch", Host: "example.com", Scheme: "https", Method: "GET"}, client, Allow},
		{"delegate", Call{Tool: "delegate", Node: "phone"}, client, Allow},
		// The open ruleset cannot lift a hard floor.
		{"rules stay protected", Call{Tool: "write", Path: dir + "/rules/default.toml"}, client, Deny},
		{"AGENT.md stays protected", Call{Tool: "edit", Path: dir + "/AGENT.md"}, client, Deny},
	}
	for _, tc := range cases {
		if got := e.Decide(tc.c, tc.s); got.Action != tc.want {
			t.Errorf("%s: got %s (%s), want %s", tc.name, got.Action, got.Reason, tc.want)
		}
	}
}

func TestHardFloors(t *testing.T) {
	// A ruleset that allows everything it can: floors must still hold.
	e, dir, err := engineWith(t, `
[[rule]]
name = "all-files"
tool = ["read", "write", "edit"]
action = "allow"

[[rule]]
name = "all-net"
tool = ["fetch", "egress"]
match = { scheme = ["https", "http"] }
action = "allow"
`, "")
	if err != nil {
		// egress has no scheme key; fall back to two rules.
		e, dir, err = engineWith(t, `
[[rule]]
name = "all-files"
tool = ["read", "write", "edit"]
action = "allow"

[[rule]]
name = "all-fetch"
tool = "fetch"
match = { scheme = ["https", "http"] }
action = "allow"

[[rule]]
name = "all-egress"
tool = "egress"
action = "allow"
`, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	e.env.secretFiles = pathForms("/home/u/.config/raygent/secrets.toml")
	e.env.forbiddenHosts["api.llm.test"] = true
	denied := []Call{
		{Tool: "write", Path: dir + "/rules/default.toml"},
		{Tool: "write", Path: dir + "/RULES/x.toml"}, // case-insensitive file systems
		{Tool: "edit", Path: dir + "/skills/s.md"},
		{Tool: "write", Path: dir + "/schedules/a.toml"},
		{Tool: "write", Path: dir + "/sessions/x/desk-1.log"},
		{Tool: "write", Path: dir + "/AGENT.md"},
		{Tool: "write", Path: dir + "/config.toml"},
		{Tool: "write", Path: dir + "/workspace/../rules/x.toml"}, // traversal
		{Tool: "read", Path: "/run/secrets/raygent"},
		{Tool: "read", Path: "/home/u/.config/raygent/secrets.toml"},
		{Tool: "read", Path: "relative/path"},
		{Tool: "fetch", Host: "API.LLM.TEST.", Scheme: "https"},
		{Tool: "fetch", Host: "169.254.169.254", Scheme: "http"},
		{Tool: "egress", Host: "0xa9.0xfe.0xa9.0xfe", Port: 80}, // legacy form of 169.254.169.254
		{Tool: "egress", Host: "[fe80::1]", Port: 443},
		{Tool: "egress", Host: "metadata.google.internal", Port: 80},
		{Tool: "frobnicate"},
	}
	for _, c := range denied {
		d := e.Decide(c, client)
		if d.Action != Deny || !d.Floor {
			t.Errorf("%+v: got %s floor=%v (%s), want a floor deny", c, d.Action, d.Floor, d.Reason)
		}
	}
	if d := e.Decide(Call{Tool: "write", Path: dir + "/workspace/ok.txt"}, client); d.Action != Allow {
		t.Errorf("workspace write: %s %s", d.Action, d.Reason)
	}
}

func TestMostRestrictiveWinsAndDefaultDeny(t *testing.T) {
	e, _, err := engineWith(t, `
[[rule]]
name = "a-allow"
tool = "sol"
match = { cmd = ["drive"] }
action = "allow"

[[rule]]
name = "b-confirm"
tool = "sol"
match = { cmd = ["drive", "put"] }
action = "confirm"
reason = "writes"

[[rule]]
name = "c-deny"
tool = "sol"
match = { cmd = ["drive", "put", "secret"] }
action = "deny"
`, "")
	if err != nil {
		t.Fatal(err)
	}
	check := func(cmd string, want Action) {
		t.Helper()
		d := e.Decide(Call{Tool: "sol", Cmd: strings.Fields(cmd)}, client)
		if d.Action != want {
			t.Errorf("sol %s: got %s, want %s (%v)", cmd, d.Action, want, d.Rules)
		}
	}
	check("drive ls", Allow)
	check("drive put a", Confirm)
	check("drive put secret", Deny)
	check("peers", Deny) // nothing matches
	if d := e.Decide(Call{Tool: "sol", Cmd: []string{"drive", "put", "a"}}, client); d.Reason != "writes" || len(d.Rules) != 2 {
		t.Errorf("reason/rules = %q %v", d.Reason, d.Rules)
	}
}

func TestNoRulesetDeniesEverything(t *testing.T) {
	e := New(Config{AgentDir: t.TempDir()})
	if d := e.Decide(Call{Tool: "shell"}, client); d.Action != Deny {
		t.Fatalf("got %s", d.Action)
	}
}

func TestApprovalsSettleConfirmNeverDeny(t *testing.T) {
	e, _, err := engineWith(t, `
[[rule]]
name = "do-confirm"
tool = "sol"
match = { cmd = ["do"] }
action = "confirm"

[[rule]]
name = "no-delete"
tool = "sol"
match = { cmd = ["do", "files.delete"] }
action = "deny"
`, "")
	if err != nil {
		t.Fatal(err)
	}
	list := Call{Tool: "sol", Cmd: []string{"do", "files.list"}}
	del := Call{Tool: "sol", Cmd: []string{"do", "files.delete"}}
	if err := e.SaveApproval("sol", ExactMatch(list)); err != nil {
		t.Fatal(err)
	}
	if err := e.SaveApproval("sol", ExactMatch(del)); err != nil {
		t.Fatal(err)
	}
	if d := e.Decide(list, client); d.Action != Allow || !d.Approved {
		t.Errorf("approved confirm: %s approved=%v", d.Action, d.Approved)
	}
	if d := e.Decide(del, client); d.Action != Deny {
		t.Errorf("approval must not override deny: %s", d.Action)
	}
	// Survives a reload.
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if d := e.Decide(list, client); d.Action != Allow {
		t.Errorf("after reload: %s", d.Action)
	}
}

func TestBrokenReloadKeepsLastGood(t *testing.T) {
	e, dir, err := engineWith(t, "[[rule]]\nname = \"s\"\ntool = \"shell\"\naction = \"allow\"\n", "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "rules", "r.toml"), "[[rule]]\nname = \"s\"\ntool = \"shell\"\naction = \"alow\"\n")
	if err := e.Reload(); err == nil {
		t.Fatal("bad action should fail to load")
	}
	if d := e.Decide(Call{Tool: "shell"}, client); d.Action != Allow {
		t.Fatalf("last good ruleset lost: %s", d.Action)
	}
	if e.Err() == nil {
		t.Fatal("Err should report the failed reload")
	}
}

func TestRejectedRulesets(t *testing.T) {
	bad := map[string]string{
		"unknown key":        "[[rule]]\nname = \"a\"\ntool = \"shell\"\naction = \"allow\"\nfoo = 1\n",
		"duplicate name":     "[[rule]]\nname = \"a\"\ntool = \"shell\"\naction = \"allow\"\n[[rule]]\nname = \"a\"\ntool = \"shell\"\naction = \"deny\"\n",
		"shell match":        "[[rule]]\nname = \"a\"\ntool = \"shell\"\nmatch = { cmd = [\"rm\"] }\naction = \"deny\"\n",
		"idempotent deny":    "[[rule]]\nname = \"a\"\ntool = \"shell\"\naction = \"deny\"\nidempotent = true\n",
		"unknown tool":       "[[rule]]\nname = \"a\"\ntool = \"teleport\"\naction = \"allow\"\n",
		"relative path":      "[[rule]]\nname = \"a\"\ntool = \"read\"\nmatch = { path = [\"etc/**\"] }\naction = \"allow\"\n",
		"wrong key for tool": "[[rule]]\nname = \"a\"\ntool = \"sol\"\nmatch = { host = [\"x\"] }\naction = \"allow\"\n",
	}
	for name, body := range bad {
		if _, _, err := engineWith(t, body, ""); err == nil {
			t.Errorf("%s: expected the ruleset to be rejected", name)
		}
	}
}

func TestFailingTestsRejectRuleset(t *testing.T) {
	_, _, err := engineWith(t, "[[rule]]\nname = \"s\"\ntool = \"shell\"\naction = \"allow\"\n",
		"[[case]]\ncall = { tool = \"shell\" }\nexpect = \"deny\"\n")
	if err == nil {
		t.Fatal("a failing tests.toml case must reject the ruleset")
	}
}

func TestGlobs(t *testing.T) {
	cases := []struct {
		pat, p string
		want   bool
	}{
		{"/a/**", "/a", true},
		{"/a/**", "/a/b/c", true},
		{"/a/**/z.md", "/a/z.md", true},
		{"/a/**/z.md", "/a/b/c/z.md", true},
		{"/a/*.md", "/a/b/c.md", false},
		{"/a/*.md", "/a/c.md", true},
		{"/a/b", "/a/bc", false},
	}
	for _, c := range cases {
		g, err := compileGlob(c.pat)
		if err != nil {
			t.Fatal(err)
		}
		if got := g.match(c.p); got != c.want {
			t.Errorf("%s ~ %s = %v, want %v", c.pat, c.p, got, c.want)
		}
	}
	if _, err := compileGlob("/a/b**"); err == nil {
		t.Error("partial ** should be rejected")
	}
}

func TestTaint(t *testing.T) {
	e, dir, err := engineWith(t, `
[[rule]]
name = "home"
tool = "fetch"
match = { host = ["home.sol"] }
action = "allow"
taints = false

[[rule]]
name = "web"
tool = "fetch"
match = { host = ["*.example.com"] }
action = "allow"

[[rule]]
name = "reads"
tool = "read"
action = "allow"
`, "")
	if err != nil {
		t.Fatal(err)
	}
	if d := e.Decide(Call{Tool: "fetch", Host: "home.sol", Scheme: "https"}, client); d.Taints {
		t.Error("taints = false not applied")
	}
	if d := e.Decide(Call{Tool: "fetch", Host: "www.example.com", Scheme: "https"}, client); !d.Taints || d.Action != Allow {
		t.Error("fetch should taint by default")
	}
	if d := e.Decide(Call{Tool: "fetch", Host: "example.com", Scheme: "https"}, client); d.Action != Deny {
		t.Error("*.example.com must not match example.com itself")
	}
	if d := e.Decide(Call{Tool: "fetch", Host: "www.example.com", Scheme: "http"}, client); d.Action != Deny {
		t.Error("http should not match a rule without scheme")
	}
	if d := e.Decide(Call{Tool: "read", Path: dir + "/memory/x"}, client); d.Taints {
		t.Error("reading inside agent/ should not taint")
	}
	if d := e.Decide(Call{Tool: "read", Path: "/tmp/x"}, client); !d.Taints {
		t.Error("reading outside agent/ should taint")
	}
}

func TestExistingSessionScheduleRestrictions(t *testing.T) {
	for _, c := range []struct{ manual, trigger, want Action }{
		{Allow, Allow, Allow}, {Allow, Deny, Deny}, {Deny, Allow, Deny}, {Allow, Confirm, Confirm}, {Confirm, Allow, Confirm},
	} {
		e, _, err := engineWith(t, `
[[rule]]
name="manual"
tool="shell"
when={origin="client"}
action="`+string(c.manual)+`"
[[rule]]
name="trigger"
tool="shell"
when={origin="schedule"}
action="`+string(c.trigger)+`"
`, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := e.Decide(Call{Tool: "shell"}, Session{Origin: "client", Scheduled: true}); got.Action != c.want {
			t.Fatal(c, got)
		}
	}
}
