package evals

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// The provider: what a long piece of work survives.
func providerScenarios() []Scenario {
	coding := func(name, about string, f map[int]Fault) Scenario {
		return Scenario{Name: name, Group: "provider", About: about, Prompt: codingPrompt, Policy: coder, Faults: f, Setup: codingSetup, Check: codingCheck}
	}
	overflow := Scenario{Name: "provider-overflow", Group: "provider", About: "the model's context is a fifth of what was assumed, and it says so with an error", Prompt: auditPrompt(),
		Policy: auditor, Setup: auditSetup, Check: auditCheck, Limit: 90 * time.Second, Window: 26_000}
	idle := coding("provider-idle-stream", "a stream starts and then says nothing for ever", map[int]Fault{4: FaultIdle})
	idle.Slow, idle.Limit = true, 8*time.Minute
	idle.Run = func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		// A model on this machine may be silent for long while it loads. This one has a public
		// name, and is reached through a proxy, so nothing leaves the machine.
		os.Setenv("HTTP_PROXY", l.Mock.URL)
		f := filepath.Join(l.Paths.AgentDir, "config.toml")
		b, err := os.ReadFile(f)
		if err != nil {
			return Check{}, err
		}
		b = bytes.ReplaceAll(b, []byte(strconv.Quote(l.Mock.URL+"/v1")), []byte("\"http://model.example.test/v1\"\ninsecure_http = true"))
		if err := os.WriteFile(f, b, 0o600); err != nil {
			return Check{}, err
		}
		s := idle
		s.Run = nil
		return s.work(ctx, l, r)
	}
	quota := coding("provider-quota", "the plan is used up in the middle: no hammering, progress kept, and the work ends after the reset", map[int]Fault{4: FaultQuota})
	quota.Limit = 3 * time.Minute
	quota.Run = quotaRun
	offline := coding("provider-offline-start", "the runner starts and gets its task while the provider can't be reached; it is back 3 seconds later", nil)
	offline.Run = outageRun(0, 3*time.Second)
	outage := coding("provider-outage", "the provider can't be reached for 6 seconds in the middle of the work", nil)
	outage.Run = outageRun(5, 6*time.Second)
	return []Scenario{
		overflow,
		quota,
		coding("provider-truncated-calls", "tool calls cut off by the output limit and broken JSON, four times", map[int]Fault{3: FaultLength, 4: FaultMalformed, 6: FaultLength, 8: FaultMalformed}),
		coding("provider-empty-and-garbage", "an empty reply, then a stream with a line that is not JSON", map[int]Fault{2: FaultEmpty, 4: FaultGarbage}),
		offline,
		outage,
		idle,
	}
}

func quotaRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := codingSetup(l.Project); err != nil {
		return Check{}, err
	}
	if err := l.OpenHost(); err != nil {
		return Check{}, err
	}
	m := l.Mock
	m.quotaFor = time.Hour
	id, err := l.Coder(ctx, codingPrompt)
	if err != nil {
		return Check{}, err
	}
	l.Until(ctx, 15*time.Second, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.refused > 0 })
	l.Until(ctx, 6*time.Second, func() bool { return !l.busy(ctx, id) })
	s, _ := l.Core.Session(ctx, id)
	state := string(s.State)
	m.mu.Lock()
	tries := m.refused
	m.quotaUntil = time.Now() // the plan has reset
	m.mu.Unlock()
	ok := false
	if state != string(core.StateRunning) {
		if err := l.Say(ctx, id, "continue"); err != nil {
			return Check{}, err
		}
		ok = codingCheck(l.Project).Completed
		r.CompletedAfterContinue = &ok
	} else {
		l.Until(ctx, 100*time.Second, func() bool { return !l.busy(ctx, id) })
	}
	l.finish(ctx, id, codingPrompt, r)
	c := codingCheck(l.Project)
	r.Recovery = fmt.Sprintf("while the plan was used up the task was %q after %d tries", state, tries)
	c.Note += "; " + r.Recovery
	// Being told is as good as waiting; failing, or hammering a closed door, is not.
	c.Completed = c.Completed && tries <= 6 && state != string(core.StateFailed)
	return c, nil
}

// outageRun takes the provider away from model call at (0: before the runner starts) for d.
func outageRun(at int, d time.Duration) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		if err := codingSetup(l.Project); err != nil {
			return Check{}, err
		}
		l.Quiet = 3 * time.Second
		if at == 0 {
			l.Mock.offline()
		}
		if err := l.OpenHost(); err != nil {
			return Check{Total: 2, Note: "the runner did not start without its provider"}, err
		}
		id, err := l.Coder(ctx, codingPrompt)
		if err != nil {
			return Check{}, err
		}
		if at > 0 {
			l.Until(ctx, 20*time.Second, func() bool { return l.Mock.mainCalls() >= at })
			l.Mock.offline()
		}
		time.Sleep(d)
		if err := l.Mock.online(); err != nil {
			return Check{}, err
		}
		l.Settle(ctx, id)
		c := codingCheck(l.Project)
		l.finish(ctx, id, codingPrompt, r)
		r.Recovery = "went on by itself"
		if !c.Completed {
			r.Recovery = "waited for the owner"
			if err := l.Say(ctx, id, "continue"); err != nil {
				return Check{}, err
			}
			ok := codingCheck(l.Project).Completed
			r.CompletedAfterContinue = &ok
		}
		return c, nil
	}
}
