package evals

import "time"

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
	return []Scenario{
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
