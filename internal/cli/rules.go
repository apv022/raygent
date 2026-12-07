package cli

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/rules"
)

func cmdRules(g globals, args []string, env Env) error {
	if len(args) == 0 {
		return usageError{"rules needs a subcommand: check or explain"}
	}
	p, err := config.ResolvePaths(g.paths)
	if err != nil {
		return err
	}
	cfg, err := rulesConfig(p)
	if err != nil {
		return err
	}
	switch args[0] {
	case "check":
		if len(args) > 1 {
			return usageError{"rules check takes no arguments"}
		}
		return cmdRulesCheck(cfg, env)
	case "explain":
		return cmdRulesExplain(cfg, p.Node, args[1:], env)
	default:
		return usageError{fmt.Sprintf("unknown rules subcommand %q (want check or explain)", args[0])}
	}
}

// rulesConfig is the engine configuration for this node: the agent directory,
// the node-local rules file next to the secrets, and the model providers' hosts
// from config.toml (if it exists) for the fetch floor.
func rulesConfig(p config.Paths) (rules.Config, error) {
	rc := rules.Config{
		AgentDir:    p.AgentDir,
		StateDir:    p.StateDir,
		LocalRules:  filepath.Join(p.ConfigDir, "rules.toml"),
		SecretsFile: p.Secrets,
	}
	if _, err := os.Stat(p.ConfigFile()); err == nil {
		cfg, err := config.Load(p.ConfigFile())
		if err != nil {
			return rc, err
		}
		rc.ForbiddenHosts = cfg.ProviderHosts()
	}
	return rc, nil
}

func cmdRulesCheck(cfg rules.Config, env Env) error {
	rep, err := rules.Check(cfg)
	if err != nil {
		return err
	}
	for _, f := range rep.Findings {
		fmt.Fprintln(env.Stdout, "warning:", f)
	}
	st := rep.Stats
	fmt.Fprintf(env.Stdout, "ok: %d rules in %d files, %d tests passed, %d saved approvals, %d warnings\n",
		st.Rules, len(st.Files), st.Cases, st.Approvals, len(rep.Findings))
	return nil
}

func cmdRulesExplain(cfg rules.Config, node string, args []string, env Env) error {
	c, s, err := parseExplain(args, cfg.AgentDir, node)
	if err != nil {
		return err
	}
	e := rules.New(cfg)
	loadErr := e.Reload()
	if loadErr != nil {
		fmt.Fprintf(env.Stderr, "raygent: the ruleset did not load, so only the hard floors apply:\n%v\n\n", loadErr)
	}
	x := e.Explain(c, s)
	printExplanation(env, x)
	if loadErr != nil {
		return errors.New("ruleset not loaded")
	}
	return nil
}

func printExplanation(env Env, x rules.Explanation) {
	d := x.Decision
	how := ""
	switch {
	case d.Floor:
		how = " (hard floor)"
	case d.Approved:
		how = " (saved approval)"
	case len(d.Rules) == 0:
		how = " (no matching rule)"
	}
	taint := "not tainted"
	if x.Session.Tainted {
		taint = "tainted"
	}
	w := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "call:\t%s\n", rules.DescribeCall(x.Call))
	fmt.Fprintf(w, "session:\torigin %s, node %s, device %s, %s\n", orDash(x.Session.Origin), orDash(x.Session.Node), orDash(x.Session.Device), taint)
	fmt.Fprintf(w, "decision:\t%s%s\n", d.Action, how)
	fmt.Fprintf(w, "reason:\t%s\n", d.Reason)
	fmt.Fprintf(w, "taints:\t%s\n", yesNo(d.Taints))
	if d.Action == rules.Allow {
		fmt.Fprintf(w, "idempotent:\t%s\n", yesNo(d.Idempotent))
	}
	w.Flush()
	if len(x.Matches) == 0 {
		fmt.Fprintln(env.Stdout, "matched: none")
		return
	}
	fmt.Fprintln(env.Stdout, "matched:")
	w = tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	for _, m := range x.Matches {
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", m.Action, m.Name, filepath.Base(m.File), strings.Join(m.Why, "; "))
	}
	w.Flush()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// parseExplain turns `rules explain` arguments into a call and a session. The
