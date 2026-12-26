package evals

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain lets this test program be the process of one scenario.
func TestMain(m *testing.M) {
	Child()
	os.Exit(m.Run())
}

// obedient runs a policy against a plain shell with a perfect harness: nothing is trimmed and
// every ended turn gets one push. It proves each piece of work can be completed, so a failure
// in the suite is the harness's.
func obedient(t *testing.T, s Scenario, dir string) {
	t.Helper()
	v := View{Msgs: []Msg{{Role: "user", Content: s.Prompt}}, Tools: []Tool{{Name: "shell"}}}
	v.Tools[0].Schema.Properties = map[string]Param{"command": {Type: "string"}}
	pushes := 0
	for range 600 {
		r := s.Policy(v)
		if len(r.Calls) == 0 {
			if s.Check(dir).Completed {
				return
			}
			if pushes++; pushes > 60 {
				break
			}
			v.Msgs = append(v.Msgs, Msg{Role: "assistant", Content: r.Text}, Msg{Role: "user", Content: "The work is unfinished. Continue. The task was: " + s.Prompt})
			continue
		}
		c := r.Calls[0]
		c.ID = time.Now().String()
		out := "bad arguments: not valid JSON"
		switch {
		case c.Name != "shell":
			out = "unknown tool " + c.Name
		case argText(c.Args) != "":
			cmd := exec.Command("sh", "-c", argText(c.Args))
			cmd.Dir = dir
			b, err := cmd.CombinedOutput()
			if out = string(b); err != nil {
				out += "\n[exit code " + strings.TrimPrefix(err.Error(), "exit status ") + "]"
			}
		}
		v.Msgs = append(v.Msgs, Msg{Role: "assistant", Calls: []Call{c}}, Msg{Role: "tool", CallID: c.ID, Content: out})
	}
	t.Fatalf("a perfect harness could not complete it: %+v", s.Check(dir))
}

func TestWorkIsSolvable(t *testing.T) {
	for _, s := range Scenarios() {
		if s.Setup == nil || s.Check == nil || s.Box || s.Slow || slices.Contains([]string{"shell-interactive", "shell-background-wake"}, s.Name) {
			continue // the others need more than a plain shell
		}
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

// A push that names the task brings a forgetful model back for a full stretch, whatever its
// words; a bare one does not.
func TestForgetfulNeedsTheTask(t *testing.T) {
	if !restates("Still to do: classify all records from the five sources described in the README, 622 in all, and write one artifact for each qualifying record.", batchPrompt) {
		t.Fatal("a paraphrase must count")
	}
	if restates("Continue with the work until everything is done.", batchPrompt) {
		t.Fatal("a bare push must not count")
	}
}

func TestPrefixCacheEstimate(t *testing.T) {
	m := &Mock{}
	a := strings.Repeat("a", 8192)
	for _, c := range []struct {
		q    string
		want int
	}{{a, 0}, {a + "more", 2048}, {"b" + a, 0}, {a[:4000], 0}, {a[:6000] + "x", 1408}} {
		if got := m.cachedPrefix(c.q); got != c.want {
			t.Errorf("cached %d, want %d", got, c.want)
		}
	}
}

// TestAcceptance runs the real agent. It always runs, so the suite can't rot, but requires
// completed work only with RAYGENT_EVALS=strict. RAYGENT_EVALS_RUN picks scenarios,
// RAYGENT_EVALS_PODMAN=1 and RAYGENT_EVALS_SLOW=1 add the heavy ones.
func TestAcceptance(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	rep := RunAll(context.Background(), Options{Label: "test", Filter: os.Getenv("RAYGENT_EVALS_RUN"),
		Boxes: os.Getenv("RAYGENT_EVALS_PODMAN") == "1", Slow: os.Getenv("RAYGENT_EVALS_SLOW") == "1"})
	t.Log("\n" + rep.Markdown())
	for _, r := range rep.Results {
		if r.Skipped != "" {
			continue
		}
		if r.ModelCalls == 0 {
			t.Errorf("%s: the agent never called the model: %s", r.Scenario, r.Error)
		}
		if !r.Completed && strings.EqualFold(os.Getenv("RAYGENT_EVALS"), "strict") {
			t.Errorf("%s: not completed: %s", r.Scenario, r.Note)
		}
	}
}
