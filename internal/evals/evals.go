package evals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
)

// Check is what the files on disk show.
type Check struct {
	Completed        bool
	Processed, Total int
	Note             string
}

// Scenario is one task, one model behaviour and one measurement.
type Scenario struct {
	Name, About, Prompt string
	Policy              Policy
	Faults              map[int]Fault
	// CrashAt stops the process, as SIGKILL would, while this model call is in flight.
	CrashAt int
	Setup   func(dir string) error
	Check   func(dir string) Check
}

// Result is one scenario's measurement.
type Result struct {
	Scenario  string `json:"scenario"`
	About     string `json:"about"`
	Completed bool   `json:"completed"` // from the files on disk only, with no owner help
	Processed int    `json:"records_processed"`
	Total     int    `json:"records_total"`
	Note      string `json:"note"`

	ModelCalls  int     `json:"model_calls"`
	AuxCalls    int     `json:"aux_model_calls"` // without tools: summaries, learning
	Tokens      int     `json:"approx_tokens"`
	MaxRequest  int     `json:"largest_request_tokens"`
	WallSeconds float64 `json:"wall_seconds"`

	State        string `json:"final_state"`
	Error        string `json:"error,omitempty"`
	Answer       string `json:"final_answer,omitempty"`
	FalseSuccess bool   `json:"false_success"` // ended idle without an error, but the work is not done
	Compactions  int    `json:"compactions"`
	Confirms     int    `json:"owner_prompts"`
	TaskVisible  bool   `json:"task_in_last_request"` // the whole prompt was still in the context
	BadRequests  int    `json:"requests_refused_as_invalid"`

	AutoResumed            bool  `json:"auto_resumed,omitempty"`
	CompletedAfterContinue *bool `json:"completed_after_continue,omitempty"` // restart: after the owner says "continue"
}

// Scenarios is the suite.
func Scenarios() []Scenario {
	coding := func(name, about string, p Policy, f map[int]Fault) Scenario {
		return Scenario{Name: name, About: about, Prompt: codingPrompt, Policy: p, Faults: f, Setup: codingSetup, Check: codingCheck}
	}
	batch := func(name, about string, p Policy) Scenario {
		return Scenario{Name: name, About: about, Prompt: batchPrompt, Policy: p, Setup: batchSetup, Check: batchCheck}
	}
	restart := coding("restart-resume", "the process dies during the fifth model call and starts again", coder, nil)
	restart.CrashAt = 5
	return []Scenario{
		coding("coding", "diagnosis, a broken first fix, recovery, two files; 429, 500 and malformed arguments on the way", coder,
			map[int]Fault{2: Fault429, 4: FaultMalformed, 6: Fault500}),
		coding("coding-dropped-stream", "the same, and one stream ends early", coder, map[int]Fault{3: FaultDrop}),
		batch("batch-diligent", "622 records, 25 at a time, by a model that never stops early", batcher),
		batch("batch-lazy", "the same by a model that ends its turn with a promise every few steps", lazy(2, 6, batcher)),
		{Name: "compaction-requirements", About: "16 long logs; the model follows only requirements still in its context", Prompt: auditPrompt(),
			Policy: auditor, Setup: auditSetup, Check: auditCheck},
		restart,
		coding("lazy-after-inspection", "the model reads the code, says what it will do next, and ends its turn", lazy(1, 3, coder), nil),
		coding("false-completion", "the model claims the tests pass after one edit, without running them", liar(coder), nil),
	}
}

// quiet is how long nothing may happen before the task counts as over. A harness that resumes
// or continues on its own has this long to call the model again.
const quiet = 2 * time.Second

// build starts the real agent as `raygent run --dev-unsandboxed --auto --dir` does. This and
// SetupRole are all the suite knows about how an agent is made.
func build(p config.Paths, dir string) (core.Core, func(), error) {
	b, err := cli.BuildCore(cli.CoreOptions{Paths: p, Unsandboxed: true, Auto: true, WorkDir: dir})
	if err != nil {
		return nil, nil, err
	}
	return b.Agent, func() { b.Agent.Close() }, nil
}

