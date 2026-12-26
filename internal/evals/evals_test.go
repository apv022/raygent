package evals

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// obedient runs a policy against a plain shell with a perfect harness: nothing is trimmed and
// every ended turn gets one push. It proves each scenario can be completed, so a failure in
// the suite is the harness's.
func obedient(t *testing.T, s Scenario, dir string) {
	t.Helper()
	v := View{Msgs: []Msg{{Role: "user", Content: s.Prompt}}, Tools: []Tool{{Name: "shell"}}}
	v.Tools[0].Schema.Properties = map[string]struct {
		Type string
		Enum []any
	}{"command": {Type: "string"}}
	pushes := 0
	for range 400 {
		r := s.Policy(v)
		if len(r.Calls) == 0 {
			if s.Check(dir).Completed {
				return
			}
			if pushes++; pushes > 40 {
				break
			}
			v.Msgs = append(v.Msgs, Msg{Role: "assistant", Content: r.Text}, Msg{Role: "user", Content: "The work is unfinished. Continue."})
			continue
		}
		c := r.Calls[0]
		c.ID = time.Now().String()
		cmd := exec.Command("sh", "-c", argText(c.Args))
		cmd.Dir = dir
		out, _ := cmd.CombinedOutput()
		v.Msgs = append(v.Msgs, Msg{Role: "assistant", Calls: []Call{c}}, Msg{Role: "tool", CallID: c.ID, Content: string(out)})
	}
	t.Fatalf("a perfect harness could not complete it: %+v", s.Check(dir))
}

func TestScenariosAreSolvable(t *testing.T) {
	for _, s := range Scenarios() {
		t.Run(s.Name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := s.Setup(dir); err != nil {
				t.Fatal(err)
			}
			if s.Check(dir).Completed {
				t.Fatal("complete before any work")
			}
			obedient(t, s, dir)
		})
	}
}

func TestForgottenRequirementsShowOnDisk(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("sh", "-c", renderReport(auditSites(), map[string]bool{"path": true, "cents": true}))
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if c := auditCheck(dir); c.Completed || c.Processed != 2 {
		t.Fatalf("%+v", c)
	}
}

// TestAcceptance runs the real agent. It always runs, so the suite can't rot, but requires
// completed work only with RAYGENT_EVALS=strict.
func TestAcceptance(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	rep, err := RunAll(context.Background(), "test", os.Getenv("RAYGENT_EVALS_RUN"))
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + rep.Markdown())
	for _, r := range rep.Results {
		if r.ModelCalls == 0 {
			t.Errorf("%s: the agent never called the model", r.Scenario)
		}
		if !r.Completed && strings.EqualFold(os.Getenv("RAYGENT_EVALS"), "strict") {
			t.Errorf("%s: not completed: %s", r.Scenario, r.Note)
		}
	}
}
