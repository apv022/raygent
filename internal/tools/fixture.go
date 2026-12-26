package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/runner"
)

// Keep only the last passing program in the live session. The receipt binds
// parallel calls to their own source and synthetic data, never to a grant.
type fixture struct {
	ID                              string
	Language, Source, Input, Output string
}

// skillTestTool proves a small program on made-up input before it is saved as a skill.
type skillTestTool struct{ p *place }

func (t *skillTestTool) where() *place { return t.p }

func (t *skillTestTool) Def() llm.Tool {
	return llm.Tool{Name: "skill_test", Description: "Run a small program for a new skill once on made-up input, in the offline Workbox. The input is in input.txt beside it. A pass returns the fixture_id that skill_save wants.",
		Parameters: schema(map[string]any{
			"language": map[string]any{"type": "string", "enum": []string{"python", "sh"}},
			"script":   str("The program"),
			"input":    str("Content of input.txt"),
			"expect":   str("The exact output, newline included"),
		}, "script", "input", "expect")}
}

func (t *skillTestTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct{ Language, Script, Input, Expect string }
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if err := t.p.clean(a.Script, a.Input); err != nil {
		return nil, err
	}
	test, err := prepareFixture(s, t.p.boxes, a.Language, a.Script, a.Input, a.Expect)
	if err != nil {
		return nil, err
	}
	return &Prepared{Folder: true, Rule: rules.Call{Tool: "shell"}, Run: func(ctx context.Context) Result {
		out, i, err := t.p.exactly(ctx, s, test.Language, test.Source, map[string]string{"input.txt": test.Input})
		if err != nil {
			return errorf("%v", err)
		}
		return s.recordFixture(test, out, i)
	}}, nil
}

func prepareFixture(s *Session, box boxes, lang, source, input, want string) (fixture, error) {
	if s == nil || s.tainted() || s.untrustedSeen() {
		return fixture{}, errors.New("test reusable scripts in a clean chat with owner-specified requirements, never retrieved code")
	}
	if p, ok := box.(*runner.Podman); ok && (p.Network || p.Layout == nil) {
		return fixture{}, errors.New("script fixtures need the offline Chat Workbox")
	}
	if lang == "" {
		lang = "python"
	}
	if (lang != "sh" && lang != "python") || strings.TrimSpace(input) == "" || strings.TrimSpace(want) == "" || len(input) > 2048 || len(want) > 2048 || len(source) > 4096 {
		return fixture{}, errors.New("use sh or python (4096 bytes), with input and expect (2048 bytes each)")
	}
	if learn.Sensitive(source + "\n" + input + "\n" + want) {
		return fixture{}, learn.ErrSecret
	}
	f := fixture{Language: lang, Source: source, Input: input, Output: want}
	b, _ := json.Marshal(f)
	f.ID = fmt.Sprintf("%x", sha256.Sum256(b))[:24]
	return f, nil
}

func (s *Session) recordFixture(f fixture, out string, i proc.Info) Result {
	if i.State != proc.Exited || *i.ExitCode != 0 || out != f.Output {
		return errorf("fixture failed. Expected exact output %q, observed %q. No receipt.\n%s", f.Output, out, How(i))
	}
	s.mu.Lock()
	s.tested = f
	s.mu.Unlock()
	return Result{Output: fmt.Sprintf("Fixture passed [exit 0]. Output %q. Use skill_save with fixture_id %q and the same exact example_input and example_output for owner review.", out, f.ID)}
}

func (s *Session) attachFixture(id string, d *learn.Draft) error {
	if s == nil {
		return errors.New("missing test session")
	}
	s.mu.Lock()
	f := s.tested
	s.mu.Unlock()
	if f.ID != id || f.Input != d.ExampleInput || f.Output != d.ExampleOutput {
		return errors.New("no matching passing fixture in this session. Use skill_test, then the latest fixture_id")
	}
	d.ScriptLanguage, d.Script = f.Language, f.Source
	return nil
}
