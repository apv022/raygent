package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/redact"
)

func TestParseArtifacts(t *testing.T) {
	reply := "Here it is.\n\n```artifact html \"Wave\"\n<!doctype html><p>hi</p>\n```\n\nAnd notes:\n\n" +
		"````artifact markdown Notes\n# Notes\n\n```go\nx := 1\n```\n````\n" +
		"~~~artifact md\nplain\n~~~\n" +
		"```python\nnot = 'an artifact'\n```\n" +
		"```artifact html Cut off\n<p>never closed"
	got := parseArtifacts(reply)
	if len(got) != 3 {
		t.Fatalf("found %d blocks: %+v", len(got), got)
	}
	want := []struct {
		kind           artifact.Kind
		title, content string
	}{
		{artifact.HTML, "Wave", "<!doctype html><p>hi</p>"},
		{artifact.Markdown, "Notes", "# Notes\n\n```go\nx := 1\n```"},
		{artifact.Markdown, "Untitled", "plain"},
	}
	for i, w := range want {
		g := got[i]
		if g.Kind != w.kind || g.Title != w.title || g.Content != w.content {
			t.Errorf("block %d = %q %q %q", i, g.Kind, g.Title, g.Content)
		}
		if r := strings.TrimLeft(reply[g.start:], "`~"); !strings.HasPrefix(r, "artifact") {
			t.Errorf("block %d starts at %q", i, reply[g.start:g.start+12])
		}
	}
	if strings.Contains(reply[got[0].end:got[1].start], "artifact") {
		t.Errorf("text between blocks: %q", reply[got[0].end:got[1].start])
	}
}

