package rules

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Match is a `match` table: the same keys and meaning as in a rule. Empty
// fields mean "any". It is what a saved approval stores.
type Match struct {
	Cmd    []string `toml:"cmd,omitempty"`    // sol: argument-list prefix
	Path   []string `toml:"path,omitempty"`   // read, write, edit: globs, {agent} allowed
	Host   []string `toml:"host,omitempty"`   // fetch, egress: exact or "*." suffix
	Method []string `toml:"method,omitempty"` // fetch
	Scheme []string `toml:"scheme,omitempty"` // fetch; empty means https only
	Port   []int    `toml:"port,omitempty"`   // egress
	Node   []string `toml:"node,omitempty"`   // delegate
	Name   []string `toml:"name,omitempty"`   // hand
}

func (m Match) raw() *rawMatch {
	r := &rawMatch{}
	set := func(dst *stringList, v []string) {
		if len(v) > 0 {
			*dst = append(stringList{}, v...)
		}
	}
	set(&r.Cmd, m.Cmd)
	set(&r.Path, m.Path)
	set(&r.Host, m.Host)
	set(&r.Method, m.Method)
	set(&r.Scheme, m.Scheme)
	set(&r.Node, m.Node)
	set(&r.Name, m.Name)
	if len(m.Port) > 0 {
		r.Port = append(intList{}, m.Port...)
	}
	if len(r.present()) == 0 {
		return nil
	}
	return r
}

// ExactMatch returns the narrowest match for c, the one a confirmation prompt
// shows before saving an approval: the whole argument list for sol (still a
// prefix), the exact path, host, method, scheme, port, node or folder name.
func ExactMatch(c Call) Match {
	c = normalize(c)
	switch c.Tool {
	case "sol":
		return Match{Cmd: c.Cmd}
	case "read", "write", "edit":
		return Match{Path: []string{escapeGlob(c.Path)}}
	case "fetch":
		m := Match{Host: []string{c.Host}, Scheme: []string{c.Scheme}}
		if c.Method != "" {
			m.Method = []string{c.Method}
		}
		return m
	case "egress":
		return Match{Host: []string{c.Host}, Port: []int{c.Port}}
	case "delegate":
		return Match{Node: []string{c.Node}}
	case "hand":
		return Match{Name: []string{c.Name}}
	}
	return Match{}
}

// approval is a compiled saved approval.
type approval struct {
	tool  string
	match matcher
	desc  string
}

func (a *approval) matches(c Call) bool {
	if a.tool != c.Tool {
		return false
	}
	ok, _ := a.match.matches(c)
	return ok
}

// String describes the approval as "tool {key = value, ...}".
func (a *approval) String() string { return a.desc }

type rawApproval struct {
	Tool  string    `toml:"tool"`
	Match *rawMatch `toml:"match"`
}

type approvalsFileT struct {
	Approval []rawApproval `toml:"approval"`
}

// fileApproval is the form SaveApproval writes.
type fileApproval struct {
	Tool  string `toml:"tool"`
	Match *Match `toml:"match,omitempty"`
}

func compileApproval(env *env, tool string, m *rawMatch) (*approval, error) {
	if !knownTool(tool) {
		return nil, fmt.Errorf("unknown tool %q", tool)
	}
	if tool != "shell" && len(m.present()) == 0 {
		return nil, fmt.Errorf("an approval for %s needs a match; an empty one would approve every %s confirmation", tool, tool)
	}
	cm, err := compileMatch(env, []string{tool}, m)
	if err != nil {
		return nil, err
	}
	return &approval{tool: tool, match: cm, desc: describeApproval(tool, m)}, nil
}

func describeApproval(tool string, m *rawMatch) string {
	if m == nil {
		return tool
	}
	var parts []string
	add := func(k string, v any, set bool) {
		if set {
			parts = append(parts, fmt.Sprintf("%s = %q", k, v))
		}
	}
	add("cmd", []string(m.Cmd), m.Cmd != nil)
	add("path", []string(m.Path), m.Path != nil)
	add("host", []string(m.Host), m.Host != nil)
	add("method", []string(m.Method), m.Method != nil)
	add("scheme", []string(m.Scheme), m.Scheme != nil)
	if m.Port != nil {
		parts = append(parts, fmt.Sprintf("port = %v", []int(m.Port)))
	}
	add("node", []string(m.Node), m.Node != nil)
	add("name", []string(m.Name), m.Name != nil)
	return tool + " {" + strings.Join(parts, ", ") + "}"
}

// parseApprovals compiles the content of approvals.toml.
func parseApprovals(env *env, file string, data []byte) ([]*approval, error) {
	var af approvalsFileT
	if err := decodeStrict(file, data, &af); err != nil {
		return nil, err
	}
	var out []*approval
	var errs []error
	for i, ra := range af.Approval {
		a, err := compileApproval(env, ra.Tool, ra.Match)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: approval %d: %w", file, i+1, err))
			continue
		}
		out = append(out, a)
	}
	return out, errors.Join(errs...)
}

// loadApprovals reads approvals.toml; a missing file means no approvals.
func loadApprovals(env *env, file string) ([]*approval, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseApprovals(env, file, data)
}

// SaveApproval appends a saved approval for tool and m to approvals.toml and
// makes it active at once. The file is replaced atomically (temporary file,
// fsync, rename), so a crash leaves either the old or the new file. An approval
// only ever settles a confirm; it never changes a deny or a hard floor.
func (e *Engine) SaveApproval(tool string, m Match) error {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()

	a, err := compileApproval(e.env, tool, m.raw())
	if err != nil {
		return fmt.Errorf("approval: %w", err)
	}
	file := filepath.Join(e.cfg.RulesDir, approvalsFile)
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := parseApprovals(e.env, file, old); err != nil {
		return fmt.Errorf("not saving an approval while %s has errors: %w", approvalsFile, err)
	}

	var buf bytes.Buffer
	buf.Write(old)
	if len(old) == 0 {
		buf.WriteString("# Saved approvals. Each one settles a matching confirm; none can override a deny.\n")
	} else if old[len(old)-1] != '\n' {
		buf.WriteByte('\n')
	}
	fmt.Fprintf(&buf, "\n# saved %s\n", time.Now().UTC().Format(time.RFC3339))
	fa := fileApproval{Tool: tool}
	if m.raw() != nil {
		mm := m
		fa.Match = &mm
	}
	if err := toml.NewEncoder(&buf).Encode(struct {
		Approval []fileApproval `toml:"approval"`
	}{[]fileApproval{fa}}); err != nil {
		return err
	}
	// Re-read what we are about to write, so a bug here can never leave a file
	// that breaks the next Reload.
	if _, err := parseApprovals(e.env, file, buf.Bytes()); err != nil {
		return fmt.Errorf("approval would not read back: %w", err)
	}
	if err := writeAtomic(file, buf.Bytes()); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != nil {
		st := *e.state
		st.approvals = append(append([]*approval(nil), st.approvals...), a)
		e.state = &st
	}
	return nil
}

func writeAtomic(file string, data []byte) error {
	dir := filepath.Dir(file)
	f, err := os.CreateTemp(dir, ".approvals-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}
