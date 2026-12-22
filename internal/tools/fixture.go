package tools

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/runner"
)

// Keep only the last passing program in the live session. The receipt binds
// parallel calls to their own source and synthetic data, never to a grant.
type fixture struct {
	ID                              string
	Language, Source, Input, Output string
}

func prepareFixture(s *Session, box runner.Runner, lang, source, project string, files map[string]string, want string) (fixture, error) {
	if s == nil || s.tainted() || s.untrustedSeen() {
		return fixture{}, errors.New("test reusable scripts in a clean chat with owner-specified requirements, never retrieved code")
	}
	if p, ok := box.(*runner.Podman); ok && (p.Network || p.Layout == nil) {
		return fixture{}, errors.New("script fixtures need the offline Chat Workbox")
	}
	if lang == "" {
		lang = "python"
	}
	input := files["input.txt"]
	if (lang != "sh" && lang != "python") || project != "" || len(files) != 1 || strings.TrimSpace(input) == "" || strings.TrimSpace(want) == "" || len(input) > 2048 || len(want) > 2048 || len(source) > 4096 {
		return fixture{}, errors.New("use sh or python (4096 bytes), only files.input.txt and expect (2048 bytes each), no project")
	}
	if learn.Sensitive(source + "\n" + input + "\n" + want) {
		return fixture{}, learn.ErrSecret
	}
	f := fixture{Language: lang, Source: source, Input: input, Output: want}
	b, _ := json.Marshal(f)
	f.ID = fmt.Sprintf("%x", sha256.Sum256(b))[:24]
	return f, nil
}

func (s *Session) recordFixture(f fixture, r runner.Result) Result {
	if r.ExitCode != 0 || r.TimedOut || r.Output != f.Output {
		return errorf("fixture failed (exit %d, timeout %t). Expected exact output %q, observed %q. No receipt.", r.ExitCode, r.TimedOut, f.Output, r.Output)
	}
	s.mu.Lock()
	s.tested = f
	s.mu.Unlock()
	return Result{Output: fmt.Sprintf("Fixture passed [exit 0]. Output %q. Use skill_save with fixture_id %q and the same exact example_input and example_output for owner review.", r.Output, f.ID)}
}

func (s *Session) attachFixture(id string, d *learn.Draft) error {
	if s == nil {
		return errors.New("missing test session")
	}
	s.mu.Lock()
	f := s.tested
	s.mu.Unlock()
	if f.ID != id || f.Input != d.ExampleInput || f.Output != d.ExampleOutput {
		return errors.New("no matching passing fixture in this session. Retry run with expect and use the latest fixture_id")
	}
	d.ScriptLanguage, d.Script = f.Language, f.Source
	return nil
}
