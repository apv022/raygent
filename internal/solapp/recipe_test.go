package solapp

import (
	"context"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/learn"
	"testing"
)

type recipeLearning struct{ *learn.Learner }

func (r recipeLearning) Draft(ctx context.Context, id core.SessionID) (string, error) {
	return r.Learner.Draft(ctx, string(id))
}

func TestRecipeOwnerActions(t *testing.T) {
	e := newEnv(t)
	l := &learn.Learner{Dir: t.TempDir(), StateDir: t.TempDir()}
	e.app.cfg.Learning = recipeLearning{l}
	_, err := l.SaveDraft(learn.Draft{Name: "normalize", Description: "Normalize tag", Body: "Trim", Steps: []string{"trim"}, ExampleInput: " X ", ExampleOutput: "X"})
	if err != nil {
		t.Fatal(err)
	}
	skill := e.act(t, "raygent.learned", "{}")["skills"].([]any)[0].(map[string]any)
	args := `{"name":"normalize","action":"approve","revision":"` + skill["revision"].(string) + `"}`
	if code, _ := e.do(t, "POST", "/_sol/actions/raygent.skill", args, map[string]string{"Sol-Self": "1", "Sol-Agent": "k1"}); code != 403 {
		t.Fatalf("agent approval: %d", code)
	}
	e.act(t, "raygent.skill", args)
	if out, err := l.RunSkill("normalize", " Y "); err != nil || out != "Y" {
		t.Fatal(out, err)
	}
	e.act(t, "raygent.skill", `{"name":"normalize","action":"archive"}`)
	if _, err := l.RunSkill("normalize", " Z "); err == nil {
		t.Fatal("archived recipe still runnable")
	}
}

func TestAgentCannotDraftOrChangeChat(t *testing.T) {
	e := newEnv(t)
	for _, action := range []string{"raygent.draft_skill", "raygent.chat_control"} {
		if code, _ := e.do(t, "POST", "/_sol/actions/"+action, `{"session":"example","op":"compress"}`, map[string]string{"Sol-Self": "1", "Sol-Agent": "k1"}); code != 403 {
			t.Fatalf("%s: %d", action, code)
		}
	}
}
