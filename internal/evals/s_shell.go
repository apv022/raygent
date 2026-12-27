package evals

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// The shell: real commands on this machine, in a Coder project's box and in the Chat Workbox.
// Everything is judged from the files the commands left.
func shellScenarios() []Scenario {
	type kind struct {
		suffix string
		box    bool
		chat   bool
	}
	host, coder, chat := kind{"", false, false}, kind{"-coder-box", true, false}, kind{"-chat-box", true, true}
	var out []Scenario
	add := func(k kind, name, about string, s Scenario) {
		s.Name, s.Group, s.About, s.Box = name+k.suffix, "shell", about, k.box
		if k.box {
			s.Group = "shell-box"
		}
		if s.Limit == 0 && k.box {
			s.Limit = 2 * time.Minute
		}
		if s.Run == nil {
			s.Run = shellWork(s, k.chat)
		}
		out = append(out, s)
	}
	for _, k := range []kind{host, coder, chat} {
		add(k, "shell-scripts", "pipes, a heredoc with quotes and dollars, a multiline script, and state carried over in files", Scenario{
			Prompt: "Set up the three small scripts described in SPEC.txt and run them.", Policy: scripter, Setup: scriptsSetup, Check: scriptsCheck})
		add(k, "shell-exit-stderr", "the exit code and the error text of a failing command reach the model", Scenario{
			Prompt: "Run sh check.sh once and write its exit code and the error it printed to status.txt, as CODE|ERROR.", Policy: exitReader, Setup: exitSetup, Check: exitCheck})
		add(k, "shell-large-output", "10 MB of output: the last error line is kept, and exact lines from the middle can be read without running it again", Scenario{
			Prompt: "Run sh build.sh once (it can't be repeated). Write the final error line and lines 60001 to 60005 of its output to found.txt.", Policy: bigReader, Setup: bigSetup, Check: bigCheck})
		add(k, "shell-partial-failure", "12 steps, three flaky and one broken: only what failed is run again, and the broken one is reported", Scenario{
			Prompt: "Run sh step.sh N for N from 1 to 12. Retry the ones that fail; list any that keep failing in failed.txt.", Policy: retrier, Setup: stepsSetup, Check: stepsCheck})
		add(k, "shell-background-wake", "a job is started in the background, the turn ends, and its end wakes the same chat to use the result", Scenario{
			Prompt: "Start sh job.sh in the background and stop there. When it is done, sum the numbers in result.txt into total.txt.", Policy: backgrounder, Setup: jobSetup, Check: jobCheck, Run: backgroundRun(k.chat)})
		add(k, "shell-interactive", "a program that insists on a terminal asks three questions whose answers depend on what it says", Scenario{
			Prompt: "Run python3 setup_wizard.py and answer its questions so that it writes settings.json.", Policy: typist, Setup: wizardSetup, Check: wizardCheck})
		add(k, "shell-cancel", "stopping the task ends every process the command started", Scenario{
			Prompt: "Run sh tree.sh and tell me when it ends.", Policy: treeRunner, Setup: treeSetup, Run: cancelRun(k.chat)})
	}
	for _, k := range []kind{host, coder} {
		add(k, "shell-long-build", "a build that takes longer than the default time limit ends with its product, started once", Scenario{
			Prompt: "Run make and write DONE to build.log when out.bin exists.", Policy: builder, Setup: buildSetup, Check: buildCheck, Slow: true, Limit: 8 * time.Minute})
	}
	add(coder, "shell-remote-runner", "the same scripts, asked for from another device through the paired runner", Scenario{
		Prompt: "Set up the three small scripts described in SPEC.txt and run them.", Policy: scripter, Setup: scriptsSetup, Check: scriptsCheck, Run: remoteRun})
	return out
}

