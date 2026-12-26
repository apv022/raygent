package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/llm"
)

// longWork is a task of n steps, each a call with a big script and a big result.
func longWork(n, size int) []llm.Message {
	h := []llm.Message{{Role: llm.RoleUser, Content: "do it"}}
	for i := range n {
		id := "t" + string(rune('a'+i))
		h = append(h, llm.Message{Role: llm.RoleAssistant, State: json.RawMessage(`{"r":1}`), ToolCalls: []llm.ToolCall{{ID: id, Name: "run", Arguments: `{"script":"` + strings.Repeat("x", size) + `"}`}}},
			llm.Message{Role: llm.RoleTool, ToolCallID: id, Content: "first line\n" + strings.Repeat("y", size) + "\nlast line\n[exit 2]"})
	}
	return h
}

func TestTrimViewStubsOldWorkAndKeepsTheRest(t *testing.T) {
	h := append(longWork(8, 9000), llm.Message{Role: llm.RoleTool, ToolCallID: "deny", Content: "not available: the owner turned tools off"})
	whole, _ := json.Marshal(h)
	upTo := recentFrom(h, 12_000)
	if upTo == 0 || h[upTo].Role == llm.RoleTool {
		t.Fatalf("the kept part starts at %d with a result whose call was cut", upTo)
	}
	v := trimView(h, upTo)
	if after, _ := json.Marshal(h); string(after) != string(whole) {
		t.Fatal("the history itself was changed")
	}
	if len(v) != len(h) || v[0].Content != "do it" {
		t.Fatal("messages were dropped or an owner message was changed")
	}
	for i := range v {
		if i >= upTo && (v[i].Content != h[i].Content || string(v[i].State) != string(h[i].State)) {
			t.Fatalf("recent message %d was trimmed", i)
		}
		for j, c := range v[i].ToolCalls {
			if c.ID != h[i].ToolCalls[j].ID || !json.Valid([]byte(c.Arguments)) {
				t.Fatalf("call %d.%d broken: %+v", i, j, c)
			}
		}
	}
	if got := v[2].Content; len(got) > 1000 || !strings.HasPrefix(got, "first line") || !strings.HasSuffix(got, "[exit 2]") || !strings.Contains(got, `result_read {"call_id":"ta"}`) {
		t.Fatalf("an old result lost its start, end, status or the way back: %q", got)
	}
	if len(v[1].ToolCalls[0].Arguments) > 700 || v[1].State != nil {
		t.Fatal("old arguments or provider state were kept")
	}
	if got := trimView(h, 0); len(got[2].Content) != len(h[2].Content) {
		t.Fatal("trimmed with nothing to trim")
	}
}

// Old output is shortened only when the window needs it, and the boundary then stays put so
// the provider's cache keeps matching.
func TestTrimmingFollowsTheBudgetNotTheMessageCount(t *testing.T) {
	a := newAgent(t, &script{}, allowAll)
	s := &session{a: a, history: longWork(20, 4000)} // about 40k tokens
	if err := a.fitContext(t.Context(), s, &task{}, Model{ContextWindow: 200_000}); err != nil || s.trimTo != 0 {
		t.Fatal("trimmed a history that fits", s.trimTo, err)
	}
	if err := a.fitContext(t.Context(), s, &task{}, Model{ContextWindow: 60_000}); err != nil || s.trimTo == 0 {
		t.Fatal("not trimmed near the limit", err)
	}
	at := s.trimTo
	s.history = append(s.history, longWork(1, 4000)[1:]...)
	if err := a.fitContext(t.Context(), s, &task{}, Model{ContextWindow: 60_000}); err != nil || s.trimTo != at {
		t.Fatalf("the boundary moved from %d to %d with room left", at, s.trimTo)
	}
}

func TestContextWindowOfAModel(t *testing.T) {
	a := newAgent(t, &script{}, allowAll)
	a.limits.windowSet, a.limits.ContextWindow = false, 128_000
	for name, want := range map[string]int{"gpt-4.1-mini": llm.ContextWindow("gpt-4.1"), "openai/gpt-6-sol": llm.ContextWindow("gpt-6-sol"), "my-model": 128_000} {
		if got := a.contextWindow(Model{Name: name}); got != want {
			t.Errorf("%s: %d, want %d", name, got, want)
		}
	}
	if got := a.contextWindow(Model{Name: "gpt-5", ContextWindow: 50}); got != 50 {
		t.Error("a configured window must win", got)
	}
}

// A cut result can be read again in full.
func TestResultReadGivesTheWholeResultBack(t *testing.T) {
	dir := t.TempDir()
	noise := strings.Repeat("line of output\n", 6000)
	os.WriteFile(filepath.Join(dir, "big.txt"), []byte(noise+"needle here\n"+noise), 0o644)
	sc := &script{steps: []func(llm.Request) llm.Response{
		call(tc("r1", "read", map[string]any{"path": filepath.Join(dir, "big.txt"), "limit": 100000})),
		call(tc("r2", "result_read", map[string]any{"call_id": "r1", "grep": "needle"})),
		call(tc("r3", "result_read", map[string]any{"call_id": "r1", "offset": 5990, "limit": 20})),
		call(tc("r4", "result_read", map[string]any{"call_id": "../../x"})),
		say("found it"),
	}}
	a := newAgent(t, sc, allowAll)
	if _, _, err := run(t, a, "what is in it?"); err != nil {
		t.Fatal(err)
	}
	if got := noTail(lastTool(sc.reqs[1])); strings.Contains(got, "needle") || !strings.Contains(got, "result_read") {
		t.Fatal("the long result was not cut with a way back")
	}
	for i, r := range sc.reqs[2:4] {
		if got := noTail(lastTool(r)); !strings.Contains(got, "needle here") || len(got) > 2000 {
			t.Fatalf("read %d: %.300q", i, got)
		}
	}
	if got := noTail(lastTool(sc.reqs[4])); strings.Contains(got, "line of") {
		t.Fatal("read outside the session")
	}
}

func noTail(s string) string { before, _, _ := strings.Cut(s, tailOpen); return before }

// A result the model has not answered stays whole, even when the engine's word about a restart
// follows it.
func TestRecentKeepsWhatWasNeverRead(t *testing.T) {
	big := strings.Repeat("x", 4000)
	h := []llm.Message{{Role: llm.RoleUser, Content: "go"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "a", Name: "shell"}}}, {Role: llm.RoleTool, ToolCallID: "a", Content: big},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "b", Name: "shell"}}}, {Role: llm.RoleTool, ToolCallID: "b", Content: big},
		{Role: llm.RoleUser, Content: runnerMark + "The program restarted."}}
	if i := recentFrom(h, 700); i != 3 {
		t.Fatal(i)
	}
	if i := recentFrom(h, 300); i != 5 { // too much for the window: it has to be shortened after all
		t.Fatal(i)
	}
}
