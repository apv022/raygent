// Package rules is Raygent's policy engine (spec section 6): it decides allow,
// confirm or deny for every tool call and every sandbox connection.
//
// This file is the contract the core codes against. The engine lives in this
// package's other files: [Engine] implements [Decider].
//
// Invariants the engine keeps:
//
//   - Hard floors are checked first and no rule, approval or missing ruleset can
//     turn them off. A floor always yields Deny with Decision.Floor set.
//   - The most restrictive matching rule wins (deny > confirm > allow). Rule order,
//     file order and file names never change a decision.
//   - A call that no rule matches is denied. With no ruleset ever loaded, every
//     call that passes the floors is denied.
//   - A saved approval can only turn a Confirm into an Allow. It never touches a
//     Deny, a floor, or a call no rule matched.
//   - Paths are evaluated after path.Clean, so ".." can never step around a floor
//     or a rule; a path that is not absolute is denied.
//   - A ruleset that does not parse, uses an unknown key, or fails a case in
//     tests.toml is rejected and the last good ruleset stays active, so a broken
//     edit can never fail open.
//   - Engine is safe for concurrent use; a decision always sees one complete
//     ruleset, never a mix of an old and a new one.
package rules

// Action is a decision.
type Action string

const (
	// Allow lets the call run.
	Allow Action = "allow"
	// Confirm pauses the task until a person answers.
	Confirm Action = "confirm"
	// Deny refuses the call.
	Deny Action = "deny"
)

// Call is one thing to decide. Only the fields for Tool are used.
type Call struct {
	Tool string // sol, read, write, edit, fetch, shell, delegate, egress, hand

	Cmd    []string // sol: argument list after "sol"
	Path   string   // read, write, edit: resolved absolute path
	Host   string   // fetch, egress
	Port   int      // egress; fetch: 0 means the scheme's default
	Method string   // fetch; compared case-insensitively
	Scheme string   // fetch: "https", "http"; required, never defaulted
	Node   string   // delegate: target node
	Name   string   // hand: folder name
}

// Session is the session state that `when` conditions test.
type Session struct {
	Scheduled bool // owner schedule in an existing session, retaining its origin
	Tainted   bool
	Origin    string // client, schedule, delegate
	Node      string // the node running the session
	Device    string // the paired device that sent the current prompt, if any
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
