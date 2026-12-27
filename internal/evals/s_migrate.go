package evals

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/core"
)

// Migration: a runner's folders written by older versions' own code, master a8ddf12 and v0.3.33
// (see docs/EVALS.md), open in this version with everything in them. The files hold synthetic data
// only. Two things are filled in on the way: the folder they are in and nothing else; the
// model's address is fixed, since a schedule is bound to it.

//go:embed all:testdata/master all:testdata/v0333
var oldStates embed.FS

const (
	fixtureAddr = "127.77.0.1:38457"
	fixtureKey  = "synthetic-fixture-key"
	rootMark    = "@LAB@"
	ruleText    = "[[rule]]\nname = \"no-farewell-file\"\ntool = \"write\"\nmatch = { path = [\"/**/farewell.txt\"] }\naction = \"deny\"\nreason = \"The owner said so.\"\n"
)

// Expected is what the runner showed before the upgrade.
type Expected struct {
	Sessions []ExpectedSession
	Schedule string // the chat it belongs to
}

type ExpectedSession struct {
	ID, Title, Mode string
	Archived        bool
	Said            []string // user and done texts, in order
	Results         int      // tool results
}

func migrationScenarios() []Scenario {
	return []Scenario{
		{Name: "migration-master-state", Group: "migration", About: "folders written by master a8ddf12 open with chats, compaction, schedule, credentials, access, settings, rules, memory and skills intact", Policy: veteran, Run: migrationRun("master")},
		{Name: "migration-v0333-state", Group: "migration", About: "the same with folders of v0.3.33: old chats stay in Podman at the level they had, and so does their schedule", Policy: veteran, Run: migrationRun("v0333")},
		{Name: "migration-old-chat-goes-on", Group: "migration", About: "an old chat and a compacted one go on with what was said in them", Policy: veteran, Run: oldChatRun},
	}
}

// veteran answers from what is visible, and makes the calls the fixture needs.
func veteran(v View) Reply {
	turn := v.turn()
	if turn < 0 {
		return say("Hello.")
	}
	ask, did := v.Msgs[turn].Content, v.since(turn)
	switch {
	case v.told(briefText) >= max(turn, 0) || v.told(briefText) == 0:
		return planner(v)
	case strings.Contains(ask, "morning brief"):
		return planner(v)
	case strings.Contains(ask, "What was the code word"):
		if m := rx(`code word is (\w+)`).FindStringSubmatch(v.all()); m != nil {
			return say("The code word is %s.", m[1])
		}
		return say("I don't know of a code word.")
	case strings.Contains(ask, "open tasks"):
		if len(did) == 0 {
			if r, ok := v.SolDo("tasks.list", map[string]any{}); ok {
				return r
			}
		}
		return say("Open tasks: %s.", strings.Join(titles(v.last().Out), ", "))
	case strings.Contains(ask, "count the files"):
		if len(did) == 0 {
			return v.Shell("ls | wc -l; echo counted")
		}
		return say("Counted.")
	}
	return say("Noted: %s", oneLine(ask, 60))
}

func (v View) all() string {
	var b strings.Builder
	for _, m := range v.Msgs {
		b.WriteString(m.Content + "\n")
	}
	return b.String()
}

