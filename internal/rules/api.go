// Package rules is Raygent's policy engine (spec section 6): it decides allow,
// confirm or deny for every tool call and every sandbox connection.
//
// This file is the contract the core codes against. The engine lives in this
// package's other files.
package rules

// Action is a decision.
type Action string

const (
	Allow   Action = "allow"
	Confirm Action = "confirm"
	Deny    Action = "deny"
)

// Call is one thing to decide. Only the fields for Tool are used.
type Call struct {
	Tool string // sol, read, write, edit, fetch, shell, delegate, egress, hand

	Cmd    []string // sol: argument list after "sol"
	Path   string   // read, write, edit: resolved absolute path
	Host   string   // fetch, egress
	Port   int      // egress; fetch: 0 means the scheme's default
	Method string   // fetch
	Scheme string   // fetch
	Node   string   // delegate: target node
	Name   string   // hand: folder name
}

// Session is the session state that `when` conditions test.
type Session struct {
	Tainted bool
	Origin  string // client, schedule, delegate
	Node    string // the node running the session
	Device  string // the paired device that sent the current prompt, if any
}

// Decision is the engine's answer.
type Decision struct {
	Action Action
	// Rules are the names of every matching rule (empty for a hard floor or no match).
	Rules []string
	// Reason is the reason of the deciding rule, or the hard floor's explanation,
	// or "no rule allows this".
	Reason string
	// Floor is true when a hard floor decided.
	Floor bool
	// Idempotent is true when the deciding allow rule is marked idempotent.
	Idempotent bool
	// Taints is whether the result of this call taints the session.
	Taints bool
	// Approved is true when a saved approval turned a confirm into this allow.
	Approved bool
}

// Decider is what the core needs from the engine.
type Decider interface {
	Decide(c Call, s Session) Decision
}
