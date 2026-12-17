package learn

import (
	"os"
	"strings"
	"testing"
)

func TestRecipeLifecycle(t *testing.T) {
	l := &Learner{Dir: t.TempDir(), StateDir: t.TempDir()}
	d := Draft{Name: "normalize-tag", Description: "Normalize a tag", Body: "Normalize selected text.", Steps: []string{"trim", "lowercase", "collapse_space"}, ExampleInput: "  HELLÓ   World ", ExampleOutput: "helló world"}
	if _, err := l.SaveDraft(Draft{Name: "bad", Description: "Bad", Body: "x", Steps: []string{"shell"}, ExampleInput: "x", ExampleOutput: "x"}); err == nil {
		t.Fatal("shell accepted")
	}
	wrong := d
	wrong.ExampleOutput = "not the output"
	if _, err := l.SaveDraft(wrong); err == nil {
		t.Fatal("false fixture accepted")
	}
	r, err := l.SaveDraft(d)
	if err != nil || r.State != "pending" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err = l.RunSkill(d.Name, d.ExampleInput); err == nil {
		t.Fatal("ran pending recipe")
	}
	sk, _ := l.List()
	rev := sk[0].Revision
	p := l.path("skills-pending", d.Name+".md")
	b, _ := os.ReadFile(p)
	if err = os.WriteFile(p, append(b, []byte("\nMore context.\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err = l.Act(d.Name, "approve", rev); err == nil {
		t.Fatal("stale approval accepted")
	}
	sk, _ = l.List()
	if (&Learner{Dir: l.Dir}).Act(d.Name, "approve", sk[0].Revision) == nil {
		t.Fatal("approved in synced storage")
	}
	if err = l.Act(d.Name, "approve", sk[0].Revision); err != nil {
		t.Fatal(err)
	}
	if result, err := l.RunSkill(d.Name, " NEW   NODE "); err != nil || result != "new node" {
		t.Fatalf("%q %v", result, err)
	}
	sibling := &Learner{Dir: l.Dir, StateDir: t.TempDir()}
	if _, err := sibling.RunSkill(d.Name, "X"); err == nil {
		t.Fatal("synced skill minted runner approval")
	}
	active := l.path("skills", d.Name+".md")
	original, err := os.ReadFile(active)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(active, append(append([]byte{}, original...), []byte("changed after review")...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = l.RunSkill(d.Name, "X"); err == nil {
		t.Fatal("edited active recipe retained approval")
	}
	if err = os.WriteFile(active, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = l.RunSkill(d.Name, strings.Repeat("a", 8193)); err == nil {
		t.Fatal("oversized input accepted")
	}
	if err = l.Act(d.Name, "archive"); err != nil {
		t.Fatal(err)
	}
	if _, err = l.RunSkill(d.Name, "X"); err == nil {
		t.Fatal("archived recipe executed")
	}
	if _, err := os.Stat(l.recipeApprovalPath(d.Name)); !os.IsNotExist(err) {
		t.Fatal("archive retained approval")
	}
	sk, _ = l.List()
	if err = l.Act(d.Name, "restore", sk[0].Revision); err != nil {
		t.Fatal(err)
	}
	if result, err := l.RunSkill(d.Name, " X  Y "); err != nil || result != "x y" {
		t.Fatalf("%q %v", result, err)
	}
}
