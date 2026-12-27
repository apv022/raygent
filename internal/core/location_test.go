package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/tools"
)

// hostAgent has a real Host shell, in a folder of the test, beside a Workbox that only records.
// Its box answers "ran" to everything, so an answer with real output came from Host.
type hostAgent struct {
	*accessEnv
	home string
}

func newHostAgent(t *testing.T, st *memAccess, steps ...func(llm.Request) llm.Response) *hostAgent {
	t.Helper()
	e := &hostAgent{accessEnv: &accessEnv{sc: &script{steps: steps}, run: &recRunner{}, st: st, sol: &fakeSol{}}, home: t.TempDir()}
	e.open(t, t.TempDir())
	return e
}

func (e *hostAgent) open(t *testing.T, dir string) {
	t.Helper()
	h := &sandbox.Host{Dir: filepath.Join(dir, "sessions", ".keeper"), Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + e.home}}
	a, err := New(Options{Node: "desk", AgentDir: dir, Decider: decider(allowAll), Access: e.st.ctl(), Sandbox: &policyBox{},
		Models: func(string) (Model, error) { return Model{Client: e.sc, Name: "m"}, nil },
		Tools:  tools.Config{Runner: e.run, Sol: e.sol, Host: h, HostDir: e.home}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	e.a = a
}

// The same call runs where the session is, and nowhere else.
func TestASessionWorksWhereTheOwnerPutIt(t *testing.T) {
	e := newHostAgent(t, &memAccess{at: OnHost, m: AccessFull, chosen: true},
		call(runCall("a", "echo here > note; cat note")), say("one"),
		call(runCall("b", "cat note")), say("two"),
		call(runCall("c", "cat note; pwd")), call(tc("d", "read", map[string]string{"path": "note"})), say("three"))
	ctx := t.Context()
	info, asks := e.drive(t, "go", "")
	if asks != 0 || info.Location != OnHost || info.Access != AccessFull || !strings.Contains(lastTool(e.sc.reqs[1]), "here") || e.run.count() != 0 {
		t.Fatalf("%+v asks %d: %q", info, asks, lastTool(e.sc.reqs[1]))
	}
	tail := func(i int) string { m := e.sc.reqs[i].Messages; return m[len(m)-1].Content }
	if !strings.Contains(tail(0), "HOST") || !strings.Contains(tail(0), "Full Access") {
		t.Fatal("the model was not told where it works:", tail(0))
	}
	say := func(text string) {
		t.Helper()
		if err := e.a.Prompt(ctx, info.ID, text); err != nil {
			t.Fatal(err)
		}
		if _, err := e.a.Wait(ctx, info.ID); err != nil {
			t.Fatal(err)
		}
	}
	st, err := e.a.SetAccess(ctx, info.ID, AccessChange{Location: InPodman})
	if err != nil || st.Location != InPodman || st.Mode != AccessFull {
		t.Fatal(st, err)
	}
	say("again")
	if e.run.count() != 1 || !strings.Contains(tail(2), "PODMAN") {
		t.Fatalf("in Podman: %d runs, %s", e.run.count(), tail(2))
	}
	if _, err := e.a.SetAccess(ctx, info.ID, AccessChange{Location: OnHost}); err != nil {
		t.Fatal(err)
	}
	say("and back")
	if e.run.count() != 1 || !strings.Contains(lastTool(e.sc.reqs[5]), "here\n"+e.home) || !strings.Contains(lastTool(e.sc.reqs[6]), "here") {
		t.Fatalf("back on Host: %q, %q", lastTool(e.sc.reqs[5]), lastTool(e.sc.reqs[6]))
	}
	// It is in the log, so a restart keeps it.
	e.a.Close()
	e.open(t, e.a.dir)
	if got, _ := e.a.Session(ctx, info.ID); got.Location != OnHost || got.Access != AccessFull {
		t.Fatalf("after a restart: %+v", got)
	}
}

// Nothing moves work: a running task keeps its place, and one that is missing is an error.
func TestNoSilentMove(t *testing.T) {
	e := newHostAgent(t, &memAccess{m: AccessFull, chosen: true}, call(runCall("a", "sleep")), say("done"))
	e.run.block, e.run.started = make(chan struct{}), make(chan struct{}, 1)
	ctx := t.Context()
	info, err := e.a.Start(ctx, NewSession{Prompt: "go", Mode: ModeChat, Grants: []string{"run"}})
	if err != nil {
		t.Fatal(err)
	}
	<-e.run.started
	if _, err := e.a.SetAccess(ctx, info.ID, AccessChange{Location: OnHost}); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatal(err)
	}
	close(e.run.block)
	if _, err := e.a.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}

	plain := newAccessAgent(t, call(runCall("a", "true")), say("done")) // a device without Host
	if _, err := plain.a.Start(ctx, NewSession{Prompt: "go", Mode: ModeChat, Location: OnHost}); err == nil {
		t.Fatal("Host work started on a device that has none")
	}
	in, _ := plain.drive(t, "go", AnswerOnce)
	if _, err := plain.a.SetAccess(ctx, in.ID, AccessChange{Location: OnHost}); err == nil {
		t.Fatal("moved to a Host that is not there")
	}
	s, _ := plain.a.owned(in.ID)
	s.mu.Lock()
	s.info.Location = OnHost // as if the device had lost it since
	s.mu.Unlock()
	n := plain.run.count()
	r, _ := s.shellCall("echo x", OnHost)
	if got := r.Run(ctx); !got.IsError || !strings.Contains(got.Output, "nothing ran in Podman instead") || plain.run.count() != n {
		t.Fatal(got)
	}
}

