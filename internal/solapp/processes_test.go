package solapp

import (
	"context"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
)

// procCore answers for one command of one chat.
type procCore struct {
	*fakecore.Core
	asked core.ProcessQuery
}

func (p *procCore) Processes(_ context.Context, id core.SessionID) ([]core.ProcessInfo, error) {
	return []core.ProcessInfo{{ID: "p-1", Command: "make", State: "running"}}, nil
}
func (p *procCore) ProcessLog(_ context.Context, id core.SessionID, q core.ProcessQuery) (core.ProcessLog, error) {
	if q.ID != "p-1" {
		return core.ProcessLog{}, core.ErrNoProcess
	}
	p.asked = q
	return core.ProcessLog{Text: "built\n", Next: 6, Lines: 1}, nil
}
func (p *procCore) StopProcess(_ context.Context, id core.SessionID, process string) (core.ProcessInfo, error) {
	return core.ProcessInfo{ID: process, State: "killed"}, nil
}

func TestProcessActions(t *testing.T) {
	e := newEnv(t)
	e.app.cfg.Core = struct{ core.Core }{e.core} // the methods of Core and nothing more
	if code, body := e.do(t, "POST", "/_sol/actions/raygent.processes", `{"session":"s"}`, self); code == 200 || !strings.Contains(body, "can't show running commands") {
		t.Fatalf("a core without them: %d %s", code, body)
	}
	pc := &procCore{Core: e.core}
	e.app.cfg.Core = pc
	ps := e.act(t, "raygent.processes", `{"session":"s"}`)["processes"].([]any)
	if len(ps) != 1 || ps[0].(map[string]any)["id"] != "p-1" {
		t.Fatal(ps)
	}
	l := e.act(t, "raygent.process_log", `{"session":"s","id":"p-1","after":3,"grep":"x"}`)
	if l["text"] != "built\n" || l["next"].(float64) != 6 || pc.asked.After != 3 || pc.asked.Grep != "x" {
		t.Fatal(l, pc.asked)
	}
	if p := e.act(t, "raygent.process_stop", `{"session":"s","id":"p-1"}`); p["state"] != "killed" {
		t.Fatal(p)
	}
	for action, args := range map[string]string{"process_log": `{"session":"s","id":"p-2"}`, "process_stop": `{"session":"s"}`, "processes": `{}`} {
		if code, _ := e.do(t, "POST", "/_sol/actions/raygent."+action, args, self); code == 200 {
			t.Error(action, args, "answered")
		}
	}
	if code, _ := e.do(t, "POST", "/_sol/actions/raygent.process_stop", `{"session":"s","id":"p-1"}`, map[string]string{"Sol-Person": "stranger", "Sol-Device": "x"}); code == 200 {
		t.Error("a stranger stopped a command")
	}
}

// Typing into a command is the owner's, from the page, and never an agent's.
func TestProcessInput(t *testing.T) {
	e := newEnv(t)
	head := func(agent string) map[string]string {
		h := map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "same-origin", "X-Raygent-Settings": "access", "Sol-Self": "1", "Sol-Person": e.p.ID, "Sol-Device": e.p.Devices[0].ID}
		if agent != "" {
			h["Sol-Agent"] = agent
		}
		return h
	}
	post := func(body, agent string) int {
		code, _ := e.do(t, "POST", "/api/process-input", body, head(agent))
		return code
	}
	ok := `{"session":"s","id":"p1","input":"x"}`
	if c := post(ok, "assistant"); c != 403 {
		t.Fatalf("an agent typed: %d", c)
	}
	if c := post(`{"session":"s"}`, ""); c != 400 {
		t.Fatalf("no process named: %d", c)
	}
	if c := post(ok, ""); c != 409 {
		t.Fatalf("a process that is not there: %d", c)
	}
	e.app.cfg.Core = struct{ core.Core }{e.core}
	if c := post(ok, ""); c != 501 {
		t.Fatalf("a core without the control: %d", c)
	}
}
