package rules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Tools are the tool names a rule, a call or an approval may use.
var Tools = []string{"sol", "read", "write", "edit", "fetch", "shell", "delegate", "egress", "hand"}

// Origins are the values `when.origin` may test.
var Origins = []string{"client", "schedule", "delegate"}

// matchKeys lists the match keys each tool accepts (spec section 6).
var matchKeys = map[string][]string{
	"sol":      {"cmd"},
	"read":     {"path"},
	"write":    {"path"},
	"edit":     {"path"},
	"fetch":    {"host", "method", "scheme"},
	"egress":   {"host", "port"},
	"delegate": {"node"},
	"hand":     {"name"},
	"shell":    nil,
}

// taintTools are the tools whose rules may set `taints`.
var taintTools = map[string]bool{"fetch": true, "read": true, "egress": true}

func knownTool(t string) bool {
	_, ok := matchKeys[t]
	return ok
}

// stringList decodes a TOML string or array of strings. A present key always
// decodes to a non-nil value, so nil means the key was missing.
type stringList []string

// UnmarshalTOML implements toml.Unmarshaler.
func (l *stringList) UnmarshalTOML(v any) error {
	switch x := v.(type) {
	case string:
		*l = stringList{x}
	case []any:
		out := make(stringList, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return fmt.Errorf("want a string or a list of strings, found %T in the list", e)
			}
			out = append(out, s)
		}
		*l = out
	default:
		return fmt.Errorf("want a string or a list of strings, found %T", v)
	}
	return nil
}

// intList decodes a TOML integer or array of integers.
type intList []int

// UnmarshalTOML implements toml.Unmarshaler.
func (l *intList) UnmarshalTOML(v any) error {
	conv := func(e any) (int, error) {
		n, ok := e.(int64)
		if !ok {
			return 0, fmt.Errorf("want an integer or a list of integers, found %T", e)
		}
		return int(n), nil
	}
	switch x := v.(type) {
	case []any:
		out := make(intList, 0, len(x))
		for _, e := range x {
			n, err := conv(e)
			if err != nil {
				return err
			}
			out = append(out, n)
		}
		*l = out
	default:
		n, err := conv(v)
		if err != nil {
			return err
		}
		*l = intList{n}
	}
	return nil
}

// rawMatch is `match` as written. nil fields were not given.
type rawMatch struct {
	Cmd    stringList `toml:"cmd"`
	Path   stringList `toml:"path"`
	Host   stringList `toml:"host"`
	Method stringList `toml:"method"`
	Scheme stringList `toml:"scheme"`
	Port   intList    `toml:"port"`
	Node   stringList `toml:"node"`
	Name   stringList `toml:"name"`
}

// present returns the keys given, in a fixed order.
func (m *rawMatch) present() []string {
	if m == nil {
		return nil
	}
	var keys []string
	add := func(k string, set bool) {
		if set {
			keys = append(keys, k)
		}
	}
	add("cmd", m.Cmd != nil)
	add("path", m.Path != nil)
	add("host", m.Host != nil)
	add("method", m.Method != nil)
	add("scheme", m.Scheme != nil)
	add("port", m.Port != nil)
	add("node", m.Node != nil)
	add("name", m.Name != nil)
	return keys
}

// rawWhen is `when` as written.
type rawWhen struct {
	Tainted *bool      `toml:"tainted"`
	Origin  stringList `toml:"origin"`
	Node    stringList `toml:"node"`
	Device  stringList `toml:"device"`
}

type rawRule struct {
	Name       string     `toml:"name"`
	Tool       stringList `toml:"tool"`
	Match      *rawMatch  `toml:"match"`
	When       *rawWhen   `toml:"when"`
	Action     string     `toml:"action"`
	Reason     string     `toml:"reason"`
	Idempotent *bool      `toml:"idempotent"`
	Taints     *bool      `toml:"taints"`
}

type ruleFile struct {
	Rule []rawRule `toml:"rule"`
}

// rule is a compiled rule.
type rule struct {
	name       string
	file       string
	tools      []string
	match      matcher
	when       condition
	action     Action
	reason     string
	idempotent bool
	taints     *bool
	raw        rawRule // kept for lint
}

func (r *rule) hasTool(t string) bool {
	for _, x := range r.tools {
		if x == t {
			return true
		}
	}
	return false
}

// condition is a compiled `when`. nil slices mean "any".
type condition struct {
	tainted *bool
	origin  []string
	node    []string
	device  []string
}