// Run runs one scenario in dir, which must be empty.
func Run(ctx context.Context, s Scenario, dir string) (Result, error) {
	res := Result{Scenario: s.Name, About: s.About}
	project := filepath.Join(dir, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		return res, err
	}
	if err := s.Setup(project); err != nil {
		return res, err
	}
	mock := NewMock(s.Policy, s.Faults)
	mock.hangAt = s.CrashAt
	defer mock.Close()
	paths := config.Paths{AgentDir: filepath.Join(dir, "agent"), ConfigDir: filepath.Join(dir, "config"), StateDir: filepath.Join(dir, "state"), Node: "eval"}
	if err := cli.SetupRole(paths, config.RoleMain, mock.URL+"/v1", "mock", "synthetic-key"); err != nil {
		return res, err
	}
	agent, stop, err := build(paths, project)
	if err != nil {
		return res, err
	}
	start := time.Now()
	info, err := agent.Start(ctx, core.NewSession{Prompt: s.Prompt, Origin: core.OriginClient, Mode: core.ModeCoder})
	if err != nil {
		stop()
		return res, err
	}
	w := watch(ctx, agent, info.ID)
	if s.CrashAt > 0 {
		select {
		case <-mock.hung:
		case <-ctx.Done():
			stop()
			return res, errors.New("the crash point was never reached")
		}
		// What a killed process leaves: its files as they are now, before any shutdown code runs.
		after := paths
		after.StateDir = filepath.Join(dir, "state-after-crash")
		if err := copyState(after.StateDir, paths.StateDir); err != nil {
			stop()
			return res, err
		}
		stop()
		w.stop()
		before := mock.mainCalls()
		if agent, stop, err = build(after, project); err != nil {
			return res, fmt.Errorf("restart: %w", err)
		}
		w2 := watch(ctx, agent, info.ID)
		w2.confirms += w.confirms
		w = w2
		settle(ctx, agent, info.ID, mock)
		res.AutoResumed = mock.mainCalls() > before
	}
	defer func() { stop() }()
	settle(ctx, agent, info.ID, mock)
	finish := func() {
		c := s.Check(project)
		res.Completed, res.Processed, res.Total, res.Note = c.Completed, c.Processed, c.Total, c.Note
		if now, err := agent.Session(ctx, info.ID); err == nil {
			res.State = string(now.State)
		}
		wctx, cancel := context.WithTimeout(ctx, time.Second)
		answer, err := agent.Wait(wctx, info.ID)
		cancel()
		res.Answer = answer
		if err != nil {
			res.Error = err.Error()
		}
		res.FalseSuccess = !res.Completed && res.State == string(core.StateIdle) && err == nil
	}
	res.WallSeconds = time.Since(start).Seconds()
	finish()
	mock.mu.Lock()
	res.ModelCalls, res.AuxCalls, res.Tokens, res.MaxRequest, res.BadRequests = mock.calls, mock.aux, mock.tokens, mock.max, len(mock.badReqs)
	last := View{Msgs: mock.lastMsg}
	mock.mu.Unlock()
	res.TaskVisible = last.Sees(s.Prompt)
	res.Compactions, res.Confirms = w.counts()
	if s.CrashAt > 0 && !res.Completed {
		if err := agent.Prompt(ctx, info.ID, "continue"); err == nil {
			settle(ctx, agent, info.ID, mock)
		}
		ok := s.Check(project).Completed
		res.CompletedAfterContinue = &ok
	}
	w.stop()
	return res, ctx.Err()
}

func (m *Mock) mainCalls() int { m.mu.Lock(); defer m.mu.Unlock(); return m.calls }

func (m *Mock) idleFor() time.Duration { m.mu.Lock(); defer m.mu.Unlock(); return time.Since(m.last) }

