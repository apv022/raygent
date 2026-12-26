package rules

import (
	"fmt"
	"path/filepath"
	"sync"
)

// Config tells the engine where its files are and what the hard floors protect.
type Config struct {
	// AgentDir is the agent/ directory. {agent} in path patterns expands to it,
	// and the write floors protect its rules/, skills/, schedules/, sessions/,
	// AGENT.md and config.toml.
	AgentDir string
	// StateDir is the node-local state directory (sessions); the same floors protect it.
	StateDir string
	// RulesDir holds the synced rule files, tests.toml and approvals.toml.
	// Default AgentDir/rules.
	RulesDir string
	// LocalRules is the optional node-local rules file (not synced). A missing
	// file is not an error.
	LocalRules string
	// SecretsFile is this node's secrets file; read never returns it and the file
	// tools never write it. /run/secrets is always protected as well.
	SecretsFile string
	// ForbiddenHosts are the model providers' hosts; fetch never reaches them.
	// Entries may be host names or URLs.
	ForbiddenHosts []string
}

// Engine decides calls against the last good ruleset. It is safe for
// concurrent use. The zero value is not usable; call New.
type Engine struct {
	cfg Config
	env *env

	// saveMu serialises Reload and SaveApproval, which both write state and
	// read approvals.toml.
	saveMu sync.Mutex

	mu    sync.RWMutex
	state *state // nil until a ruleset loads
	err   error  // the last Reload error, nil after a good one
}

// state is one consistent view: rules plus the approvals that go with them.
type state struct {
	rs        *ruleset
	approvals []*approval
}

var _ Decider = (*Engine)(nil)

// New returns an engine for cfg with no ruleset loaded: until Reload succeeds
// only the hard floors apply and every other call is denied.
func New(cfg Config) *Engine {
	if cfg.RulesDir == "" && cfg.AgentDir != "" {
		cfg.RulesDir = filepath.Join(cfg.AgentDir, "rules")
	}
	return &Engine{cfg: cfg, env: newEnv(cfg)}
}

// Config returns the engine's configuration, with defaults filled in.
func (e *Engine) Config() Config { return e.cfg }

// Reload loads the rule files, runs tests.toml against them and reads saved
// approvals. On any error the previous ruleset stays active and the error is
// returned (and kept for Err).
func (e *Engine) Reload() error {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	st, err := e.load()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.err = err
	if err == nil {
		e.state = st
	}
	return err
}

func (e *Engine) load() (*state, error) {
	rs, err := loadRules(e.env, e.cfg.RulesDir, e.cfg.LocalRules)
	if err != nil {
		return nil, err
	}
	n, err := runCases(e.env, rs, filepath.Join(e.cfg.RulesDir, testsFile))
	if err != nil {
		return nil, err
	}
	rs.cases = n
	apps, err := loadApprovals(e.env, filepath.Join(e.cfg.RulesDir, approvalsFile))
	if err != nil {
		return nil, err
	}
	return &state{rs: rs, approvals: apps}, nil
}

// Err returns the error of the last Reload, or nil if it succeeded.
func (e *Engine) Err() error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.err
}

// Loaded reports whether a ruleset is active.
func (e *Engine) Loaded() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.state != nil
}

// Stats describes the active ruleset.
type Stats struct {
	Files     []string // rule files loaded, synced first, node-local last
	Rules     int
	Cases     int // tests.toml cases, all passed
	Approvals int
}

// Stats returns figures for the active ruleset; the zero Stats if none is loaded.
func (e *Engine) Stats() Stats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.state == nil {
		return Stats{}
	}
	return Stats{
		Files:     append([]string(nil), e.state.rs.files...),
		Rules:     len(e.state.rs.rules),
		Cases:     e.state.rs.cases,
		Approvals: len(e.state.approvals),
	}
}

// Decide implements Decider.
func (e *Engine) Decide(c Call, s Session) Decision {
	return e.Explain(c, s).Decision
}

// RuleMatch is one rule that matched a call, and why.
type RuleMatch struct {
	Name   string
	File   string
	Action Action
	Reason string
	// Why lists the parts of the rule that applied, e.g. `tool sol`,
	// `cmd starts with ["drive" "put"]`, `when tainted = true`.
	Why []string
}

// Explanation is a decision with everything that led to it.
type Explanation struct {
	// Call is the call as evaluated (path cleaned, host and method normalised).
	Call     Call
	Session  Session
	Decision Decision
	// Loaded is false when no ruleset was ever loaded.
	Loaded bool
	// Matches are every rule whose tool, match and when applied, in load order.
	// They are listed even when a hard floor decided.
	Matches []RuleMatch
	// Approval describes the saved approval that turned a confirm into an allow.
	Approval string
}

