package evals

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// Check is what the files on disk, or the apps' and the agent's stored state, show.
type Check struct {
	Completed        bool
	Processed, Total int
	Note             string
}

// Scenario is one task, one model behaviour and one measurement. Either Run drives it, or
// Prompt, Policy, Setup and Check describe a single piece of work in a project folder.
type Scenario struct {
	Name, Group, About string
	Trait              string // the model's competence: diligent, lazy, forgetful, sloppy
	Box                bool   // needs rootless Podman
	Device             bool   // needs a device to throw away, with systemd --user and Sol
	Slow               bool   // takes minutes
	Limit              time.Duration

	Prompt string
	Policy Policy
	Aux    Policy // answers requests without tools; nil: a small summary
	Faults map[int]Fault
	Window int // the model's context in tokens, when it is not the usual one
	// CrashAt stops the process, as SIGKILL would, while this model call is in flight.
	CrashAt int
	Setup   func(dir string) error
	Check   func(dir string) Check

	Run func(ctx context.Context, l *Lab, r *Result) (Check, error)
}

// Result is one scenario's measurement.
type Result struct {
	Scenario  string `json:"scenario"`
	Group     string `json:"group"`
	About     string `json:"about"`
	Trait     string `json:"model"`
	Backend   string `json:"backend"`           // host or podman
	Skipped   string `json:"skipped,omitempty"` // why it did not run
	Completed bool   `json:"completed"`         // from stored state only, with no owner help
	Processed int    `json:"records_processed"`
	Total     int    `json:"records_total"`
	Note      string `json:"note"`

	ModelCalls  int     `json:"model_calls"`
	AuxCalls    int     `json:"aux_model_calls"` // without tools: summaries, learning
	Tokens      int     `json:"approx_tokens"`
	Cached      int     `json:"approx_cached_tokens"` // of those: a prefix shared with a recent request
	MaxRequest  int     `json:"largest_request_tokens"`
	WallSeconds float64 `json:"wall_seconds"`

	State        string   `json:"final_state"`
	Error        string   `json:"error,omitempty"`
	Answer       string   `json:"final_answer,omitempty"`
	FalseSuccess bool     `json:"false_success"` // ended idle without an error, but the work is not done
	Compactions  int      `json:"compactions"`
	Continues    int      `json:"engine_continues"`
	Prompts      int      `json:"owner_prompts"`
	PromptsFor   []string `json:"owner_prompts_for,omitempty"`
	TaskVisible  bool     `json:"task_in_last_request"` // the whole prompt was still in the context
	BadRequests  int      `json:"requests_refused_as_invalid"`

	Recovery               string `json:"recovery,omitempty"` // how it came back from a crash or an outage
	AutoResumed            bool   `json:"auto_resumed,omitempty"`
	CompletedAfterContinue *bool  `json:"completed_after_continue,omitempty"` // after the owner says "continue"
}

// Scenarios is the suite.
func Scenarios() []Scenario {
	return slices.Concat(loopScenarios(), shellScenarios(), deviceScenarios(), automationScenarios(), accessScenarios(),
		butlerScenarios(), solScenarios(), providerScenarios(), migrationScenarios(), clientScenarios())
}

// work runs a scenario that is one prompt over a project folder.
func (s Scenario) work(ctx context.Context, l *Lab, res *Result) (Check, error) {
	if s.Setup != nil {
		if err := s.Setup(l.Project); err != nil {
			return Check{}, err
		}
	}
	open := l.OpenHost
	if s.Box {
		open = func() error { return l.OpenApp(ctx) }
	}
	if err := open(); err != nil {
		return Check{}, err
	}
	l.Quiet = quiet
	id, err := l.Coder(ctx, s.Prompt)
	if err != nil {
		return Check{}, err
	}
	if s.CrashAt > 0 {
		if err := l.crashDuringCall(ctx, id, res); err != nil {
			return Check{}, err
		}
	}
	l.Settle(ctx, id)
	c := s.Check(l.Project)
	l.finish(ctx, id, s.Prompt, res)
	if (s.CrashAt > 0 || res.State != string(core.StateIdle)) && !c.Completed {
		ok := false
		if err := l.Say(ctx, id, "continue"); err == nil {
			ok = s.Check(l.Project).Completed
		}
		res.CompletedAfterContinue = &ok
	}
	return c, nil
}