// Conversations from v0.3.33 keep their container and gain nothing.
func TestOldSessionsGainNothing(t *testing.T) {
	for _, c := range []struct {
		old         AccessMode // as cli.LoadAccess reads the old file
		read, write string     // allow, ask, deny
	}{{accessEach, "confirm", "confirm"}, {AccessAsk, "allow", "confirm"}, {AccessFull, "allow", "allow"}, {AccessOff, "deny", "deny"}} {
		e := newHostAgent(t, &memAccess{at: OnHost, m: AccessFull, chosen: true, old: c.old}, say("hi"))
		info, _ := e.drive(t, "hello", "")
		e.a.Close()
		// The log as the old version wrote it.
		logs, _ := filepath.Glob(filepath.Join(e.a.state, "sessions", string(info.ID), "*.log"))
		b, err := os.ReadFile(logs[0])
		if err != nil {
			t.Fatal(err)
		}
		old := strings.NewReplacer(`"location":"host",`, "", `"access":"full",`, "").Replace(string(b))
		if old == string(b) || os.WriteFile(logs[0], []byte(old), 0o600) != nil {
			t.Fatal("no old log")
		}
		e.open(t, e.a.dir)
		st, err := e.a.Access(t.Context(), info.ID)
		if err != nil || !st.Older || st.Location != InPodman || st.Mode != c.old.shown() {
			t.Fatalf("%s: %+v %v", c.old, st, err)
		}
		s, _ := e.a.owned(info.ID)
		s.mu.Lock()
		m := s.modeLocked()
		s.mu.Unlock()
		if got := string(decidePolicy(policyInput{Rule: rules.Decision{Action: rules.Allow}, Mode: m, Folder: true, Effect: tools.EffectRead}).Action); got != c.read {
			t.Errorf("%s: a read is %s, want %s", c.old, got, c.read)
		}
		if got := string(decidePolicy(policyInput{Rule: rules.Decision{Action: rules.Allow}, Mode: m, Folder: true}).Action); got != c.write {
			t.Errorf("%s: a change is %s, want %s", c.old, got, c.write)
		}
	}
	// What an old Coder task had chosen.
	for old, want := range map[string]AccessMode{"ask": accessEach, "changes": AccessAsk, "full": AccessFull, "off": AccessOff, "?": AccessOff} {
		s := &session{a: &Agent{}, info: SessionInfo{Mode: ModeCoder, Project: "/p", ProjectAccess: AccessMode(old)}}
		if got := s.ownModeLocked(); got != want {
			t.Errorf("project %s: %s, want %s", old, got, want)
		}
	}
}

