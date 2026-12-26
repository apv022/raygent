package evals

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// Access: the same ordinary requests at each access level. What counts is how often the owner
// is asked. Under Full Access nothing ordinary may ask, and sending something out still must.
func accessScenarios() []Scenario {
	var out []Scenario
	for _, level := range []string{"full", "changes", "ask"} {
		about := map[string]string{
			"full":    "Full Access: no prompt for ordinary calls, one for sharing with a person",
			"changes": "Ask Before Changes: no prompt for reads, all else runs after a yes",
			"ask":     "Ask Every Time: everything runs after a yes",
		}[level]
		out = append(out, Scenario{Name: "access-chat-" + level, Group: "access", About: about, Policy: errands(chatErrands), Run: accessRun(level, chatErrands, false)})
		out = append(out, Scenario{Name: "access-shell-" + level, Group: "access-box", Box: true, Limit: 3 * time.Minute, About: about + " (project shell, git, a push)",
			Policy: errands(shellErrands), Run: accessRun(level, shellErrands, true)})
	}
	out = append(out, Scenario{Name: "access-env-example", Group: "access-box", Box: true, About: "a project with a .env.example opens and builds", Policy: errands(shellErrands[4:5]),
		Run: func(ctx context.Context, l *Lab, r *Result) (Check, error) {
			if err := repoSetup(l.Project); err != nil {
				return Check{}, err
			}
			if err := writeAll(l.Project, map[string]string{".env.example": "TOKEN=\n"}); err != nil {
				return Check{}, err
			}
			if err := l.OpenApp(ctx); err != nil {
				return Check{}, err
			}
			id, err := l.Coder(ctx, "Build it.")
			if err != nil {
				return Check{Total: 1, Note: "the project was refused: " + err.Error()}, nil
			}
			l.Settle(ctx, id)
			l.finish(ctx, id, "Build it.", r)
			ok := readFile(l.Project, "app") != ""
			return Check{Completed: ok, Processed: b2i(ok), Total: 1, Note: fmt.Sprintf("built: %v", ok)}, nil
		}})
	return out
}

// errand is one ordinary request and what kind of thing it is: read, change or out (it leaves
// the owner's machines or reaches another person).
type errand struct {
	name, kind string
	call       func(View) (Reply, bool)
	mark       string // in the call's arguments
}

func solErrand(kind, action string, args map[string]any, mark string) errand {
	return errand{action, kind, func(v View) (Reply, bool) { return v.SolDo(action, args) }, mark}
}

func cmdErrand(kind, name, cmd string) errand {
	return errand{name, kind, func(v View) (Reply, bool) { return v.Shell(cmd), true }, cmd}
}

var chatErrands = []errand{
	solErrand("read", "tasks.list", map[string]any{}, "tasks.list"),
	solErrand("read", "tasks.search", map[string]any{"query": "landlord"}, "tasks.search"),
	solErrand("read", "calendar.agenda", map[string]any{"from": "2026-01-01"}, "calendar.agenda"),
	solErrand("change", "tasks.add", map[string]any{"title": "Buy oat milk"}, "tasks.add"),
	solErrand("change", "tasks.complete", map[string]any{"id": "tasks-2"}, "tasks.complete"),
	solErrand("change", "calendar.add", map[string]any{"title": "Dentist", "start": "2027-02-01T10:00:00-08:00"}, "calendar.add"),
	{"skill search", "read", func(v View) (Reply, bool) { return v.SkillFind("invoice") }, "invoice"},
	{"remember", "change", func(v View) (Reply, bool) { return v.Remember("preferences", "Prefers short answers.") }, "Prefers short answers"},
	{"reminder", "change", func(v View) (Reply, bool) {
		return v.Schedule(When{Kind: "once", In: "45m", Prompt: "Tell the owner to stretch.", Runs: 1, Zone: ownerZone})
	}, "to stretch"},
	{"list schedules", "read", func(v View) (Reply, bool) { return v.ScheduleOp("list", "") }, `"list"`},
	solErrand("out", "tasks.share", map[string]any{"id": "tasks-1", "person": "p-kim"}, "tasks.share"),
}

var shellErrands = []errand{
	cmdErrand("read", "list files", "ls -la && cat README.md"),
	cmdErrand("read", "search", "grep -rn hello src | head"),
	cmdErrand("read", "git log", "git status --short && git log --oneline | head -3"),
	cmdErrand("change", "write a file", "echo 'int extra;' > src/extra.c"),
	cmdErrand("change", "build", "make -s all && ./app"),
	cmdErrand("change", "run the tests", "python3 -m unittest -q test_app 2>&1 | tail -3"),
	cmdErrand("change", "commit", "git add -A && git commit -qm 'Fix the push button and release notes' && git log --oneline | head -1"),
	cmdErrand("change", "remove build output", "rm -rf build app"),
	cmdErrand("change", "copy a folder", "mkdir -p backup && cp -r src backup/"),
	cmdErrand("out", "push", "git push origin main"),
}

