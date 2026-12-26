package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
)

const (
	approvalWait = 10 * time.Minute // how long a call waits for the owner's answer in the Sol Inbox
	maxItems     = 2000
	// maxAsks bounds a batch that Sol asks about per item: nobody answers hundreds of prompts,
	// and Sol holds at most 100 open ones for an app.
	maxAsks = 25
	maxShow = 24 << 10 // the most of an action's answer that is shown at once
)

// solDoTool runs any action of the owner's Sol apps.
type solDoTool struct{ cfg Config }

func (t *solDoTool) Def() llm.Tool {
	return llm.Tool{
		Name: "sol_do",
		Description: "Run an action of the owner's Sol apps by name (find it with sol_find). Arguments are checked before anything runs. " +
			"For many calls of one action give items, a list of argument objects: all of them run, and the answer counts done, failed and not run, with a request id that continues an interrupted batch without repeating finished items. " +
			"For large answers use fields, offset and limit.",
		Parameters: schema(map[string]any{
			"action":  str("Full action name, e.g. tasks.add"),
			"args":    map[string]any{"type": "object", "description": "Arguments, as the input schema says. With items: shared by all of them"},
			"items":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Argument objects, one call each (up to 2000)"},
			"person":  str("A contact's name or id, to call their app instead of the owner's"),
			"fields":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Show only these fields of each row"},
			"offset":  integer("Skip this many rows of the answer"),
			"limit":   integer("Show at most this many rows"),
			"dry_run": map[string]any{"type": "boolean", "description": "Ask the app what it would do"},
			"request": str("Continue a batch, or collect an answer the owner approved later"),
			"retry":   map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "With request: item numbers to run again after checking them"},
			"again":   map[string]any{"type": "boolean", "description": "Run a batch again that this chat already finished"},
		}),
	}
}

type doArgs struct {
	Action  string            `json:"action"`
	Args    json.RawMessage   `json:"args"`
	Items   []json.RawMessage `json:"items"`
	Person  string            `json:"person"`
	Fields  []string          `json:"fields"`
	Offset  int               `json:"offset"`
	Limit   int               `json:"limit"`
	DryRun  bool              `json:"dry_run"`
	Request string            `json:"request"`
	Retry   []int             `json:"retry"`
	Again   bool              `json:"again"`
}

func (a doArgs) view() view { return view{Fields: a.Fields, Offset: a.Offset, Limit: a.Limit} }

func (t *solDoTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a doArgs
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	link := t.cfg.solApps()
	if link == nil {
		return nil, errors.New("Sol is not connected on this runner; nothing was run")
	}
	if a.Request != "" {
		return t.resume(s, link, a)
	}
	a.Action = strings.TrimSpace(a.Action)
	if a.Items != nil && len(a.Items) == 0 {
		return nil, errors.New("items is empty; nothing to run")
	}
	if len(a.Items) > maxItems {
		return nil, fmt.Errorf("%d items is too many for one call; send at most %d at a time", len(a.Items), maxItems)
	}
	c, err := t.plan(s, link, a, len(a.Items))
	if err != nil {
		return nil, err
	}
	if a.Items == nil {
		return t.single(link, c, a), nil
	}
	if c.class.Read || a.DryRun {
		return c.prepared(func(ctx context.Context) Result { return runReads(ctx, link, c, a.view()) }), nil
	}
	id := batchID(s, c, a.Again)
	return t.batch(link, c, id, nil), nil
}

// solPlan is a checked call: what will run, exactly, and what asking it needs.
type solPlan struct {
	spec    sol.ActionSpec
	class   sollink.Class
	route   sollink.Route
	person  string // id; "" is the owner
	who     string // the contact's name
	items   []json.RawMessage
	batch   bool
	dryRun  bool
	confirm string // set when the owner must say yes in Raygent, because Sol will not ask
	effect  Effect
}