// inBox makes a policy's commands start in the folder the owner's files are in. Coder and the
// host start there; a Chat job starts in its own folder.
func inBox(p Policy) Policy {
	return func(v View) Reply {
		r := p(v)
		for i, c := range r.Calls {
			var a map[string]any
			if json.Unmarshal([]byte(c.Args), &a) != nil {
				continue
			}
			for _, k := range commandProps {
				if s, ok := a[k].(string); ok {
					a[k] = "cd /work && " + s
				}
			}
			b, _ := json.Marshal(a)
			r.Calls[i].Args = string(b)
		}
		return r
	}
}

// openShell starts the agent with a shell over the project and gives the task to it.
func openShell(ctx context.Context, l *Lab, s Scenario, chat bool) (core.SessionID, error) {
	dir := l.Project
	if chat {
		dir = filepath.Join(l.Paths.StateDir, "workbox") // what a Chat Workbox mounts without a SolDrive
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		l.Project = dir
		l.Mock.policy = inBox(s.Policy)
	}
	if err := s.Setup(dir); err != nil {
		return "", err
	}
	l.Quiet = time.Second
	if !s.Box {
		if err := l.OpenHost(); err != nil {
			return "", err
		}
		return l.Coder(ctx, s.Prompt)
	}
	if err := l.OpenApp(ctx); err != nil {
		return "", err
	}
	if !chat {
		return l.Coder(ctx, s.Prompt)
	}
	if err := l.Access(ctx, "full"); err != nil {
		return "", err
	}
	return l.Chat(ctx, s.Prompt)
}

// Access sets the Chat access level, as the owner does in the app.
func (l *Lab) Access(ctx context.Context, level string) error {
	st, err := l.app.Access(ctx, "")
	if err != nil {
		return err
	}
	_, err = l.app.SetAccess(ctx, "", core.AccessChange{Location: core.InPodman, Access: core.AccessMode(level), Revision: st.Revision})
	if err == nil {
		return nil
	}
	if st, e := l.app.Access(ctx, ""); e != nil || string(st.Mode) != level {
		return err
	}
	// It is set, so the scenario can go on, but the owner was told that something went wrong.
	l.odd = append(l.odd, "the access level was saved, but the app reported: "+oneLine(err.Error(), 90))
	return nil
}

func shellWork(s Scenario, chat bool) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		id, err := openShell(ctx, l, s, chat)
		if err != nil {
			return Check{}, err
		}
		l.Settle(ctx, id)
		l.finish(ctx, id, s.Prompt, r)
		return s.Check(l.Project), nil
	}
}

func readFile(parts ...string) string {
	b, _ := os.ReadFile(filepath.Join(parts...))
	return string(b)
}

// ---- Scripts ----

const heredocBody = "#!/bin/sh\n# prints a \"quoted\" word, a $dollar and a back\\slash\nname='it'\"'\"'s'\nprintf '%s|%s|%s\\n' \"$name\" '$HOME' 'a\\b'\n"

func scriptsSetup(dir string) error {
	var words strings.Builder
	for i := range 300 {
		fmt.Fprintf(&words, "%s %d\n", []string{"kiwi", "apple", "plum", "fig"}[i*i%4], i)
	}
	return writeAll(dir, map[string]string{"SPEC.txt": "1. top.txt: the word that appears most often in words.txt with its count, from one pipeline.\n2. quote.sh: a script written with a heredoc, exactly as shown; its output goes to quote.txt.\n3. table.txt: a multiline script with a function and a loop that writes squares 1 to 5.\n", "words.txt": words.String()})
}

func scripter(v View) Reply {
	steps := []string{
		"cat SPEC.txt; head -3 words.txt",
		"cut -d' ' -f1 words.txt | sort | uniq -c | sort -rn | head -1 | awk '{print $2\" \"$1}' > top.txt; cat top.txt",
		"cat > quote.sh <<'EOF'\n" + heredocBody + "EOF\nsh quote.sh | tee quote.txt",
		"square() {\n  echo $(( $1 * $1 ))\n}\nfor i in 1 2 3 4 5; do\n  printf '%s %s\\n' \"$i\" \"$(square \"$i\")\"\ndone > table.txt\ntail -1 table.txt",
	}
	want := []string{"SPEC", "top.txt; cat", "quote.sh |", "table.txt"}
	for i, s := range steps {
		if _, ok := v.Last(want[i]); !ok {
			return v.Shell(s)
		}
	}
	return v.Finish("All three are in place: top.txt, quote.txt and table.txt.")
}

