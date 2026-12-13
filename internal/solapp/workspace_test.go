package solapp

import (
	"strings"
	"testing"
)

func TestWorkspaceActions(t *testing.T) {
	e, _ := newArtEnv(t)
	out := e.act(t, "raygent.start", `{"prompt":"fix the cache","mode":"coder"}`)
	id := out["session"].(string)

	st := e.act(t, "raygent.workspace", `{"session":"`+id+`"}`)
	files := st["files"].([]any)
	if st["branch"] != "main" || len(files) == 0 || st["since"] == nil {
		t.Fatalf("workspace: %v", st)
	}
	if o := files[0].(map[string]any)["origin"]; o == nil || o == "" {
		t.Fatalf("no origin: %v", files[0])
	}
	// With no session: the folder new Coder sessions use, without a comparison.
	if st := e.act(t, "raygent.workspace", `{}`); st["since"] != nil {
		t.Fatalf("no-session workspace compared: %v", st)
	}

	d := e.act(t, "raygent.workspace_diff", `{"session":"`+id+`","path":"store/cache.go"}`)
	if !strings.Contains(d["text"].(string), "@@") || d["added"].(float64) == 0 {
		t.Fatalf("diff: %v", d)
	}
	for _, args := range []string{
		`{"session":"` + id + `","path":"/etc/passwd"}`, // not a change: never read
		`{"session":"` + id + `"}`,                      // no path
	} {
		if code, _ := e.do(t, "POST", "/_sol/actions/raygent.workspace_diff", args, self); code == 200 {
			t.Errorf("%s: answered 200", args)
		}
	}
	chat := e.act(t, "raygent.start", `{"prompt":"hello","mode":"chat"}`)["session"].(string)
	if code, body := e.do(t, "POST", "/_sol/actions/raygent.workspace", `{"session":"`+chat+`"}`, self); code == 200 ||
		!strings.Contains(body, "no working folder") {
		t.Fatalf("chat workspace: %d %s", code, body)
	}
}