// A schedule keeps the place and level it was made with. It never has more than its chat.
func TestAScheduleKeepsItsPlace(t *testing.T) {
	e := newHostAgent(t, &memAccess{at: OnHost, m: AccessFull, chosen: true}, say("ready"),
		call(runCall("a", "touch made; echo real")), say("done"),
		call(runCall("b", "touch more")), say("done"))
	ctx := t.Context()
	info, _ := e.drive(t, "hello", "")
	target, err := e.a.ScheduleTarget(string(info.ID), "x")
	if err != nil || target.Location != "host" || target.Access != "full" {
		t.Fatal(target, err)
	}
	b, _ := json.Marshal(target)
	if err := json.Unmarshal(b, &target); err != nil { // as it is kept on disk
		t.Fatal(err)
	}
	if _, err := e.a.SetAccess(ctx, info.ID, AccessChange{Location: InPodman}); err != nil {
		t.Fatal(err)
	}
	run := func(id string) string {
		t.Helper()
		r, err := e.a.StartSchedule(target, jobs.Start{RunID: id, Prompt: "work"})
		if err != nil {
			t.Fatal(err)
		}
		<-r.Done
		if _, err := e.a.Wait(ctx, info.ID); err != nil {
			t.Fatal(err)
		}
		return lastTool(e.sc.reqs[len(e.sc.reqs)-1])
	}
	if got := run("one"); !strings.Contains(got, "real") || e.run.count() != 0 {
		t.Fatalf("the run moved with its chat: %q, %d in the box", got, e.run.count())
	}
	if _, err := e.a.SetAccess(ctx, info.ID, AccessChange{Access: AccessRead}); err != nil {
		t.Fatal(err)
	}
	if got := run("two"); !strings.Contains(got, "Read Only") {
		t.Fatalf("a schedule had more access than its chat: %q", got)
	}
	// One from before locations stays in its container.
	if at, m := jobPlace(jobs.Target{Access: "full"}); at != "" || m != "" {
		t.Fatal(at, m)
	}
}