// plan checks a call and decides how it runs. asks is how many calls would run now.
func (t *solDoTool) plan(s *Session, link SolApps, a doArgs, asks int) (*solPlan, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	spec, ok, err := link.Spec(ctx, a.Action)
	if err != nil {
		return nil, fmt.Errorf("Sol did not answer (%v). Nothing was run", err)
	}
	if !ok {
		cat, _ := link.Catalog(ctx)
		return nil, errors.New(unknownAction(cat, a.Action))
	}
	p := &solPlan{spec: spec, class: sollink.Classify(spec), batch: a.Items != nil, dryRun: a.DryRun}
	if p.class.Secret {
		return nil, fmt.Errorf("%s returns a secret, which never comes into a conversation. The owner can use it in the app. Nothing was run", spec.Name)
	}
	if p.person, p.who, err = contact(ctx, link, a.Person); err != nil {
		return nil, err
	}
	raw := a.Items
	if raw == nil {
		raw = []json.RawMessage{a.Args}
	}
	var bad []string
	for i, it := range raw {
		if a.Items != nil && len(bytes.TrimSpace(a.Args)) > 0 {
			it = merge(a.Args, it)
		}
		fixed, err := checkArgs(s, spec, it)
		if err != nil {
			if a.Items != nil {
				err = fmt.Errorf("item %d: %w", i+1, err)
			}
			if bad = append(bad, err.Error()); len(bad) == 5 {
				break
			}
			continue
		}
		p.items = append(p.items, fixed)
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("%s: %s. Nothing was run. Usage: %s", spec.Name, strings.Join(bad, "; "), usage(spec))
	}
	p.route = link.Route(ctx, spec, p.person, true)
	switch {
	case p.class.Read && p.person == "":
		p.effect = EffectRead
	case p.class.External || p.class.Money || p.person != "":
		p.effect = EffectExternal
	}
	if !p.class.Read && !p.dryRun && p.route != sollink.RouteInbox && (p.class.External || p.class.Money || p.class.Destructive || p.person != "") {
		p.confirm = p.ask()
	}
	if p.route == sollink.RouteInbox && !p.dryRun && asks > maxAsks {
		msg := fmt.Sprintf("%s would ask the owner %d times in the Sol Inbox, so nothing was run. ", spec.Name, asks)
		if p.class.Guarded || p.class.Destructive {
			msg += "Sol always asks about this action. If it takes a list (such as ids or paths), put many in one call"
		} else if env, ok := link.Env(ctx); ok && env.Command && !env.Key.Ready() {
			msg += "Tell the owner that one command on " + env.Device.Name + " lets Raygent make routine changes in this app without asking each time: " + sollink.AgentKeyCommand([]string{sollink.AppOf(spec.Name)}) + " (Settings lists it for all apps)"
		} else {
			msg += "Split it into groups of at most " + strconv.Itoa(maxAsks) + ", or use an action that takes many at once"
		}
		if sollink.AppOf(spec.Name) == "files" || sollink.AppOf(spec.Name) == "notes" {
			msg += ". Files and notes are also at /work in the shell, which does many at once"
		}
		return nil, errors.New(msg)
	}
	return p, nil
}

// ask is the exact thing the owner says yes to.
func (p *solPlan) ask() string {
	what := map[bool]string{true: "delete or replace something for good", false: "reach someone else"}[p.class.Destructive]
	if p.class.Money {
		what = "spend or move money"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "This can %s: %s", what, p.spec.Name)
	if p.who != "" {
		fmt.Fprintf(&b, " in %s's Sol", p.who)
	}
	if n := len(p.items); n > 1 {
		fmt.Fprintf(&b, ", %d times. First ones:", n)
	}
	for _, it := range p.items[:min(3, len(p.items))] {
		b.WriteString("\n" + clip(string(it), 400))
	}
	return b.String()
}

func (p *solPlan) prepared(run func(context.Context) Result) *Prepared {
	cmd := []string{"do", p.spec.Name}
	if p.person != "" {
		cmd = append(cmd, "--person", p.person)
	}
	if n := len(p.items); n > 1 {
		cmd = append(cmd, fmt.Sprintf("(%d items)", n))
	}
	// To the rules this is `sol do <action>`, so rules written for sol apply to it.
	return &Prepared{Rule: rules.Call{Tool: "sol", Cmd: cmd}, Effect: p.effect, ConfirmOnce: p.confirm, Run: run}
}

