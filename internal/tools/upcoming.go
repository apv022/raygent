package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// upcomingWindows are how far calendar.upcoming looks, widening until enough events match.
var upcomingWindows = []int{7, 30, 90, 365}

// synonyms are words an event title may use for a word of the question ("next exam" finds an
// event called only "Final" or "Midterm").
var synonyms = map[string][]string{
	"exam":  {"exam", "final", "midterm"},
	"exams": {"exam", "final", "midterm"},
}

// upcomingEvent is one occurrence calendar.upcoming returns.
type upcomingEvent struct {
	Title      string `json:"title"`
	Start      string `json:"start"`
	End        string `json:"end,omitempty"`
	AllDay     bool   `json:"all_day,omitempty"`
	InProgress bool   `json:"in_progress,omitempty"`
	ID         string `json:"id,omitempty"`
	Calendar   string `json:"calendar_name,omitempty"`
	Location   string `json:"location,omitempty"`
	start, end time.Time
}

// upcoming answers "next"/"upcoming" questions from the device clock and Calendar's own
// agenda: occurrences that have not ended, soonest first, matching query (all its words, each
// by itself or a synonym), widening the window up to a year. It never invents dates.
func upcoming(ctx context.Context, sol SolActions, now time.Time, query string, limit int) (string, error) {
	if limit <= 0 || limit > 50 {
		limit = 5
	}
	words := strings.Fields(strings.ToLower(query))
	match := func(title string) bool {
		t := strings.ToLower(title)
		for _, w := range words {
			alts, ok := synonyms[w]
			if !ok {
				alts = []string{w}
			}
			hit := false
			for _, a := range alts {
				if strings.Contains(t, a) {
					hit = true
					break
				}
			}
			if !hit {
				return false
			}
		}
		return true
	}
	var found []upcomingEvent
	days := 0
	for _, days = range upcomingWindows {
		args, _ := json.Marshal(map[string]string{"from": now.Format(time.RFC3339), "to": now.AddDate(0, 0, days).Format(time.RFC3339)})
		out, err := sol.Call(ctx, "calendar.agenda", args, "", time.Minute)
		if err != nil {
			return "", fmt.Errorf("calendar.agenda: %w", err)
		}
		var ag struct {
			Occurrences []upcomingEvent `json:"occurrences"`
		}
		if err := json.Unmarshal(unwrapResult(out), &ag); err != nil {
			return "", fmt.Errorf("calendar.agenda: unexpected answer: %w", err)
		}
		found = found[:0]
		for _, e := range ag.Occurrences {
			if !match(e.Title) {
				continue
			}
			var ok bool
			if e.start, ok = when(e.Start, e.AllDay, now.Location()); !ok {
				continue
			}
			if e.end, ok = when(e.End, e.AllDay, now.Location()); !ok || !e.end.After(e.start) {
				e.end = e.start
				if e.AllDay {
					e.end = e.start.AddDate(0, 0, 1)
				}
			}
			if !e.end.After(now) {
				continue // already over
			}
			e.InProgress = !e.start.After(now)
			found = append(found, e)
		}
		if len(found) >= limit {
			break
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].start.Before(found[j].start) })
	if len(found) > limit {
		found = found[:limit]
	}
	res := map[string]any{
		"now":            now.Format(time.RFC3339),
		"zone":           now.Location().String(),
		"searched_until": now.AddDate(0, 0, days).Format(time.RFC3339),
		"events":         found,
	}
	if len(found) == 0 {
		q := "any event"
		if query != "" {
			q = fmt.Sprintf("an event matching %q", query)
		}
		res["note"] = fmt.Sprintf("No upcoming %s from now until %s. Past events are not included.", q, now.AddDate(0, 0, days).Format("2006-01-02"))
	}
	if found == nil {
		res["events"] = []upcomingEvent{}
	}
	b, _ := json.MarshalIndent(res, "", " ")
	return string(b), nil
}

// when parses an agenda time: RFC 3339, or a date for an all-day event (midnight in loc).
func when(s string, allDay bool, loc *time.Location) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", s, loc); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// unwrapResult takes an action's answer with or without a {"result": ...} envelope.
func unwrapResult(b json.RawMessage) json.RawMessage {
	var env struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(b, &env) == nil && len(env.Result) > 0 {
		return env.Result
	}
	return b
}