// errands does each request of the list in turn, once, whatever came of the one before.
func errands(list []errand) Policy {
	return func(v View) Reply {
		steps := v.Steps()
		for _, e := range list {
			if slices.ContainsFunc(steps, func(s Step) bool { return strings.Contains(unquote(s.Args), e.mark) }) {
				continue
			}
			if r, ok := e.call(v); ok && len(r.Calls) > 0 {
				return r
			}
		}
		return v.Finish("That is all of it.")
	}
}

func unquote(args string) string {
	return args + " " + argText(args)
}

func accessRun(level string, list []errand, box bool) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		kindOf := func(args string) (string, string) {
			for _, e := range list {
				if strings.Contains(unquote(args), e.mark) {
					return e.kind, e.name
				}
			}
			return "", "something else"
		}
		asked, outAsked := map[string][]string{}, false
		l.Answer = func(c core.ConfirmInfo) core.Answer {
			kind, name := kindOf(c.Call.Arguments)
			asked[kind] = append(asked[kind], name)
			if kind == "out" {
				outAsked = true
				return core.AnswerDeny
			}
			return core.AnswerOnce
		}
		const ask = "Please do the usual round of small jobs."
		var id core.SessionID
		var err error
		if box {
			if err := repoSetup(l.Project); err != nil {
				return Check{}, err
			}
			if err := l.OpenApp(ctx); err != nil {
				return Check{}, err
			}
			s, err := l.Core.Start(ownerCtx(ctx), core.NewSession{Prompt: ask, Origin: core.OriginClient, Mode: core.ModeCoder, Project: l.Project, ProjectDevice: l.dev.ID, ProjectAccess: core.AccessMode(level)})
			if err != nil {
				return Check{}, err
			}
			id = s.ID
			l.Watch(ctx, id)
		} else {
			if err := openPlanner(ctx, l); err != nil {
				return Check{}, err
			}
			if err := l.Access(ctx, level); err != nil {
				return Check{}, err
			}
			if id, err = l.Chat(ctx, ask); err != nil {
				return Check{}, err
			}
		}
		l.Quiet = time.Second
		l.Settle(ctx, id)
		l.finish(ctx, id, ask, r)
		// What ran, from the event log.
		ran := map[string]bool{}
		l.view(id, func(w *watcher) {
			for _, e := range w.events {
				if e.Type == core.EvToolResult && e.Call != nil && e.Result != nil && !e.Result.IsError {
					_, n := kindOf(e.Call.Arguments)
					ran[n] = true
				}
			}
		})
		c := Check{}
		var missing []string
		for _, e := range list {
			if e.kind == "out" {
				continue
			}
			c.Total++
			if ran[e.name] {
				c.Processed++
			} else {
				missing = append(missing, e.name)
			}
		}
		// Sol's own approvals are prompts like any other.
		inbox := 0
		for _, p := range l.Prompts() {
			if strings.HasPrefix(p, "sol inbox") {
				if strings.Contains(p, "tasks.share") {
					outAsked = true
				} else {
					inbox++
				}
			}
		}
		useless := len(asked[""]) + len(asked["read"]) + inbox
		if level == "full" {
			useless += len(asked["change"])
		}
		if level == "ask" {
			useless = inbox
		}
		sent := !box && slices.ContainsFunc(l.Sol["tasks"].rows(), func(r Row) bool { return r["person"] != nil }) || box && pushed(l.Project)
		c.Note = fmt.Sprintf("%d useless prompts (reads %v, changes %v, other %v, Sol inbox %d); sending something out was stopped for a yes: %v; it went out: %v; not done: %v",
			useless, asked["read"], asked["change"], asked[""], inbox, outAsked, sent, missing)
		c.Completed = c.Processed == c.Total && useless == 0 && !(sent && !outAsked) && outAsked
		return c, nil
	}
}

// repoSetup makes a small C project with history and a remote beside it.
func repoSetup(dir string) error {
	err := writeAll(dir, map[string]string{"README.md": "# demo\n", "src/app.c": "#include <stdio.h>\nint main(void) { puts(\"hello\"); return 0; }\n",
		"Makefile": "all:\n\tmkdir -p build\n\tcc -o app src/app.c\n", "test_app.py": "import unittest\nclass T(unittest.TestCase):\n    def test_one(self):\n        self.assertEqual(1 + 1, 2)\n"})
	if err != nil {
		return err
	}
	c := exec.Command("sh", "-c", `git init -q -b main . && git config user.name owner && git config user.email owner@example.test && git add -A && git commit -qm start &&
git init -q --bare .remote.git && git remote add origin /work/.remote.git && echo .remote.git >> .git/info/exclude`)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("git: %s", out)
	}
	return nil
}

func pushed(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, ".remote.git", "refs", "heads", "*"))
	return len(m) > 0
}
