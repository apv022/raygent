package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
)

// Only the container admission is simulated. The provider never runs a command.
type dispatchBox struct{ runner.Projects }

func (*dispatchBox) StopTask(context.Context, string, string) error { return nil }

func (*dispatchBox) BindApproved(_ context.Context, _, dir, _, _ string) (string, error) {
	return dir, nil
}

func TestScopedCoderReceipt(t *testing.T) {
	ctx := t.Context()
	sc := &script{steps: []func(llm.Request) llm.Response{say("proposal"), say("other"), say("private child output"), say("seen"), say("unrelated")}}
	dir := t.TempDir()
	build := func() *Agent {
		a, e := New(Options{Node: "desk", AgentDir: dir, Decider: decider(allowAll), Models: func(string) (Model, error) { return Model{Client: sc, Name: "fixture"}, nil }, Sandbox: &dispatchBox{}, Tools: tools.Config{WorkboxOnly: true}})
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	a := build()
	chat := startWait(t, a, NewSession{Prompt: "suggest", Mode: ModeChat})
	other := startWait(t, a, NewSession{Prompt: "another", Mode: ModeChat})
	n := NewSession{RequestID: strings.Repeat("1", 32), Dispatch: &Dispatch{Chat: chat.ID, Identity: "inode", Network: "pasta"}, Origin: OriginClient, Mode: ModeCoder, Tainted: true, Project: "/private/project", Prompt: "private task"}
	var group sync.WaitGroup
	ids := make(chan SessionID, 8)
	for range cap(ids) {
		group.Go(func() {
			info, err := a.Start(ctx, n)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- info.ID
		})
	}
	group.Wait()
	close(ids)
	id := <-ids
	for v := range ids {
		if v != id {
			t.Fatal("duplicate admission")
		}
	}
	if _, e := a.Wait(ctx, id); e != nil {
		t.Fatal(e)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = build()
	defer a.Close()
	for _, parent := range []SessionID{chat.ID, other.ID} {
		p, e := (coderTask{a}).Prepare(&tools.Session{ID: string(parent)}, `{"action":"result"}`)
		if e != nil {
			t.Fatal(e)
		}
		got := p.Run(ctx).Output
		if strings.Contains(got, "private") || strings.Contains(got, string(id)) != (parent == chat.ID) || strings.Contains(got, `"partial":false`) != (parent == chat.ID) {
			t.Fatal(got)
		}
		if err := a.Prompt(ctx, parent, "status"); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Wait(ctx, parent); err != nil {
			t.Fatal(err)
		}
	}
	for i, req := range sc.reqs[3:] {
		data, _ := json.Marshal(req.Messages)
		if strings.Contains(string(data), "private") || strings.Count(string(data), "Linked Coder session status: completed") != 1-i {
			t.Fatalf("wrong receipt %s", data)
		}
	}
	if err := a.Prompt(ctx, id, "fail"); err == nil {
		// A simulated project lacks a persistent container binding. It cannot
		// be resumed on a host shell after reload.
		t.Fatal("resumed without a verified project")
	}
	failed := n
	failed.Dispatch = &Dispatch{Chat: other.ID, Identity: "inode", Network: "none"}
	failed.RequestID = strings.Repeat("2", 32)
	info, e := a.Start(ctx, failed)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.Wait(ctx, info.ID); e == nil || !strings.Contains(a.coderReceipt(other.ID), "failed") {
		t.Fatal("missing failure receipt")
	}
}

func TestDispatchKeepsOwnerContextInChat(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{say("draft"), say("ok")}}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENT.md"), []byte("Respect project checks"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Node: "desk", AgentDir: dir, Decider: decider(allowAll), Models: func(string) (Model, error) { return Model{Client: sc, Name: "fixture"}, nil }, Sandbox: &dispatchBox{}, Tools: tools.Config{WorkboxOnly: true},
		SharedContext: func(context.Context) (string, error) { return "unrelated-personal-note", nil },
		SolIndex:      func(context.Context) string { return "personal-app-catalog" },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	chat := startWait(t, a, NewSession{Prompt: "parent-only-content", Mode: ModeChat})
	startWait(t, a, NewSession{RequestID: strings.Repeat("9", 32), Dispatch: &Dispatch{Chat: chat.ID, Identity: "inode", Network: "none"}, Origin: OriginClient, Mode: ModeCoder, Tainted: true, Project: "/fixture", Prompt: "approved-brief"})
	if len(sc.reqs) != 2 {
		t.Fatal("unexpected model requests")
	}
	if !strings.Contains(sc.reqs[0].Messages[0].Content, "unrelated-personal-note") {
		t.Fatal("fixture missing Chat context")
	}
	child, err := json.Marshal(sc.reqs[1].Messages)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"parent-only-content", "unrelated-personal-note", "personal-app-catalog"} {
		if strings.Contains(string(child), marker) {
			t.Errorf("unexpected context in delegated request: %s", marker)
		}
	}
	if !strings.Contains(string(child), "Respect project checks") || !strings.Contains(string(child), "approved-brief") {
		t.Fatal("missing owner instructions or brief")
	}
}

func TestBoundedExecutionSummary(t *testing.T) {
	s := session{events: []Event{
		{Type: EvToolDenied}, {Type: EvUser, Seq: 2}, {Type: EvToolDenied},
		{Type: EvToolResult, Result: &ToolResult{Output: "private", IsError: true}},
		{Type: EvToolResult, Result: &ToolResult{Interrupted: true}},
	}}
	got := s.executionSummary()
	for _, want := range []string{`"denials":1`, `"errors_or_interruptions":2`, `"partial":false`, `"prompt_seq":2`} {
		if !strings.Contains(got, want) || strings.Contains(got, "private") {
			t.Fatal(got)
		}
	}
	s.events = append(s.events, make([]Event, 1024)...)
	if got = s.executionSummary(); !strings.Contains(got, `"partial":true`) || !strings.Contains(got, `"tool_results":0`) {
		t.Fatal(got)
	}
}
