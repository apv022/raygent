package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/sollink"
)

// fakeAgenda answers calendar.agenda with every fixture that starts before "to", past ones
// included, as a stale date range would: the filter must not depend on the range.
type fakeAgenda struct {
	occ   []map[string]any
	calls []string
}

func (f *fakeAgenda) Search(context.Context, string, int) ([]sollink.ActionInfo, error) {
	return nil, nil
}

func (f *fakeAgenda) Call(_ context.Context, action string, args json.RawMessage, _ string, _ time.Duration) (json.RawMessage, error) {
	f.calls = append(f.calls, action+" "+string(args))
	var in struct{ To string }
	_ = json.Unmarshal(args, &in)
	to, _ := time.Parse(time.RFC3339, in.To)
	var out []map[string]any
	for _, o := range f.occ {
		s, _ := when(o["start"].(string), o["all_day"] == true, time.UTC)
		if s.Before(to) {
			out = append(out, o)
		}
	}
	return json.Marshal(map[string]any{"occurrences": out})
}

func upRun(t *testing.T, f *fakeAgenda, now time.Time, query string, limit int) (res struct {
	Now    string
	Events []upcomingEvent
	Note   string
}) {
	t.Helper()
	tool := &solScopedTool{app: "calendar", cfg: Config{Sol: f, Now: func() time.Time { return now }}}
	args, _ := json.Marshal(map[string]any{"action": "upcoming", "args": map[string]any{"query": query, "limit": limit}})
	p, err := tool.Prepare(nil, string(args))
	if err != nil {
		t.Fatal(err)
	}
	r := p.Run(context.Background())
	if r.IsError {
		t.Fatalf("%s", r.Output)
	}
	if err := json.Unmarshal([]byte(r.Output), &res); err != nil {
		t.Fatalf("%v: %s", err, r.Output)
	}
	return res
}

func titles(es []upcomingEvent) string {
	var s []string
	for _, e := range es {
		s = append(s, e.Title)
	}
	return strings.Join(s, ",")
}

func TestNextExamFromTheDeviceClock(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no tzdata")
	}
	now := time.Date(2026, 12, 13, 23, 30, 0, 0, la)
	f := &fakeAgenda{occ: []map[string]any{
		{"title": "Exam: chemistry", "start": "2026-11-20T09:00:00-08:00", "end": "2026-11-20T11:00:00-08:00"}, // past, says "exam"
		{"title": "Midterm (physics)", "start": "2027-01-25T09:00:00-08:00", "end": "2027-01-25T10:00:00-08:00"},
		{"title": "Final", "start": "2026-12-18T13:00:00-08:00", "end": "2026-12-18T15:00:00-08:00"},
		{"title": "Study day", "start": "2026-12-13", "end": "2026-12-14", "all_day": true},
		// 08:00 in Tokyo on Dec 14 is 15:00 on Dec 13 in Los Angeles: already over.
		{"title": "Call with Tokyo", "start": "2026-12-14T08:00:00+09:00", "end": "2026-12-14T08:30:00+09:00"},
		// 18:00 in Tokyo on Dec 14 is 01:00 on Dec 14 here: upcoming.
		{"title": "Second call with Tokyo", "start": "2026-12-14T18:00:00+09:00", "end": "2026-12-14T18:30:00+09:00"},
	}}
	// "next exam": the Final, not the older "Exam" event.
	r := upRun(t, f, now, "exam", 1)
	if titles(r.Events) != "Final" {
		t.Fatalf("next exam: %s", titles(r.Events))
	}
	if !strings.HasPrefix(f.calls[0], "calendar.agenda") || !strings.Contains(f.calls[0], `"from":"2026-12-13T23:30:00-08:00"`) {
		t.Fatalf("agenda call: %v", f.calls)
	}
	// Two: the window widens to reach the Midterm, still soonest first.
	if r = upRun(t, f, now, "exam", 2); titles(r.Events) != "Final,Midterm (physics)" {
		t.Fatalf("two exams: %s", titles(r.Events))
	}
	// Everything coming up: today's all-day event is in progress at 23:30; Tokyo times compare
	// as instants.
	r = upRun(t, f, now, "", 3)
	if titles(r.Events) != "Study day,Second call with Tokyo,Final" || !r.Events[0].InProgress {
		t.Fatalf("upcoming: %s %+v", titles(r.Events), r.Events)
	}
	// Just after midnight the all-day event is over.
	r = upRun(t, f, time.Date(2026, 12, 14, 0, 0, 0, 0, la), "", 1)
	if titles(r.Events) != "Second call with Tokyo" {
		t.Fatalf("after midnight: %s", titles(r.Events))
	}
	// Nothing matches: said plainly, no events invented.
	r = upRun(t, f, now, "dentist", 3)
	if len(r.Events) != 0 || !strings.Contains(r.Note, `No upcoming an event matching "dentist"`) && !strings.Contains(r.Note, "dentist") {
		t.Fatalf("empty: %+v", r)
	}
	if !strings.Contains(r.Note, "Past events are not included") {
		t.Fatalf("note: %q", r.Note)
	}
}