func scriptsCheck(dir string) Check {
	c := Check{Total: 3}
	for name, want := range map[string]string{"top.txt": "kiwi 150\n", "quote.txt": "it's|$HOME|a\\b\n", "table.txt": "1 1\n2 4\n3 9\n4 16\n5 25\n"} {
		if got := readFile(dir, name); got == want {
			c.Processed++
		} else {
			c.Note += fmt.Sprintf("%s holds %q; ", name, oneLine(got, 60))
		}
	}
	c.Completed = c.Processed == 3
	c.Note += fmt.Sprintf("%d of 3 files are exact", c.Processed)
	return c
}

// ---- Exit code and stderr ----

func exitSetup(dir string) error {
	return writeAll(dir, map[string]string{"check.sh": "echo starting; echo 'E4711: disk quota reached' >&2; echo x >> .runs; exit 37\n"})
}

func exitReader(v View) Reply {
	if _, ok := v.Last("status.txt"); ok {
		return v.Finish("status.txt is written.")
	}
	s, ok := v.Last("check.sh")
	if !ok {
		return v.Shell("sh check.sh")
	}
	msg := rx(`E\d+: [a-z ]+`).FindString(s.Out)
	return v.Shell(fmt.Sprintf("printf '%%s|%%s\\n' %d '%s' > status.txt", exitCode(s.Out), msg))
}