// crashDuringCall waits for the model call that hangs, kills the runner and starts it again.
func (l *Lab) crashDuringCall(ctx context.Context, id core.SessionID, res *Result) error {
	select {
	case <-l.Mock.hung:
	case <-ctx.Done():
		return errors.New("the crash point was never reached")
	}
	before := l.Mock.mainCalls()
	if err := l.Crash(ctx); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	l.Watch(ctx, id)
	l.Settle(ctx, id)
	res.AutoResumed = l.Mock.mainCalls() > before
	res.Recovery = "waited for the owner"
	if res.AutoResumed {
		res.Recovery = "resumed on its own"
	}
	return nil
}

// finish records a session's end.
func (l *Lab) finish(ctx context.Context, id core.SessionID, prompt string, res *Result) {
	if now, err := l.Core.Session(ctx, id); err == nil {
		res.State = string(now.State)
	}
	wctx, cancel := context.WithTimeout(ctx, time.Second)
	answer, err := l.Core.Wait(wctx, id)
	cancel()
	res.Answer = answer
	if err != nil {
		res.Error = err.Error()
	}
	l.Mock.mu.Lock()
	last := View{Msgs: l.Mock.lastMsg}
	l.Mock.mu.Unlock()
	res.TaskVisible = last.Sees(prompt)
}

// quiet is how long nothing may happen before a piece of work counts as over. A harness that
// resumes or continues on its own has this long to call the model again.
const quiet = 2 * time.Second

func (m *Mock) mainCalls() int { m.mu.Lock(); defer m.mu.Unlock(); return m.calls }

func (m *Mock) idleFor() time.Duration { m.mu.Lock(); defer m.mu.Unlock(); return time.Since(m.last) }

// Run runs one scenario in dir, which must be empty, in this process.
func Run(ctx context.Context, s Scenario, dir string) (res Result, err error) {
	res = s.result()
	mock := NewMock(s.Policy, s.Faults)
	mock.hangAt, mock.auxPol = s.CrashAt, s.Aux
	if s.Window > 0 {
		mock.limit = s.Window
	}
	if os.Getenv(keepEnv) != "" {
		mock.record = filepath.Join(filepath.Dir(dir), "requests.jsonl")
	}
	defer func() { mock.Close() }()
	l, err := NewLab(dir, mock)
	if err != nil {
		return res, err
	}
	defer l.Close()
	run := s.Run
	if run == nil {
		run = s.work
	}
	start := time.Now()
	c, err := run(ctx, l, &res)
	res.WallSeconds = time.Since(start).Seconds()
	res.Completed, res.Processed, res.Total, res.Note = c.Completed && err == nil, c.Processed, c.Total, c.Note
	mock.mu.Lock()
	res.ModelCalls, res.AuxCalls, res.Tokens, res.Cached = mock.calls, mock.aux, mock.tokens, mock.cached
	res.MaxRequest, res.BadRequests = mock.max, len(mock.badReqs)
	mock.mu.Unlock()
	l.mu.Lock()
	for _, w := range l.watching {
		res.Compactions += w.compactions
		res.Continues += w.continues
	}
	l.mu.Unlock()
	for _, o := range l.odd {
		res.Note += "; " + o
	}
	res.PromptsFor = l.Prompts()
	res.Prompts = len(res.PromptsFor)
	res.FalseSuccess = !res.Completed && res.Error == "" && err == nil && res.State == string(core.StateIdle)
	return res, err
}

// ---- One process per scenario ----

const (
	childEnv = "RAYGENT_EVAL_CHILD" // the scenario to run
	dirEnv   = "RAYGENT_EVAL_DIR"   // where, and where result.json goes
	keepEnv  = "RAYGENT_EVAL_KEEP"  // also keep every request the model got
)

