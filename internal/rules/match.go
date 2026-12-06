package rules

import (
	"errors"
	"fmt"
	"net/netip"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// matcher is a compiled `match`. A nil field means the key was missing ("any"),
// except schemes: missing means https only.
type matcher struct {
	cmd     []string
	paths   []glob
	hosts   []string
	methods []string
	schemes []string
	ports   []int
	nodes   []string
	names   []string
}

// matches reports whether c (already normalised) satisfies m, and why.
func (m matcher) matches(c Call) (bool, []string) {
	var why []string
	if m.cmd != nil {
		if len(c.Cmd) < len(m.cmd) {
			return false, nil
		}
		for i, a := range m.cmd {
			if c.Cmd[i] != a {
				return false, nil
			}
		}
		why = append(why, fmt.Sprintf("cmd starts with %q", m.cmd))
	}
	if m.paths != nil {
		hit := ""
		for _, g := range m.paths {
			if g.match(c.Path) {
				hit = g.orig
				break
			}
		}
		if hit == "" {
			return false, nil
		}
		why = append(why, fmt.Sprintf("path matches %q", hit))
	}
	if m.hosts != nil {
		hit := ""
		for _, h := range m.hosts {
			if hostMatch(h, c.Host) {
				hit = h
				break
			}
		}
		if hit == "" {
			return false, nil
		}
		why = append(why, fmt.Sprintf("host matches %q", hit))
	}
	if c.Tool == "fetch" {
		schemes := m.schemes
		if schemes == nil {
			schemes = []string{"https"}
		}
		if !contains(schemes, c.Scheme) {
			return false, nil
		}
		if m.schemes != nil {
			why = append(why, fmt.Sprintf("scheme %s", c.Scheme))
		}
	}
	if m.methods != nil {
		if !contains(m.methods, c.Method) {
			return false, nil
		}
		why = append(why, fmt.Sprintf("method %s", c.Method))
	}
	if m.ports != nil {
		ok := false
		for _, p := range m.ports {
			ok = ok || p == c.Port
		}
		if !ok {
			return false, nil
		}
		why = append(why, fmt.Sprintf("port %d", c.Port))
	}
	if m.nodes != nil {
		if !contains(m.nodes, c.Node) {
			return false, nil
		}
		why = append(why, fmt.Sprintf("node %q", c.Node))
	}
	if m.names != nil {
		if !contains(m.names, c.Name) {
			return false, nil
		}
		why = append(why, fmt.Sprintf("name %q", c.Name))
	}
	return true, why
}

// normalize returns c in the form rules match against: a cleaned slash path,
// a lower-case host without brackets or a trailing dot, an upper-case method and
// a lower-case scheme.
func normalize(c Call) Call {
	c.Tool = strings.TrimSpace(c.Tool)
	if c.Path != "" {
		c.Path = path.Clean(filepath.ToSlash(c.Path))
	}
	c.Host = normalizeHost(c.Host)
	c.Method = strings.ToUpper(strings.TrimSpace(c.Method))
	c.Scheme = strings.ToLower(strings.TrimSpace(c.Scheme))
	c.Cmd = append([]string(nil), c.Cmd...)
	return c
}

func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return strings.TrimSuffix(h, ".")
}

// checkHostPattern validates and normalises a host pattern: an exact host, an IP
// literal, or "*." followed by a domain.
func checkHostPattern(h string) (string, error) {
	n := normalizeHost(h)
	if n == "" {
		return "", errors.New("empty host")
	}
	if _, err := netip.ParseAddr(n); err == nil {
		return n, nil
	}
	rest := strings.TrimPrefix(n, "*.")
	if rest == "" || strings.Contains(rest, "*") {
		return "", errors.New(`"*" is only allowed as a leading "*." (leave host out to mean any host)`)
	}
	if strings.ContainsAny(rest, ":/ @") {
		return "", errors.New("want a host name only (no scheme, port, path or user)")
	}
	return n, nil
}

// hostMatch reports whether host matches the pattern p: exact, or for "*.d" any
// host ending in ".d" (not d itself).
func hostMatch(p, host string) bool {
	if host == "" {
		return false
	}
	if strings.HasPrefix(p, "*.") {
		return strings.HasSuffix(host, p[1:]) && len(host) > len(p)-1
	}
	return p == host
}

// glob is a compiled path pattern. Segments are matched with path.Match; a
// segment "**" matches zero or more whole segments.
type glob struct {
	orig string // the pattern as written, for explanations
	src  string // after {agent} expansion and cleaning
	segs []string
}

func compileGlob(p string) (glob, error) {
	if !strings.HasPrefix(p, "/") {
		return glob{}, errors.New("path patterns must be absolute (start with / or {agent})")
	}
	p = path.Clean(p)
	g := glob{orig: p, src: p}
	for _, s := range splitPath(p) {
		if s == "**" {
			if n := len(g.segs); n > 0 && g.segs[n-1] == "**" {
				continue // a/**/**/b is a/**/b
			}
		} else {
			if strings.Contains(s, "**") {
				return glob{}, fmt.Errorf("%q: ** must be a whole path segment", s)
			}
			if _, err := path.Match(s, ""); err != nil {
				return glob{}, fmt.Errorf("%q: %w", s, err)
			}
		}
		g.segs = append(g.segs, s)
	}
	return g, nil
}

// splitPath splits a clean absolute path into its segments; "/" has none.
func splitPath(p string) []string {
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// match reports whether the clean absolute path p matches g.
func (g glob) match(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	return matchSegs(g.segs, splitPath(p))
}

func matchSegs(pat, s []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(s); i++ {
				if matchSegs(pat[1:], s[i:]) {
					return true
				}
			}
			return false
		}
		if len(s) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], s[0]); !ok {
			return false
		}
		pat, s = pat[1:], s[1:]
	}
	return len(s) == 0
}

// escapeGlob quotes the characters path.Match treats specially, so s matches
// only itself.
func escapeGlob(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*', '?', '[', ']', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// hasMeta reports whether s has any glob metacharacter.
func hasMeta(s string) bool { return strings.ContainsAny(s, `*?[\`) }

// literalIP parses host as an IP address, including the legacy forms a resolver
// may accept ("2852039166", "0xa9.0xfe.0xa9.0xfe", "169.254.43518").
func literalIP(host string) (netip.Addr, bool) {
	h := normalizeHost(host)
	if a, err := netip.ParseAddr(h); err == nil {
		return a.WithZone("").Unmap(), true
	}
	return legacyIPv4(h)
}

// legacyIPv4 parses inet_aton forms: one to four parts, each decimal, octal
// (leading 0) or hex (0x); the last part fills the remaining bytes.
func legacyIPv4(h string) (netip.Addr, bool) {
	parts := strings.Split(h, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		base := 10
		switch {
		case len(p) > 2 && (p[:2] == "0x" || p[:2] == "0X"):
			base, p = 16, p[2:]
		case len(p) > 1 && p[0] == '0':
			base, p = 8, p[1:]
		}
		if p == "" || strings.ContainsAny(p, "+-_") {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(p, base, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var n uint64
	last := len(vals) - 1
	for i := 0; i < last; i++ {
		if vals[i] > 255 {
			return netip.Addr{}, false
		}
		n |= vals[i] << (24 - 8*uint(i))
	}
	if vals[last] >= 1<<(8*uint(4-last)) {
		return netip.Addr{}, false
	}
	n |= vals[last]
	return netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}), true
}
