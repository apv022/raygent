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
	i := f.steps.Add(1) - 1
	step := i % 4
	zone := "America/Vancouver"
	if i >= 4 {
		zone = "Asia/Tokyo"
	}
	// The clock goes out with the owner's message and stands until it is stale.
	clock := ""
	for _, m := range r.Messages {
		if strings.Contains(m.Content, "Current clock") {
			clock = m.Content
		}
	}
	if !strings.Contains(clock, zone) {
		return nil, io.ErrUnexpectedEOF
	}
	if step > 0 && f.policy == rules.Allow && f.calls.Load() > 0 && !strings.Contains(r.Messages[len(r.Messages)-1].Content, "Public evidence") {
		return &llm.Response{Message: llm.Message{Content: "missing evidence"}}, nil
	}
	if step == 3 {
		return &llm.Response{Message: llm.Message{Content: "done"}}, nil
	}
	calls := []llm.ToolCall{
		{ID: "a", Name: "web_search", Arguments: "{\"query\":\"wombat habitats\"}"},
		{ID: "b", Name: "web_search", Arguments: "{\"query\":\"wombat diet\"}"},
		{ID: "c", Name: "web_read", Arguments: "{\"url\":\"https://timeapi.io/api/Time/current/zone?timeZone=Europe%2FMoscow\"}"},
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
		{"no provider", "", rules.Allow, 0, 0},
		{"full", core.AccessFull, rules.Allow, 0, 6},
		{"default", "", rules.Allow, 0, 6},
		{"files off", core.AccessOff, rules.Allow, 0, 6},
		{"ask", core.AccessAsk, rules.Allow, 0, 6},
		{"read only", core.AccessRead, rules.Allow, 0, 6},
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
				Access: &core.ChatAccess{Load: func() (core.StoredAccess, error) {
					if test.mode == "" {
						return core.StoredAccess{Chats: core.AccessAsk}, nil
					}
					return core.StoredAccess{New: core.WorkChoice{Location: core.InPodman, Access: test.mode}}, nil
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
			ctx = core.WithZone(ctx, "America/Vancouver")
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
					if err := c.Prompt(core.WithZone(ctx, "Asia/Tokyo"), info.ID, "check again\n\n"+core.VoiceTag); err != nil {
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