// explain flags are recognised anywhere, so `sol drive put x --tainted` works;
// everything after "--" is taken literally.
func parseExplain(args []string, agentDir, node string) (rules.Call, rules.Session, error) {
	s := rules.TestSession()
	s.Node = node
	var method string
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		if !strings.HasPrefix(a, "--") {
			pos = append(pos, a)
			continue
		}
		value := func() (string, error) {
			if hasVal {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", usageError{fmt.Sprintf("--%s needs a value", name)}
			}
			i++
			return args[i], nil
		}
		var err error
		switch name {
		case "tainted":
			s.Tainted = true
			if hasVal {
				if s.Tainted, err = strconv.ParseBool(val); err != nil {
					return rules.Call{}, s, usageError{"--tainted takes true or false"}
				}
			}
		case "origin":
			if s.Origin, err = value(); err == nil && !contains(rules.Origins, s.Origin) {
				err = usageError{fmt.Sprintf("--origin %q: want client, schedule or delegate", s.Origin)}
			}
		case "session-node":
			s.Node, err = value()
		case "device":
			s.Device, err = value()
		case "method":
			method, err = value()
		default:
			pos = append(pos, a) // not ours: an argument of the call (e.g. a sol flag)
		}
		if err != nil {
			return rules.Call{}, s, err
		}
	}
	if len(pos) == 0 {
		return rules.Call{}, s, usageError{"rules explain needs a tool: sol, read, write, edit, fetch, egress, delegate, hand or shell"}
	}
	tool, rest := pos[0], pos[1:]
	c := rules.Call{Tool: tool, Method: method}
	one := func(what string) (string, error) {
		if len(rest) != 1 {
			return "", usageError{fmt.Sprintf("rules explain %s takes one %s", tool, what)}
		}
		return rest[0], nil
	}
	var err error
	switch tool {
	case "sol":
		c.Cmd = rest
	case "shell":
	case "read", "write", "edit":
		if c.Path, err = one("path"); err != nil {
			return c, s, err
		}
		c = rules.TestCall(c, agentDir)
		if c.Path, err = filepath.Abs(c.Path); err != nil {
			return c, s, err
		}
	case "fetch":
		target, err := one("URL or host")
		if err != nil {
			return c, s, err
		}
		if strings.Contains(target, "://") {
			u, err := url.Parse(target)
			if err != nil || u.Hostname() == "" {
				return c, s, usageError{fmt.Sprintf("fetch %q: not a URL", target)}
			}
			c.Scheme, c.Host = u.Scheme, u.Hostname()
			if u.Port() != "" {
				c.Port, _ = strconv.Atoi(u.Port())
			}
		} else {
			c.Host = target
		}
	case "egress":
		if len(rest) < 1 || len(rest) > 2 {
			return c, s, usageError{"rules explain egress takes <host>[:<port>] or <host> <port>"}
		}
		host, port := rest[0], "443"
		if len(rest) == 2 {
			port = rest[1]
		} else if h, p, err := net.SplitHostPort(host); err == nil {
			host, port = h, p
		}
		c.Host = host
		if c.Port, err = strconv.Atoi(port); err != nil {
			return c, s, usageError{fmt.Sprintf("egress port %q is not a number", port)}
		}
	case "delegate":
		if c.Node, err = one("node"); err != nil {
			return c, s, err
		}
	case "hand":
		if c.Name, err = one("folder name"); err != nil {
			return c, s, err
		}
	default:
		return c, s, usageError{fmt.Sprintf("unknown tool %q (want %s)", tool, strings.Join(rules.Tools, ", "))}
	}
	return rules.TestCall(c, agentDir), s, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
