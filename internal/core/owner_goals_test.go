package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
)

func TestMemoryOnDemand(t *testing.T) {
	env := &grantEnv{}
	sc := &script{steps: []func(llm.Request) llm.Response{
		say("ok"),
		call(tc("q", "memory", map[string]string{"action": "search", "subject": "orchid"})), say("ok"),
		call(tc("r", "memory", map[string]string{"action": "read", "subject": "orchid"})), say("ok"),
	}}
	a := newGrantAgent(t, sc, env)
	for name, text := range map[string]string{"identity": "Example owner", "preferences": "Prefer short answers", "orchid": "Water on Friday", "other": "Irrelevant travel plans"} {
		if err := env.learn.EditSubject(t.Context(), name, "", text, false); err != nil {
			t.Fatal(err)
		}
	}
	// Reconstruct the previous 8 KiB memory block on the same fixture.
	for i := 0; i < 12; i++ {
		if err := env.learn.EditSubject(t.Context(), fmt.Sprintf("archive-%02d", i), "", strings.Repeat("Unrelated archive. ", 30), false); err != nil {
			t.Fatal(err)
		}
	}
	_, mem := env.learn.List()
	var before strings.Builder
	for _, m := range mem {
		line := fmt.Sprintf("- memory/%s.md: %s\n", m.Name, oneLine(m.Text, 4096))
		if before.Len()+len(line) > 8192 {
			t.Fatal("fixture exceeds former cap")
		}
		before.WriteString(line)
	}
	after := a.memorySnapshot()
	t.Logf("ls memory block %d -> %d bytes (~%d -> %d tokens at four bytes/token)", len(strings.TrimSpace(before.String())), len(after), before.Len()/4, len(after)/4)
	if len(after) > before.Len()/10 {
		t.Fatal("unrelated memory in prefix")
	}
	ns := NewSession{Prompt: "ls", Mode: ModeChat, Grants: []string{"skills"}}
	startWait(t, a, ns)
	prefix := sc.reqs[0].Messages[0].Content
	if !strings.Contains(prefix, "Example owner") || !strings.Contains(prefix, "Prefer short answers") || strings.Contains(prefix, "Friday") || strings.Contains(prefix, "travel plans") || strings.Contains(prefix, "Unrelated archive") {
		t.Fatal(prefix)
	}
	ns.Prompt = "orchid schedule?"
	startWait(t, a, ns)
	if out := lastTool(sc.reqs[2]); !strings.Contains(out, "Friday") || strings.Contains(out, "travel plans") {
		t.Fatal(out)
	}
	m, err := env.learn.Subject("orchid")
	if err != nil {
		t.Fatal(err)
	}
	if err = env.learn.EditSubject(t.Context(), "orchid", m.Revision, "Water on Tuesday", false); err != nil {
		t.Fatal(err)
	}
	startWait(t, a, ns)
	if out := lastTool(sc.reqs[4]); !strings.Contains(out, "Tuesday") || strings.Contains(out, "Friday") {
		t.Fatal(out)
	}
}

// The real planner tools hit this Sol fixture. No expectation of a successful
// mutation is built into the mock.
type daySol struct{ fakeSol }

func (f *daySol) Call(ctx context.Context, action string, args json.RawMessage, p string, d time.Duration) (json.RawMessage, error) {
	_, _ = f.fakeSol.Call(ctx, action, args, p, d)
	switch action {
	case "tasks.today", "tasks.list":
		return json.RawMessage(`{"date":"2027-03-09","tasks":[{"id":"t17","title":"Review samples","done":false,"due":"2027-03-09"}]}`), nil
	case "calendar.agenda":
		return json.RawMessage(`{"occurrences":[{"id":"e1","title":"Already finished","start":"2027-03-09T06:00:00-08:00","end":"2027-03-09T07:00:00-08:00"},{"id":"e2","title":"Site visit","start":"2027-03-09T10:00:00-08:00","end":"2027-03-09T11:00:00-08:00"}]}`), nil
	default:
		return nil, fmt.Errorf("unexpected action %s", action)
	}
}

