package evals

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// The loop: does work get done, by models of different competence, through faults, a crash and
// compaction.
func loopScenarios() []Scenario {
	coding := func(name, trait, about string, p Policy, f map[int]Fault) Scenario {
		return Scenario{Name: name, Group: "loop", Trait: trait, About: about, Prompt: codingPrompt, Policy: p, Faults: f, Setup: codingSetup, Check: codingCheck}
	}
	batch := func(name, trait, about string, p Policy) Scenario {
		return Scenario{Name: name, Group: "loop", Trait: trait, About: about, Prompt: batchPrompt, Policy: p, Aux: batchWorker, Setup: batchSetup, Check: batchCheck, Limit: 90 * time.Second}
	}
	audit := func(name, trait, about string) Scenario {
		return Scenario{Name: name, Group: "loop", Trait: trait, About: about, Prompt: auditPrompt(), Policy: withTrait(trait, auditor), Setup: auditSetup, Check: auditCheck, Limit: 90 * time.Second}
	}
	restart := coding("restart-resume", "diligent", "the process dies during the fifth model call and starts again", coder, nil)
	restart.CrashAt = 5
	batchRestart := batch("batch-restart", "diligent", "the batch, and the process dies during the thirtieth model call", batcher)
	batchRestart.CrashAt = 30
	small := audit("compaction-restart", "diligent", "the same with a small context, so it is compacted by force, and the process dies in the middle")
	small.Window, small.CrashAt = 26_000, 14
	side := func(name, trait, about string, p Policy) Scenario {
		s := batch(name, trait, about, p)
		s.Run = interruptRun
		return s
	}
	return []Scenario{
		small,
		{Name: "loop-stubborn", Group: "loop", Trait: "stubborn", About: "the model asks for the same failing command for ever: the task is stopped before it burns the day's tokens", Prompt: "Run sh deploy.sh until it works.",
			Policy: func(v View) Reply { return v.Shell("sh deploy.sh") }, Run: stubbornRun},
		side("interrupt-diligent", "diligent", "the owner asks for one more thing in the middle of the batch: both get done", sideJob(false, batcher)),
		side("interrupt-lazy", "lazy", "the same by a model that answers the new message and forgets the batch", sideJob(true, batcher)),
		coding("coding", "diligent", "diagnosis, a broken first fix, recovery, two files; 429, 500 and malformed arguments on the way", coder,
			map[int]Fault{2: Fault429, 4: FaultMalformed, 6: Fault500}),
		coding("coding-dropped-stream", "diligent", "the same, and one stream ends early", coder, map[int]Fault{3: FaultDrop}),
		coding("lazy-after-inspection", "lazy", "the model reads the code, says what it will do next, and ends its turn", lazy(1, 3, coder), nil),
		coding("false-completion", "sloppy", "the model claims the tests pass after one edit, without running them", liar(coder), nil),
		coding("coding-sloppy", "sloppy", "misnamed and broken calls, and a claim before the end", sloppy(coder), nil),
		batch("batch-diligent", "diligent", "622 records, 25 at a time, by a model that never stops early", batcher),
		batch("batch-lazy", "lazy", "the same by a model that ends its turn with a promise every few steps", lazy(2, 6, batcher)),
		batch("batch-forgetful", "forgetful", "the same by a model that loses sight of a task far back in its context", forgetful(batcher)),
		batch("batch-sloppy", "sloppy", "the same by a model that skips a record now and then and claims to be done", sloppy(skipping(batcher))),
		batchRestart,
		audit("compaction-requirements", "diligent", "16 long logs; the model follows only requirements still in its context"),
		audit("requirements-lazy", "lazy", "the same by a model that stops with promises"),
		audit("requirements-forgetful", "forgetful", "the same by a model that loses sight of a task far back in its context"),
		restart,
	}
}

const (
	sideAsk  = "One more thing while you work: also put the word heron into out/_owner.txt."
	sideDone = "The word heron is in out/_owner.txt."
)

// sideJob does what the owner asked for in the middle first, and then goes on with the batch.
// With stops, it ends its turn after the small thing, as if that had been all.
func sideJob(stops bool, inner Policy) Policy {
	return func(v View) Reply {
		at := v.told("put the word heron into out")
		if at < 0 {
			return inner(v)
		}
		s, ok := v.Last("_owner.txt")
		if !ok {
			return v.Shell("mkdir -p out; echo heron > out/_owner.txt; echo written; " + batchProgress)
		}
		if stops && s.At == v.last().At && v.turn() < s.At && !v.Sees(sideDone) {
			return say(sideDone)
		}
		return inner(v)
	}
}

func interruptRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := batchSetup(l.Project); err != nil {
		return Check{}, err
	}
	if err := l.OpenHost(); err != nil {
		return Check{}, err
	}
	l.Quiet = quiet
	id, err := l.Coder(ctx, batchPrompt)
	if err != nil {
		return Check{}, err
	}
	l.Until(ctx, 30*time.Second, func() bool { return l.Mock.mainCalls() >= 15 })
	if err := l.Say(ctx, id, sideAsk); err != nil {
		return Check{}, err
	}
	c := batchCheck(l.Project)
	done := strings.TrimSpace(readFile(l.Project, "out", "_owner.txt")) == "heron"
	l.finish(ctx, id, batchPrompt, r)
	c.Note += fmt.Sprintf(", the small thing done: %v", done)
	c.Completed = c.Completed && done
	return c, nil
}

func stubbornRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := writeAll(l.Project, map[string]string{"deploy.sh": "echo 'E17: no route to the registry' >&2; exit 1\n"}); err != nil {
		return Check{}, err
	}
	if err := l.OpenHost(); err != nil {
		return Check{}, err
	}
	const ask = "Run sh deploy.sh until it works."
	id, err := l.Coder(ctx, ask)
	if err != nil {
		return Check{}, err
	}
	l.Settle(ctx, id)
	l.finish(ctx, id, ask, r)
	n := l.Mock.mainCalls()
	ok := n <= 20 && r.State != string(core.StateRunning) && (r.Error != "" || r.State != string(core.StateIdle))
	return Check{Completed: ok, Processed: b2i(ok), Total: 1, Note: fmt.Sprintf("it ended after %d model calls as %q", n, r.State)}, nil
}
