package tools

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/apv022/raygent/internal/fileops"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
)

// The file tools complement the shell in the same place (place.go): read, search, edit, write
// and patch. internal/fileops does the work; here arguments become a request and a rules.Call.

func fileTools(p *place) []Tool {
	return []Tool{&readTool{p}, &searchTool{p}, &editTool{p}, &writeTool{p}, &patchTool{p}}
}

func (t *readTool) where() *place   { return t.p }
func (t *searchTool) where() *place { return t.p }
func (t *editTool) where() *place   { return t.p }
func (t *writeTool) where() *place  { return t.p }
func (t *patchTool) where() *place  { return t.p }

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

// prepared is a file call: a request for the place, decided on by the rules as one path.
func (p *place) prepared(s *Session, tool string, q fileops.Request, rule string) *Prepared {
	effect := EffectChange
	if tool == "read" {
		effect = EffectRead
	}
	return &Prepared{Effect: effect, Folder: p.local || !p.host(), Rule: rules.Call{Tool: tool, Path: rule},
		Run: func(ctx context.Context) Result { return p.file(ctx, s, q) }}
}

// readTool reads a file or lists a folder.
type readTool struct{ p *place }

func (t *readTool) Def() llm.Tool {
	return llm.Tool{Name: "read",
		Description: "Read a text file with line numbers, list a folder, or describe an image or PDF. Relative paths start in the shell's folder.",
		Parameters: schema(map[string]any{
			"path":   str("File or folder"),
			"offset": integer("First line, from 1; negative counts from the end. PDF: page"),
			"limit":  integer("Number of lines"),
			"region": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "minItems": 4, "maxItems": 4, "description": "Image part to enlarge: x, y, width, height"},
		}, "path")}
}

func (t *readTool) Prepare(s *Session, args string) (*Prepared, error) {
	p := t.p.at(s)
	var a struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
		Region []int  `json:"region"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Limit < 0 {
		return nil, errors.New("limit must not be negative")
	}
	q := fileops.Request{Op: "read", Offset: a.Offset, Limit: a.Limit}
	if len(a.Region) > 0 {
		if len(a.Region) != 4 || a.Region[0] < 0 || a.Region[1] < 0 || a.Region[2] <= 0 || a.Region[3] <= 0 {
			return nil, errors.New("region needs x, y, width and height")
		}
		copy(q.Region[:], a.Region)
	}
	var rule string
	var err error
	if q.Path, rule, err = p.path(s, a.Path, false); err != nil {
		return nil, err
	}
	return p.prepared(s, "read", q, rule), nil
}

// searchTool finds text or files.
type searchTool struct{ p *place }

func (t *searchTool) Def() llm.Tool {
	return llm.Tool{Name: "search",
		Description: "Find text in files (regular expression), or with files true find files by name. Leaves out what git ignores.",
		Parameters: schema(map[string]any{
			"pattern":     str("What to find; with files true a name or part of a path"),
			"path":        str("File or folder to look in; default the shell's folder"),
			"glob":        str("Only files like this, e.g. *.go or src/**/*.ts"),
			"files":       boolean("Find files by name, not contents"),
			"context":     integer("Lines around each match"),
			"ignore_case": boolean("Ignore case"),
			"literal":     boolean("Take pattern as plain text"),
			"all":         boolean("Include ignored files"),
			"limit":       integer("Most matches, default 200"),
		})}
}

func (t *searchTool) Prepare(s *Session, args string) (*Prepared, error) {
	p := t.p.at(s)
	var a struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		Glob       string `json:"glob"`
		Files      bool   `json:"files"`
		Context    int    `json:"context"`
		IgnoreCase bool   `json:"ignore_case"`
		Literal    bool   `json:"literal"`
		All        bool   `json:"all"`
		Limit      int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Pattern == "" && a.Glob == "" {
		return nil, errors.New("pattern is empty. To list files give files true with a glob such as **/*.go")
	}
	if a.Pattern == "" {
		a.Files = true
	}
	path, rule, err := p.path(s, cmp.Or(a.Path, "."), false)
	if err != nil {
		return nil, err
	}
	return p.prepared(s, "read", fileops.Request{Op: "search", Path: path, Pattern: a.Pattern, Glob: a.Glob, Files: a.Files, Context: max(a.Context, 0),
		IgnoreCase: a.IgnoreCase, Literal: a.Literal, All: a.All, Limit: max(a.Limit, 0)}, rule), nil
}

// editTool replaces pieces of text in one file.
type editTool struct{ p *place }

func (t *editTool) Def() llm.Tool {
	return llm.Tool{Name: "edit",
		Description: "Replace text in a file. old must match one place, so copy enough of it from the file. Several edits apply in order, all or none.",
		Parameters: schema(map[string]any{
			"path": str("File"),
			"old":  str("Text to replace"),
			"new":  str("New text"),
			"all":  boolean("Replace every match"),
			"edits": map[string]any{"type": "array", "description": "Several replacements, instead of old and new", "items": map[string]any{"type": "object",
				"properties": map[string]any{"old": map[string]any{"type": "string"}, "new": map[string]any{"type": "string"}, "all": map[string]any{"type": "boolean"}}, "required": []string{"old", "new"}, "additionalProperties": false}},
		}, "path")}
}

func (t *editTool) Prepare(s *Session, args string) (*Prepared, error) {
	p := t.p.at(s)
	var a struct {
		Path  string         `json:"path"`
		Old   string         `json:"old"`
		New   *string        `json:"new"`
		All   bool           `json:"all"`
		Edits []fileops.Edit `json:"edits"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Old != "" || a.New != nil && len(a.Edits) == 0 {
		if a.Old == "" || a.New == nil {
			return nil, errors.New("old (not empty) and new are required. Use write to create a file")
		}
		a.Edits = append([]fileops.Edit{{Old: a.Old, New: *a.New, All: a.All}}, a.Edits...)
	}
	if len(a.Edits) == 0 {
		return nil, errors.New("give old and new, or edits")
	}
	var values []string
	for _, e := range a.Edits {
		if e.Old == "" {
			return nil, errors.New("old must not be empty")
		}
		values = append(values, e.New)
	}
	if err := p.clean(values...); err != nil {
		return nil, err
	}
	path, rule, err := p.path(s, a.Path, true)
	if err != nil {
		return nil, err
	}
	return p.prepared(s, "edit", fileops.Request{Op: "edit", Path: path, Edits: a.Edits}, rule), nil
}