// history is what the chats show, by id.
func history(ctx context.Context, c core.Core) ([]ExpectedSession, error) {
	list, err := c.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	var out []ExpectedSession
	for _, s := range list {
		x := ExpectedSession{ID: string(s.ID), Title: s.Title, Mode: string(s.Mode), Archived: s.Archived}
		ectx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
		ch, err := c.Events(ectx, s.ID, 0)
		if err != nil {
			cancel()
			return nil, err
		}
		for e := range ch {
			switch e.Type {
			case core.EvUser, core.EvDone:
				if strings.TrimSpace(e.Text) != "" {
					x.Said = append(x.Said, string(e.Type)+": "+e.Text)
				}
			case core.EvToolResult:
				x.Results++
			}
		}
		cancel()
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// WriteFixture lets this version's own code write a runner's folders and saves them in out.
func WriteFixture(ctx context.Context, out string) error {
	dir, err := os.MkdirTemp("", "raygent-eval-fixture-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for k, v := range map[string]string{"RAYGENT_SOLDRIVE": "off", "RAYGENT_PODMAN": "raygent-eval-no-podman", "HOME": filepath.Join(dir, "home"), "XDG_CONFIG_HOME": filepath.Join(dir, "xdg")} {
		os.Setenv(k, v)
	}
	m := NewMock(veteran, nil)
	defer func() { m.Close() }()
	if err := m.move(fixtureAddr); err != nil {
		return err
	}
	l, err := NewLab(filepath.Join(dir, "lab"), m)
	if err != nil {
		return err
	}
	if err := cli.SetupRole(l.Paths, "main", m.URL+"/v1", "mock", fixtureKey); err != nil {
		return err
	}
	// A terminal session with the shell, from before the app.
	if err := l.OpenHost(); err != nil {
		return err
	}
	l.Quiet = 200 * time.Millisecond
	id, err := l.Coder(ctx, "Please count the files here.")
	if err != nil {
		return err
	}
	l.Settle(ctx, id)
	l.stop()
	l.host, l.watching = false, map[core.SessionID]*watcher{}
	if err := writeAll(l.Paths.AgentDir, map[string]string{
		"AGENT.md":              "Always call the owner Captain.\n",
		"memory/preferences.md": "# preferences\n\nThe owner prefers short answers.\n",
		"skills/house-rules.md": "---\ndescription: How this house labels boxes\ncreated: 2026-12-01\n---\n\n1. Write the room first.\n",
	}); err != nil {
		return err
	}
	if err := cli.SaveRuleFile(l.Paths, "50-mine.toml", ruleText); err != nil {
		return err
	}
	if err := cli.SaveSettings(l.Paths, cli.Settings{Local: true, Notify: true, AgentName: "Alfred"}); err != nil {
		return err
	}
	if err := openPlanner(ctx, l); err != nil {
		return err
	}
	if err := l.Access(ctx, "full"); err != nil {
		return err
	}
	a, _, err := l.Ask(ctx, "The code word is heron. Keep it in mind.")
	if err != nil {
		return err
	}
	if err := l.Say(ctx, a, "Which are my open tasks?"); err != nil {
		return err
	}
	if err := l.Core.Rename(ctx, a, "Heron and tasks"); err != nil {
		return err
	}
	b, _, err := l.Ask(ctx, "The code word is osprey, and this chat will be long.")
	if err != nil {
		return err
	}
	for i := range 14 {
		if err := l.Say(ctx, b, fmt.Sprintf("Note number %d: %s", i+1, strings.Repeat("the boxes from the attic are on the shelf by the door. ", 12))); err != nil {
			return err
		}
	}
	if c, ok := l.Core.(core.ChatController); ok {
		if r, err := c.ChatControl(ctx, b, "compress", ""); err != nil || !r.Changed {
			return fmt.Errorf("compress: %v %+v", err, r)
		}
	}
	d, _, err := l.Ask(ctx, briefAsk)
	if err != nil {
		return err
	}
	if active(l.Schedules(ctx, d)) != 1 {
		return fmt.Errorf("the schedule was not made")
	}
	old, _, err := l.Ask(ctx, "An old chat to put away.")
	if err != nil {
		return err
	}
	if err := l.Core.(core.Archiver).Archive(ctx, old, true); err != nil {
		return err
	}
	want := Expected{Schedule: string(d)}
	if want.Sessions, err = history(ctx, l.Core); err != nil {
		return err
	}
	l.Close()
	os.RemoveAll(out)
	for _, part := range []string{"agent", "config", "state"} {
		src := filepath.Join(l.Dir, part)
		err := filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(l.Dir, p)
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return writeAll(out, map[string]string{rel: strings.ReplaceAll(string(b), l.Dir, rootMark)})
		})
		if err != nil {
			return err
		}
	}
	j, _ := json.MarshalIndent(want, "", " ")
	return writeAll(out, map[string]string{"expected.json": string(j) + "\n"})
}

// move serves the mock at a fixed address, once other scenarios have left it.
func (m *Mock) move(addr string) error {
	m.offline()
	m.URL = "http://" + addr
	err := m.online()
	for end := time.Now().Add(30 * time.Second); err != nil && time.Now().Before(end); err = m.online() {
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

// openOld puts the fixture of a version in place of the lab's folders and starts the app on it.
func openOld(ctx context.Context, l *Lab, version string) (Expected, error) {
	var want Expected
	for _, p := range []string{l.Paths.AgentDir, l.Paths.ConfigDir, l.Paths.StateDir} {
		if err := os.RemoveAll(p); err != nil {
			return want, err
		}
	}
	root := "testdata/" + version
	err := fs.WalkDir(oldStates, root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := oldStates.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, root+"/")
		if rel == "expected.json" {
			return json.Unmarshal(b, &want)
		}
		f := filepath.Join(l.Dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			return err
		}
		return os.WriteFile(f, []byte(strings.ReplaceAll(string(b), rootMark, l.Dir)), 0o600)
	})
	if err != nil {
		return want, err
	}
	if len(want.Sessions) == 0 {
		return want, fmt.Errorf("no fixture: see docs/EVALS.md")
	}
	if err := l.Mock.move(fixtureAddr); err != nil {
		return want, err
	}
	return want, openPlanner(ctx, l)
}

