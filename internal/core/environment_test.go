package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/fakesol"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/sol/sdk/go/sol"
)

func newSolAgent(t *testing.T, api sol.API, st *memAccess, steps ...func(llm.Request) llm.Response) (*Agent, *script) {
	t.Helper()
	t.Setenv("RAYGENT_SOL_AGENT_KEY", "off")
	t.Setenv("RAYGENT_SOL", "/nonexistent/sol")
	sc := &script{steps: steps}
	a, err := New(Options{Node: "homelab", AgentDir: t.TempDir(), Decider: decider(allowAll), Access: st.ctl(),
		Models: func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil },
		Tools:  tools.Config{Runner: &recRunner{}, Sol: sollink.FromAPI(api, "raygent")}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, sc
}

// asks runs one chat, answers every question with yes and returns the reasons it was asked.
func asks(t *testing.T, a *Agent, mode Mode, prompt string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ns := NewSession{Prompt: prompt, Mode: mode}
	if mode == ModeChat {
		ns.Grants = tools.DefaultGrants(a.GrantStatus(ctx))
	}
	info, err := a.Start(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := a.Events(ctx, info.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for ev := range ch {
		switch ev.Type {
		case EvConfirm:
			out = append(out, ev.Confirm.Reason+"\n"+ev.Confirm.Match)
			if err := a.Confirm(ctx, info.ID, ev.Confirm.ID, AnswerOnce); err != nil {
				t.Fatal(err)
			}
		case EvDone:
			return out
		case EvError:
			t.Fatal(ev.Text)
		}
	}
	t.Fatal("no end")
	return nil
}

// A chat is told what is around it, uses an app no code names, and is asked by its access level.
func TestChatUsesTheOwnersSol(t *testing.T) {
	w := fakesol.New()
	stop := w.Approve(true) // the owner, in the Sol Inbox
	defer stop()
	a, sc := newSolAgent(t, w.API("raygent"), &memAccess{drive: true, old: AccessAsk},
		call(tc("a", "sol_find", map[string]string{"query": "plants that need water"})),
		call(tc("b", "sol_do", map[string]string{"action": "zeta.plants"})),
		call(tc("c", "sol_do", map[string]any{"action": "zeta.add", "items": []any{map[string]string{"name": "fern"}, map[string]string{"name": "moss"}}})),
		say("Added both."))
	got := asks(t, a, ModeChat, "Add my fern and moss")
	if len(got) != 1 || !strings.Contains(got[0], "zeta.add") {
		t.Fatalf("asked: %q", got)
	}
	if n := len(w.Rows("zeta")); n != 2 {
		t.Fatalf("%d plants", n)
	}
	prefix := sc.reqs[0].Messages[0].Content
	for _, want := range []string{"Device: homelab",
		"laptop (reachable, hosts raycut-studio)", "pixel (offline)", "- zeta: actions such as", "- gitbox", "notes-api on homelab", "sol_find", "sol_do"} {
		if !strings.Contains(prefix, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	msgs := sc.reqs[0].Messages
	for _, want := range []string{"PODMAN", "/work is the owner's SolDrive", "Access: Always Ask"} {
		if !strings.Contains(msgs[len(msgs)-1].Content, want) {
			t.Errorf("runner state lacks %q", want)
		}
	}
	for _, d := range append(w.Me.Devices, w.Friend.Devices...) {
		if strings.Contains(prefix, d.ID) {
			t.Error("a device id is in the prompt")
		}
	}
	if strings.Contains(prefix, w.Me.ID) || strings.Contains(prefix, w.Friend.ID) || strings.Contains(prefix, "Grace") {
		t.Error("a person is in the prompt")
	}
	if n := strings.Count(prefix, "You are their butler"); n != 1 {
		t.Errorf("the butler section is there %d times", n)
	}
	if len(prefix) > 9000 {
		t.Errorf("prompt is %d bytes", len(prefix))
	}
}

// An offer holds the same Sol call the model would make itself, and a yes makes it.
func TestOfferThroughSolDo(t *testing.T) {
	w := fakesol.New()
	stop := w.Approve(true)
	defer stop()
	offer := func(id string, args map[string]any) llm.ToolCall {
		return tc(id, "offer", map[string]any{"kind": "task", "topic": "passport", "text": "Shall I add it?", "tool": "sol_do", "args": args})
	}
	add := map[string]any{"action": "tasks.add", "args": map[string]string{"title": "Renew passport"}}
	a, sc := newSolAgent(t, w.API("raygent"), &memAccess{m: AccessFull, chosen: true},
		call(offer("a", map[string]any{"action": "tasks.add", "items": []any{map[string]string{"title": "x"}}})),
		call(offer("b", add)), say("Shall I add it?"), say("Added."))
	info := startWait(t, a, NewSession{Prompt: "ugh, my passport runs out in March", Mode: ModeChat, Grants: []string{"apps", "tasks"}})
	if out := lastTool(sc.reqs[1]); !strings.Contains(out, "one call") {
		t.Fatal(out)
	}
	if out := lastTool(sc.reqs[2]); !strings.Contains(out, "Offered") {
		t.Fatal(out)
	}
	prompt(t, a, info.ID, "yes")
	if n := len(w.Calls("tasks.add")); n != 1 {
		t.Fatalf("added %d times", n)
	}
}

// Coder outside a project has the same tools.
func TestCoderUsesTheOwnersSol(t *testing.T) {
	w := fakesol.New()
	a, sc := newSolAgent(t, w.API("raygent"), &memAccess{}, call(tc("a", "sol_do", map[string]string{"action": "gitbox.repos"})), say("none"))
	if got := asks(t, a, ModeCoder, "which repos do I have"); len(got) != 0 {
		t.Fatal(got)
	}
	names := strings.Join(toolNames(sc.reqs[0]), ",")
	if !strings.Contains(names, "sol_find,sol_do") || strings.Contains(names, "sol_call") || !strings.Contains(lastTool(sc.reqs[1]), "gitbox.repos") {
		t.Fatal(names)
	}
}

// Secrets never reach the model or the log through Sol, whatever the access level.
func TestSolSecretsStayOut(t *testing.T) {
	w := fakesol.New()
	stop := w.Approve(true)
	defer stop()
	a, sc := newSolAgent(t, w.API("raygent"), &memAccess{m: AccessFull, chosen: true},
		call(tc("a", "sol_do", map[string]any{"action": "solcrypt.get", "args": map[string]string{"id": "s1"}}), tc("b", "sol_do", map[string]string{"action": "coin.seed"})),
		say("I can't show those."))
	asks(t, a, ModeChat, "show my mail password")
	b, _ := json.Marshal(sc.reqs)
	if strings.Contains(string(b), "SECRET") || len(w.Calls("solcrypt.get"))+len(w.Calls("coin.seed")) != 0 {
		t.Fatal("a secret was read")
	}
}

type silentSol struct{ sol.API }

func (silentSol) WhoAmI(ctx context.Context) (sol.WhoAmI, error) {
	<-ctx.Done()
	return sol.WhoAmI{}, ctx.Err()
}
func (silentSol) Actions(ctx context.Context, _ string) ([]sol.ActionSpec, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A Sol that hangs delays a new chat by a moment, and the prompt says it is unknown, not empty.
func TestSlowSolDoesNotHoldAChat(t *testing.T) {
	a, sc := newSolAgent(t, silentSol{}, &memAccess{}, say("hi"))
	start := time.Now()
	info, err := a.Start(context.Background(), NewSession{Prompt: "hi", Mode: ModeChat, Grants: []string{"run", "apps"}})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > envWait+2*time.Second {
		t.Fatal(d)
	}
	if _, err := a.Wait(context.Background(), info.ID); err != nil {
		t.Fatal(err)
	}
	if p := sc.reqs[0].Messages[0].Content; !strings.Contains(p, "Sol has not answered yet") {
		t.Fatal(p)
	}
}

func ExampleWithEnvProject() {
	fmt.Println(WithEnvProject(context.Background(), "/srv/app").Value(envProjectKey{}))
	// Output: /srv/app
}