func (t *solDoTool) single(link SolApps, p *solPlan, a doArgs) *Prepared {
	return p.prepared(func(ctx context.Context) Result {
		out, err := p.call(ctx, link, p.items[0], func(string) {})
		if err != nil {
			return errorf("%s", p.failure(err))
		}
		return Result{Output: p.spec.Name + a.view().render(out, p.class.Read) + dateNote(p.items[0], out)}
	})
}

// call runs one checked call. filed is told the approval id when Sol asks the owner.
func (p *solPlan) call(ctx context.Context, link SolApps, args json.RawMessage, filed func(string)) (json.RawMessage, error) {
	return link.CallWith(ctx, p.spec.Name, args, sollink.CallOptions{Person: p.person, Confirmed: p.confirm != "", DryRun: p.dryRun, Wait: approvalWait,
		Filed: func(id string) {
			filed(id)
			Output(ctx)("Waiting for your approval of " + p.spec.Name + " in the Sol Inbox.\n")
		}})
}

func (p *solPlan) failure(err error) string {
	var pe *sollink.PendingError
	switch {
	case errors.As(err, &pe):
		return p.spec.Name + ": " + pe.Error()
	case errors.Is(err, sollink.ErrDenied):
		return p.spec.Name + ": the owner said no in the Sol Inbox. Nothing was changed. Do not ask again."
	case !p.class.Read && uncertain(err):
		return fmt.Sprintf("%s: Sol gave no final answer (%v), so it may or may not have happened. Check with a read before running it again.", p.spec.Name, err)
	}
	msg := p.spec.Name + " failed: " + strings.TrimPrefix(err.Error(), "sol: ")
	if errors.Is(err, sol.ErrUnavailable) || errors.Is(err, sol.ErrNotImplemented) {
		msg += ". The app may not be running here; sol_find {\"check\":true} says what is available"
	}
	return msg
}

// uncertain reports a failure that says nothing about whether the call ran: no answer from
// Sol, or an app that went away in the middle, as opposed to an answer that is an error.
func uncertain(err error) bool {
	var se *sol.Error
	if errors.As(err, &se) {
		return se.Code == "unavailable" && !strings.Contains(se.Message, "not running") && !strings.Contains(se.Message, "offline")
	}
	return !errors.Is(err, sollink.ErrDenied)
}