func TestOwnerDayAcrossRestarts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir, state := t.TempDir(), t.TempDir()
	l := &learn.Learner{Dir: dir, StateDir: state}
	sol := &daySol{}
	now := time.Date(2027, 3, 9, 8, 0, 0, 0, time.FixedZone("Pacific", -8*3600))
	run := func(prompt string, answer Answer, grants []string, steps ...func(llm.Request) llm.Response) string {
		t.Helper()
		sc := &script{steps: steps}
		a, err := New(Options{Node: "desk", AgentDir: dir, StateDir: state, Decider: decider(allowAll), Models: func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil }, Tools: tools.Config{Sol: sol, Skills: &learn.Learner{Dir: dir, StateDir: state}, Now: func() time.Time { return now }}, Access: (&memAccess{}).ctl()})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		ns, err := a.Start(ctx, NewSession{Mode: ModeChat, Prompt: prompt, Grants: grants})
		if err != nil {
			t.Fatal(err)
		}
		answerConfirms(t, a, ns.ID, answer)
		out, err := a.Wait(ctx, ns.ID)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for name, text := range map[string]string{"identity": "Owner example", "studio": "Arrive before nine", "travel": "Private unrelated travel detail"} {
		if err := l.EditSubject(ctx, name, "", text, false); err != nil {
			t.Fatal(err)
		}
	}
	grants := []string{"skills", "tasks", "calendar"}
	write := func(text, rev string) func(llm.Request) llm.Response {
		return call(tc("save", "memory", map[string]string{"action": "upsert", "subject": "goals", "text": text, "revision": rev}))
	}
	original := "Owner 2027-03-08. Long term open a studio for local artists. Near milestone secure space. Decision keep oak. Priority lighting."
	run("Save my studio goals", AnswerOnce, grants, write(original, ""), say("ok"))
	old, err := l.Subject("goals")
	if err != nil {
		t.Fatal(err)
	}
	revised := strings.Replace(original, "Priority lighting.", "2027-03-09 samples supersede lighting. Sol t17.", 1)
	run("Make samples my priority", AnswerDeny, grants, write(revised, old.Revision), say("declined"))
	run("Save this priority", AnswerOnce, []string{"tasks"}, write(revised, old.Revision), say("unavailable"))
	if current, err := l.Subject("goals"); err != nil || current.Revision != old.Revision {
		t.Fatal("unauthorized change")
	}
	run("Confirm the samples priority", AnswerOnce, grants, write(revised, old.Revision), say("ok"))
	// The scripted model builds the answer from tool outputs, including live
	// clock, task and event. Unrelated memories never enter this request.
	plan := run("Plan my day", AnswerDeny, grants,
		call(tc("find", "skill_search", map[string]string{"query": "daily plan"})),
		call(tc("guide", "skill_read", map[string]string{"name": "owner-goals"})),
		call(tc("aim", "memory", map[string]string{"action": "read", "subject": "goals"})),
		call(tc("facts", "memory", map[string]string{"action": "search", "subject": "studio"})),
		call(tc("due", "tasks", map[string]string{"action": "today"})),
		call(tc("open", "tasks", map[string]string{"action": "list"})),
		call(tc("busy", "calendar", map[string]any{"action": "upcoming", "args": map[string]int{"limit": 1}})),
		func(req llm.Request) llm.Response {
			var outputs []string
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "Private unrelated") || strings.Contains(m.Content, "Priority lighting.") {
					return say("stale or unrelated context")(req)
				}
				if m.Role == llm.RoleTool {
					outputs = append(outputs, noTail(m.Content))
				}
			}
			if len(outputs) != 7 || !strings.Contains(outputs[0], "owner-goals") || !strings.Contains(outputs[1], "tasks.today") || !strings.Contains(outputs[3], "Arrive before nine") || !strings.Contains(outputs[4], "t17") {
				return say(fmt.Sprint(outputs))(req)
			}
			var goals learn.Subject
			var tasks struct {
				Tasks []struct {
					ID, Title string
					Done      bool
				}
			}
			var cal struct {
				Now, Zone string
				Events    []struct{ Title, Start string }
			}
			if json.Unmarshal([]byte(outputs[2]), &goals) != nil || json.Unmarshal([]byte(outputs[5]), &tasks) != nil || json.Unmarshal([]byte(outputs[6]), &cal) != nil || len(tasks.Tasks) != 1 || len(cal.Events) != 1 {
				return say("missing live data")(req)
			}
			task, event := tasks.Tasks[0], cal.Events[0]
			if task.Done || !strings.Contains(goals.Text, task.ID) {
				return say("reconcile")(req)
			}
			return say(strings.Join([]string{goals.Text, cal.Now, cal.Zone, task.Title, event.Title, event.Start}, " "))(req)
		})
	for _, want := range []string{"Long term open a studio", "Near milestone secure space", "keep oak", "samples supersede lighting", "2027-03-09T08:00:00-08:00", "Pacific", "Review samples", "Site visit", "10:00:00-08:00"} {
		if !strings.Contains(plan, want) {
			t.Fatal(plan)
		}
	}
	if len(sol.calls) != 3 {
		t.Fatal(sol.calls)
	}
	t.Log(plan, sol.calls)
}