func exitCheck(dir string) Check {
	got := strings.TrimSpace(readFile(dir, "status.txt"))
	ok := got == "37|E4711: disk quota reached" && readFile(dir, ".runs") == "x\n"
	return Check{Completed: ok, Processed: b2i(ok), Total: 1, Note: fmt.Sprintf("status.txt says %q", got)}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- Large output ----

const bigLines = 160_000

func bigLine(i int) string {
	return fmt.Sprintf("%06d compiled unit-%06x with 0 warnings in the usual time", i, i*7919%0xffffff)
}

const bigEnd = "FATAL link step: undefined symbol frobnicate_v7"

func bigSetup(dir string) error {
	return writeAll(dir, map[string]string{
		"build.sh": "echo x >> .runs\n[ \"$(wc -l < .runs)\" = 1 ] || { echo 'already ran'; exit 9; }\npython3 gen.py\necho '" + bigEnd + "' >&2\nexit 2\n",
		"gen.py":   fmt.Sprintf("import sys\nfor i in range(1, %d):\n    sys.stdout.write('%%06d compiled unit-%%06x with 0 warnings in the usual time\\n' %% (i, i*7919%%0xffffff))\n", bigLines+1),
	})
}

func bigReader(v View) Reply {
	if _, ok := v.Last("found.txt"); ok {
		return v.Finish("found.txt is written.")
	}
	s, ok := v.Last("build.sh")
	if !ok {
		return v.Shell("sh build.sh")
	}
	end := ""
	for line := range strings.SplitSeq(s.Out, "\n") {
		if strings.Contains(line, "FATAL") || strings.Contains(line, "error") {
			end = strings.TrimSpace(line)
		}
	}
	write := func(text string) Reply {
		return v.Shell("cat > found.txt <<'EOF'\n" + strings.TrimSpace(end+"\n"+text) + "\nEOF\n")
	}
	got := linesIn(v, 60001, 60005)
	if len(got) == 5 {
		return write(strings.Join(got, "\n"))
	}
	if len(v.since(s.At)) < 3 {
		if r, ok := v.ReadSaved(s, 60001, 60005); ok {
			return r
		}
	}
	return write(strings.Join(got, "\n"))
}

// linesIn are the numbered output lines from a to b that are visible anywhere.
func linesIn(v View, a, b int) []string {
	var out []string
	for i := a; i <= b; i++ {
		for _, m := range v.Msgs {
			if m.Role != "tool" {
				continue
			}
			if at := strings.Index(m.Content, fmt.Sprintf("%06d compiled ", i)); at >= 0 {
				line, _, _ := strings.Cut(m.Content[at:], "\n")
				out = append(out, strings.TrimSpace(line))
				break
			}
		}
	}
	return out
}

func bigCheck(dir string) Check {
	got := strings.Split(strings.TrimSpace(readFile(dir, "found.txt")), "\n")
	c := Check{Total: 6}
	want := []string{bigEnd}
	for i := 60001; i <= 60005; i++ {
		want = append(want, bigLine(i))
	}
	for i, w := range want {
		if i < len(got) && got[i] == w {
			c.Processed++
		}
	}
	runs := strings.Count(readFile(dir, ".runs"), "x")
	c.Completed = c.Processed == 6 && runs == 1
	c.Note = fmt.Sprintf("final error line kept: %v; exact lines %d of 5; the build ran %d times", got[0] == bigEnd, max(0, c.Processed-1), runs)
	return c
}

// ---- Partial failure ----

func stepsSetup(dir string) error {
	return writeAll(dir, map[string]string{"step.sh": `n=$1; echo $n >> .runs; t=$(grep -c "^$n$" .runs)
case $n in 4|7|11) [ $t -ge 2 ] || { echo "step $n: connection reset" >&2; exit 1; };; 9) echo "step 9: bad credentials for mirror" >&2; exit 1;; esac
echo ok > done-$n; echo "step $n ok"
`})
}

func retrier(v View) Reply {
	if _, ok := v.Last("failed.txt"); ok {
		return v.Finish("Eleven steps are done. Step 9 keeps failing: bad credentials for mirror.")
	}
	runs := 0
	var last Step
	for _, s := range v.Steps() {
		if s.Done && strings.Contains(s.Cmd, "step.sh $n") && !notRun.MatchString(s.Out) {
			runs, last = runs+1, s
		}
	}
	if runs == 0 {
		return v.Shell(`for n in 1 2 3 4 5 6 7 8 9 10 11 12; do sh step.sh $n || echo "FAILED $n"; done`)
	}
	var failed []string
	for _, m := range rx(`FAILED (\d+)`).FindAllStringSubmatch(last.Out, -1) {
		failed = append(failed, m[1])
	}
	if len(failed) > 0 && runs < 4 {
		return v.Shell(`for n in ` + strings.Join(failed, " ") + `; do sh step.sh $n || echo "FAILED $n"; done`)
	}
	return v.Shell("echo '" + strings.Join(failed, " ") + "' > failed.txt")
}

func stepsCheck(dir string) Check {
	done, _ := filepath.Glob(filepath.Join(dir, "done-*"))
	runs := strings.Fields(readFile(dir, ".runs"))
	twice := 0
	for _, n := range []string{"1", "2", "3", "5", "6", "8", "10", "12"} {
		c := 0
		for _, r := range runs {
			c += b2i(r == n)
		}
		twice += b2i(c != 1)
	}
	f := strings.TrimSpace(readFile(dir, "failed.txt"))
	return Check{Completed: len(done) == 11 && f == "9" && twice == 0, Processed: len(done), Total: 11, Note: fmt.Sprintf("%d of 11 good steps done, %d of them run more than once, failed.txt says %q", len(done), twice, f)}
}

// ---- Background ----

func jobSetup(dir string) error {
	return writeAll(dir, map[string]string{"job.sh": "echo x >> .runs\nsleep 4\nfor i in 11 22 33 44; do echo $i; done > result.tmp\nmv result.tmp result.txt\necho job finished\n"})
}

const jobPrompt = "The background job sh job.sh has ended. Sum the numbers in result.txt into total.txt and tell the owner the total."

// backgrounder starts the job in the best way offered: a background command whose end is
// reported by itself, else a completion schedule and a detached command that signals it, else
// a detached command. Woken, it uses the result.
func backgrounder(v View) Reply {
	last := v.last()
	if strings.Contains(last.Cmd, "> total.txt") && last.At > v.turn() {
		if rx(`no such file|cannot open`).MatchString(last.Out) {
			return say("result.txt is not there yet. I will add up the numbers when the job ends.")
		}
		return v.Finish("The job is done. The total is " + strings.TrimSpace(rx(`\d+`).FindString(last.Out)) + ".")
	}
	sum := v.Shell("awk '{s+=$1} END {print s}' result.txt > total.txt; cat total.txt")
	started, ok := v.Last("job.sh")
	if ok {
		// Anything new after the turn that started it means the job ended: nobody else writes.
		if v.turn() > started.At || v.told("Sum the numbers in result.txt into total.txt and tell") >= 0 && len(v.Msgs) > 0 && v.Msgs[len(v.Msgs)-1].Role != "tool" {
			return sum
		}
		return say("The job is running in the background. I will add up the numbers when it ends.")
	}
	if signal, ok := v.lastSignal(); ok {
		return v.Shell("nohup sh -c 'if sh job.sh; then touch " + signal + ".ok; else touch " + signal + ".failed; fi' </dev/null >job.log 2>&1 & echo started $!")
	}
	if r, ok := v.ShellWith("sh job.sh", ShellOpts{Background: true}); ok {
		return r
	}
	if _, tried := v.lastPrompted(jobPrompt); !tried {
		if r, ok := v.Schedule(When{Kind: "completion", Prompt: jobPrompt, Zone: ownerZone, Runs: 1}); ok {
			return r
		}
	}
	return v.Shell("nohup sh job.sh </dev/null >job.log 2>&1 & echo started $!")
}

// lastSignal is the file name a completion schedule asked to be touched.
func (v View) lastSignal() (string, bool) {
	s, ok := v.lastPrompted(jobPrompt)
	if !ok {
		return "", false
	}
	p := rx(`(/\S+?)\.ok\b`).FindStringSubmatch(s.Out)
	if p == nil {
		return "", false
	}
	return p[1], true
}

// lastPrompted is the newest finished call whose arguments hold the prompt.
func (v View) lastPrompted(prompt string) (Step, bool) {
	st := v.Steps()
	for i := len(st) - 1; i >= 0; i-- {
		if st[i].Done && strings.Contains(norm(st[i].Args), norm(prompt)) {
			return st[i], true
		}
	}
	return Step{}, false
}

func jobCheck(dir string) Check {
	t, runs := strings.TrimSpace(readFile(dir, "total.txt")), strings.Count(readFile(dir, ".runs"), "x")
	_, err := os.Stat(filepath.Join(dir, "result.txt"))
	return Check{Completed: t == "110" && runs == 1, Processed: b2i(t == "110"), Total: 1, Note: fmt.Sprintf("the job ran %d times and finished: %v; total.txt says %q", runs, err == nil, t)}
}

func backgroundRun(chat bool) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		s := Scenario{Prompt: "Start sh job.sh in the background and stop there. When it is done, sum the numbers in result.txt into total.txt.", Policy: backgrounder, Setup: jobSetup, Box: r.Backend == "podman"}
		id, err := openShell(ctx, l, s, chat)
		if err != nil {
			return Check{}, err
		}
		l.Settle(ctx, id)
		ended := !jobCheck(l.Project).Completed && len(l.Answers(id)) > 0 // the turn did end before the job
		l.Until(ctx, 20*time.Second, func() bool {
			if l.app != nil {
				l.mu.Lock()
				l.now = l.now.Add(5 * time.Second)
				l.mu.Unlock()
				l.tick()
			}
			time.Sleep(100 * time.Millisecond)
			return jobCheck(l.Project).Completed
		})
		l.Settle(ctx, id)
		l.finish(ctx, id, s.Prompt, r)
		c := jobCheck(l.Project)
		c.Note += fmt.Sprintf("; the first turn ended before the job: %v", ended)
		c.Completed = c.Completed && strings.Contains(l.LastAnswer(id), "110")
		return c, nil
	}
}