// Explain decides c in s and reports every rule that matched and why.
func (e *Engine) Explain(c Call, s Session) Explanation {
	e.mu.RLock()
	st := e.state
	e.mu.RUnlock()
	if st == nil {
		return evaluate(e.env, nil, nil, c, s)
	}
	return evaluate(e.env, st.rs, st.approvals, c, s)
}

// evaluate is the whole decision procedure of spec section 6, Evaluation.
func evaluate(env *env, rs *ruleset, apps []*approval, c Call, s Session) Explanation {
	c = normalize(c)
	x := Explanation{Call: c, Session: s, Loaded: rs != nil}

	// 2. Collect every rule whose tool, match and when apply.
	var matched []*rule
	sessionMatch := false
	if rs != nil {
		for _, r := range rs.rules {
			if !r.hasTool(c.Tool) {
				continue
			}
			okM, whyM := r.match.matches(c)
			if !okM {
				continue
			}
			okW, whyW := r.when.matches(s)
			if okW {
				sessionMatch = true
			} else {
				// Existing session grants are the ceiling. Only additional
				// schedule restrictions can apply to an owner-triggered job.
				if !s.Scheduled || r.action == Allow || !contains(r.when.origin, "schedule") {
					continue
				}
				trigger := s
				trigger.Origin = "schedule"
				okW, whyW = r.when.matches(trigger)
				if !okW {
					continue
				}
			}
			matched = append(matched, r)
			why := append([]string{"tool " + c.Tool}, whyM...)
			x.Matches = append(x.Matches, RuleMatch{Name: r.name, File: r.file, Action: r.action, Reason: r.reason, Why: append(why, whyW...)})
		}
	}

	// 1. Hard floors first; nothing overrides them.
	if why := env.floor(c); why != "" {
		x.Decision = Decision{Action: Deny, Reason: why, Floor: true, Taints: env.taintsByDefault(c)}
		return x
	}
	if rs == nil {
		x.Decision = Decision{Action: Deny, Reason: "no ruleset is loaded; only the hard floors apply and everything else is denied", Taints: env.taintsByDefault(c)}
		return x
	}
	// 4. No matching rule means deny.
	if !sessionMatch {
		x.Decision = Decision{Action: Deny, Reason: "no rule allows this", Taints: env.taintsByDefault(c)}
		return x
	}

	// 3. The most restrictive action wins.
	d := Decision{Action: Allow}
	for _, r := range matched {
		d.Rules = append(d.Rules, r.name)
		if rank(r.action) > rank(d.Action) {
			d.Action = r.action
		}
	}
	var deciding *rule
	for _, r := range matched {
		if r.action != d.Action {
			continue
		}
		if deciding == nil {
			deciding = r
		}
		if d.Reason == "" && r.reason != "" {
			d.Reason = r.reason
		}
	}
	if d.Reason == "" {
		d.Reason = fmt.Sprintf("rule %q: %s", deciding.name, pastTense(d.Action))
	}

	// Idempotent only if every matching allow rule says so: replay is the
	// less restrictive choice, so one rule without it is enough to refuse.
	if d.Action == Allow {
		d.Idempotent = true
		for _, r := range matched {
			d.Idempotent = d.Idempotent && r.idempotent
		}
	}

	// Taint: the default for the tool and path, then `taints` on matching
	// allow or confirm rules. An explicit true beats a false.
	d.Taints = env.taintsByDefault(c)
	var anyFalse, anyTrue bool
	for _, r := range matched {
		if r.action == Deny || r.taints == nil {
			continue
		}
		anyTrue = anyTrue || *r.taints
		anyFalse = anyFalse || !*r.taints
	}
	switch {
	case anyTrue:
		d.Taints = true
	case anyFalse:
		d.Taints = false
	}

	// 5. A saved approval can settle a confirm, never a deny.
	if d.Action == Confirm {
		for _, a := range apps {
			if a.matches(c) {
				d.Action = Allow
				d.Approved = true
				d.Idempotent = false
				d.Reason = "allowed by a saved approval: " + a.String()
				x.Approval = a.String()
				break
			}
		}
	}
	x.Decision = d
	return x
}

func rank(a Action) int {
	switch a {
	case Allow:
		return 0
	case Confirm:
		return 1
	}
	return 2
}

func pastTense(a Action) string {
	switch a {
	case Allow:
		return "allowed"
	case Confirm:
		return "needs confirmation"
	}
	return "denied"
}