func TestOwnerPlanHandoff(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	l := &learn.Learner{Dir: dir, StateDir: state}
	if err := l.EditSubject(t.Context(), "goals", "", "Private studio plan", false); err != nil {
		t.Fatal(err)
	}
	sc := &script{steps: []func(llm.Request) llm.Response{
		call(tc("goal", "memory", map[string]string{"action": "read", "subject": "goals"})),
		call(tc("draft", "coder_task", map[string]string{"action": "propose", "name": "Website", "brief": "Check layout"})),
		say("Draft ready"), say("Done"), say("Status"),
	}}
	a, err := New(Options{Node: "desk", AgentDir: dir, StateDir: state, Decider: decider(allowAll), Models: func(string) (Model, error) { return Model{Client: sc, Name: "fixture"}, nil }, Sandbox: &dispatchBox{}, Tools: tools.Config{Skills: l, WorkboxOnly: true, Sol: &daySol{}, Runner: &runner.Podman{Layout: &runner.Layout{}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	parent := startWait(t, a, NewSession{Prompt: "Plan the next task", Mode: ModeChat, Grants: tools.GrantNames})
	defs, _ := json.Marshal(sc.reqs[0].Tools)
	size := len(defs) + len(sc.reqs[0].Messages[0].Content)
	t.Logf("Chat on project-capable runner, all grants: %d fixed bytes", size)
	if size > 30_000 {
		t.Errorf("prefix too large: %d", size)
	}
	if !strings.Contains(lastTool(sc.reqs[1]), "Private studio plan") || !strings.Contains(lastTool(sc.reqs[2]), "Nothing started") || a.linkedCoder(parent.ID) != nil {
		t.Fatal("recall or inert draft failed")
	}
	startWait(t, a, NewSession{RequestID: strings.Repeat("e", 32), Dispatch: &Dispatch{Chat: parent.ID, Identity: "inode", Network: "none"}, Origin: OriginClient, Mode: ModeCoder, Tainted: true, Project: "/fixture", Prompt: "Website\nCheck layout"})
	child, _ := json.Marshal(sc.reqs[3].Messages)
	if strings.Contains(string(child), "Private studio plan") || strings.Join(toolNames(sc.reqs[3]), ",") != "shell,process,read,search,edit,write,patch" {
		t.Fatal("private planning context reached Coder")
	}
	if err := a.Prompt(t.Context(), parent.ID, "status"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Wait(t.Context(), parent.ID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sc.reqs[4].Messages[len(sc.reqs[4].Messages)-1].Content, "Linked Coder session status: completed") {
		t.Fatal("missing status")
	}
}
