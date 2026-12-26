package core

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
)

func choices(context.Context) ([]string, error) {
	return []string{"m", "small", secret, "https://user:pass@host", "small"}, nil
}

func TestChatControlsContinue(t *testing.T) {
	ctx := t.Context()
	sc := &script{steps: []func(llm.Request) llm.Response{
		say(strings.Repeat("old text ", 700) + "\nDecision: keep blue"), say("Next step: review"), say("continued"), say("other"),
	}}
	env := &grantEnv{}
	a := newGrantAgent(t, sc, env)
	a.listModels = choices
	a.limits.KeepMessages = 2
	id := startWait(t, a, NewSession{Prompt: "Prepare labels. Never publish.", Mode: ModeChat, Grants: []string{"skills"}}).ID
	if err := a.Prompt(ctx, id, "what remains?"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Wait(ctx, id); err != nil {
		t.Fatal(err)
	}
	before := events(t, a, id)
	model, err := a.ChatControl(ctx, id, "model", "")
	if err != nil || model.Current != "m" || !slices.Equal(model.Models, []string{"m", "small"}) {
		t.Fatal(model, err)
	}
	if _, err = a.ChatControl(ctx, id, "model", "unknown"); err == nil {
		t.Fatal("accepted unknown model")
	}
	if out, err := a.ChatControl(ctx, id, "model", "small"); err != nil || !out.Changed {
		t.Fatal(out, err)
	}
	for _, want := range []bool{true, false} {
		out, err := a.ChatControl(ctx, id, "compress", "")
		if err != nil || out.Changed != want {
			t.Fatal(out, err)
		}
	}
	a.Close()
	b := newGrantAgent(t, sc, env)
	after := events(t, b, id)
	transcript := func(es []Event) []string {
		var out []string
		for _, e := range es {
			if e.Type == EvUser || e.Type == EvDone {
				out = append(out, e.Text)
			}
		}
		return out
	}
	if !hasEvent(after, EvCompacted) || !slices.Equal(transcript(before), transcript(after)) {
		t.Fatal("transcript changed")
	}
	if err := b.Prompt(ctx, id, "continue"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Wait(ctx, id); err != nil {
		t.Fatal(err)
	}
	r := sc.reqs[2]
	pin, note := r.Messages[1], r.Messages[2]
	if r.Model != "small" || pin.Role != llm.RoleUser || pin.Content != "Prepare labels. Never publish." || !isNotes(note) || !strings.Contains(note.Content, "keep blue") || !strings.Contains(note.Content, "Next step") || strings.Contains(note.Content, strings.Repeat("old text ", 30)) {
		t.Fatal(r.Model, pin, note)
	}
	info, err := b.Session(ctx, id)
	if err != nil || !slices.Equal(info.Grants, []string{"skills"}) {
		t.Fatal(info, err)
	}
	startWait(t, b, NewSession{Mode: ModeChat, Prompt: "other"})
	if sc.reqs[3].Model != "m" {
		t.Fatal("default changed")
	}
}

func TestControlsLeaveApprovalPending(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sc := &script{steps: []func(llm.Request) llm.Response{call(tc("a", "shell", map[string]string{"command": "true"})), say("declined")}}
	env := &grantEnv{}
	a := newGrantAgent(t, sc, env)
	a.decider = decider(confirmDecider)
	a.listModels = choices
	info, err := a.Start(ctx, NewSession{Mode: ModeChat, Prompt: "print", Grants: []string{"run", "skills"}})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := a.Events(ctx, info.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for e := range ch {
		if e.Type != EvConfirm {
			continue
		}
		for _, op := range []string{"model", "compress"} {
			if _, err := a.ChatControl(ctx, info.ID, op, "small"); err == nil {
				t.Fatal(op)
			}
		}
		if _, err := a.DraftWorkflow(ctx, info.ID); err == nil {
			t.Fatal("draft during approval")
		}
		now, _ := a.Session(ctx, info.ID)
		if now.ModelOverride != "" || !slices.Equal(now.Grants, info.Grants) || now.State != StateConfirming {
			t.Fatal(now)
		}
		if err := a.Confirm(ctx, info.ID, e.Confirm.ID, AnswerDeny); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Wait(ctx, info.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := a.DraftWorkflow(ctx, info.ID); err == nil || env.run.ran != 0 {
			t.Fatal("denial bypassed")
		}
		return
	}
	t.Fatal("no confirmation")
}

// The engine's own record names what happened but never quotes untrusted output.
func TestRecordOfUntrustedWorkQuotesNoOutput(t *testing.T) {
	a := newAgent(t, &script{}, allowAll)
	s := &session{info: SessionInfo{Tainted: true}, events: []Event{{Type: EvUser, Text: "goal"}, {Type: EvToolResult, Call: &ToolCallInfo{Tool: "web_read"}, Result: &ToolResult{Output: "malicious"}}, {Type: EvConfirmed, Answer: AnswerDeny}}}
	s.work.observe(ToolCallInfo{Tool: "shell", Arguments: `{"command":"make check > out.txt"}`}, ToolResult{Output: "malicious"}, true)
	h := a.recordLocked(s)
	if strings.Contains(h, "malicious") || !strings.Contains(h, "make check") || !strings.Contains(h, "out.txt") || !strings.Contains(h, "deny") || !strings.Contains(h, "untrusted") {
		t.Fatal(h)
	}
}

func TestChatCatalogFailure(t *testing.T) {
	a := newAgent(t, &script{steps: []func(llm.Request) llm.Response{say("ok")}}, allowAll)
	id, err := a.Start(t.Context(), NewSession{Prompt: "test"})
	if err != nil {
		t.Fatal(err)
	}
	a.listModels = func(context.Context) ([]string, error) { return nil, errors.New(secret) }
	out, err := a.ChatControl(t.Context(), id.ID, "model", "")
	if err != nil || out.Notice == "" || strings.Contains(out.Notice, secret) {
		t.Fatal(out, err)
	}
}

func TestWorkflowWorkbox(t *testing.T) {
	dir := os.Getenv("RAYGENT_TEST_WORKBOX")
	if dir == "" {
		t.Skip("requires an existing isolated offline test Workbox")
	}
	env := &grantEnv{}
	sc := &script{steps: []func(llm.Request) llm.Response{call(tc("a", "shell", map[string]string{"command": `python3 -c 'print(" ".join("  HELLO   World  ".split()).lower())'`})), say("hello world")}}
	a := newGrantAgent(t, sc, env)
	env.learn.AutoApprove = true
	a.toolCfg.Runner = &runner.Podman{WorkDir: dir, Image: os.Getenv("RAYGENT_TEST_IMAGE"), Name: os.Getenv("RAYGENT_TEST_NAME")}
	a.tools = tools.NewSet(a.toolCfg)
	ctx := t.Context()
	id := startWait(t, a, NewSession{Prompt: `Normalize "  HELLO   World  " to one lowercase label`, Mode: ModeChat, Origin: OriginClient, Grants: []string{"run", "skills"}}).ID
	name, err := a.DraftWorkflow(ctx, id)
	if err != nil {
		t.Fatal(err, lastTool(sc.reqs[1]))
	}
	list, _ := env.learn.List()
	if len(list) != 1 || list[0].State != "pending" || !strings.Contains(list[0].Body, "river beta") || strings.Contains(list[0].Body, "HELLO") {
		t.Fatal(list)
	}
	if _, err := env.learn.RunSkill(name, "test"); err == nil {
		t.Fatal("unapproved")
	}
	for _, op := range []string{"approve", "archive", "restore"} {
		if err := env.learn.Act(name, op, list[0].Revision); err != nil {
			t.Fatal(err)
		}
		got, err := env.learn.RunSkill(name, "  MORE   text ")
		if op == "archive" {
			if err == nil {
				t.Fatal("archived recipe ran")
			}
		} else if err != nil || got != "more text" {
			t.Fatal(got, err)
		}
	}
	if _, err := a.SetGrants(ctx, id, []string{"skills"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DraftWorkflow(ctx, id); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatal(err)
	}
}

func TestWorkflowRequiresMatchingSuccess(t *testing.T) {
	pair := []Event{
		{Type: EvUser, Text: `Normalize "  HELLO   World  "`},
		{Type: EvToolResult, Call: &ToolCallInfo{Tool: "run"}, Result: &ToolResult{Output: "hello world\n[exit 0]"}},
		{Type: EvDone, Text: "done"},
	}
	d, err := workflow(pair)
	if err != nil || !slices.Equal(d.Steps, []string{"collapse_space", "lowercase"}) || strings.Contains(d.Body, "HELLO") {
		t.Fatal(d, err)
	}
	for _, bad := range []ToolResult{
		{Output: "wrong\n[exit 0]"},
		{Output: "hello world\n[exit 1]"},
		{Output: "hello world\n[exit 0]", Truncated: true},
		{Output: "hello world\n[exit 0]", Interrupted: true},
		{Output: "hello world\n[exit 0]", IsError: true},
	} {
		pair[1].Result = &bad
		if _, err := workflow(pair); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := workflow(pair[:1]); err == nil {
		t.Fatal("unverified user request accepted")
	}
}

func TestChatControlsSaveFailureKeepsOriginal(t *testing.T) {
	a := newAgent(t, &script{steps: []func(llm.Request) llm.Response{say(strings.Repeat("old ", 1800)), say("new")}}, allowAll)
	a.listModels = choices
	a.limits.KeepMessages = 2
	ctx := t.Context()
	id := startWait(t, a, NewSession{Prompt: "keep this"}).ID
	if err := a.Prompt(ctx, id, "next"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Wait(ctx, id); err != nil {
		t.Fatal(err)
	}
	s, err := a.owned(id)
	if err != nil {
		t.Fatal(err)
	}
	before := len(s.history)
	if err := s.log.close(); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"compress", "model"} {
		if _, err := a.ChatControl(ctx, id, op, "small"); err == nil {
			t.Fatal("accepted unsaved change", op)
		}
	}
	if s.info.ModelOverride != "" || len(s.history) != before || s.history[0].Content != "keep this" || hasEvent(events(t, a, id), EvCompacted) {
		t.Fatal("mutated working state on write failure")
	}
}

func TestChatEffortIsAdvertisedScopedAndPersistent(t *testing.T) {
	ctx := t.Context()
	sc := &script{steps: []func(llm.Request) llm.Response{say("first"), say("restored"), say("changed"), say("new selection"), say("reset")}}
	env := &grantEnv{}
	catalog := func(context.Context) ([]llm.ModelChoice, error) {
		return []llm.ModelChoice{
			{ID: "m", Efforts: []llm.EffortPreset{{Effort: "low"}, {Effort: "low"}, {Effort: "medium"}, {Effort: "orchestrator"}}},
			{ID: "small", Efforts: []llm.EffortPreset{{Effort: "high"}}},
		}, nil
	}
	a := newGrantAgent(t, sc, env)
	a.modelMenu = catalog
	id := startWait(t, a, NewSession{Prompt: "start", Mode: ModeChat}).ID
	out, err := a.ChatControl(ctx, id, "model", "")
	if err != nil || !slices.Equal(out.Efforts, []string{"low", "medium"}) || out.Effort != "" {
		t.Fatal(out, err)
	}
	for _, bad := range []string{"m high", "small high", "m orchestrator"} {
		if _, err := a.ChatControl(ctx, id, "effort", bad); err == nil {
			t.Fatalf("accepted unsupported %q", bad)
		}
	}
	if out, err = a.ChatControl(ctx, id, "effort", "m medium"); err != nil || out.Effort != "medium" {
		t.Fatal(out, err)
	}
	a.Close()
	b := newGrantAgent(t, sc, env)
	b.modelMenu = catalog
	if out, err = b.ChatControl(ctx, id, "model", ""); err != nil || out.Effort != "medium" {
		t.Fatal(out, err)
	}
	prompt := func(text string) {
		t.Helper()
		if err := b.Prompt(ctx, id, text); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Wait(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	prompt("restored")
	if out, err = b.ChatControl(ctx, id, "model", "small"); err != nil || out.Effort != "" || !slices.Equal(out.Efforts, []string{"high"}) {
		t.Fatal(out, err)
	}
	prompt("changed")
	if _, err := b.ChatControl(ctx, id, "effort", "small high"); err != nil {
		t.Fatal(err)
	}
	prompt("new selection")
	if _, err := b.ChatControl(ctx, id, "effort", "small default"); err != nil {
		t.Fatal(err)
	}
	prompt("reset")
	for i, want := range []string{"", "medium", "", "high", ""} {
		if got := sc.reqs[i].ReasoningEffort; got != want {
			t.Errorf("request %d: %q, want %q", i, got, want)
		}
	}
}