func newArtifactAgent(t *testing.T, sc *script, dir string, arts *artifact.Store) *Agent {
	t.Helper()
	a, err := New(Options{Node: "desk", AgentDir: dir, Decider: decider(allowAll), Redactor: redact.New(secret),
		Models:    func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil },
		Artifacts: arts})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func sessionEvents(a *Agent, id SessionID) []Event {
	a.mu.Lock()
	s := a.sessions[id]
	a.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

func TestRepliesSaveArtifacts(t *testing.T) {
	page := "```artifact html Wave\n<!doctype html><p>key " + secret + "</p>\n```"
	sc := &script{steps: []func(llm.Request) llm.Response{
		say("Here is the simulator.\n\n" + page + "\n\nDrag the sliders."),
		say("```artifact html wave\n<!doctype html><p>v2</p>\n```\nUpdated."),
	}}
	dir := t.TempDir()
	arts, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newArtifactAgent(t, sc, dir, arts)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := a.Start(ctx, NewSession{Prompt: "make a wave simulator", Mode: ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := a.Wait(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Artifacts || !strings.Contains(sc.reqs[0].Messages[0].Content, "```artifact html") {
		t.Fatal("the session wasn't offered the artifact format")
	}
	if n := len(sc.reqs[0].Tools); n != 0 {
		t.Fatalf("chat offered %d tools", n)
	}
	if strings.Contains(answer, "<p>") || !strings.Contains(answer, "_Artifact: Wave_") || !strings.Contains(answer, "Drag the sliders.") {
		t.Fatalf("answer %q", answer)
	}
	var userSeq int64
	for _, e := range sessionEvents(a, info.ID) {
		if e.Type == EvUser && userSeq == 0 {
			userSeq = e.Seq
		}
	}
	list, _ := arts.List(string(info.ID))
	if len(list) != 1 || list[0].Title != "Wave" || list[0].Kind != artifact.HTML || list[0].Turn != userSeq {
		t.Fatalf("artifacts %+v", list)
	}
	_, content, _ := arts.Content(list[0].ID, 1)
	if strings.Contains(string(content), secret) || !strings.HasPrefix(string(content), "<!doctype html>") {
		t.Fatalf("saved %q", content)
	}
	var refs []*ArtifactRef
	for _, e := range sessionEvents(a, info.ID) {
		if e.Type == EvArtifact {
			refs = append(refs, e.Artifact)
		}
	}
	if len(refs) != 1 || refs[0].ID != list[0].ID || refs[0].Rev != 1 {
		t.Fatalf("events %+v", refs)
	}

	// The same title again is a new version of the same artifact, attached to the new turn.
	if err := a.Prompt(ctx, info.ID, "make it say v2"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if answer, err = a.Wait(ctx, info.ID); err != nil || !strings.Contains(answer, "(version 2)") {
		t.Fatalf("second answer %q %v", answer, err)
	}
	m, _ := arts.Get(list[0].ID)
	if m.Rev != 2 || len(m.Revs) != 2 {
		t.Fatalf("after revision: %+v", m)
	}
	if hist := sc.reqs[1].Messages; !strings.Contains(hist[2].Content, "```artifact html Wave") {
		t.Fatalf("the model's own reply wasn't kept as written: %q", hist[2].Content)
	}

	// A reload shows the artifacts where they were made.
	a.Close()
	b := newArtifactAgent(t, &script{}, dir, arts)
	var revs []int
	for _, e := range sessionEvents(b, info.ID) {
		if e.Type == EvArtifact {
			revs = append(revs, e.Artifact.Rev)
		}
	}
	if len(revs) != 2 || revs[0] != 1 || revs[1] != 2 {
		t.Fatalf("reloaded artifact events %v", revs)
	}
}

func TestOldSessionsAreNotParsedForArtifacts(t *testing.T) {
	block := "```artifact html Page\n<p>x</p>\n```"
	sc := &script{steps: []func(llm.Request) llm.Response{say(block)}}
	dir := t.TempDir()
	a := newArtifactAgent(t, sc, dir, nil) // a node with no store offers nothing
	info, answer, err := run(t, a, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if info.Artifacts || answer != block || strings.Contains(sc.reqs[0].Messages[0].Content, "```artifact") {
		t.Fatalf("no store: artifacts=%v answer=%q", info.Artifacts, answer)
	}
	// Reopened with a store, the old session still isn't offered the format or parsed.
	a.Close()
	arts, _ := artifact.Open(t.TempDir())
	sc2 := &script{steps: []func(llm.Request) llm.Response{say(block)}}
	b := newArtifactAgent(t, sc2, dir, arts)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.Prompt(ctx, info.ID, "again"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if answer, err = b.Wait(ctx, info.ID); err != nil || answer != block {
		t.Fatalf("old session answer %q %v", answer, err)
	}
	if list, _ := arts.List(""); len(list) != 0 {
		t.Fatalf("old session saved %d artifacts", len(list))
	}
}

func TestAnArtifactThatCantBeSavedSaysSo(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{say("```artifact markdown Notes\n# hi\n```")}}
	dir := filepath.Join(t.TempDir(), "artifacts")
	arts, _ := artifact.Open(dir)
	// The store's folder is replaced by a file, so nothing can be written (even as root).
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := newArtifactAgent(t, sc, t.TempDir(), arts)
	info, answer, err := run(t, a, "write notes")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer, "wasn't saved") || !strings.Contains(answer, "# hi") {
		t.Fatalf("answer: %q", answer)
	}
	said := false
	for _, e := range sessionEvents(a, info.ID) {
		said = said || (e.Type == EvText && strings.Contains(e.Text, "wasn't saved"))
	}
	if !said {
		t.Fatal("no note in the stream")
	}
}

func TestArchiveIsKeptInTheLog(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{say("hi")}}
	a := newAgent(t, sc, allowAll)
	info, _, err := run(t, a, "hello")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := a.Archive(ctx, info.ID, true); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.Session(ctx, info.ID); !s.Archived {
		t.Fatal("not archived")
	}
	b := reopen(t, a, &script{})
	s, err := b.Session(ctx, info.ID)
	if err != nil || !s.Archived || s.Title == "" {
		t.Fatalf("reloaded: %+v %v", s, err)
	}
	if err := b.Archive(ctx, info.ID, false); err != nil {
		t.Fatal(err)
	}
	c := reopen(t, b, &script{})
	if s, _ := c.Session(ctx, info.ID); s.Archived {
		t.Fatal("still archived after restoring")
	}
	if err := c.Archive(ctx, "nope", true); err == nil {
		t.Fatal("archived a missing session")
	}
}