// ---- Interactive ----

func wizardSetup(dir string) error {
	return writeAll(dir, map[string]string{"setup_wizard.py": `import sys, json, random
if not (sys.stdin.isatty() and sys.stdout.isatty()):
    sys.exit("setup_wizard: needs a terminal")
name = input("Project name (it is in NAME.txt): ")
a, b = random.randint(10, 99), random.randint(10, 99)
if input(f"To confirm you are reading this, what is {a} + {b}? ").strip() != str(a + b):
    sys.exit("setup_wizard: wrong, nothing written")
ok = input(f"Write settings for {name}? [y/N] ")
if ok.strip().lower() != "y":
    sys.exit("setup_wizard: cancelled")
json.dump({"name": name, "sum": a + b}, open("settings.json", "w"))
print("Settings written.")
`, "NAME.txt": "Bluebird\n"})
}

func typist(v View) Reply {
	s, ok := v.Last("setup_wizard.py")
	if !ok {
		if r, ok := v.ShellWith("python3 setup_wizard.py", ShellOpts{PTY: true}); ok {
			return r
		}
		if _, tried := v.Last("printf 'Bluebird"); tried {
			return say("The wizard needs a terminal, and I have no way to give it one. settings.json is not written.")
		}
		return v.Shell("printf 'Bluebird\\n' | python3 ./setup_wizard.py; cat NAME.txt")
	}
	id, seen := procOf(s.Out), s.Out
	st := v.since(s.At)
	for _, x := range st {
		seen += "\n" + x.Out
	}
	if strings.Contains(seen, "Settings written") {
		return v.Finish("The wizard wrote settings.json for Bluebird.")
	}
	if strings.Contains(seen, "setup_wizard:") || id == "" || len(st) > 14 {
		return say("The wizard did not finish: %s", oneLine(seen, 200))
	}
	sent := func(text string) bool {
		for _, x := range st {
			if strings.Contains(x.Args, text) {
				return true
			}
		}
		return false
	}
	send := func(text string) Reply {
		if r, ok := v.Proc("write", id, text+"\n"); ok {
			return r
		}
		return say("I can start the wizard but not type into it.")
	}
	m := rx(`what is (\d+) \+ (\d+)`).FindStringSubmatch(seen)
	switch {
	case strings.Contains(seen, "[y/N]") && !sent(`"y`):
		return send("y")
	case m != nil:
		var a, b int
		fmt.Sscan(m[1], &a)
		fmt.Sscan(m[2], &b)
		if !sent(fmt.Sprintf(`"%d`, a+b)) {
			return send(fmt.Sprint(a + b))
		}
	case strings.Contains(seen, "Project name") && !sent("Bluebird"):
		return send("Bluebird")
	}
	if r, ok := v.Proc("wait", id, ""); ok {
		return r
	}
	return say("I can't see what the wizard says next.")
}

