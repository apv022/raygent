package rules

import (
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

// RunSecrets is the directory Podman mounts secrets in. read never returns it.
const RunSecrets = "/run/secrets"

// protectedDirs are the agent/ subdirectories the file tools never write.
var protectedDirs = []string{"rules", "skills", "schedules", "sessions"}

// protectedFiles are the agent/ top-level files the file tools never write.
var protectedFiles = []string{"AGENT.md", "config.toml"}

// metadataPrefixes are link-local and cloud metadata ranges no fetch or sandbox
// connection may reach.
var metadataPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fd00:ec2::254/128"), // AWS IPv6 metadata
}

// metadataHosts are metadata service names that resolve to the ranges above.
var metadataHosts = []string{"metadata.google.internal", "metadata.goog"}

// env is what the hard floors and path patterns need to know about this node.
type env struct {
	agentDirs      []string // clean slash paths: as configured, and with symlinks resolved
	secretFiles    []string // the secrets file, both forms
	localRules     []string // the node-local rules file, both forms
	forbiddenHosts map[string]bool
}

func newEnv(cfg Config) *env {
	e := &env{forbiddenHosts: map[string]bool{}}
	e.agentDirs = pathForms(cfg.AgentDir)
	if cfg.StateDir != "" && cfg.StateDir != cfg.AgentDir {
		e.agentDirs = append(e.agentDirs, pathForms(cfg.StateDir)...) // after the brain: [0] stays the brain
	}
	e.secretFiles = pathForms(cfg.SecretsFile)
	e.localRules = pathForms(cfg.LocalRules)
	for _, h := range cfg.ForbiddenHosts {
		if strings.Contains(h, "://") {
			if u, err := url.Parse(h); err == nil {
				h = u.Hostname()
			}
		}
		if h = normalizeHost(h); h != "" {
			e.forbiddenHosts[h] = true
		}
	}
	return e
}

// pathForms returns p cleaned, plus its symlink-resolved form if that differs,
// so a floor holds whether or not the caller resolved the agent directory.
func pathForms(p string) []string {
	if p == "" {
		return nil
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	out := []string{path.Clean(filepath.ToSlash(abs))}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		if r = path.Clean(filepath.ToSlash(r)); r != out[0] {
			out = append(out, r)
		}
	}
	return out
}

// under reports whether p is dir or inside it, and the rest of p after dir.
// The comparison ignores case, so a case-insensitive file system cannot be used
// to step around a floor; that only ever makes a floor wider.
func under(p, dir string) (string, bool) {
	if dir == "/" {
		return strings.TrimPrefix(p, "/"), strings.HasPrefix(p, "/")
	}
	if len(p) < len(dir) || !strings.EqualFold(p[:len(dir)], dir) {
		return "", false
	}
	if len(p) == len(dir) {
		return "", true
	}
	if p[len(dir)] != '/' {
		return "", false
	}
	return p[len(dir)+1:], true
}

func underAny(p string, dirs []string) bool {
	for _, d := range dirs {
		if _, ok := under(p, d); ok {
			return true
		}
	}
	return false
}

// floor returns the reason a hard floor denies c (normalised), or "".
func (e *env) floor(c Call) string {
	switch c.Tool {
	case "read", "write", "edit":
		if c.Path == "" || !strings.HasPrefix(c.Path, "/") {
			return "hard floor: file tools need an absolute, resolved path"
		}
		if c.Tool == "read" {
			if underAny(c.Path, []string{RunSecrets}) || underAny(c.Path, e.secretFiles) {
				return "hard floor: read never returns secrets"
			}
			return ""
		}
		for _, d := range e.agentDirs {
			rel, ok := under(c.Path, d)
			if !ok || rel == "" {
				continue
			}
			first, _, _ := strings.Cut(rel, "/")
			for _, p := range protectedDirs {
				if strings.EqualFold(first, p) {
					return "hard floor: the file tools never write " + p + "/ in the agent directory"
				}
			}
			for _, f := range protectedFiles {
				if strings.EqualFold(rel, f) {
					return "hard floor: the file tools never write " + f + " in the agent directory"
				}
			}
		}
		if underAny(c.Path, e.localRules) {
			return "hard floor: the file tools never write the node-local rules file"
		}
		if underAny(c.Path, []string{RunSecrets}) || underAny(c.Path, e.secretFiles) {
			return "hard floor: the file tools never write secrets"
		}
	case "fetch", "egress":
		if c.Host == "" {
			return "hard floor: " + c.Tool + " needs a host"
		}
		if c.Tool == "fetch" && e.forbiddenHosts[c.Host] {
			return "hard floor: fetch never reaches the model provider's endpoint"
		}
		if contains(metadataHosts, c.Host) {
			return "hard floor: never reach a cloud metadata service"
		}
		if a, ok := literalIP(c.Host); ok {
			for _, p := range metadataPrefixes {
				if p.Contains(a) {
					return "hard floor: never reach link-local or metadata addresses (" + p.String() + ")"
				}
			}
		}
	case "sol", "shell", "delegate", "hand":
	default:
		return "hard floor: unknown tool " + `"` + c.Tool + `"`
	}
	return ""
}

// taintsByDefault is whether c's result taints the session before any rule's
// `taints` applies (spec section 6, Taint).
func (e *env) taintsByDefault(c Call) bool {
	switch c.Tool {
	case "fetch", "egress":
		return true
	case "read":
		for _, d := range e.agentDirs {
			// Case-sensitive here: being inside agent/ makes a read less
			// restrictive, so it must be exact.
			if c.Path == d || strings.HasPrefix(c.Path, strings.TrimSuffix(d, "/")+"/") {
				return false
			}
		}
		return true
	}
	return false
}
