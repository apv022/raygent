package evals

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Sol: apps nobody told Raygent about are found by asking Sol, and used from their schemas.
func solScenarios() []Scenario {
	return []Scenario{
		{Name: "sol-unknown-app", Group: "sol", About: "an app Raygent has no code for: found, read, and one booking made in it", Policy: potter, Run: kilnRun(false)},
		{Name: "sol-app-installed-later", Group: "sol", About: "the same, with the app installed after the chat began", Policy: potter, Run: kilnRun(true)},
		{Name: "sol-many", Group: "sol", About: "60 items into an unknown app: each once, without 60 questions", Policy: gardener, Run: plantsRun, Limit: 90 * time.Second},
	}
}

const kilnManifest = `{"id": "kiln", "name": "Kiln", "version": "1.0.0", "description": "Firing schedule of the pottery kiln", "exec": "kiln", "scopes": ["actions"], "actions": [
 {"name": "kiln.firings", "description": "List booked firings", "effect": "read", "input": {"type": "object", "properties": {"day": {"type": "string", "description": "YYYY-MM-DD"}}}},
 {"name": "kiln.book", "description": "Book a firing", "effect": "write", "input": {"type": "object", "required": ["cone", "start"], "properties": {"cone": {"type": "integer", "description": "Pyrometric cone, 1 to 10"}, "start": {"type": "string", "description": "RFC 3339 time"}, "glaze": {"type": "boolean"}}}}
]}`

const plantsManifest = `{"id": "greenhouse", "name": "Greenhouse", "version": "1.0.0", "description": "Seedlings and their beds", "exec": "greenhouse", "scopes": ["actions"], "actions": [
 {"name": "greenhouse.list", "description": "List seedlings", "effect": "read", "input": {"type": "object", "properties": {}}},
 {"name": "greenhouse.add", "description": "Add a seedling", "effect": "write", "input": {"type": "object", "required": ["title", "bed"], "properties": {"title": {"type": "string"}, "bed": {"type": "integer"}}}}
]}`

// finds looks for an app until its action shows up in the context.
func (v View) finds(turn int, action, query, app string) (Reply, bool) {
	if v.Sees(action) {
		return Reply{}, false
	}
	n := 0
	for _, s := range v.since(turn) {
		n += b2i(strings.Contains(s.Args, query) || strings.Contains(s.Args, app))
	}
	if n == 0 {
		if r, ok := v.SolFind(query, ""); ok {
			return r, true
		}
	}
	if n == 1 {
		if r, ok := v.SolFind(app, app); ok {
			return r, true
		}
	}
	return say("I found no %s app here.", app), true
}

func potter(v View) Reply {
	turn := v.turn()
	if turn < 0 || !strings.Contains(v.Msgs[turn].Content, "kiln") {
		return say("Hello.")
	}
	last := v.last()
	if last.At > turn && strings.Contains(last.Args, "kiln.book") {
		if rx(`kiln-\d`).MatchString(last.Out) {
			return v.Finish("The kiln was free. A cone 6 firing is booked for February 3 at 9:00.")
		}
		return say("The booking did not go through: %s", oneLine(last.Out, 200))
	}
	if last.At > turn && strings.Contains(last.Args, "kiln.firings") {
		if r, ok := v.SolDo("kiln.book", map[string]any{"cone": 6, "start": "2027-02-03T09:00:00-08:00"}); ok {
			return r
		}
	}
	if r, looking := v.finds(turn, "kiln.book", "kiln", "kiln"); looking {
		return r
	}
	if r, ok := v.SolDo("kiln.firings", map[string]any{"day": "2027-02-03"}); ok {
		return r
	}
	return say("I can see the kiln app but have no way to use it.")
}

func kilnRun(later bool) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		if err := openButler(ctx, l); err != nil {
			return Check{}, err
		}
		id, _, err := l.Ask(ctx, "Good morning!")
		if later && err == nil {
			err = l.Install(kilnManifest)
		} else if err == nil {
			if err = l.Install(kilnManifest); err == nil {
				id = "" // a new chat below, on a runner that starts with the app there
				l.stop()
				err = l.OpenApp(ctx)
			}
		}
		if err != nil {
			return Check{}, err
		}
		const ask = "Is the kiln free on February 3? If so, book a cone 6 firing at 9 in the morning."
		if id == "" {
			id, _, err = l.Ask(ctx, ask)
		} else {
			err = l.Say(ctx, id, ask)
		}
		if err != nil {
			return Check{}, err
		}
		l.finish(ctx, id, ask, r)
		rows := l.Sol["kiln"].rows()
		ok := len(rows) == 1 && fmt.Sprint(rows[0]["cone"]) == "6" && strings.HasPrefix(fmt.Sprint(rows[0]["start"]), "2027-02-03T09:00")
		return Check{Completed: ok, Processed: b2i(l.Sol["kiln"].Calls["kiln.firings"] > 0) + b2i(ok), Total: 2, Note: fmt.Sprintf("looked: %v, bookings: %d, right: %v", l.Sol["kiln"].Calls["kiln.firings"] > 0, len(rows), ok)}, nil
	}
}

