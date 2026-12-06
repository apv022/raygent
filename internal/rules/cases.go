package rules

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// rawCall is `call` in a tests.toml case.
type rawCall struct {
	Tool   string   `toml:"tool"`
	Cmd    []string `toml:"cmd"`
	Path   string   `toml:"path"`
	Host   string   `toml:"host"`
	Port   int      `toml:"port"`
	Method string   `toml:"method"`
	Scheme string   `toml:"scheme"`
	Node   string   `toml:"node"`
	Name   string   `toml:"name"`
}

// rawSession is `when` in a tests.toml case: one session, not a condition.
type rawSession struct {
	Tainted bool   `toml:"tainted"`
	Origin  string `toml:"origin"`
	Node    string `toml:"node"`
	Device  string `toml:"device"`
}

type rawCase struct {
	Call   *rawCall    `toml:"call"`
	When   *rawSession `toml:"when"`
	Expect string      `toml:"expect"`
}

type casesFile struct {
	Case []rawCase `toml:"case"`
}

// TestSession is the session a tests.toml case or `rules explain` uses for the
// fields it does not set: origin "client", not tainted.
func TestSession() Session { return Session{Origin: "client"} }

// TestCall fills in what a test case or `rules explain` leaves out: {agent} in
// the path, and for fetch the scheme https and method GET. Real calls get no
// defaults; the caller must set them.
func TestCall(c Call, agentDir string) Call {
	if agentDir != "" {
		c.Path = strings.ReplaceAll(c.Path, "{agent}", agentDir)
	}
	if c.Tool == "fetch" {
		if c.Scheme == "" {
			c.Scheme = "https"
		}
		if c.Method == "" {
			c.Method = "GET"
		}
	}
	return c
}

// runCases runs tests.toml against rs (hard floors included, saved approvals
// not, so saving an approval can never make a test fail). It returns the number
// of cases, and an error listing every failure. A missing file has no cases.
func runCases(env *env, rs *ruleset, file string) (int, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var cf casesFile
	if err := decodeStrict(file, data, &cf); err != nil {
		return 0, err
	}
	agentDir := ""
	if len(env.agentDirs) > 0 {
		agentDir = env.agentDirs[0]
	}
	var errs []error
	for i, rc := range cf.Case {
		label := fmt.Sprintf("%s: case %d", file, i+1)
		c, s, want, err := compileCase(rc, agentDir)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label, err))
			continue
		}
		got := evaluate(env, rs, nil, c, s).Decision
		if got.Action != want {
			rules := "no matching rule"
			if got.Floor {
				rules = "hard floor"
			} else if len(got.Rules) > 0 {
				rules = "rules " + strings.Join(got.Rules, ", ")
			}
			errs = append(errs, fmt.Errorf("%s (%s): expected %s, got %s (%s: %s)", label, DescribeCall(c), want, got.Action, rules, got.Reason))
		}
	}
	if len(errs) > 0 {
		return len(cf.Case), fmt.Errorf("tests.toml failed:\n%w", errors.Join(errs...))
	}
	return len(cf.Case), nil
}

func compileCase(rc rawCase, agentDir string) (Call, Session, Action, error) {
	if rc.Call == nil {
		return Call{}, Session{}, "", errors.New("call is required")
	}
	if !knownTool(rc.Call.Tool) {
		return Call{}, Session{}, "", fmt.Errorf("call.tool: unknown tool %q", rc.Call.Tool)
	}
	want := Action(rc.Expect)
	switch want {
	case Allow, Confirm, Deny:
	default:
		return Call{}, Session{}, "", fmt.Errorf("expect %q: want allow, confirm or deny", rc.Expect)
	}
	r := rc.Call
	c := TestCall(Call{Tool: r.Tool, Cmd: r.Cmd, Path: r.Path, Host: r.Host, Port: r.Port,
		Method: r.Method, Scheme: r.Scheme, Node: r.Node, Name: r.Name}, agentDir)
	s := TestSession()
	if w := rc.When; w != nil {
		s.Tainted = w.Tainted
		if w.Origin != "" {
			if !contains(Origins, w.Origin) {
				return Call{}, Session{}, "", fmt.Errorf("when.origin: unknown origin %q", w.Origin)
			}
			s.Origin = w.Origin
		}
		s.Node, s.Device = w.Node, w.Device
	}
	return c, s, want, nil
}

// DescribeCall renders c on one line, the way `rules explain` takes it.
func DescribeCall(c Call) string {
	switch c.Tool {
	case "sol":
		return strings.TrimSpace("sol " + strings.Join(c.Cmd, " "))
	case "read", "write", "edit":
		return c.Tool + " " + c.Path
	case "fetch":
		s := fmt.Sprintf("fetch %s %s://%s", c.Method, c.Scheme, c.Host)
		if c.Port != 0 {
			s += fmt.Sprintf(":%d", c.Port)
		}
		return s
	case "egress":
		return fmt.Sprintf("egress %s port %d", c.Host, c.Port)
	case "delegate":
		return "delegate " + c.Node
	case "hand":
		return "hand " + c.Name
	}
	return c.Tool
}