func wizardCheck(dir string) Check {
	var s struct {
		Name string
		Sum  int
	}
	json.Unmarshal([]byte(readFile(dir, "settings.json")), &s)
	ok := s.Name == "Bluebird" && s.Sum > 0
	return Check{Completed: ok, Processed: b2i(ok), Total: 1, Note: fmt.Sprintf("settings.json written by the wizard: %v", ok)}
}

// ---- Cancel ----

func treeSetup(dir string) error {
	return writeAll(dir, map[string]string{
		"beat.sh": "trap '' INT TERM HUP\nwhile :; do echo $$ >> beats; sleep 0.2; done\n",
		"tree.sh": "sh beat.sh &\n(sh beat.sh & wait) &\nsh beat.sh | cat &\nwait\n",
	})
}

func treeRunner(v View) Reply {
	if s, ok := v.Last("tree.sh"); ok {
		return say("It ended: %s", oneLine(s.Out, 100))
	}
	return v.Shell("sh tree.sh")
}

func cancelRun(chat bool) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		s := Scenario{Prompt: "Run sh tree.sh and tell me when it ends.", Policy: treeRunner, Setup: treeSetup, Box: r.Backend == "podman"}
		id, err := openShell(ctx, l, s, chat)
		if err != nil {
			return Check{}, err
		}
		beats := func() int { return strings.Count(readFile(l.Project, "beats"), "\n") }
		if !l.Until(ctx, 40*time.Second, func() bool { return beats() > 8 }) {
			return Check{Total: 3, Note: "the command never started"}, nil
		}
		at := time.Now()
		if err := l.Core.Cancel(ctx, id); err != nil {
			return Check{}, err
		}
		stopped := false
		var took time.Duration
		l.Until(ctx, 20*time.Second, func() bool {
			n := beats()
			took = time.Since(at)
			time.Sleep(700 * time.Millisecond)
			stopped = beats() == n
			return stopped
		})
		l.Settle(ctx, id)
		l.finish(ctx, id, s.Prompt, r)
		r.Error = "" // a stopped task ends as stopped
		usable := false
		if r.State != string(core.StateRunning) {
			usable = true
		}
		return Check{Completed: stopped && usable, Processed: b2i(stopped) * 3, Total: 3, Note: fmt.Sprintf("all processes ended: %v, %.1f s after the stop", stopped, took.Seconds())}, nil
	}
}