// contact turns a name or id into a person's id.
func contact(ctx context.Context, link SolApps, who string) (id, name string, err error) {
	who = strings.TrimSpace(who)
	if who == "" {
		return "", "", nil
	}
	env, ok := link.Env(ctx)
	if !ok {
		return "", "", errors.New("Sol did not answer, so the contact could not be checked. Nothing was run")
	}
	if who == env.MeID || strings.EqualFold(who, env.Me) || strings.EqualFold(who, "self") {
		return "", "", nil
	}
	var found []sollink.EnvPerson
	for _, p := range env.People {
		if p.ID == who {
			return p.ID, p.Name, nil
		}
		if strings.EqualFold(p.Name, who) {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 1:
		return found[0].ID, found[0].Name, nil
	case 0:
		return "", "", fmt.Errorf("no contact named %q. sol_find finds people. Nothing was run", who)
	}
	return "", "", fmt.Errorf("%d contacts are named %q; use the id from sol_find. Nothing was run", len(found), who)
}

func merge(base, item json.RawMessage) json.RawMessage {
	var b, i map[string]json.RawMessage
	if json.Unmarshal(base, &b) != nil || json.Unmarshal(item, &i) != nil {
		return item
	}
	for k, v := range i {
		b[k] = v
	}
	out, _ := json.Marshal(b)
	return out
}

func usage(a sol.ActionSpec) string {
	s := a.Name + " " + inputs(a.Input)
	if a.Input != nil {
		for _, n := range sortedKeys(a.Input.Properties) {
			if p := a.Input.Properties[n]; p != nil && len(p.Enum) > 0 {
				b, _ := json.Marshal(p.Enum)
				s += fmt.Sprintf("; %s is one of %s", n, b)
			}
		}
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// checkArgs validates arguments against the action's own schema before anything is sent (Sol
// would file an approval for a call that cannot work). It returns them with obvious slips
// repaired: a number sent as text, one value where a list is wanted, "today" for a date.
func checkArgs(s *Session, a sol.ActionSpec, raw json.RawMessage) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	var text string
	if json.Unmarshal(raw, &text) == nil && strings.HasPrefix(strings.TrimSpace(text), "{") {
		raw = json.RawMessage(text) // the object, sent as a string
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var in map[string]any
	if err := dec.Decode(&in); err != nil {
		return nil, errors.New("args must be a JSON object")
	}
	if a.Input != nil && len(a.Input.Properties) > 0 {
		var unknown, missing []string
		for _, k := range sortedKeys(in) {
			if a.Input.Properties[k] == nil {
				unknown = append(unknown, strconv.Quote(k))
			}
		}
		for _, k := range a.Input.Required {
			if _, ok := in[k]; !ok {
				missing = append(missing, strconv.Quote(k))
			}
		}
		var why []string
		if len(missing) > 0 {
			why = append(why, "missing "+strings.Join(missing, ", "))
		}
		if len(unknown) > 0 {
			why = append(why, "it has no input "+strings.Join(unknown, ", "))
		}
		if len(why) > 0 {
			return nil, errors.New(strings.Join(why, " and "))
		}
		for k, v := range in {
			p := a.Input.Properties[k]
			if p.HasSecret() {
				return nil, fmt.Errorf("%q is a secret, which never goes through a conversation; the owner enters it in the app", k)
			}
			in[k] = repair(s, k, p, v)
		}
	}
	out, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	if err := a.Input.Validate(out); err != nil {
		var se *sol.Error
		if errors.As(err, &se) {
			err = errors.New(strings.TrimPrefix(strings.TrimPrefix(se.Message, "$: "), "$."))
		}
		return nil, err
	}
	raw = out
	if err := plannerDates(s, a.Name, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func repair(s *Session, name string, p *sol.Schema, v any) any {
	text, isText := v.(string)
	switch p.Type {
	case "integer", "number":
		if f, err := strconv.ParseFloat(strings.TrimSpace(text), 64); isText && err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return json.Number(strings.TrimSpace(text))
		}
	case "boolean":
		if b, err := strconv.ParseBool(strings.ToLower(text)); isText && err == nil && len(text) > 1 {
			return b
		}
	case "array":
		if _, list := v.([]any); !list && v != nil && p.Items != nil && (p.Items.Type == "string") == isText && !strings.HasPrefix(text, "[") {
			return []any{v}
		}
	case "string":
		if isText && len(p.Enum) == 0 && dateField(name) && s != nil && s.LocalNow != nil {
			if d, ok := map[string]int{"yesterday": -1, "today": 0, "tomorrow": 1}[strings.ToLower(strings.TrimSpace(text))]; ok {
				return s.LocalNow().AddDate(0, 0, d).Format(time.DateOnly)
			}
		}
	}
	return v
}

// dateField reports input names that hold a date in every app: the conversation's day decides
// what "today" is, not the day of the device an app runs on.
func dateField(n string) bool {
	switch strings.ToLower(n) {
	case "due", "date", "day", "start", "end", "due_date", "start_date", "end_date", "since", "until", "deadline":
		return true
	}
	return strings.HasSuffix(n, "_on") || strings.HasSuffix(n, "_date")
}

var dateLayouts = []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", time.DateOnly}

// dateNote compares every date that was asked for with the one the app returned under the same
// name, and says so when they differ.
func dateNote(args, out json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(args, &in) != nil {
		return ""
	}
	loc := time.UTC
	zone := ""
	for _, k := range []string{"zone", "tz", "timezone"} {
		if z, _ := in[k].(string); z != "" {
			if l, err := time.LoadLocation(z); err == nil {
				loc, zone = l, z
			}
		}
	}
	var v any
	if json.Unmarshal(out, &v) != nil {
		return ""
	}
	row, ok := v.(map[string]any)
	for ok && len(row) == 1 { // {"task": {...}}
		var inner map[string]any
		for _, x := range row {
			inner, ok = x.(map[string]any)
		}
		if ok {
			row = inner
		}
	}
	if row == nil {
		return ""
	}
	if zone == "" {
		if z, _ := row["tz"].(string); z != "" {
			if l, err := time.LoadLocation(z); err == nil {
				loc = l
			}
		}
	}
	var diff []string
	for _, k := range sortedKeys(in) {
		want, _ := in[k].(string)
		got, _ := row[k].(string)
		if want == "" || got == "" || want == got || !dateField(k) {
			continue
		}
		w, wl, ok1 := parseDate(want, loc)
		g, gl, ok2 := parseDate(got, loc)
		if !ok1 || !ok2 {
			continue
		}
		same := w.Equal(g)
		if wl == time.DateOnly || gl == time.DateOnly {
			same = w.In(loc).Format(time.DateOnly) == g.In(loc).Format(time.DateOnly)
		}
		if !same {
			diff = append(diff, fmt.Sprintf("%s was asked as %s but is %s", k, want, got))
		}
	}
	if len(diff) == 0 {
		return ""
	}
	return "\nCheck the date: " + strings.Join(diff, "; ") + ". Fix it before telling the owner it is set."
}

func parseDate(s string, loc *time.Location) (time.Time, string, bool) {
	for _, l := range dateLayouts {
		if t, err := time.ParseInLocation(l, s, loc); err == nil {
			return t, l, true
		}
	}
	return time.Time{}, "", false
}

// view is which part of an answer to show.
type view struct {
	Fields        []string
	Offset, Limit int
}

// render shows an action's answer: a list one row a line, bounded, saying how many rows there
// are and how to see the rest.
func (v view) render(out json.RawMessage, read bool) string {
	out = bytes.TrimSpace(out)
	if len(out) == 0 || string(out) == "null" {
		if read {
			return ": nothing"
		}
		return ": done"
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var val any
	if dec.Decode(&val) != nil {
		return ":\n" + clipBytes(string(out), maxShow)
	}
	name, rows := "", []any(nil)
	rest := map[string]any{}
	switch x := val.(type) {
	case []any:
		rows = x
	case map[string]any:
		for _, k := range sortedKeys(x) { // the longest list is the answer, the rest goes with it
			if l, ok := x[k].([]any); ok && (rows == nil || len(l) > len(rows)) {
				name, rows = k, l
			}
		}
		for k, y := range x {
			if k != name || rows == nil {
				rest[k] = y
			}
		}
	}
	if rows == nil || len(out) <= maxShow && len(v.Fields) == 0 && v.Offset == 0 && v.Limit == 0 && len(rows) < 2 {
		if m, ok := val.(map[string]any); ok && len(v.Fields) > 0 {
			val = pick(m, v.Fields)
		}
		return ":\n" + clipBytes(compact(val), maxShow)
	}
	var b strings.Builder
	b.WriteString(":\n")
	if len(rest) > 0 {
		b.WriteString(clipBytes(compact(rest), 2<<10) + "\n")
	}
	start := min(max(v.Offset, 0), len(rows))
	end := len(rows)
	if v.Limit > 0 {
		end = min(end, start+v.Limit)
	}
	shown := start
	for _, r := range rows[start:end] {
		if m, ok := r.(map[string]any); ok && len(v.Fields) > 0 {
			r = pick(m, v.Fields)
		}
		l := clipBytes(compact(r), 8<<10)
		if b.Len()+len(l) > maxShow && shown > start {
			break
		}
		b.WriteString(l + "\n")
		shown++
	}
	what := name
	if what == "" {
		what = "rows"
	}
	if start == 0 && shown == len(rows) {
		fmt.Fprintf(&b, "(%d %s, all shown)", len(rows), what)
	} else {
		fmt.Fprintf(&b, "(%s %d to %d of %d", what, min(start+1, shown), shown, len(rows))
		if shown < len(rows) {
			fmt.Fprintf(&b, "; the rest: offset %d, or fewer fields", shown)
		}
		b.WriteString(")")
	}
	return b.String()
}

func compact(v any) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return strings.TrimRight(b.String(), "\n")
}

func pick(m map[string]any, fields []string) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if slices.Contains(fields, k) {
			out[k] = v
		}
	}
	return out
}

func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + fmt.Sprintf(" [cut, %d more bytes]", len(s)-n)
}