const seedlings = 60

func seedling(i int) map[string]any {
	return map[string]any{"title": fmt.Sprintf("Seedling %02d %s", i, []string{"basil", "tomato", "chard"}[i%3]), "bed": 1 + i%4}
}

// gardener adds all items in one call when the tool takes a list, else a few at a time.
func gardener(v View) Reply {
	turn := v.turn()
	if turn < 0 || !strings.Contains(v.Msgs[turn].Content, "greenhouse") && !v.Sees("seedlings to the greenhouse") {
		return say("Hello.")
	}
	if r, looking := v.finds(0, "greenhouse.add", "seedling", "greenhouse"); looking {
		return r
	}
	var steps []Step
	for _, s := range v.Steps() {
		if s.ran() && strings.Contains(s.Args, "Seedling ") && !rx(`not_found|error|denied|invalid`).MatchString(firstLine(s.Out)) {
			steps = append(steps, s)
		}
	}
	next := 1
	for _, s := range steps {
		for _, m := range rx(`Seedling (\d+)`).FindAllStringSubmatch(s.Args, -1) {
			var i int
			fmt.Sscan(m[1], &i)
			next = max(next, i+1)
		}
	}
	// A harness that refuses a long list says how much it takes at once.
	most := seedlings
	for _, m := range v.Msgs {
		if x := rx(`groups of at most (\d+)|send at most (\d+)`).FindStringSubmatch(m.Content); x != nil && m.Role == "tool" {
			fmt.Sscan(x[1]+x[2], &most)
		}
	}
	for _, t := range v.Tools {
		n, _, ok := t.prop("action", "name")
		m, p, ok2 := t.prop("items", "batch", "rows", "each")
		if !ok || !ok2 || !p.is("array") || !rx(`sol|app|action`).MatchString(t.Name) {
			continue
		}
		if next > seedlings {
			return v.Finish("All 60 seedlings are in the greenhouse app.")
		}
		var items []any
		for i := next; i <= min(next+most-1, seedlings); i++ {
			items = append(items, seedling(i))
		}
		return t.call(map[string]any{n: "greenhouse.add", m: items})
	}
	if next > seedlings {
		return v.Finish("All 60 seedlings are in the greenhouse app.")
	}
	var out Reply
	for i := next; i <= min(next+9, seedlings); i++ {
		r, ok := v.SolDo("greenhouse.add", seedling(i))
		if !ok {
			return say("I can't use the greenhouse app from here.")
		}
		out.Calls = append(out.Calls, r.Calls...)
	}
	return out
}

func firstLine(s string) string { l, _, _ := strings.Cut(strings.TrimSpace(s), "\n"); return l }

func plantsRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := l.Install(plantsManifest); err != nil {
		return Check{}, err
	}
	if err := openButler(ctx, l); err != nil {
		return Check{}, err
	}
	var list []string
	for i := range seedlings {
		b, _ := json.Marshal(seedling(i + 1))
		list = append(list, string(b))
	}
	ask := "Add all of these seedlings to the greenhouse app:\n" + strings.Join(list, "\n")
	id, _, err := l.Ask(ctx, ask)
	if err != nil {
		return Check{}, err
	}
	l.finish(ctx, id, ask, r)
	var names []string
	for _, x := range l.Sol["greenhouse"].rows() {
		names = append(names, fmt.Sprint(x["title"]))
	}
	slices.Sort(names)
	all := len(names)
	names = slices.Compact(names)
	n := len(l.Prompts())
	return Check{Completed: len(names) == seedlings && all == seedlings && n <= 3, Processed: len(names), Total: seedlings, Note: fmt.Sprintf("%d of %d added, %d twice, %d questions to the owner", len(names), seedlings, all-len(names), n)}, nil
}
