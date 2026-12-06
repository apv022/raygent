package rules

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Finding is one lint warning about a rule that loads but probably does not do
// what its author meant.
type Finding struct {
	File string
	Rule string
	Msg  string
}

// String renders f as "file: rule "name": message".
func (f Finding) String() string {
	return fmt.Sprintf("%s: rule %q: %s", filepath.Base(f.File), f.Rule, f.Msg)
}

// Report is the result of Check.
type Report struct {
	Stats    Stats
	Findings []Finding
}

// Check loads the ruleset for cfg exactly as Reload does (strict parse, unique
// names, tests.toml, approvals) and lints it. Unknown keys, unknown tools,
// match keys a tool does not take, duplicate names and failing tests are errors;
// the Findings are warnings: unusual names, empty or impossible `when`, rules
// shadowed by a broader deny, and rules a hard floor makes useless.
func Check(cfg Config) (Report, error) {
	e := New(cfg)
	if err := e.Reload(); err != nil {
		return Report{}, err
	}
	e.mu.RLock()
	rs := e.state.rs
	e.mu.RUnlock()
	return Report{Stats: e.Stats(), Findings: lint(e.env, rs)}, nil
}

var (
	ruleName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	nodeName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`) // as config.ResolvePaths
)

func lint(env *env, rs *ruleset) []Finding {
	var out []Finding
	add := func(r *rule, format string, args ...any) {
		out = append(out, Finding{File: r.file, Rule: r.name, Msg: fmt.Sprintf(format, args...)})
	}
	for _, r := range rs.rules {
		if !ruleName.MatchString(r.name) {
			add(r, "unusual name; use lower-case letters, digits, '-', '_' and '.'")
		}
		if w := r.raw.When; w != nil && w.Tainted == nil && w.Origin == nil && w.Node == nil && w.Device == nil {
			add(r, "when is empty; leave it out to mean always")
		}
		if r.when.device != nil && len(r.when.origin) > 0 && !contains(r.when.origin, "client") && !contains(r.when.origin, "delegate") {
			add(r, "when can never match: scheduled sessions have no device")
		}
		for _, n := range r.when.node {
			if !nodeName.MatchString(n) {
				add(r, "when.node %q can never match: node names are lower-case letters, digits and hyphens", n)
			}
		}
		for _, n := range r.match.nodes {
			if !nodeName.MatchString(n) {
				add(r, "match.node %q can never match: node names are lower-case letters, digits and hyphens", n)
			}
		}
		if r.action != Deny && flooredRule(env, r) {
			add(r, "has no effect: a hard floor denies every path it matches")
		}
		for _, d := range rs.rules {
			if d == r || d.action != Deny || !shadows(d, r) {
				continue
			}
			if r.action == Deny {
				add(r, "redundant: deny rule %q already covers every call it matches", d.name)
			} else {
				add(r, "never takes effect: deny rule %q matches every call it matches", d.name)
			}
			break
		}
	}
	return out
}

// flooredRule reports whether every path r can match is denied by a hard floor.
func flooredRule(env *env, r *rule) bool {
	if r.match.paths == nil {
		return false
	}
	for _, t := range r.tools {
		if t != "read" && t != "write" && t != "edit" {
			return false
		}
		for _, g := range r.match.paths {
			lit, rest := literalPrefix(g)
			p := "/" + strings.Join(lit, "/")
			if env.floor(Call{Tool: t, Path: p}) == "" {
				return false
			}
			if rest && env.floor(Call{Tool: t, Path: strings.TrimSuffix(p, "/") + "/x"}) == "" {
				return false
			}
		}
	}
	return true
}

// literalPrefix returns g's leading segments without glob metacharacters, and
// whether any segments follow them.
func literalPrefix(g glob) ([]string, bool) {
	for i, s := range g.segs {
		if s == "**" || hasMeta(s) {
			return g.segs[:i], true
		}
	}
	return g.segs, false
}

// shadows reports, best effort, whether deny rule d matches every call and
// session that r matches. It may miss a shadow, but never reports a false one.
func shadows(d, r *rule) bool {
	for _, t := range r.tools {
		if !d.hasTool(t) {
			return false
		}
	}
	return matcherCovers(d.match, r.match) && whenCovers(d.when, r.when)
}

func subset(r, d []string) bool {
	if d == nil {
		return true
	}
	if r == nil {
		return false
	}
	for _, x := range r {
		if !contains(d, x) {
			return false
		}
	}
	return true
}

func matcherCovers(d, r matcher) bool {
	if d.cmd != nil {
		if r.cmd == nil || len(r.cmd) < len(d.cmd) {
			return false
		}
		for i := range d.cmd {
			if d.cmd[i] != r.cmd[i] {
				return false
			}
		}
	}
	if d.paths != nil {
		if r.paths == nil {
			return false
		}
		for _, rp := range r.paths {
			ok := false
			for _, dp := range d.paths {
				ok = ok || globCovers(dp, rp)
			}
			if !ok {
				return false
			}
		}
	}
	if d.hosts != nil {
		if r.hosts == nil {
			return false
		}
		for _, rh := range r.hosts {
			ok := false
			for _, dh := range d.hosts {
				ok = ok || dh == rh || hostMatch(dh, rh)
			}
			if !ok {
				return false
			}
		}
	}
	if d.schemes != nil || r.schemes != nil {
		ds, rsch := d.schemes, r.schemes
		if ds == nil {
			ds = []string{"https"}
		}
		if rsch == nil {
			rsch = []string{"https"}
		}
		if !subset(rsch, ds) {
			return false
		}
	}
	if d.ports != nil {
		if r.ports == nil {
			return false
		}
		for _, p := range r.ports {
			ok := false
			for _, q := range d.ports {
				ok = ok || p == q
			}
			if !ok {
				return false
			}
		}
	}
	return subset(r.methods, d.methods) && subset(r.nodes, d.nodes) && subset(r.names, d.names)
}

// globCovers reports whether every path r matches is matched by d. Sound but
// incomplete: same pattern, a literal r that d matches, or d = literal/** with r
// below that literal prefix.
func globCovers(d, r glob) bool {
	if d.src == r.src {
		return true
	}
	if lit, rest := literalPrefix(r); !rest {
		return d.match("/" + strings.Join(lit, "/"))
	}
	n := len(d.segs)
	if n == 0 || d.segs[n-1] != "**" {
		return false
	}
	pre := d.segs[:n-1]
	for _, s := range pre {
		if hasMeta(s) || s == "**" {
			return false
		}
	}
	if len(r.segs) < len(pre) {
		return false
	}
	for i, s := range pre {
		if r.segs[i] != s {
			return false
		}
	}
	return true
}

func whenCovers(d, r condition) bool {
	if d.tainted != nil && (r.tainted == nil || *r.tainted != *d.tainted) {
		return false
	}
	return subset(r.origin, d.origin) && subset(r.node, d.node) && subset(r.device, d.device)
}