func (w condition) matches(s Session) (bool, []string) {
	var why []string
	if w.tainted != nil {
		if s.Tainted != *w.tainted {
			return false, nil
		}
		why = append(why, fmt.Sprintf("when tainted = %t", *w.tainted))
	}
	for _, f := range []struct {
		key  string
		want []string
		got  string
	}{{"origin", w.origin, s.Origin}, {"node", w.node, s.Node}, {"device", w.device, s.Device}} {
		if f.want == nil {
			continue
		}
		if !contains(f.want, f.got) {
			return false, nil
		}
		why = append(why, fmt.Sprintf("when %s = %q", f.key, f.got))
	}
	return true, why
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ruleset is one loaded set of rules.
type ruleset struct {
	rules []*rule
	files []string
	cases int
}

// decodeStrict decodes TOML in data into v and rejects unknown keys.
func decodeStrict(file string, data []byte, v any) error {
	md, err := toml.Decode(string(data), v)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, len(und))
		for i, k := range und {
			keys[i] = k.String()
		}
		return fmt.Errorf("%s: unknown keys: %s", file, strings.Join(keys, ", "))
	}
	return nil
}

// ruleFiles lists the rule files to load: every *.toml in dir except tests.toml
// and approvals.toml, sorted, then local if it exists.
func ruleFiles(dir, local string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("rules directory: %w", err)
	}
	var files []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".toml") || n == testsFile || n == approvalsFile {
			continue
		}
		files = append(files, filepath.Join(dir, n))
	}
	sort.Strings(files)
	if local != "" {
		if _, err := os.Stat(local); err == nil {
			files = append(files, local)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("node-local rules: %w", err)
		}
	}
	return files, nil
}

const (
	testsFile     = "tests.toml"
	approvalsFile = "approvals.toml"
)

