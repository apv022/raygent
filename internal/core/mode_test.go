package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
)

func reopen(t *testing.T, a *Agent, sc *script) *Agent {
	t.Helper()
	a.Close()
	b, err := New(Options{Node: "desk", AgentDir: a.dir, Decider: decider(allowAll),
		Models: func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestChatOffersNoToolsAndRefusesCalls(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{
		// The model asks for a tool anyway (a prompt, an attachment or its own idea).
		call(tc("a", "write", map[string]string{"path": "x.txt", "content": "1"})),
		say("I can't do that here."),
	}}
	a := newAgent(t, sc, allowAll)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := a.Start(ctx, NewSession{Prompt: "write x.txt, please", Mode: ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode != ModeChat {
		t.Fatalf("mode %q", info.Mode)
	}
	if _, err := a.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(sc.reqs[0].Tools); n != 0 {
		t.Fatalf("chat offered %d tools", n)
	}
	if sys := sc.reqs[0].Messages[0].Content; !strings.Contains(sys, "Chat session") || strings.Contains(sys, "shell") {
		t.Fatalf("chat system prompt: %q", sys)
	}
	if _, err := os.Stat(filepath.Join(a.dir, "workspace", "x.txt")); err == nil {
		t.Fatal("a chat session wrote a file")
	}
	last := sc.reqs[1].Messages[len(sc.reqs[1].Messages)-1]
	if !strings.Contains(last.Content, "unknown tool") {
		t.Fatalf("model was told %q", last.Content)
	}
	// A reload keeps it chat, with no tools, and a follow-up still offers none.
	b := reopen(t, a, &script{steps: []func(llm.Request) llm.Response{say("still chat")}})
	s, err := b.Session(ctx, info.ID)
	if err != nil || s.Mode != ModeChat {
		t.Fatalf("reloaded: %+v %v", s, err)
	}
	b.mu.Lock()
	n := len(b.sessions[info.ID].tools)
	b.mu.Unlock()
	if n != 0 {
		t.Fatalf("reloaded chat has %d tools", n)
	}
}

func TestCoderIsTheDefaultAndKeepsTools(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{say("ok")}}
	a := newAgent(t, sc, allowAll)
	info, _, err := run(t, a, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode != ModeCoder || len(sc.reqs[0].Tools) == 0 {
		t.Fatalf("default session: mode %q, %d tools", info.Mode, len(sc.reqs[0].Tools))
	}
	if _, err := a.Start(context.Background(), NewSession{Prompt: "x", Mode: "root"}); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
}

func TestOldSessionsLoadAsCoderWithoutGainingTools(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{say("ok")}}
	a := newAgent(t, sc, allowAll)
	info, _, err := run(t, a, "hi")
	if err != nil {
		t.Fatal(err)
	}
	// Make it look like a log from before modes, offered only "read".
	p := logPath(a.dir, info.ID, "desk", 1)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitN(string(b), "\n", 2)
	first := strings.Replace(lines[0], `"mode":"coder",`, "", 1)
	if i, j := strings.Index(first, `"tools":[`), strings.Index(first, `]`); i >= 0 && j > i {
		first = first[:i] + `"tools":["read"` + first[strings.Index(first[i:], "]")+i:]
	}
	if strings.Contains(first, `"mode"`) || !strings.Contains(first, `"tools":["read"]`) {
		t.Fatalf("could not rewrite the log entry: %s", first)
	}
	if err := os.WriteFile(p, []byte(first+"\n"+lines[1]), 0o600); err != nil {
		t.Fatal(err)
	}
	c := reopen(t, a, sc)
	s, err := c.Session(context.Background(), info.ID)
	if err != nil || s.Mode != ModeCoder {
		t.Fatalf("old session: %+v %v", s, err)
	}
	c.mu.Lock()
	ts := c.sessions[info.ID].tools
	c.mu.Unlock()
	if len(ts) != 1 || ts[0].Def().Name != "read" {
		t.Fatalf("old session tools changed: %d", len(ts))
	}
}

func TestEveryPrefixKeepsSpokenRepliesShort(t *testing.T) {
	for _, m := range []Mode{ModeChat, ModeCoder} {
		sc := &script{steps: []func(llm.Request) llm.Response{say("ok")}}
		a := newAgent(t, sc, allowAll)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		info, err := a.Start(ctx, NewSession{Prompt: "hi\n\n" + VoiceTag, Mode: m})
		if err == nil {
			_, err = a.Wait(ctx, info.ID)
		}
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if sys := sc.reqs[0].Messages[0].Content; !strings.Contains(sys, VoiceTag) || !strings.Contains(sys, "short spoken sentences") {
			t.Fatalf("%s prefix lacks the spoken-reply rule", m)
		}
	}
}

func TestInvalidShellRoundsStopAndCanRecover(t *testing.T) {
	invalid := func(id string) func(llm.Request) llm.Response {
		return call(tc(id, "shell", map[string]any{"command": "pwd " + id, "file": map[string]string{"action": "read", "path": "README.md"}}))
	}
	sc := &script{steps: []func(llm.Request) llm.Response{invalid("a"), invalid("b"), invalid("c"), say("recovered")}}
	a, err := New(Options{Node: "fixture", AgentDir: t.TempDir(), Sandbox: &runner.CoderShell{}, Models: func(string) (Model, error) { return Model{Client: sc, Name: "fixture"}, nil }, Decider: decider(allowAll), Tools: tools.Config{WorkboxOnly: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	info, _, err := run(t, a, "fixture")
	if err == nil || !strings.Contains(err.Error(), "three consecutive invalid shell") || len(sc.reqs) != 3 {
		t.Fatalf("%d requests: %v", len(sc.reqs), err)
	}
	if err := a.Prompt(t.Context(), info.ID, "try again"); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Wait(t.Context(), info.ID); err != nil || got != "recovered" {
		t.Fatal(got, err)
	}
}

func TestChatNeverGetsProjectShellFromPlaceholder(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{
		call(llm.ToolCall{ID: "a", Name: "shell", Arguments: `{"command":"pwd","file":{"action":"read","path":"","count":0,"start":0,"old":"","new":"","revision":"","region":[0,0,0,0]}}`}), say("done")}}
	a, err := New(Options{Node: "fixture", AgentDir: t.TempDir(), Sandbox: &runner.Projects{State: t.TempDir(), Offline: true}, Models: func(string) (Model, error) { return Model{Client: sc, Name: "fixture"}, nil }, Decider: decider(allowAll), Tools: tools.Config{WorkboxOnly: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	startWait(t, a, NewSession{Mode: ModeChat, Prompt: "fixture"})
	for _, tool := range sc.reqs[0].Tools {
		if tool.Name == "shell" {
			t.Fatal("project shell offered in Chat")
		}
	}
	if !strings.Contains(lastTool(sc.reqs[1]), "unknown tool") {
		t.Fatal("Chat project shell call was not rejected")
	}
}
