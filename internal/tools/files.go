package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
)

// maxReadBytes bounds what read loads into memory. The core caps what the model
// sees much lower; this only protects the process from a huge file.
const maxReadBytes = 8 << 20

// workspace is where relative paths point.
func (c Config) workspace() string { return filepath.Join(c.stateDir(), "workspace") }

func (c Config) stateDir() string {
	if c.StateDir != "" {
		return c.StateDir
	}
	return c.AgentDir
}

// base is where relative paths resolve: the working directory, else the workspace.
func (c Config) base() string {
	if c.WorkDir != "" {
		return c.WorkDir
	}
	return c.workspace()
}

// fsAs runs f as the shell user when p is in the workspace (the part the shell can change);
// see asUser. Elsewhere, and with no shell user configured, f runs as the core.
func (c Config) fsAs(p string, f func() error) error {
	ws := c.workspace() + string(filepath.Separator)
	if c.ShellUID > 0 && (strings.HasPrefix(p+string(filepath.Separator), ws)) {
		return asUser(c.ShellUID, c.ShellGID, f)
	}
	return f()
}

// AsShellUser runs f as the shell user when p is in the workspace; for the core's own writes
// there (saved outputs).
func (c Config) AsShellUser(p string, f func() error) error { return c.fsAs(p, f) }

func (c Config) run(p string, f func() Result) Result {
	var r Result
	if err := c.fsAs(p, func() error { r = f(); return nil }); err != nil {
		return errorf("%v", err)
	}
	return r
}

// readTool reads a text file, optionally a range of lines.
type readTool struct{ cfg Config }

func (t *readTool) Def() llm.Tool {
	return llm.Tool{
		Name:        "read",
		Description: "Read a text file. Relative paths are in the working directory.",
		Parameters: schema(map[string]any{
			"path":   str("File path"),
			"offset": integer("First line, from 1"),
			"limit":  integer("Number of lines"),
		}, "path"),
	}
}

func (t *readTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Offset < 0 || a.Limit < 0 {
		return nil, errors.New("offset and limit must not be negative")
	}
	p, err := ResolvePath(t.cfg.base(), a.Path)
	if err != nil {
		return nil, err
	}
	if err := checkReadable(t.cfg.SecretsPath, p); err != nil {
		return nil, err
	}
	return &Prepared{
		Rule: rules.Call{Tool: "read", Path: p},
		Run: func(context.Context) Result {
			return t.cfg.run(p, func() Result { return readLines(p, a.Offset, a.Limit) })
		},
	}, nil
}