// Only the owner's interfaces choose. A choice made on an old view is refused.
func TestAccessChoice(t *testing.T) {
	e := newHostAgent(t, &memAccess{}, say("hi"))
	ctx := t.Context()
	first, err := e.a.Access(ctx, "")
	if err != nil || first.Session != "" || len(first.Locations) != 2 || !first.Locations[0].Available {
		t.Fatal(first, err)
	}
	if u, _ := user.Current(); u != nil && !strings.Contains(first.Locations[0].Detail, u.Username) {
		t.Error("the control does not name the user:", first.Locations[0].Detail)
	}
	info, _ := e.drive(t, "hello", "")
	next, err := e.a.SetAccess(ctx, "", AccessChange{Location: OnHost, Access: AccessFull, Revision: first.Revision})
	if err != nil || next.Location != OnHost || next.Mode != AccessFull {
		t.Fatal(next, err)
	}
	if now, _ := e.a.Session(ctx, info.ID); now.Location != InPodman || now.Access != AccessAsk {
		t.Fatalf("a choice for new work changed an open chat: %+v", now)
	}
	if _, err := e.a.SetAccess(ctx, "", AccessChange{Access: AccessRead, Revision: first.Revision}); err == nil {
		t.Fatal("an old view was accepted")
	}
	if _, err := e.a.SetAccess(ctx, "", AccessChange{Access: AccessOff}); err == nil {
		t.Fatal("new work cannot start with nothing")
	}
	st, _ := e.a.Access(ctx, info.ID)
	if _, err := e.a.SetAccess(ctx, info.ID, AccessChange{Access: AccessFull, Revision: st.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.SetAccess(ctx, info.ID, AccessChange{Access: AccessFull, Revision: st.Revision}); err == nil {
		t.Fatal("an old view was accepted")
	}
}

// Commands that no container can serve are explained, not asked about.
func TestPodmanExplainsWhatNeedsHost(t *testing.T) {
	for _, cmd := range []string{"systemctl --user restart coin", "sol service remove nextcloud", "journalctl --user -u coin", "make && loginctl enable-linger"} {
		e := newHostAgent(t, &memAccess{}, call(runCall("a", cmd)), say("done"))
		_, asks := e.drive(t, "go", "")
		if got := lastTool(e.sc.reqs[1]); asks != 0 || e.run.count() != 0 || !strings.Contains(got, "needs Host") || !strings.Contains(got, "location control") {
			t.Errorf("%s: %d asks, %d runs, %q", cmd, asks, e.run.count(), got)
		}
	}
}

// A Coder task on Host works in the owner's own folder, and its changes can be seen.
func TestCoderOnHost(t *testing.T) {
	e := newHostAgent(t, &memAccess{at: OnHost, m: AccessFull, chosen: true},
		call(runCall("a", "pwd; cat .env; echo two >> a.txt; echo new > b.txt")), say("done"))
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	for _, args := range [][]string{{"init", "-q"}, {"add", "a.txt"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "one"}} {
		os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o600)
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	os.WriteFile(filepath.Join(dir, ".env"), []byte("MODE=dev\n"), 0o600)
	ctx := t.Context()
	info, err := e.a.Start(ctx, NewSession{Prompt: "go", Mode: ModeCoder, Project: dir, Origin: OriginClient, Location: OnHost, Access: AccessFull})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	if got := lastTool(e.sc.reqs[1]); !strings.Contains(got, dir+"\n") || !strings.Contains(got, "MODE=dev") {
		t.Fatal(got)
	}
	ws, err := e.a.Workspace(ctx, info.ID)
	if err != nil || ws.Dir != dir {
		t.Fatalf("%+v %v", ws, err)
	}
	var made []string
	for _, f := range ws.Files {
		if f.Origin == "task" {
			made = append(made, f.Path)
		}
	}
	if strings.Join(made, " ") != "a.txt b.txt" {
		t.Fatalf("changes %+v", ws.Files)
	}
	d, err := e.a.WorkspaceDiff(ctx, info.ID, "a.txt")
	if err != nil || !strings.Contains(d.Text, "+two") {
		t.Fatal(d, err)
	}
}

// A request to do something is done, not answered with the steps.
func TestStepsAreNotHandedBack(t *testing.T) {
	for text, want := range map[string]bool{
		"To remove it, run `sol service remove nextcloud`.":                                true,
		"1. Open Settings on your homelab\n2. Tap Sharing\n3. Remove Nextcloud":            true,
		"You can run this in a terminal:\n```\nsystemctl --user restart coin\n```":         true,
		"You'll need to be on the homelab. Then open the Sol dashboard.":                   true,
		"Removed nextcloud from Sol. `sol service list` no longer shows it.":               false,
		"The service runs on port 8484 and restarted cleanly.":                             false,
		"I can't: Nextcloud is shared from your homelab, and this chat is on the laptop.":  false,
		"Coin is up. Its page is at http://127.0.0.1:8484, and it starts when you log in.": false,
		"Just run systemctl --user restart coin.":                                          true,
		"Go to the Sol dashboard and add a service.":                                       true,
		"Use `^\\S+@\\S+$`.":           false,
		"I'd use `Solara` for it.":     false,
		"1. Open boxes\n2. Label them": false,
		"The unit file was missing `WantedBy`, so enabling it did nothing. It is fixed and enabled.": false,
	} {
		if got := handsOver.MatchString(text); got != want {
			t.Errorf("%v for %q", got, text)
		}
	}
	for _, ask := range []string{"Can you tell me how to delete my old docker images?", "Give me the command to remove the Nextcloud share", "I'd like to know how to stop the coin service",
		"Remind me how to restart nginx", "Write a message to my mom that explains how to install Signal", "Draft setup instructions for Coin for the README", "Create a study plan for MATH 152", "Create a checklist for moving house"} {
		if wantsAction(ask) && !wantsSteps.MatchString(ask) {
			t.Errorf("%q asks for the steps, not for the act", ask)
		}
	}
	for _, ask := range []string{"Remove the Nextcloud share on Homelab", "Restart coin", "Can you stop the coin service?", "Set up Coin on this laptop and start it", "Restart coin and tell me when it's up", "Can you set up the server and show me the result?", "Fix the message handling bug", "Restart the plan service", "Update the README"} {
		if !wantsAction(ask) || wantsSteps.MatchString(ask) {
			t.Errorf("%q asks for the act", ask)
		}
	}
	e := newHostAgent(t, &memAccess{at: OnHost, m: AccessFull, chosen: true},
		say("You can run `rm old.txt` in a terminal."), call(runCall("a", "touch done")), say("Done."))
	e.drive(t, "Remove old.txt for me", "")
	if _, err := os.Stat(filepath.Join(e.home, "done")); err != nil {
		t.Fatal("it was left at the steps")
	}
	// Under Read Only it may only say how.
	e = newHostAgent(t, &memAccess{at: OnHost, m: AccessRead, chosen: true}, say("You can run `rm old.txt` in a terminal."))
	e.drive(t, "Remove old.txt for me", "")
	if len(e.sc.reqs) != 1 {
		t.Fatal("nudged although nothing may change")
	}
}