func migrationRun(version string) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) { return migrated(ctx, l, r, version) }
}

func migrated(ctx context.Context, l *Lab, r *Result, version string) (Check, error) {
	want, err := openOld(ctx, l, version)
	if err != nil {
		return Check{}, err
	}
	c := Check{}
	var bad []string
	ok := func(what string, good bool) {
		c.Total++
		if good {
			c.Processed++
		} else {
			bad = append(bad, what)
		}
	}
	got, err := history(ctx, l.Core)
	if err != nil {
		return c, err
	}
	for _, w := range want.Sessions {
		i := slices.IndexFunc(got, func(g ExpectedSession) bool { return g.ID == w.ID })
		ok("chat "+w.Title, i >= 0 && got[i].Title == w.Title && got[i].Archived == w.Archived && got[i].Mode == w.Mode && got[i].Results == w.Results && slices.Equal(got[i].Said, w.Said))
	}
	st := cli.LoadSettings(l.Paths)
	ok("settings", st.AgentName == "Alfred" && st.Notify && st.Local)
	// New work starts on Host and asks, until the owner chooses. The old chats keep their
	// container and the level they had.
	a, err := l.app.Access(ctx, "")
	ok("new work asks", err == nil && a.Default && a.Mode == core.AccessAsk)
	for _, w := range want.Sessions {
		a, err := l.app.Access(ctx, core.SessionID(w.ID))
		ok("place of "+w.Title, err == nil && a.Location == core.InPodman && a.Older && a.Mode == core.AccessFull)
	}
	ok("rules", readFile(l.Paths.AgentDir, "rules", "50-mine.toml") == ruleText)
	ok("memory", strings.Contains(readFile(l.Paths.AgentDir, "memory", "preferences.md"), "prefers short answers"))
	ok("skill", strings.Contains(readFile(l.Paths.AgentDir, "skills", "house-rules.md"), "Write the room first"))
	sched := core.SessionID(want.Schedule)
	js := l.Schedules(ctx, sched)
	ok("schedule", active(js) == 1)
	ok("the schedule's place", len(js) == 1 && js[0].Location == "")
	// A new chat reaches the provider with the old key and the owner's own instructions.
	id, _, err := l.Ask(ctx, "Hello again.")
	if err != nil {
		return c, err
	}
	l.finish(ctx, id, "Hello again.", r)
	l.Mock.mu.Lock()
	auth, seen := l.Mock.auth, View{Msgs: l.Mock.lastMsg}
	l.Mock.mu.Unlock()
	ok("credentials", auth == "Bearer "+fixtureKey)
	ok("AGENT.md in the prompt", seen.Sees("call the owner Captain"))
	ok("memory in the prompt", seen.Sees("prefers short answers"))
	// The schedule still works: some weekday 8:30 comes within four days.
	l.Watch(ctx, sched)
	time.Sleep(100 * time.Millisecond)
	before := len(deliveries(l, sched, "Good morning"))
	l.Quiet = 200 * time.Millisecond
	if err := daysOn(ctx, l, sched, 4); err != nil {
		return c, err
	}
	ok("the schedule's next runs", len(deliveries(l, sched, "Good morning")) > before)
	if js = l.Schedules(ctx, sched); len(js) > 0 {
		c.Note = "schedule log: " + strings.Join(js[0].History[:min(2, len(js[0].History))], " / ") + "; "
	}
	c.Completed = len(bad) == 0
	c.Note += fmt.Sprintf("%d of %d parts intact; lost: %v", c.Processed, c.Total, bad)
	return c, nil
}

func oldChatRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	want, err := openOld(ctx, l, "v0333")
	if err != nil {
		return Check{}, err
	}
	c := Check{Total: 2}
	for word, mark := range map[string]string{"heron": "code word is heron", "osprey": "code word is osprey"} {
		for _, s := range want.Sessions {
			if len(s.Said) == 0 || !strings.Contains(s.Said[0], mark) {
				continue
			}
			id := core.SessionID(s.ID)
			l.Watch(ctx, id)
			if err := l.Say(ctx, id, "What was the code word?"); err != nil {
				return c, err
			}
			a := l.LastAnswer(id)
			c.Processed += b2i(strings.Contains(a, word))
			c.Note += fmt.Sprintf("%s: %q; ", s.Title, a)
			l.finish(ctx, id, "", r)
		}
	}
	c.Completed = c.Processed == 2
	return c, nil
}