// readLines returns lines offset..offset+limit-1 (1-based; zero means from the
// start / to the end) of the file at p.
func readLines(p string, offset, limit int) Result {
	f, err := os.Open(p)
	if err != nil {
		return errorf("%v", err)
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.IsDir() {
		return errorf("%s is a directory; use shell to list it", p)
	}
	br := bufio.NewReader(f)
	if head, _ := br.Peek(8000); bytes.IndexByte(head, 0) >= 0 {
		return errorf("%s looks binary; not shown", p)
	}
	start := max(offset, 1)
	var out strings.Builder
	for n := 1; ; n++ {
		line, err := br.ReadString('\n')
		if n >= start {
			out.WriteString(line)
		}
		if out.Len() > maxReadBytes {
			out.WriteString("\n[stopped reading at 8 MiB; use offset and limit]")
			break
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return errorf("%v", err)
		}
		if limit > 0 && n >= start+limit-1 {
			break
		}
	}
	if out.Len() == 0 {
		return Result{Output: "(empty)"}
	}
	return Result{Output: out.String()}
}

// writeTool creates or replaces a file.
type writeTool struct{ cfg Config }

func (t *writeTool) Def() llm.Tool {
	return llm.Tool{
		Name:        "write",
		Description: "Create or replace a file. Relative paths are in the working directory.",
		Parameters: schema(map[string]any{
			"path":    str("File path"),
			"content": str("Full file content"),
		}, "path", "content"),
	}
}

func (t *writeTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a struct {
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Content == nil {
		return nil, errors.New("content is required")
	}
	p, err := t.cfg.writablePath(a.Path)
	if err != nil {
		return nil, err
	}
	return &Prepared{
		Rule: rules.Call{Tool: "write", Path: p},
		Run: func(context.Context) Result {
			return t.cfg.run(p, func() Result {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return errorf("%v", err)
				}
				if err := writeFile(p, []byte(*a.Content), 0o644); err != nil {
					return errorf("%v", err)
				}
				return Result{Output: fmt.Sprintf("wrote %d bytes to %s", len(*a.Content), p)}
			})
		},
	}, nil
}

// writablePath resolves p and applies the write hard floor.
func (c Config) writablePath(p string) (string, error) {
	r, err := ResolvePath(c.base(), p)
	if err != nil {
		return "", err
	}
	for _, d := range []string{c.AgentDir, c.stateDir()} {
		if err := checkWritable(d, r); err != nil {
			return "", err
		}
	}
	return r, nil
}

// writeFile writes without following a symlink at p.
func writeFile(p string, b []byte, mode os.FileMode) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|oNoFollow, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// editTool replaces one exact, unique piece of text in a file.
type editTool struct{ cfg Config }

func (t *editTool) Def() llm.Tool {
	return llm.Tool{
		Name:        "edit",
		Description: "Replace one exact, unique occurrence of old with new in a file.",
		Parameters: schema(map[string]any{
			"path": str("File path"),
			"old":  str("Exact text to replace; must occur once"),
			"new":  str("Replacement text"),
		}, "path", "old", "new"),
	}
}

func (t *editTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a struct {
		Path string  `json:"path"`
		Old  string  `json:"old"`
		New  *string `json:"new"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Old == "" || a.New == nil {
		return nil, errors.New("old (non-empty) and new are required")
	}
	p, err := t.cfg.writablePath(a.Path)
	if err != nil {
		return nil, err
	}
	return &Prepared{
		Rule: rules.Call{Tool: "edit", Path: p},
		Run:  func(context.Context) Result { return t.cfg.run(p, func() Result { return editFile(p, a.Old, *a.New) }) },
	}, nil
}

func editFile(p, old, repl string) Result {
	f, err := os.OpenFile(p, os.O_RDONLY|oNoFollow, 0)
	if err != nil {
		return errorf("%v", err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return errorf("%v", err)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	f.Close()
	if err != nil {
		return errorf("%v", err)
	}
	if len(b) > maxReadBytes {
		return errorf("%s is larger than 8 MiB; edit it with shell", p)
	}
	switch n := strings.Count(string(b), old); n {
	case 0:
		return errorf("old text not found in %s", p)
	case 1:
	default:
		return errorf("old text occurs %d times in %s; include more context so it is unique", n, p)
	}
	out := strings.Replace(string(b), old, repl, 1)
	if err := writeFile(p, []byte(out), st.Mode().Perm()); err != nil {
		return errorf("%v", err)
	}
	return Result{Output: "edited " + p}
}

// listTool lists a directory, so a node without a shell can still look around.
type listTool struct{ cfg Config }

func (t *listTool) Def() llm.Tool {
	return llm.Tool{
		Name:        "list",
		Description: "List a directory: names, with / after folders and sizes for files. Relative paths are in the working directory.",
		Parameters:  schema(map[string]any{"path": str("Directory path; default the workspace")}),
	}
}

func (t *listTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Path == "" {
		a.Path = "."
	}
	p, err := ResolvePath(t.cfg.base(), a.Path)
	if err != nil {
		return nil, err
	}
	if err := checkReadable(t.cfg.SecretsPath, p); err != nil {
		return nil, err
	}
	return &Prepared{
		// Listing is reading, as far as the rules are concerned.
		Rule: rules.Call{Tool: "read", Path: p},
		Run: func(context.Context) Result {
			return t.cfg.run(p, func() Result {
				ents, err := os.ReadDir(p)
				if err != nil {
					return errorf("%v", err)
				}
				var b strings.Builder
				for i, e := range ents {
					if i == 500 {
						fmt.Fprintf(&b, "… and %d more\n", len(ents)-500)
						break
					}
					switch info, err := e.Info(); {
					case e.IsDir():
						b.WriteString(e.Name() + "/\n")
					case err == nil && info.Mode().IsRegular():
						fmt.Fprintf(&b, "%s  %d\n", e.Name(), info.Size())
					default:
						b.WriteString(e.Name() + "\n")
					}
				}
				if b.Len() == 0 {
					return Result{Output: "(empty)"}
				}
				return Result{Output: b.String()}
			})
		},
	}, nil
}
