package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/llm"
)

func reqBytes(r llm.Request) int {
	b, _ := json.Marshal(r.Messages)
	return len(b)
}

// A wave-demo-like history: a page built over several tool calls, the page replayed in the
// reply, then follow-ups. trimView shortens only the copy sent; the numbers are logged.
func waveHistory() []llm.Message {
	page := "<html>" + strings.Repeat("<canvas id=wave></canvas><script>/* simulation */</script>\n", 400) + "</html>" // ~27 KB
	h := []llm.Message{{Role: llm.RoleUser, Content: "Build a wave simulator I can play with"}}
	for i := 0; i < 4; i++ {
		id := "c" + string(rune('a'+i))
		h = append(h,
			llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: id, Name: "run", Arguments: `{"script":"` + strings.ReplaceAll(page, `"`, `'`) + `"}`}}},
			llm.Message{Role: llm.RoleTool, ToolCallID: id, Content: strings.Repeat("log line of the preview server\n", 200)},
		)
	}
	h = append(h, llm.Message{Role: llm.RoleTool, ToolCallID: "deny", Content: "not available: the owner turned tools off"})
	h = append(h, llm.Message{Role: llm.RoleAssistant, Content: "Here it is:\n```html\n" + page + "\n```"})
	h = append(h, llm.Message{Role: llm.RoleUser, Content: "make the waves blue"})
	return h
}

func TestTrimViewShortensOnlyTheCopyAndKeepsState(t *testing.T) {
	h := waveHistory()
	before := estimateTokens("sys", h)
	snapshot, _ := json.Marshal(h)
	v := trimView("sys", h)
	if after, _ := json.Marshal(h); string(after) != string(snapshot) {
		t.Fatal("the history itself was changed")
	}
	after := estimateTokens("sys", v)
	t.Logf("wave-demo history, next call input: ~%d tokens before trimming, ~%d after (%d%% less)", before, after, 100-after*100/before)
	if after*3 > before {
		t.Fatalf("expected at least 3x smaller: %d -> %d", before, after)
	}
	if len(v) != len(h) {
		t.Fatal("messages were dropped: tool calls and results must stay paired")
	}
	for i, m := range v {
		switch {
		case m.Role == llm.RoleUser && m.Content != h[i].Content:
			t.Fatalf("a user message was changed: %q", m.Content)
		case m.ToolCallID == "deny" && m.Content != h[i].Content:
			t.Fatal("a short refusal was stubbed")
		}
		for j, c := range m.ToolCalls {
			if c.ID != h[i].ToolCalls[j].ID || c.Name != "run" || !json.Valid([]byte(c.Arguments)) {
				t.Fatalf("tool call %d.%d broken: %+v", i, j, c)
			}
		}
	}
	if !strings.HasPrefix(v[2].Content, "[output of call ca removed") {
		t.Fatalf("old output not stubbed: %.60q", v[2].Content)
	}
	if v[len(v)-2].Content != h[len(h)-2].Content {
		t.Fatal("the newest long reply (the page to edit) was trimmed")
	}
	// An older long reply is superseded and shortened.
	h2 := append([]llm.Message{{Role: llm.RoleUser, Content: "first"}, {Role: llm.RoleAssistant, Content: strings.Repeat("old page ", 3000)}}, h...)
	if v2 := trimView("sys", h2); len(v2[1].Content) > 3500 || !strings.Contains(v2[1].Content, "removed to save context") {
		t.Fatalf("old reply not shortened: %d", len(v2[1].Content))
	}
	// A short history is returned as is.
	short := []llm.Message{{Role: llm.RoleUser, Content: "hi"}, {Role: llm.RoleAssistant, Content: "hello"}, {Role: llm.RoleUser, Content: "and?"}}
	if got := trimView("s", short); len(got) != 3 || got[1].Content != "hello" {
		t.Fatal("short history changed")
	}
}

func TestTrimViewInsideALongTaskKeepsTheRecentWork(t *testing.T) {
	h := []llm.Message{{Role: llm.RoleUser, Content: "do it"}}
	big := strings.Repeat("x", 9000)
	for i := 0; i < 8; i++ {
		id := "t" + string(rune('a'+i))
		h = append(h, llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: id, Name: "run", Arguments: `{"script":"` + big + `"}`}}},
			llm.Message{Role: llm.RoleTool, ToolCallID: id, Content: big})
	}
	v := trimView("s", h)
	// the last trimKeepRecent messages are verbatim, earlier ones are shortened
	for i := len(h) - trimKeepRecent; i < len(h); i++ {
		if v[i].Content != h[i].Content || (len(v[i].ToolCalls) > 0 && v[i].ToolCalls[0].Arguments != h[i].ToolCalls[0].Arguments) {
			t.Fatalf("recent message %d was trimmed", i)
		}
	}
	if len(v[2].Content) > 300 || len(v[1].ToolCalls[0].Arguments) > 100 {
		t.Fatalf("old work not trimmed: %d / %d", len(v[2].Content), len(v[1].ToolCalls[0].Arguments))
	}
	if v[len(v)-trimKeepRecent].Role == llm.RoleTool {
		t.Fatal("the kept part starts with a result whose call was cut")
	}
}

// End to end: the request of a follow-up is far smaller than the stored history, the stored
// history and log are whole, and grants still apply.
func TestFollowUpRequestIsTrimmedButHistoryIsWhole(t *testing.T) {
	env := &grantEnv{}
	sc := &script{}
	a := newGrantAgent(t, sc, env)
	page := strings.Repeat("<div class=wave>wave simulation</div>\n", 800) // ~30 KB
	sc.steps = []func(llm.Request) llm.Response{
		call(tc("r1", "run", map[string]any{"script": page})),
		call(tc("r2", "run", map[string]any{"script": page})),
		say("```html\n" + page + "\n```"),
		say("blue now"),
	}
	info := startWait(t, a, NewSession{Prompt: "build it", Mode: ModeChat, Grants: []string{"run"}})
	if err := a.Prompt(context.Background(), info.ID, "make the waves blue"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a, info.ID)
	a.mu.Lock()
	hist := a.sessions[info.ID].history
	full := estimateTokens(a.sessions[info.ID].system, hist)
	a.mu.Unlock()
	last := sc.reqs[len(sc.reqs)-1]
	sent := reqBytes(last) / 4
	t.Logf("follow-up call: ~%d tokens sent, ~%d tokens in the stored history", sent, full)
	if sent*5 > full*2 { // JSON escaping inflates the sent size
		t.Fatalf("not trimmed: sent %d of %d", sent, full)
	}
	if len(toolNames(last)) == 0 {
		t.Fatal("the grant's tools were dropped")
	}
	// The full arguments are still in the history for the log and for replay.
	if !strings.Contains(hist[1].ToolCalls[0].Arguments, "wave simulation") || len(hist[1].ToolCalls[0].Arguments) < 20_000 {
		t.Fatal("history was shortened")
	}
}
