package tools

import (
	"github.com/apv022/raygent/internal/learn"
	"strings"
	"testing"
)

func TestReviewPlaybooks(t *testing.T) {
	store := &learn.Learner{Dir: t.TempDir(), StateDir: t.TempDir()}
	cfg := Config{Skills: store}
	for _, q := range []struct{ query, name, needle string }{
		{"weekly review", "weekly-goals", "calendar.agenda"},
		{"ssh backup", "server-check", "snapshot IDs"},
		{"release", "coder-verification", "coder_task"},
	} {
		p, e := (&skillSearchTool{cfg}).Prepare(nil, `{"query":"`+q.query+`"}`)
		if e != nil || p.Effect != EffectRead || !strings.Contains(p.Run(t.Context()).Output, q.name) {
			t.Fatal(q, e)
		}
		p, e = (&skillReadTool{cfg}).Prepare(nil, `{"name":"`+q.name+`"}`)
		if e != nil || p.Effect != EffectRead || !strings.Contains(p.Run(t.Context()).Output, q.needle) {
			t.Fatal(q, e)
		}
		if _, e = store.SaveDraft(learn.Draft{Name: q.name, Description: "test", Body: "replace"}); e == nil || !strings.Contains(e.Error(), "reserved") {
			t.Fatal(q, e)
		}
	}
}
