package remote

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/raygent/internal/websearch"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type publicFixture struct {
	calls, steps atomic.Int32
	policy       rules.Action
}

func (f *publicFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	body, mime := "Public evidence", "text/plain"
	if r.URL.Host == "search.example" {
		body, mime = `{"results":[{"url":"https://docs.example/source","title":"Evidence","content":"Public evidence"}]}`, "application/json"
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func (f *publicFixture) Decide(rules.Call, rules.Session) rules.Decision {
	return rules.Decision{Action: f.policy}
}

// Script only the model and HTTPS responses. Exercise real paired Chat grants,
// the runner access decision, SearXNG request construction and page extraction.
func (f *publicFixture) Stream(_ context.Context, r llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	step := (f.steps.Add(1) - 1) % 4
	if step > 0 && f.policy == rules.Allow && f.calls.Load() > 0 && !strings.Contains(r.Messages[len(r.Messages)-1].Content, "Public evidence") {
		return &llm.Response{Message: llm.Message{Content: "missing evidence"}}, nil
	}
	if step == 3 {
		return &llm.Response{Message: llm.Message{Content: "done"}}, nil
	}
	calls := []llm.ToolCall{
		{ID: "a", Name: "web_search", Arguments: "{\"query\":\"wombat habitats\"}"},
		{ID: "b", Name: "web_search", Arguments: "{\"query\":\"wombat diet\"}"},
		{ID: "c", Name: "web_read", Arguments: "{\"url\":\"https://docs.example/source\"}"},
	}
	return &llm.Response{Message: llm.Message{ToolCalls: calls[step : step+1]}}, nil
}

func TestPairedChatPublicLookups(t *testing.T) {
	for _, test := range []struct {
		name       string
		mode       core.AccessMode
		policy     rules.Action
		asks, sent int32
	}{
		{"no provider", core.DefaultAccess, rules.Allow, 0, 0},
		{"default", core.DefaultAccess, rules.Allow, 0, 6},
		{"files off", core.AccessOff, rules.Allow, 0, 6},
		{"ask", core.AccessAsk, rules.Allow, 6, 0},
		{"rule confirm", core.AccessFull, rules.Confirm, 6, 0},
		{"rule deny", core.AccessFull, rules.Deny, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			f := &publicFixture{policy: test.policy}
			client := &http.Client{Transport: f}
			p, err := websearch.NewSearXNG("https://search.example/search", client)
			if err != nil {
				t.Fatal(err)
			}
			web := tools.WebConfig{Client: client}
			if test.name != "no provider" {
				web.Search = p
			}
			host, err := core.New(core.Options{Node: "desk", AgentDir: t.TempDir(), Decider: f,
				Access: &core.ChatAccess{Load: func() (core.AccessMode, bool, string, error) {
					return test.mode, test.mode != core.DefaultAccess, "", nil
				}},
				Models: func(string) (core.Model, error) { return core.Model{Client: f, Name: "fixture"}, nil },
				Tools:  tools.Config{Web: web}})
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			me := memsol.New().AddPerson("owner")
			phone := me.AddDevice("phone", false)
			me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(ctx, host, conn, caller) })
			dial := Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID)
			c := NewClient(dial, "desk")
			if test.name == "no provider" {
				for _, grant := range c.GrantStatus(ctx) {
					if grant.Name == tools.GrantWebSearch && !grant.Available && grant.Reason == websearch.ErrNoProvider.Error() {
						return
					}
				}
				t.Fatal("missing provider was not reported to phone")
			}
			info, err := c.Start(ctx, core.NewSession{Prompt: "research wombats", Mode: core.ModeChat, Grants: []string{"web_search", "web_read"}})
			if err != nil || info.Owner != "desk" {
				t.Fatal(info, err)
			}
			var asks int32
			var seq int64
			for turn := range 2 {
				if turn > 0 {
					c = NewClient(dial, "desk")
					if _, err := c.Session(ctx, info.ID); err != nil {
						t.Fatal(err)
					}
					if err := c.Prompt(ctx, info.ID, "check again"); err != nil {
						t.Fatal(err)
					}
				}
				ch, err := c.Events(ctx, info.ID, seq)
				if err != nil {
					t.Fatal(err)
				}
				done := false
				for e := range ch {
					seq = e.Seq
					if e.Type == core.EvConfirm {
						asks++
						if err := c.Confirm(ctx, info.ID, e.Confirm.ID, core.AnswerDeny); err != nil {
							t.Fatal(err)
						}
					}
					if e.Type == core.EvDone {
						done = true
						break
					}
				}
				if !done || f.steps.Load() != int32(4*(turn+1)) {
					t.Fatal("incomplete research turn", turn, f.steps.Load())
				}
			}
			if asks != test.asks || f.calls.Load() != test.sent {
				t.Fatalf("prompts %d requests %d", asks, f.calls.Load())
			}
		})
	}
}