// loadRules reads and compiles every rule file. It does not run the tests.
func loadRules(env *env, dir, local string) (*ruleset, error) {
	files, err := ruleFiles(dir, local)
	if err != nil {
		return nil, err
	}
	rs := &ruleset{files: files}
	seen := map[string]string{}
	var errs []error
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var rf ruleFile
		if err := decodeStrict(f, data, &rf); err != nil {
			errs = append(errs, err)
			continue
		}
		for i, raw := range rf.Rule {
			r, err := compileRule(env, raw)
			if err != nil {
				label := fmt.Sprintf("rule %d", i+1)
				if raw.Name != "" {
					label = fmt.Sprintf("rule %q", raw.Name)
				}
				errs = append(errs, fmt.Errorf("%s: %s: %w", f, label, err))
				continue
			}
			if prev, dup := seen[r.name]; dup {
				errs = append(errs, fmt.Errorf("%s: rule %q: name already used in %s", f, r.name, prev))
				continue
			}
			seen[r.name] = f
			r.file = f
			rs.rules = append(rs.rules, r)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return rs, nil
}

var placeholder = regexp.MustCompile(`\{[A-Za-z_]+\}`)

func compileRule(env *env, raw rawRule) (*rule, error) {
	r := &rule{name: strings.TrimSpace(raw.Name), reason: raw.Reason, taints: raw.Taints, raw: raw}
	if r.name == "" {
		return nil, errors.New("name is required")
	}
	if raw.Tool == nil || len(raw.Tool) == 0 {
		return nil, errors.New("tool is required")
	}
	for _, t := range raw.Tool {
		if !knownTool(t) {
			return nil, fmt.Errorf("unknown tool %q (want one of %s)", t, strings.Join(Tools, ", "))
		}
		if !contains(r.tools, t) {
			r.tools = append(r.tools, t)
		}
	}
	switch Action(raw.Action) {
	case Allow, Confirm, Deny:
		r.action = Action(raw.Action)
	case "":
		return nil, errors.New("action is required (allow, confirm or deny)")
	default:
		return nil, fmt.Errorf("unknown action %q (want allow, confirm or deny)", raw.Action)
	}
	if raw.Idempotent != nil {
		if r.action != Allow {
			return nil, errors.New("idempotent is only valid with action = \"allow\"")
		}
		r.idempotent = *raw.Idempotent
	}
	if raw.Taints != nil {
		if r.action == Deny {
			return nil, errors.New("taints has no effect on a deny rule")
		}
		for _, t := range r.tools {
			if !taintTools[t] {
				return nil, fmt.Errorf("taints is only valid for fetch, read and egress, not %s", t)
			}
		}
	}
	m, err := compileMatch(env, r.tools, raw.Match)
	if err != nil {
		return nil, err
	}
	r.match = m
	w, err := compileWhen(raw.When)
	if err != nil {
		return nil, err
	}
	r.when = w
	return r, nil
}

func compileWhen(w *rawWhen) (condition, error) {
	var c condition
	if w == nil {
		return c, nil
	}
	c.tainted = w.Tainted
	for _, f := range []struct {
		key string
		in  stringList
		out *[]string
	}{{"origin", w.Origin, &c.origin}, {"node", w.Node, &c.node}, {"device", w.Device, &c.device}} {
		if f.in == nil {
			continue
		}
		if len(f.in) == 0 {
			return c, fmt.Errorf("when.%s is an empty list, which never matches; leave it out to mean any", f.key)
		}
		for _, v := range f.in {
			if v == "" {
				return c, fmt.Errorf("when.%s: empty value", f.key)
			}
			if f.key == "origin" && !contains(Origins, v) {
				return c, fmt.Errorf("when.origin: unknown origin %q (want client, schedule or delegate)", v)
			}
		}
		*f.out = append([]string(nil), f.in...)
	}
	return c, nil
}

// compileMatch checks m against every tool in tools and compiles it.
func compileMatch(env *env, tools []string, m *rawMatch) (matcher, error) {
	var out matcher
	keys := m.present()
	for _, t := range tools {
		if t == "shell" && m != nil {
			return out, errors.New("shell rules take no match: a shell command line cannot be judged reliably by pattern; use when, the sandbox, egress rules and granted folders instead")
		}
		for _, k := range keys {
			if !contains(matchKeys[t], k) {
				return out, fmt.Errorf("match key %q is not valid for tool %s (valid: %s)", k, t, describeKeys(matchKeys[t]))
			}
		}
	}
	if m == nil {
		return out, nil
	}
	empty := func(k string, n int) error {
		if n == 0 {
			return fmt.Errorf("match.%s is an empty list, which never matches; leave it out to mean any", k)
		}
		return nil
	}
	if m.Cmd != nil {
		if err := empty("cmd", len(m.Cmd)); err != nil {
			return out, err
		}
		out.cmd = append([]string(nil), m.Cmd...)
	}
	if m.Path != nil {
		if err := empty("path", len(m.Path)); err != nil {
			return out, err
		}
		for _, p := range m.Path {
			gs, err := compilePathPattern(env, p)
			if err != nil {
				return out, fmt.Errorf("match.path %q: %w", p, err)
			}
			out.paths = append(out.paths, gs...)
		}
	}
	if m.Host != nil {
		if err := empty("host", len(m.Host)); err != nil {
			return out, err
		}
		for _, h := range m.Host {
			n, err := checkHostPattern(h)
			if err != nil {
				return out, fmt.Errorf("match.host %q: %w", h, err)
			}
			out.hosts = append(out.hosts, n)
		}
	}
	if m.Method != nil {
		if err := empty("method", len(m.Method)); err != nil {
			return out, err
		}
		for _, v := range m.Method {
			v = strings.ToUpper(strings.TrimSpace(v))
			if v == "" || strings.ContainsAny(v, " \t/") {
				return out, fmt.Errorf("match.method %q is not an HTTP method", v)
			}
			out.methods = append(out.methods, v)
		}
	}
	if m.Scheme != nil {
		if err := empty("scheme", len(m.Scheme)); err != nil {
			return out, err
		}
		for _, v := range m.Scheme {
			v = strings.ToLower(v)
			if v != "https" && v != "http" {
				return out, fmt.Errorf("match.scheme %q: want https or http", v)
			}
			out.schemes = append(out.schemes, v)
		}
	}
	if m.Port != nil {
		if err := empty("port", len(m.Port)); err != nil {
			return out, err
		}
		for _, p := range m.Port {
			if p < 1 || p > 65535 {
				return out, fmt.Errorf("match.port %d is out of range 1-65535", p)
			}
		}
		out.ports = append([]int(nil), m.Port...)
	}
	for _, f := range []struct {
		key string
		in  stringList
		out *[]string
	}{{"node", m.Node, &out.nodes}, {"name", m.Name, &out.names}} {
		if f.in == nil {
			continue
		}
		if err := empty(f.key, len(f.in)); err != nil {
			return out, err
		}
		for _, v := range f.in {
			if v == "" {
				return out, fmt.Errorf("match.%s: empty value", f.key)
			}
		}
		*f.out = append([]string(nil), f.in...)
	}
	return out, nil
}

func describeKeys(keys []string) string {
	if len(keys) == 0 {
		return "none"
	}
	return strings.Join(keys, ", ")
}

// compilePathPattern expands {agent} and compiles p into one glob per form of
// the agent directory (as given and with symlinks resolved).
func compilePathPattern(env *env, p string) ([]glob, error) {
	for _, ph := range placeholder.FindAllString(p, -1) {
		if ph != "{agent}" {
			return nil, fmt.Errorf("unknown placeholder %s (only {agent} is defined)", ph)
		}
	}
	var srcs []string
	if strings.Contains(p, "{agent}") {
		if len(env.agentDirs) == 0 {
			return nil, errors.New("{agent} used but no agent directory is configured")
		}
		for _, d := range env.agentDirs {
			srcs = append(srcs, strings.ReplaceAll(p, "{agent}", escapeGlob(d)))
		}
	} else {
		srcs = []string{p}
	}
	var out []glob
	for _, s := range srcs {
		g, err := compileGlob(s)
		if err != nil {
			return nil, err
		}
		g.orig = p
		out = append(out, g)
	}
	return out, nil
}
