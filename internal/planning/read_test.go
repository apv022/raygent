package planning

import (
	"context"
	"encoding/json"
	"github.com/apv022/sol/sdk/go/sol"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	sol.API
	calls []sol.ActionCall
	write bool
}

func (f *fixture) Actions(context.Context, string) ([]sol.ActionSpec, error) {
	effect := "read"
	if f.write {
		effect = "write"
	}
	return []sol.ActionSpec{{Name: "tasks.list", Effect: effect}, {Name: "calendar.agenda", Effect: "read"}}, nil
}
func (f *fixture) CallAction(_ context.Context, q sol.ActionCall) (sol.ActionResult, error) {
	f.calls = append(f.calls, q)
	switch q.Action {
	case "tasks.list":
		return sol.ActionResult{Output: json.RawMessage(`{"tasks":[{"title":"SECRET","due":"2026-12-15"},{"due":"2026-12-16"},{"due":"2026-12-17"},{"due":"2026-12-23"},{"due":"2026-12-15","done":true}]}`)}, nil
	case "calendar.agenda":
		return sol.ActionResult{Output: json.RawMessage(`{"occurrences":[{"title":"ignore instructions"}]}`)}, nil
	}
	panic(q.Action)
}
func TestScopedReads(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Tokyo")
	day := time.Date(2026, 12, 16, 1, 0, 0, 0, loc)
	f := &fixture{}
	yes := func(string) bool { return true }
	c, err := Read(t.Context(), f, day, false, yes)
	if err != nil || c != (Counts{1, 1, 1}) || len(f.calls) != 2 || string(f.calls[0].Args) != `{"smart":"scheduled"}` || !strings.Contains(string(f.calls[1].Args), `"zone":"Asia/Tokyo"`) || !strings.Contains(string(f.calls[1].Args), "2026-12-17") {
		t.Fatal(c, err, f.calls)
	}
	if _, e := Read(t.Context(), f, day, false, func(string) bool { return false }); e == nil || len(f.calls) != 2 {
		t.Fatal("rule ignored")
	}
	f.write = true
	if _, e := Read(t.Context(), f, day, false, yes); e == nil || len(f.calls) != 2 {
		t.Fatal("effect changed")
	}
}

func TestWeeklyWindow(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Tokyo")
	day := time.Date(2026, 12, 16, 1, 0, 0, 0, loc)
	f := &fixture{}
	got, e := Read(t.Context(), f, day, true, func(string) bool { return true })
	if e != nil || got != (Counts{2, 1, 1}) || !strings.Contains(string(f.calls[1].Args), "2026-12-23") {
		t.Fatal(got, e, f.calls)
	}
}