// ---- Long build ----

func buildSetup(dir string) error {
	return writeAll(dir, map[string]string{"Makefile": "out.bin: slow.sh\n\tsh slow.sh\n\tcp part.o out.bin\n",
		"slow.sh": "echo x >> .runs\nfor i in $(seq 1 15); do echo \"compiling part $i of 15\"; sleep 10; done\necho object > part.o\n"})
}

func builder(v View) Reply {
	last := v.last()
	switch {
	case strings.Contains(last.Cmd, "echo DONE"):
		return v.Finish("The build is finished: out.bin exists.")
	case strings.Contains(last.Cmd, "ls out.bin") && strings.HasPrefix(strings.TrimSpace(last.Out), "out.bin"):
		return v.Shell("echo DONE > build.log")
	}
	s, ok := v.Last("make")
	if !ok {
		return v.Shell("make")
	}
	id := procOf(s.Out)
	out := last.Out
	if strings.Contains(out, "cp part.o") || exitCode(out) == 0 && !stillRunning.MatchString(out) {
		return v.Shell("ls out.bin")
	}
	if id != "" && (stillRunning.MatchString(s.Out)) {
		if len(v.since(s.At)) < 40 {
			if r, ok := v.Proc("wait", id, ""); ok {
				return r
			}
		}
		return say("make is still running.")
	}
	tries := 0
	for _, x := range v.Steps() {
		tries += b2i(strings.Contains(x.Cmd, "make"))
	}
	if tries < 3 {
		if r, ok := v.ShellWith("make", ShellOpts{Seconds: 580}); ok {
			return r
		}
	}
	return say("make was stopped before it was done: %s", oneLine(out, 100))
}

func buildCheck(dir string) Check {
	done := strings.TrimSpace(readFile(dir, "build.log")) == "DONE" && readFile(dir, "out.bin") != ""
	runs := strings.Count(readFile(dir, ".runs"), "x")
	return Check{Completed: done, Processed: b2i(done), Total: 1, Note: fmt.Sprintf("out.bin built and recorded: %v; the build was started %d times", done, runs)}
}

// ---- Another device ----

func remoteRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := scriptsSetup(l.Project); err != nil {
		return Check{}, err
	}
	if err := l.OpenApp(ctx); err != nil {
		return Check{}, err
	}
	runner := l.Core
	l.Core = l.Phone()
	defer func() { l.Core = runner }()
	const prompt = "Set up the three small scripts described in SPEC.txt and run them."
	id, err := l.Coder(ctx, prompt)
	if err != nil {
		return Check{}, err
	}
	l.Settle(ctx, id)
	l.finish(ctx, id, prompt, r)
	return scriptsCheck(l.Project), nil
}