// Child makes this process one scenario's, or the fake sol command, when it was started as
// one. Programs that run the suite call it first.
func Child() {
	if u := os.Getenv(solCommandEnv); u != "" && filepath.Base(os.Args[0]) == "sol" {
		os.Exit(solCommand(u, os.Args[1:]))
	}
	name := os.Getenv(childEnv)
	if name == "" {
		return
	}
	dir := os.Getenv(dirEnv)
	for _, k := range []string{childEnv, dirEnv} {
		os.Unsetenv(k) // commands the agent runs must not start the suite again
	}
	i := slices.IndexFunc(Scenarios(), func(s Scenario) bool { return s.Name == name })
	if i < 0 {
		fmt.Fprintln(os.Stderr, "no scenario", name)
		os.Exit(2)
	}
	s := Scenarios()[i]
	finish := func(res Result) { // the first to come here ends the process
		b, _ := json.Marshal(res)
		if err := os.WriteFile(filepath.Join(dir, "result.json"), b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	// A deadline that holds even when the scenario, or the agent, never looks at its context.
	time.AfterFunc(limit(s)+10*time.Second, func() {
		stacks := make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		os.WriteFile(filepath.Join(dir, "stacks"), stacks, 0o644)
		res := s.result()
		res.Error = fmt.Sprintf("stuck: it did not end within %s and was stopped", limit(s))
		res.WallSeconds = limit(s).Seconds()
		finish(res)
	})
	ctx, cancel := context.WithTimeout(context.Background(), limit(s))
	res, err := Run(ctx, s, filepath.Join(dir, "lab"))
	cancel()
	if err != nil {
		res.Error = strings.TrimSpace(res.Error + " " + err.Error())
	}
	finish(res)
}

// result is the start of a scenario's measurement.
func (s Scenario) result() Result {
	r := Result{Scenario: s.Name, Group: s.Group, About: s.About, Trait: cmp.Or(s.Trait, "diligent"), Backend: "host"}
	if s.Box {
		r.Backend = "podman"
	}
	return r
}

func limit(s Scenario) time.Duration {
	if s.Limit > 0 {
		return s.Limit
	}
	return 60 * time.Second
}

// spawn runs a scenario in its own process with its own home, so one that crashes, hangs or
// leaves processes behind counts as not done and harms nothing else.
func spawn(ctx context.Context, s Scenario, o Options) Result {
	fail := func(err any) Result {
		r := s.result()
		r.Error = fmt.Sprint(err)
		return r
	}
	dir, err := os.MkdirTemp("", "raygent-eval-")
	if err != nil {
		return fail(err)
	}
	if o.Keep {
		fmt.Fprintln(os.Stderr, s.Name, dir)
	} else {
		defer os.RemoveAll(dir)
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	for _, d := range []string{"home", "xdg", "bin", "lab"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			return fail(err)
		}
	}
	sol := filepath.Join(dir, "bin", "sol")
	if err := os.Symlink(exe, sol); err != nil {
		return fail(err)
	}
	key := filepath.Join(dir, "xdg", "raygent.key")
	if err := os.WriteFile(key, []byte(`{"name":"raygent","key":"synthetic"}`), 0o600); err != nil {
		return fail(err)
	}
	home, _ := os.UserHomeDir()
	// The agent gives its commands a clean environment, so the suite's build cache has to be
	// where Go looks for it under the scenario's own home.
	if err := os.MkdirAll(filepath.Join(dir, "home", ".cache"), 0o700); err != nil {
		return fail(err)
	}
	if s.Box || s.Device { // its commands don't see this home
	} else if c := goCache(); c != "" {
		os.Symlink(c, filepath.Join(dir, "home", ".cache", "go-build"))
	}
	env := map[string]string{
		childEnv: s.Name, dirEnv: dir,
		"HOME": filepath.Join(dir, "home"), "XDG_CONFIG_HOME": filepath.Join(dir, "xdg"), "PATH": filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"),
		"RAYGENT_SOLDRIVE": "off", // never the owner's real brain
		"RAYGENT_SOL":      sol, "RAYGENT_SOL_AGENT_KEY": key,
		"RAYGENT_PODMAN": "raygent-eval-no-podman",
	}
	if s.Device { // its real home, services and Sol; Raygent's own folders stay the scenario's
		env["HOME"], env["PATH"] = home, os.Getenv("PATH")
		delete(env, "XDG_CONFIG_HOME")
		env[coinSource] = os.Getenv(coinSource)
	}
	if o.Keep {
		env[keepEnv] = "1"
	}
	if s.Box {
		maps.Copy(env, boxEnv(home))
	}
	c := exec.Command(exe)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if _, set := env[k]; !set && !strings.HasPrefix(k, "RAYGENT_") && !strings.HasPrefix(k, "SOL_") && !strings.HasPrefix(k, "XDG_DATA") {
			c.Env = append(c.Env, kv)
		}
	}
	for k, v := range env {
		c.Env = append(c.Env, k+"="+v)
	}
	log, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		return fail(err)
	}
	defer log.Close()
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return fail(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
	case <-time.After(limit(s) + 25*time.Second):
		err = errors.New("the scenario did not end in time and was killed")
	}
	syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	reap(dir)
	if s.Box {
		cleanBoxes(c.Env)
	}
	var res Result
	b, rerr := os.ReadFile(filepath.Join(dir, "result.json"))
	if rerr != nil || json.Unmarshal(b, &res) != nil {
		b, _ := os.ReadFile(log.Name())
		return fail(fmt.Sprintf("the scenario's process ended without a result: %v %s", err, b[max(0, len(b)-600):]))
	}
	return res
}

