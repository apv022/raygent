package learn

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

type said string

func (s said) Stream(context.Context, llm.Request, func(llm.Event)) (*llm.Response, error) {
	return &llm.Response{Message: llm.Message{Content: string(s)}}, nil
}

func learner(t *testing.T, answer string) *Learner {
	t.Helper()
	return &Learner{Dir: t.TempDir(), Model: func() (Model, error) { return Model{Client: said(answer), Name: "cheap"}, nil }}
}

const answer = "```json\n" + `{"memories":[{"file":"Go Style.md","text":"The owner wants gofmt and table tests."}],
 "skill":{"name":"Release Build","description":"Cut a release: tag, build, upload","body":"1. git tag\n2. make release"}}` + "\n```"

func TestMemoryAndSkillLifecycle(t *testing.T) {
	l := learner(t, answer)
	l.AfterTask(context.Background(), "a session", false, false)
	b, err := os.ReadFile(filepath.Join(l.Dir, "memory", "go-style.md"))
	if err != nil || !strings.Contains(string(b), "table tests") {
		t.Fatalf("memory: %q %v", b, err)
	}
	if !exists(filepath.Join(l.Dir, "skills-candidates", "release-build.md")) {
		t.Fatal("first sighting should be a candidate")
	}
	// Second sighting: drafted for review; the memory is not repeated.
	l.AfterTask(context.Background(), "another session", false, false)
	if !exists(filepath.Join(l.Dir, "skills-pending", "release-build.md")) || exists(filepath.Join(l.Dir, "skills-candidates", "release-build.md")) {
		t.Fatal("second sighting should be pending")
	}
	b, _ = os.ReadFile(filepath.Join(l.Dir, "memory", "go-style.md"))
	if strings.Count(string(b), "table tests") != 1 {
		t.Fatalf("memory repeated:\n%s", b)
	}
	if err := l.Act("release-build", "approve"); err != nil {
		t.Fatal(err)
	}
	sk, mem := l.List()
	if len(sk) != 1 || sk[0].State != "active" || sk[0].Description != "Cut a release: tag, build, upload" || len(mem) != 1 {
		t.Fatalf("list: %+v %+v", sk, mem)
	}
	l.Read(filepath.Join(l.Dir, "skills", "release-build.md"))
	if sk, _ := l.List(); sk[0].Uses != 1 {
		t.Fatalf("uses: %+v", sk[0])
	}
}

func TestNothingFromTaintedSessions(t *testing.T) {
	l := learner(t, answer)
	l.AfterTask(context.Background(), "a session", true, false)
	if sk, mem := l.List(); len(sk)+len(mem) != 0 {
		t.Fatalf("learned from a tainted session: %v %v", sk, mem)
	}
}

func TestDraftAndAutoApprove(t *testing.T) {
	l := learner(t, answer)
	l.AutoApprove = true
	name, err := l.Draft(context.Background(), "s")
	if err != nil || name != "release-build" || !exists(filepath.Join(l.Dir, "skills", "release-build.md")) {
		t.Fatalf("%q %v", name, err)
	}
}

func TestStaleSkillsAreArchivedUnlessPinned(t *testing.T) {
	l := learner(t, answer)
	now := time.Now()
	l.Now = func() time.Time { return now }
	for _, n := range []string{"old", "kept"} {
		if err := writeFile(filepath.Join(l.Dir, "skills", n+".md"), "x"); err != nil {
			t.Fatal(err)
		}
		l.Read(filepath.Join(l.Dir, "skills", n+".md"))
	}
	if err := l.Act("kept", "pin"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(StaleAfter + time.Hour)
	l.Maintain()
	if !exists(filepath.Join(l.Dir, "skills-archive", "old.md")) || !exists(filepath.Join(l.Dir, "skills", "kept.md")) {
		t.Fatal("staleness")
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"../../rules/x": "rules-x", "Go Style.md": "go-style", "": ""} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}