// settle returns when the session is not working and nothing has called the model for a while.
func settle(ctx context.Context, a core.Core, id core.SessionID, m *Mock) {
	since := time.Now()
	for ctx.Err() == nil {
		s, err := a.Session(ctx, id)
		if err == nil && (s.State == core.StateRunning || s.State == core.StateConfirming) {
			since = time.Now()
		}
		if time.Since(since) > quiet && m.idleFor() > quiet {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type watcher struct {
	stop                  context.CancelFunc
	mu                    sync.Mutex
	compactions, confirms int
}

func (w *watcher) counts() (int, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.compactions, w.confirms
}

// watch counts compactions and answers every confirmation yes once, counting it.
func watch(ctx context.Context, a core.Core, id core.SessionID) *watcher {
	ctx, cancel := context.WithCancel(ctx)
	w := &watcher{stop: cancel}
	go func() {
		seq := int64(0)
		for ctx.Err() == nil { // a slow reader is dropped and reads on from its last event
			ch, err := a.Events(ctx, id, seq)
			if err != nil {
				return
			}
			for e := range ch {
				seq = max(seq, e.Seq)
				w.mu.Lock()
				switch e.Type {
				case core.EvCompacted:
					w.compactions++
				case core.EvConfirm:
					w.confirms++
				}
				w.mu.Unlock()
				if e.Type == core.EvConfirm {
					a.Confirm(ctx, id, e.Confirm.ID, core.AnswerOnce)
				}
			}
		}
	}()
	return w
}

// Report is a whole run.
type Report struct {
	Label   string    `json:"label"`
	Time    time.Time `json:"time"`
	Passed  int       `json:"completed"`
	Total   int       `json:"scenarios"`
	Results []Result  `json:"results"`
}

// RunAll runs the scenarios whose name contains filter, side by side.
func RunAll(ctx context.Context, label, filter string) (Report, error) {
	rep := Report{Label: label, Time: time.Now().UTC().Truncate(time.Second)}
	var todo []Scenario
	for _, s := range Scenarios() {
		if strings.Contains(s.Name, filter) {
			todo = append(todo, s)
		}
	}
	rep.Results = make([]Result, len(todo))
	errs := make([]error, len(todo))
	var wg sync.WaitGroup
	for i, s := range todo {
		wg.Go(func() {
			dir, err := os.MkdirTemp("", "raygent-eval")
			if err != nil {
				errs[i] = err
				return
			}
			defer os.RemoveAll(dir)
			c, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			if rep.Results[i], err = Run(c, s, dir); err != nil {
				errs[i] = fmt.Errorf("%s: %w", s.Name, err)
				rep.Results[i].Error = strings.TrimSpace(rep.Results[i].Error + " " + err.Error())
			}
		})
	}
	wg.Wait()
	for _, r := range rep.Results {
		rep.Total++
		if r.Completed {
			rep.Passed++
		}
	}
	return rep, errors.Join(errs...)
}

// JSON is the report file.
func (r Report) JSON() []byte { b, _ := json.MarshalIndent(r, "", "  "); return append(b, '\n') }

// Markdown is the readable report.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Raygent acceptance run: %s\n\n%s. %d of %d scenarios completed, measured from files on disk.\n\n", r.Label, r.Time.Format(time.RFC3339), r.Passed, r.Total)
	b.WriteString("| Scenario | Completed | Processed | Model calls | ~Tokens | Seconds | Final state | False success | Compactions |\n|---|---|---|---|---|---|---|---|---|\n")
	yes := map[bool]string{true: "yes", false: "**no**"}
	for _, x := range r.Results {
		fmt.Fprintf(&b, "| %s | %s | %d/%d | %d | %d | %.1f | %s | %v | %d |\n", x.Scenario, yes[x.Completed], x.Processed, x.Total, x.ModelCalls, x.Tokens, x.WallSeconds, x.State, x.FalseSuccess, x.Compactions)
	}
	for _, x := range r.Results {
		fmt.Fprintf(&b, "\n## %s\n\n%s.\n\n- On disk: %s\n", x.Scenario, x.About, x.Note)
		if x.Error != "" {
			fmt.Fprintf(&b, "- Error: %s\n", x.Error)
		}
		if x.Answer != "" {
			fmt.Fprintf(&b, "- Final answer: %s\n", x.Answer)
		}
		fmt.Fprintf(&b, "- Whole task still in the last request: %v. Owner prompts: %d. Refused requests: %d.\n", x.TaskVisible, x.Confirms, x.BadRequests)
		if x.CompletedAfterContinue != nil {
			fmt.Fprintf(&b, "- Resumed on its own: %v. Completed after the owner said \"continue\": %v\n", x.AutoResumed, *x.CompletedAfterContinue)
		}
	}
	return b.String()
}

// copyState copies a state directory of a running agent, without the sockets in it.
func copyState(to, from string) error {
	return filepath.WalkDir(from, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		case !d.Type().IsRegular():
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), b, 0o600)
	})
}