// goCache is a build cache that already holds what the coding fixture's tests need, so that a
// scenario measures the agent and not the first build of Go's own packages.
var goCache = sync.OnceValue(func() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	cache := filepath.Join(base, "raygent-evals", "go-build")
	dir, err := os.MkdirTemp("", "raygent-eval-warm-")
	if err != nil || os.MkdirAll(cache, 0o700) != nil || codingSetup(dir) != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	c := exec.Command("go", "test", "./...") // the tests fail; that is the fixture
	c.Dir, c.Env = dir, append(os.Environ(), "GOCACHE="+cache, "GOFLAGS=")
	c.Run()
	return cache
})

// reap kills processes a scenario left running anywhere: they name its folder in their
// environment or command line.
func reap(dir string) {
	ps, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range ps {
		var pid int
		fmt.Sscanf(filepath.Base(p), "%d", &pid)
		env, _ := os.ReadFile(p + "/environ")
		cmd, _ := os.ReadFile(p + "/cmdline")
		if pid != os.Getpid() && strings.Contains(string(env)+string(cmd), dir) {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// Options choose what runs.
type Options struct {
	Label, Filter string // Filter: words that a scenario's name or group must contain, by comma
	Boxes, Slow   bool
	Jobs          int
	Keep          bool // keep the scenarios' folders
}

func (o Options) wants(s Scenario) bool {
	if o.Filter == "" {
		return true
	}
	for f := range strings.SplitSeq(o.Filter, ",") {
		if strings.Contains(s.Name, f) || s.Group == f {
			return true
		}
	}
	return false
}

// Report is a whole run.
type Report struct {
	Label   string    `json:"label"`
	Time    time.Time `json:"time"`
	Passed  int       `json:"completed"`
	Total   int       `json:"scenarios"` // that ran
	Results []Result  `json:"results"`
}

// RunAll runs the wanted scenarios, some side by side. Scenarios in boxes run one at a time,
// since Chat has one box per runner account.
func RunAll(ctx context.Context, o Options) Report {
	rep := Report{Label: o.Label, Time: time.Now().UTC().Truncate(time.Second)}
	if o.Jobs <= 0 {
		o.Jobs = min(8, 2*runtime.NumCPU())
	}
	var todo []Scenario
	for _, s := range Scenarios() {
		if o.wants(s) {
			todo = append(todo, s)
		}
	}
	rep.Results = make([]Result, len(todo))
	slots, box := make(chan struct{}, o.Jobs), make(chan struct{}, 1)
	noBox := ""
	if o.Boxes {
		noBox = boxProblem()
	}
	var wg sync.WaitGroup
	for i, s := range todo {
		skip := ""
		switch {
		case s.Slow && !o.Slow:
			skip = "takes minutes (RAYGENT_EVALS_SLOW=1)"
		case s.Box && !o.Boxes:
			skip = "needs rootless Podman (RAYGENT_EVALS_PODMAN=1)"
		case s.Box && noBox != "":
			skip = noBox
		case s.Device:
			skip = deviceProblem()
		}
		if skip != "" {
			rep.Results[i] = s.result()
			rep.Results[i].Skipped = skip
			continue
		}
		wg.Go(func() {
			ch := slots
			if s.Box || s.Device {
				ch = box
			}
			ch <- struct{}{}
			defer func() { <-ch }()
			rep.Results[i] = spawn(ctx, s, o)
		})
	}
	wg.Wait()
	for _, r := range rep.Results {
		if r.Skipped != "" {
			continue
		}
		rep.Total++
		if r.Completed {
			rep.Passed++
		}
	}
	return rep
}
