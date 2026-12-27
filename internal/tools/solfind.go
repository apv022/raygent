package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
)

// SolApps is the owner's whole Sol as sol_find and sol_do use it (sollink.Link).
type SolApps interface {
	SolActions
	Catalog(ctx context.Context) ([]sol.ActionSpec, error)
	Spec(ctx context.Context, action string) (sol.ActionSpec, bool, error)
	Env(ctx context.Context) (sollink.Env, bool)
	Route(ctx context.Context, a sol.ActionSpec, person string, confirmed bool) sollink.Route
	CallWith(ctx context.Context, action string, args json.RawMessage, o sollink.CallOptions) (json.RawMessage, error)
	Collect(ctx context.Context, id string, wait time.Duration) (json.RawMessage, error)
	Folders(ctx context.Context, query string, limit int) []string
	Refresh()
}

func (c Config) solApps() SolApps {
	a, _ := c.Sol.(SolApps)
	return a
}

// appNotes are short usage notes shown with an app's actions. They are documentation: every app
// works without one.
var appNotes = map[string]string{
	"tasks":    "Use title with due (YYYY-MM-DD, the owner's date) and time, not quick. Look with tasks.list or tasks.search first when the task may exist already. A due task is the owner's reminder.",
	"calendar": "start like 2026-12-30T14:00 is wall time in zone, so pass the owner's zone. For \"next\" or \"upcoming\", use calendar.agenda from now to far enough ahead and leave out what is over; answers are in UTC with tz beside them.",
	"files":    "SolDrive files are also on the shell's disk when this chat has one (the runner state says where): use the shell to read, edit or sort many files, and these actions for sharing, versions, trash, offloading and online-only files.",
	"notes":    "Notes are Markdown files in SolDrive/Notes, so the shell can edit many at once.",
	"sol":      "Sol itself. Only its reads are here; the owner changes Sol's settings in the Sol app.",
}

const findPage = 40

// solFindTool finds what the owner's Sol offers.
type solFindTool struct{ cfg Config }

func (t *solFindTool) Def() llm.Tool {
	return llm.Tool{
		Name: "sol_find",
		Description: "Find what the owner's Sol offers: actions of any app, devices, people, services, folders. " +
			"Give query (everyday words), app (all its actions), action (its schema) or nothing (overview).",
		Parameters: schema(map[string]any{
			"query":  str("e.g. add a reminder"),
			"app":    str("App id"),
			"action": str("Full name"),
			"offset": bare("integer"),
			"check":  map[string]any{"type": "boolean", "description": "Look again: what is missing and why"},
		}),
	}
}

func bare(typ string) map[string]any { return map[string]any{"type": typ} }

