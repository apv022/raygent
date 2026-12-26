package core

import (
	"context"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/tools"
)

// The access policy. Every tool call on every surface (Chat, Coder, the terminal, voice, a
// paired phone, scheduled turns) is decided by decidePolicy and nothing else. It is a pure
// function, so policy_test.go can enumerate it.

// policyInput is everything the decision depends on. The surface is not in it on purpose.
type policyInput struct {
	Rule rules.Decision // the rules engine's answer; Allow for calls that need no rule
	Mode AccessMode
	// Folder is set for calls that act through the workbox or project folder.
	Folder bool
	Effect tools.Effect
	// NoRule marks the engine's own bookkeeping (skills, the clock, plans, schedules).
	NoRule bool
	// Review is the tool's own question about a call worth a second look.
	Review string
	// Secret is set when a call that leaves the runner carries something that looks like a secret.
	Secret bool
	// Approved is set when the owner already answered for this kind of call.
	Approved bool
}

// policyResult is the decision and how the owner's answer may be reused.
type policyResult struct {
	Action rules.Action
	Reason string
	// OnceOnly answers cover this call alone.
	OnceOnly bool
	// ByRule is set when an owner's rule asked, so "always" is saved with the rules too.
	ByRule bool
}

func (m AccessMode) label() string {
	if l := AccessLabels[m]; l != "" {
		return l
	}
	return AccessLabels[AccessFull]
}

func decidePolicy(in policyInput) policyResult {
	deny := func(r string) policyResult { return policyResult{Action: rules.Deny, Reason: r} }
	allow := func(r string) policyResult { return policyResult{Action: rules.Allow, Reason: r} }
	ask := func(r string) policyResult { return policyResult{Action: rules.Confirm, Reason: r} }

	// 1. An explicit denial or a hard floor always wins.
	if in.Rule.Action == rules.Deny {
		return deny(in.Rule.Reason)
	}
	// 2. Revoked folder access: nothing runs there.
	if in.Mode == AccessOff && in.Folder {
		return deny("the owner revoked file and shell access here: nothing was run. Say that access is revoked and that the owner can choose a level with the access button")
	}
	// 3. A secret on its way out is never covered by an earlier answer.
	if in.Secret {
		r := ask("This call leaves the runner and contains something that looks like a password or key. Check the destination.")
		r.OnceOnly = true
		return r
	}
	// 4. The owner already answered for this kind of call.
	if in.Approved {
		return allow("the owner already allowed this kind of call")
	}
	// 5. A rule that asks, asks at every level.
	if in.Rule.Action == rules.Confirm {
		r := ask(in.Rule.Reason)
		r.ByRule = true
		return r
	}
	// 6. The access level.
	label := in.Mode.label()
	reason := func(what string) string {
		if in.Review != "" {
			return in.Review
		}
		return label + ": " + what
	}
	if in.Effect == tools.EffectExternal {
		return ask(reason("this publishes, sends something to someone else or acts on another machine"))
	}
	if in.NoRule && in.Review == "" && (in.Effect == tools.EffectRead || in.Mode != AccessAsk) {
		return allow(in.Rule.Reason)
	}
	switch in.Mode {
	case AccessFull:
		return allow(label + ": ordinary work runs without asking")
	case AccessAsk:
		if in.Effect == tools.EffectRead {
			return ask(reason("this reads"))
		}
		return ask(reason("this may change files or state"))
	}
	if in.Effect == tools.EffectRead && in.Review == "" {
		return allow(label + ": this only reads")
	}
	return ask(reason("this may change files or state"))
}

// activeClock ends a task after a span of working time. Time spent waiting for the owner's
// answer does not count, so a prompt answered an hour later still finds the task alive.
type activeClock struct {
	mu      sync.Mutex
	left    time.Duration
	since   time.Time
	waiting int
	timer   *time.Timer
	stopped bool
}

// withActiveTimeout is context.WithTimeoutCause on working time.
func withActiveTimeout(parent context.Context, d time.Duration, cause error) (context.Context, *activeClock, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	c := &activeClock{left: d, since: time.Now()}
	c.timer = time.AfterFunc(d, func() { cancel(cause) })
	return ctx, c, func() {
		c.mu.Lock()
		c.stopped = true
		c.timer.Stop()
		c.mu.Unlock()
		cancel(context.Canceled)
	}
}

func (c *activeClock) pause() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiting++; c.waiting == 1 && c.timer.Stop() {
		c.left -= time.Since(c.since)
	}
}

func (c *activeClock) resume() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiting--; c.waiting == 0 && !c.stopped {
		c.since = time.Now()
		c.timer.Reset(max(c.left, time.Second))
	}
}
