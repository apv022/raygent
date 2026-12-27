package tools

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/proc"
)

// runTool is the Chat shell as sessions from before the shell tool know it. Its calls are
// ordinary shell commands of the same place.
type runTool struct{ p *place }

func (t *runTool) where() *place { return t.p }

func (t *runTool) Def() llm.Tool {
	return llm.Tool{Name: "run", Description: "Shell (sh) or Python in the Workbox.",
		Parameters: schema(map[string]any{
			"language": map[string]any{"type": "string", "enum": []string{"python", "sh"}, "description": "Default python"},
			"script":   str("The program"),
			"files":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Input files beside the script, name -> text"},
			"project":  str("Folder under /work to run in, @last for the last one"),
		}, "script")}
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (t *runTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct {
		Language string            `json:"language"`
		Script   string            `json:"script"`
		Files    map[string]string `json:"files"`
		Project  string            `json:"project"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Script) == "" {
		return nil, errors.New("script is empty")
	}
	if a.Project == "@last" {
		return nil, errors.New("no successful project in this live chat. Supply an explicit relative folder under /work")
	}
	if a.Language != "" && a.Language != "python" && a.Language != "sh" {
		return nil, fmt.Errorf("language %q is not offered (python or sh)", a.Language)
	}
	values := []string{a.Script, a.Project}
	for n, v := range a.Files {
		if !safeName.MatchString(n) || n == "main.py" || n == "main.sh" {
			return nil, fmt.Errorf("file name %q is not allowed", n)
		}
		values = append(values, v)
	}
	if err := t.p.at(s).clean(values...); err != nil {
		return nil, err
	}
	dir := ""
	if pr := strings.Trim(strings.TrimSpace(a.Project), "/"); pr != "" {
		for _, c := range strings.Split(pr, "/") {
			if !safeName.MatchString(c) {
				return nil, fmt.Errorf("project %q: folder names are plain letters, digits, dot-inside, dash or underscore", a.Project)
			}
		}
		dir = "/work/" + pr
	}
	p := t.p.at(s)
	if p.host() && dir != "" {
		return nil, errors.New("project names a folder of the container, and this chat works on Host now. Use shell with a dir")
	}
	c := &command{p: p, text: a.Script, dir: p.start}
	if a.Language == "sh" && len(a.Files) == 0 && dir == "" {
		c.read = ClassifyShell(a.Script) == EffectRead
	} else {
		c.text = job(a.Language, a.Script, a.Files, dir)
	}
	pr := c.prepared(s, args)
	if len(outwardCalls("run", args, pr.Env)) > 0 {
		pr.Effect = EffectExternal
	} else if pr.Effect == EffectExternal {
		pr.Effect = EffectChange
	}
	run := pr.Run
	pr.Run = func(ctx context.Context) Result {
		r := run(ctx)
		if !r.IsError {
			s.rememberProject(a.Project)
		}
		return r
	}
	return pr, nil
}

// job is a script that puts a program and its files into a folder of their own and runs it there,
// or in dir.
func job(lang, script string, files map[string]string, dir string) string {
	main, bin := "main.py", "python3"
	if lang == "sh" {
		main, bin = "main.sh", "sh"
	}
	var b strings.Builder
	b.WriteString("d=$(mktemp -d /scratch/job-XXXXXX 2>/dev/null || mktemp -d) && cd \"$d\" || exit 1\n")
	put := func(name, text string) {
		fmt.Fprintf(&b, "base64 -d >%s <<'RAYGENT_FILE' || exit 1\n%s\nRAYGENT_FILE\n", name, base64.StdEncoding.EncodeToString([]byte(text)))
	}
	put(main, script)
	for _, n := range sortedKeys(files) {
		put(n, files[n])
	}
	if dir != "" {
		fmt.Fprintf(&b, "mkdir -p '%s' && cd '%s' || exit 1\n", dir, dir)
	}
	fmt.Fprintf(&b, "export JOB_DIR=\"$d\"\n%s \"$d/%s\"", bin, main)
	return b.String()
}

// exactly runs a program for a test and returns its output byte for byte.
func (p *place) exactly(ctx context.Context, s *Session, lang, script string, files map[string]string) (string, proc.Info, error) {
	box, err := p.box(ctx, s.ID)
	if err != nil {
		return "", proc.Info{}, err
	}
	pr, err := p.cfg.Procs.Start(ctx, box, proc.Spec{Session: s.ID, Command: job(lang, script, files, ""), Dir: p.start, Timeout: shellWait, Label: "test of a skill's script"})
	if err != nil {
		return "", proc.Info{}, err
	}
	if !pr.Watch(ctx, shellWait+10*time.Second, ended) {
		cutOff(ctx, pr, "")
	}
	b, _ := pr.Out().Range(0, 8<<10)
	return string(slices.Clone(b)), pr.Report(), nil
}