func (t *solFindTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a struct {
		Query, App, Action string
		Offset             int
		Check              bool
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	a.Offset = max(a.Offset, 0)
	return &Prepared{Effect: EffectRead, Rule: rules.Call{Tool: "sol", Cmd: []string{"actions"}}, Run: func(ctx context.Context) Result {
		link := t.cfg.solApps()
		if link == nil {
			return errorf("Sol is not connected on this runner, so its apps are unavailable here. Everything else still works.")
		}
		if a.Check {
			link.Refresh()
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		env, ok := link.Env(ctx)
		if a.Check {
			if !ok {
				return errorf("Sol did not answer in 20 seconds. Raygent sees nothing in it now.")
			}
			return Result{Output: env.Report()}
		}
		cat, err := link.Catalog(ctx)
		if err != nil {
			return errorf("Sol did not list its apps: %v", err)
		}
		// What is known can be minutes old. An app installed since then is found by looking again.
		app := strings.ToLower(strings.TrimSpace(a.App))
		if q := strings.TrimSpace(a.Query); a.Action == "" && (app != "" && len(appOf(cat, app)) == 0 || app == "" && q != "" && len(sollink.Rank(cat, env.Apps, q)) == 0) {
			link.Refresh()
			if again, err := link.Catalog(ctx); err == nil {
				cat = again
			}
			if e, ok := link.Env(ctx); ok {
				env = e
			}
		}
		switch {
		case a.Action != "":
			return findAction(ctx, link, cat, env, strings.TrimSpace(a.Action))
		case a.App != "":
			return findApp(cat, env, app, a.Offset)
		case strings.TrimSpace(a.Query) != "":
			return findWords(ctx, link, cat, env, a.Query, a.Offset)
		}
		return Result{Output: env.Overview() + "\nSearch with query, or list one app's actions with app."}
	}}, nil
}

func findAction(ctx context.Context, link SolApps, cat []sol.ActionSpec, env sollink.Env, name string) Result {
	spec, ok, err := link.Spec(ctx, name)
	if err != nil {
		return errorf("Sol did not list its apps: %v", err)
	}
	if !ok {
		return errorf("%s", unknownAction(cat, name))
	}
	return Result{Output: describe(ctx, link, spec) + note(sollink.AppOf(name))}
}

func note(app string) string {
	if n := appNotes[app]; n != "" {
		return "\nNote (" + app + "): " + n
	}
	return ""
}

// describe is one action in full.
func describe(ctx context.Context, link SolApps, a sol.ActionSpec) string {
	in, _ := json.Marshal(a.Input)
	if a.Input == nil {
		in = []byte("{}")
	}
	return fmt.Sprintf("%s [%s] %s\n  Runs: %s.\n  Input: %s", a.Name, effectWord(a), clipLine(a.Description, 600), runsHow(ctx, link, a), in)
}

func effectWord(a sol.ActionSpec) string {
	c := sollink.Classify(a)
	switch {
	case c.Secret:
		return "secret"
	case c.Read:
		return "read"
	case c.Money:
		return "can spend money"
	case c.Destructive:
		return "destructive"
	case c.External:
		return "reaches others"
	}
	return "change"
}

func runsHow(ctx context.Context, link SolApps, a sol.ActionSpec) string {
	if sollink.Classify(a).Secret {
		return "never here, because it returns a secret; the owner uses it in the app"
	}
	switch link.Route(ctx, a, "", true) {
	case sollink.RouteRead:
		return "at once"
	case sollink.RouteKey, sollink.RouteOwner:
		return "within this chat's access level, with no Sol approval"
	}
	return "after the owner approves each call in the Sol Inbox"
}

// line is one action on one line: name, kind, inputs (required ones bare, others in brackets).
func line(a sol.ActionSpec) string {
	return strings.TrimRight(fmt.Sprintf("%s [%s] %s: %s", a.Name, effectWord(a), inputs(a.Input), clipLine(a.Description, 140)), ": ")
}

func inputs(s *sol.Schema) string {
	if s == nil {
		return ""
	}
	var req, opt []string
	for n, p := range s.Properties {
		if p != nil && p.Type != "" && p.Type != "string" {
			n += ":" + p.Type
		}
		if name, _, _ := strings.Cut(n, ":"); slices.Contains(s.Required, name) {
			req = append(req, n)
		} else {
			opt = append(opt, "["+n+"]")
		}
	}
	sort.Strings(req)
	sort.Strings(opt)
	return strings.Join(append(req, opt...), " ")
}

func clipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func appOf(cat []sol.ActionSpec, app string) []sol.ActionSpec {
	var out []sol.ActionSpec
	for _, a := range cat {
		if sollink.AppOf(a.Name) == app {
			out = append(out, a)
		}
	}
	return out
}

func findApp(cat []sol.ActionSpec, env sollink.Env, app string, offset int) Result {
	list := appOf(cat, app)
	var about *sollink.EnvApp
	for i, a := range env.Apps {
		if a.ID == app || strings.EqualFold(a.Name, app) {
			about = &env.Apps[i]
			if len(list) == 0 {
				list = appOf(cat, a.ID)
			}
		}
	}
	if len(list) == 0 {
		for _, d := range env.Devices {
			if slices.Contains(d.Apps, app) {
				return errorf("%s is on %s, not on this device (%s). Its actions run only from a chat whose runner is %s.", app, d.Name, env.Device.Name, d.Name)
			}
		}
		if about != nil {
			return errorf("%s is installed here but offers no actions, so only the owner can use it, in its own window.", app)
		}
		return errorf("No app %q on this device. %s", app, appList(env, cat))
	}
	var b strings.Builder
	if about != nil && (about.Name != "" || about.Description != "") {
		fmt.Fprintf(&b, "%s: %s\n", cmp.Or(about.Name, app), about.Description)
		if about.State == "stopped" {
			b.WriteString("It is not running, so its actions fail until the owner opens it in Sol.\n")
		}
	}
	end := min(offset+findPage, len(list))
	for _, a := range list[min(offset, end):end] {
		b.WriteString(line(a) + "\n")
	}
	if end < len(list) {
		fmt.Fprintf(&b, "%d to %d of %d. Continue with offset %d.", offset+1, end, len(list), end)
	} else {
		fmt.Fprintf(&b, "%d actions.", len(list))
	}
	return Result{Output: b.String() + " Inputs in brackets are optional; ask for one action to see its schema." + note(app)}
}

func appList(env sollink.Env, cat []sol.ActionSpec) string {
	var ids []string
	for _, a := range env.Apps {
		ids = append(ids, a.ID)
	}
	if len(ids) == 0 {
		for _, a := range cat {
			if app := sollink.AppOf(a.Name); !slices.Contains(ids, app) {
				ids = append(ids, app)
			}
		}
	}
	return "Apps here: " + strings.Join(ids, ", ") + "."
}

func findWords(ctx context.Context, link SolApps, cat []sol.ActionSpec, env sollink.Env, query string, offset int) Result {
	q := sollink.QueryWords(query)
	var b strings.Builder
	if offset == 0 {
		for _, a := range env.Apps {
			if sollink.Score(q, sollink.Field{Text: a.ID + " " + a.Name, Weight: 1}) >= 4 {
				fmt.Fprintf(&b, "App %s: %s (%d reads, %d changes)\n", a.ID, cmp.Or(a.Description, a.Name), a.Reads, a.Changes)
			}
		}
		for _, d := range append([]sollink.EnvDevice{env.Device}, env.Devices...) {
			if sollink.Score(q, sollink.Field{Text: d.Name, Weight: 1}) > 0 || slices.ContainsFunc(d.Apps, func(a string) bool { return slices.Contains(q, a) }) {
				fmt.Fprintf(&b, "Device %s (id %s)\n", d.Describe(d.ID == env.Device.ID), d.ID)
			}
		}
		for _, p := range env.People {
			if sollink.Score(q, sollink.Field{Text: p.Name, Weight: 1}) >= 3 {
				fmt.Fprintf(&b, "Person %s, %s (id %s)\n", p.Name, online(p.Online), p.ID)
			}
		}
		for _, s := range env.Services {
			if sollink.Score(q, sollink.Field{Text: s.Name + " " + s.Device, Weight: 1}) > 0 || slices.Contains(q, "service") || slices.Contains(q, "services") {
				fmt.Fprintf(&b, "Shared service %s\n", s)
			}
		}
		for _, f := range link.Folders(ctx, query, 6) {
			fmt.Fprintf(&b, "Folder %s in SolDrive\n", f)
		}
	}
	const page = 15
	hits := sollink.Rank(cat, env.Apps, query)
	end := min(offset+page, len(hits))
	apps := map[string]bool{}
	for i, h := range hits[min(offset, end):end] {
		apps[sollink.AppOf(h.Spec.Name)] = true
		if offset == 0 && i < 3 {
			b.WriteString(describe(ctx, link, h.Spec) + "\n")
		} else {
			b.WriteString(line(h.Spec) + "\n")
		}
	}
	if b.Len() == 0 {
		return Result{Output: fmt.Sprintf("Nothing in Sol matches %q. %s Try other words, or list one app's actions.%s", query, appList(env, cat), missing(env))}
	}
	if end < len(hits) {
		fmt.Fprintf(&b, "%d of %d matching actions shown. Continue with offset %d.\n", end-offset, len(hits), end)
	}
	if offset == 0 {
		for _, h := range hits[:min(len(hits), 3)] {
			if app := sollink.AppOf(h.Spec.Name); apps[app] {
				apps[app] = false
				if n := note(app); n != "" {
					b.WriteString(n[1:] + "\n")
				}
			}
		}
	}
	return Result{Output: strings.TrimRight(b.String(), "\n")}
}

func online(on bool) string {
	if on {
		return "online"
	}
	return "offline"
}

func missing(env sollink.Env) string {
	if len(env.Missing) == 0 {
		return ""
	}
	var p []string
	for _, m := range env.Missing {
		p = append(p, m.What+" ("+m.Why+")")
	}
	return " Not visible now: " + strings.Join(p, "; ") + "."
}

func unknownAction(cat []sol.ActionSpec, name string) string {
	msg := fmt.Sprintf("no action %q on this device. Nothing was run.", name)
	if hits := sollink.Rank(cat, nil, strings.NewReplacer(".", " ", "_", " ").Replace(name)); len(hits) > 0 {
		var near []string
		for _, h := range hits[:min(5, len(hits))] {
			near = append(near, line(h.Spec))
		}
		return msg + " Closest:\n" + strings.Join(near, "\n")
	}
	return msg + " Find actions with sol_find."
}