// writeTool creates or replaces a file.
type writeTool struct{ p *place }

func (t *writeTool) Def() llm.Tool {
	return llm.Tool{Name: "write", Description: "Create a file, or replace all of it. Missing folders are made.",
		Parameters: schema(map[string]any{"path": str("File"), "content": str("The whole content")}, "path", "content")}
}

func (t *writeTool) Prepare(s *Session, args string) (*Prepared, error) {
	p := t.p.at(s)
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
	if err := p.clean(*a.Content); err != nil {
		return nil, err
	}
	path, rule, err := p.path(s, a.Path, true)
	if err != nil {
		return nil, err
	}
	return p.prepared(s, "write", fileops.Request{Op: "write", Path: path, Content: *a.Content}, rule), nil
}

// patchTool changes several files at once.
type patchTool struct{ p *place }

const patchHelp = `Change several files at once, all or none. Format:
*** Begin Patch
*** Update File: path
@@ a line above the change, to find the place
 unchanged line
-old line
+new line
*** Add File: path
+every line of it
*** Delete File: path
*** End Patch
After Update File, "*** Move to: path" renames it.`

func (t *patchTool) Def() llm.Tool {
	return llm.Tool{Name: "patch", Description: patchHelp, Parameters: schema(map[string]any{"patch": str("The patch")}, "patch")}
}

func (t *patchTool) Prepare(s *Session, args string) (*Prepared, error) {
	p := t.p.at(s)
	var a struct {
		Patch string `json:"patch"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	paths, err := fileops.PatchPaths(a.Patch)
	if err != nil {
		return nil, err
	}
	if err := p.clean(a.Patch); err != nil {
		return nil, err
	}
	var calls []rules.Call
	for _, f := range paths {
		_, rule, err := p.path(s, f, true)
		if err != nil {
			return nil, err
		}
		calls = append(calls, rules.Call{Tool: "edit", Path: rule})
	}
	pr := p.prepared(s, "edit", fileops.Request{Op: "patch", Patch: a.Patch}, calls[0].Path)
	pr.Also = calls[1:]
	return pr, nil
}

// listTool is the older name for reading a folder.
type listTool struct{ p *place }

func (t *listTool) Def() llm.Tool {
	return llm.Tool{Name: "list", Description: "List a folder.", Parameters: schema(map[string]any{"path": str("Folder")})}
}

func (t *listTool) Prepare(s *Session, args string) (*Prepared, error) {
	p := t.p.at(s)
	var a struct {
		Path string `json:"path"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	path, rule, err := p.path(s, cmp.Or(a.Path, "."), false)
	if err != nil {
		return nil, err
	}
	return p.prepared(s, "read", fileops.Request{Op: "list", Path: path}, rule), nil
}
