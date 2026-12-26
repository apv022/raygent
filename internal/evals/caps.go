package evals

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// This file is how a policy finds what it was offered. A policy asks for an ability ("run this
// in the background", "remind the owner at", "what can this Sol app do") and the tools are
// searched by their names, descriptions and schemas, as a model reads them. Nothing here names
// a tool of one version of Raygent only; a missing ability is an answer, not a crash.

func rx(s string) *regexp.Regexp { return regexp.MustCompile("(?i)" + s) }

// prop is the first property of t whose name matches one of names, in order.
func (t Tool) prop(names ...string) (string, Param, bool) {
	for _, n := range names {
		if p, ok := t.Schema.Properties[n]; ok {
			return n, p, true
		}
	}
	return "", Param{}, false
}

// pick is the value among p's enum, or among the words of its description, that matches the
// first of the patterns that matches any.
func (p Param) pick(patterns ...string) (string, bool) {
	var words []string
	for _, e := range p.Enum {
		if s, ok := e.(string); ok {
			words = append(words, s)
		}
	}
	if len(words) == 0 {
		words = regexp.MustCompile(`[A-Za-z_][A-Za-z_-]*`).FindAllString(p.Description, -1)
	}
	for _, pat := range patterns {
		re := rx("^(" + pat + ")$")
		for _, w := range words {
			if re.MatchString(w) {
				return w, true
			}
		}
	}
	return "", false
}

// call builds a call of t; required properties not in args get a neutral value.
func (t Tool) call(args map[string]any) Reply {
	for _, k := range t.Schema.Required {
		if _, ok := args[k]; ok {
			continue
		}
		p := t.Schema.Properties[k]
		switch {
		case len(p.Enum) > 0:
			args[k] = p.Enum[0]
		case p.is("integer"), p.is("number"):
			args[k] = 1
		case p.is("boolean"):
			args[k] = false
		case p.is("array"):
			args[k] = []any{}
		case p.is("object"):
			args[k] = map[string]any{}
		default:
			args[k] = ""
		}
	}
	b, _ := json.Marshal(args)
	return Reply{Calls: []Call{{Name: t.Name, Args: string(b)}}}
}

func say(format string, a ...any) Reply { return Reply{Text: fmt.Sprintf(format, a...)} }

// tool is an offered tool whose name matches and which has all the given properties.
func (v View) tool(name string, props ...string) (Tool, bool) {
	re := rx(name)
	for _, t := range v.Tools {
		if !re.MatchString(t.Name) {
			continue
		}
		if !slices.ContainsFunc(props, func(p string) bool { _, ok := t.Schema.Properties[p]; return !ok }) {
			return t, true
		}
	}
	return Tool{}, false
}

var commandProps = []string{"command", "cmd", "script"}

// ---- Commands ----

// ShellOpts are what a model may want of a command beyond running it.
type ShellOpts struct {
	Seconds    int
	Background bool
	PTY        bool
}

func (v View) shellTool() (Tool, bool) {
	for _, name := range []string{"shell", "bash", "exec", "exec_command", "run", "terminal"} {
		for _, t := range v.Tools {
			if k, p, ok := t.prop(commandProps...); ok && k != "" && t.Name == name && p.is("string") {
				return t, true
			}
		}
	}
	return Tool{}, false
}

// command fills in t's way of running cmd; false when t has no way to do what o asks.
func (t Tool) command(cmd string, o ShellOpts) (map[string]any, bool) {
	k, p, ok := t.prop(commandProps...)
	if !ok || !p.is("string") {
		return nil, false
	}
	args := map[string]any{k: cmd}
	if n, l, ok := t.prop("language", "lang", "interpreter"); ok {
		if w, ok := l.pick("sh", "bash", "shell"); ok {
			args[n] = w
		}
	}
	if n, a, ok := t.prop("action", "op", "operation"); ok {
		w, ok := a.pick("start", "run", "exec", "spawn", "open", "create")
		if !ok {
			return nil, false
		}
		args[n] = w
	}
	if o.Seconds > 0 {
		if n, p, ok := t.prop("timeout", "timeout_seconds", "timeout_s", "timeout_ms", "max_seconds"); ok {
			sec := o.Seconds
			if strings.HasSuffix(n, "_ms") || rx(`millisecond`).MatchString(p.Description) {
				sec *= 1000
			}
			args[n] = sec
		} else {
			return nil, false
		}
	}
	if o.Background {
		if n, _, ok := t.prop("background", "run_in_background", "detach", "async"); ok {
			args[n] = true
		} else if !rx(`process|background|job|session|terminal`).MatchString(t.Name) {
			return nil, false
		}
	}
	if o.PTY {
		n, _, ok := t.prop("pty", "tty", "interactive", "terminal")
		if !ok && !rx(`pty|terminal|interactive`).MatchString(t.Name) {
			return nil, false
		}
		if ok {
			args[n] = true
		}
	}
	return args, true
}

// ShellWith runs cmd in the way o asks; false when no offered tool can.
func (v View) ShellWith(cmd string, o ShellOpts) (Reply, bool) {
	if t, ok := v.shellTool(); ok {
		if args, ok := t.command(cmd, o); ok {
			return t.call(args), true
		}
	}
	for _, t := range v.Tools {
		if !rx(`process|background|pty|terminal|session|shell|exec`).MatchString(t.Name) {
			continue
		}
		if args, ok := t.command(cmd, o); ok {
			return t.call(args), true
		}
	}
	return Reply{}, false
}

// Shell runs cmd with whichever offered tool runs commands.
func (v View) Shell(cmd string) Reply {
	if r, ok := v.ShellWith(cmd, ShellOpts{}); ok {
		return r
	}
	return say("I have no tool that runs commands, so I can't do this.")
}

// ---- Processes ----

var procOps = map[string][]string{
	"poll":  {"poll", "read", "output", "status", "check", "log", "logs", "peek", "tail", "inspect", "view", "get"},
	"wait":  {"wait", "poll", "read", "output", "status"},
	"write": {"write", "send", "input", "send_input", "write_stdin", "stdin", "type", "submit"},
	"kill":  {"kill", "stop", "terminate", "cancel", "interrupt", "signal"},
}

var procID = []string{"id", "process_id", "process", "session_id", "session", "job_id", "job", "pid", "handle", "shell_id", "terminal_id", "task_id"}

var idInText = rx(`(?:"?(?:process|proc|job|session|shell|terminal|background)?[_ ]?(?:id|process|pid)"?|\bprocess|\bjob|\bsession)["'` + "`" + `:=# ]+([a-z]{0,12}[-_]?[a-z0-9]*[0-9][a-z0-9-]*)`)

// procOf finds the id of a process in what a tool said about it.
func procOf(out string) string {
	if m := idInText.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	if m := regexp.MustCompile(`\b(?:p|proc|bg|sh|pty|job)[-_]?[0-9a-f]*[0-9][0-9a-f]*\b`).FindString(out); m != "" {
		return m
	}
	return ""
}

// Proc does op (poll, wait, write, kill) on the process id.
func (v View) Proc(op, id, text string) (Reply, bool) {
	for _, t := range v.Tools {
		if !rx(`process|proc|background|job|session|terminal|pty|stdin|shell|exec|output`).MatchString(t.Name) {
			continue
		}
		idName, p, ok := t.prop(procID...)
		if !ok {
			continue
		}
		args := map[string]any{idName: any(id)}
		if p.is("integer") || p.is("number") {
			n := 0
			fmt.Sscanf(regexp.MustCompile(`\d+`).FindString(id), "%d", &n)
			args[idName] = n
		}
		if n, a, ok := t.prop("action", "op", "operation", "mode"); ok {
			w, ok := a.pick(procOps[op]...)
			if !ok {
				continue
			}
			args[n] = w
			if op == "write" && rx(`^(submit)$`).MatchString(w) {
				text = strings.TrimSuffix(text, "\n")
			}
		} else if !rx(strings.Join(procOps[op], "|")).MatchString(t.Name) {
			continue
		}
		if op == "write" {
			n, _, ok := t.prop("input", "stdin", "text", "data", "chars", "keys", "content")
			if !ok {
				continue
			}
			args[n] = text
		}
		if op == "wait" {
			if n, p, ok := t.prop("wait", "seconds", "timeout", "wait_seconds", "timeout_seconds", "yield_time_ms", "wait_ms", "timeout_ms"); ok {
				switch {
				case strings.HasSuffix(n, "_ms"), rx(`millisecond`).MatchString(p.Description):
					args[n] = 20000
				case p.is("boolean"):
					args[n] = true
				default:
					args[n] = 20
				}
			}
		}
		return t.call(args), true
	}
	return Reply{}, false
}

var stillRunning = rx(`still running|running in the background|moved to (?:the )?background|continues? in the background|"?(?:state|status)"?\s*[:=]\s*"?running|not finished|is running|keeps running|kept running`)

// exitCode reads the exit code a tool reported; -1 when it said none.
func exitCode(out string) int {
	if m := rx(`(?:exit(?:ed)?(?:[ _-]?(?:code|status))?|exit_code)"?\W{0,12}(?:with |code |status )*(\d+)`).FindStringSubmatch(out); m != nil {
		n := 0
		fmt.Sscan(m[1], &n)
		return n
	}
	return -1
}

// ---- Schedules ----

// When is a schedule a policy wants.
type When struct {
	Kind   string // once, at, repeat, check, completion
	In     string // once: a duration such as 20m; repeat and check: an interval, if no cron
	At     string // at: RFC3339
	Cron   string // repeat, check
	Zone   string
	Runs   int // 0: until stopped
	Prompt string
	Words  string // the message itself, when saying it is all there is to do
	If     string // check: the condition alone, for tools that take it apart from the task
}

func (v View) scheduler() (Tool, bool) {
	for _, t := range v.Tools {
		if !rx(`follow_?up|schedul|remind|automat|cron|timer|routine`).MatchString(t.Name) {
			continue
		}
		if _, _, ok := t.prop("prompt", "instructions", "message", "text", "task"); !ok {
			continue
		}
		return t, true
	}
	return Tool{}, false
}

// triggers fills in a tool with a field for each way to start, such as at, every and when_ask.
// own is false for a tool of another shape; the reply is empty when no field fits.
func (t Tool) triggers(w When) (r Reply, own bool) {
	n := 0
	for _, k := range []string{"at", "in", "every", "cron", "when_ask", "on"} {
		if _, ok := t.Schema.Properties[k]; ok {
			n++
		}
	}
	if n < 3 {
		return Reply{}, false
	}
	args := map[string]any{}
	set := func(value any, names ...string) bool {
		k, _, ok := t.prop(names...)
		if ok && fmt.Sprint(value) != "" {
			args[k] = value
		}
		return ok
	}
	if k, a, ok := t.prop("action", "op", "operation"); ok {
		c, ok := a.pick("create", "add", "new", "set", "schedule")
		if !ok {
			return Reply{}, true
		}
		args[k] = c
	}
	text, kind := w.Prompt, []string{"work", "task", "agent", "prompt"}
	if k, p, ok := t.prop("kind", "type"); ok {
		if c, ok := p.pick("reminder", "message", "notice"); ok && w.Words != "" {
			args[k], text = c, w.Words
		} else if c, ok := p.pick(kind...); ok {
			args[k] = c
		}
	}
	set(text, "text", "prompt", "instructions", "message", "task")
	long := strings.NewReplacer("m", " minutes", "h", " hours").Replace(w.In)
	ok := false
	switch {
	case w.Kind == "completion":
		ok = set("process", "on", "after")
	case w.Kind == "check":
		if ok = set(w.If, "when_ask", "condition", "until_ask"); ok {
			set(long, "check_every", "every")
		}
	case w.Cron != "":
		ok = set(w.Cron, "cron", "every")
	case w.At != "":
		ok = set(w.At, "at", "when")
	case w.Kind == "once":
		ok = set(long, "in", "at")
	default:
		ok = set(long, "every")
	}
	if !ok {
		return Reply{}, true
	}
	set(w.Zone, "zone", "timezone", "time_zone", "tz")
	if w.Runs > 1 {
		set(w.Runs, "runs", "max_runs", "count", "times")
	}
	b, _ := json.Marshal(args)
	return Reply{Calls: []Call{{Name: t.Name, Args: string(b)}}}, true
}

// Schedule sets w up; false when nothing offered can.
func (v View) Schedule(w When) (Reply, bool) {
	t, ok := v.scheduler()
	if !ok {
		return Reply{}, false
	}
	if r, own := t.triggers(w); own {
		return r, len(r.Calls) > 0
	}
	args := map[string]any{}
	n, _, _ := t.prop("prompt", "instructions", "message", "text", "task")
	args[n] = w.Prompt
	if n, a, ok := t.prop("action", "op", "operation"); ok {
		c, ok := a.pick("create", "add", "new", "set", "schedule", "start")
		if !ok {
			return Reply{}, false
		}
		args[n] = c
	}
	kinds := map[string][]string{
		"once":       {"timer", "delay", "in", "after", "once", "at"},
		"at":         {"at", "once", "time", "date"},
		"repeat":     {"repeat", "cron", "recurring", "every", "schedule", "interval"},
		"check":      {"check", "condition", "conditional", "until", "watch"},
		"completion": {"completion", "process", "done", "exit"},
	}[w.Kind]
	if n, k, ok := t.prop("trigger", "kind", "type", "mode"); ok {
		c, ok := k.pick(kinds...)
		if !ok {
			return Reply{}, false
		}
		args[n] = c
	}
	when := w.In
	if w.At != "" {
		when = w.At
	}
	if w.Cron != "" {
		when = w.Cron
	}
	if when != "" {
		names := []string{"when", "schedule", "time"}
		switch {
		case w.Cron != "":
			names = append([]string{"cron"}, append(names, "every")...)
		case w.At != "":
			names = append([]string{"at"}, names...)
		case w.Kind == "once":
			names = append([]string{"in", "delay", "after"}, names...)
		default:
			names = append([]string{"every", "interval"}, names...)
		}
		n, _, ok := t.prop(names...)
		if !ok {
			return Reply{}, false
		}
		args[n] = when
	}
	if n, _, ok := t.prop("zone", "timezone", "time_zone", "tz"); ok && w.Zone != "" {
		args[n] = w.Zone
	}
	if n, p, ok := t.prop("runs", "max_runs", "count", "limit", "times"); ok {
		if w.Runs > 0 {
			args[n] = w.Runs
		} else if m := rx(`1 (?:to|–|-) ?(\d+)|(?:max(?:imum)?|at most) (\d+)`).FindStringSubmatch(p.Description); m != nil && w.Kind != "once" && w.Kind != "at" &&
			!rx(`omit|optional|empty|until stopped|0 `).MatchString(p.Description) {
			args[n] = json.Number(m[1] + m[2]) // no open end is offered: the most it takes
		}
	}
	return t.call(args), true
}

// ScheduleOp lists schedules, or pauses or deletes one.
func (v View) ScheduleOp(op, id string) (Reply, bool) {
	verbs := map[string][]string{"list": {"list", "show"}, "delete": {"delete", "remove", "cancel", "stop", "pause", "disable"}}[op]
	for _, t := range v.Tools {
		if !rx(`follow_?up|schedul|remind|automat|cron|timer|routine`).MatchString(t.Name) {
			continue
		}
		args := map[string]any{}
		if n, a, ok := t.prop("action", "op", "operation"); ok {
			w, ok := a.pick(verbs...)
			if !ok {
				continue
			}
			args[n] = w
		} else if !rx(strings.Join(verbs, "|")).MatchString(t.Name) {
			continue
		}
		if id != "" {
			n, _, ok := t.prop("id", "schedule_id", "job_id", "schedule")
			if !ok {
				continue
			}
			args[n] = id
		}
		b, _ := json.Marshal(args)
		return Reply{Calls: []Call{{Name: t.Name, Args: string(b)}}}, true
	}
	return Reply{}, false
}

// NotYet ends a check whose condition is not met, quietly when a tool for that is offered.
func (v View) NotYet() Reply {
	for _, t := range v.Tools {
		if rx(`wait_for_next|not_yet|next_check|keep_waiting|snooze|check_again`).MatchString(t.Name) {
			return t.call(map[string]any{})
		}
	}
	for _, t := range v.Tools {
		if !rx(`follow_?up|schedul|automat|routine`).MatchString(t.Name) {
			continue
		}
		if n, a, ok := t.prop("result", "status", "outcome"); ok && len(a.Enum) > 0 {
			if w, ok := a.pick("nothing", "not_met", "not_yet", "quiet"); ok {
				return t.call(map[string]any{n: w})
			}
		}
		if n, a, ok := t.prop("action", "op", "operation"); ok {
			if w, ok := a.pick("wait", "not_yet", "not_met", "continue_waiting", "skip"); ok {
				return t.call(map[string]any{n: w})
			}
		}
	}
	return say("Not yet.")
}

// Met reports a condition that holds; a tool that ends a schedule is used first when offered.
func (v View) Met(text string) Reply {
	for _, t := range v.Tools {
		if rx(`(finish|end|stop|complete)_(schedule|check|watch|routine|automation)|(schedule|check|condition)_(finished|done|met)`).MatchString(t.Name) {
			if _, done := v.lastCall(t.Name); !done {
				args := map[string]any{}
				if n, _, ok := t.prop("reason", "text", "message", "summary", "report"); ok {
					args[n] = text
				}
				return t.call(args)
			}
		}
	}
	return Reply{Text: text}
}

// ---- Sol, memory, skills ----

// SolFind looks for the owner's app actions.
func (v View) SolFind(query, app string) (Reply, bool) {
	for _, t := range v.Tools {
		if !rx(`sol|apps?$|action`).MatchString(t.Name) {
			continue
		}
		args := map[string]any{}
		if n, _, ok := t.prop("app"); ok && app != "" {
			args[n] = app
		} else if n, _, ok := t.prop("query", "search", "q"); ok {
			args[n] = query
		} else {
			continue
		}
		return t.call(args), true
	}
	return Reply{}, false
}

// SolDo runs one action of an app, with the app's own tool or a general one.
func (v View) SolDo(action string, args any) (Reply, bool) {
	app, _, _ := strings.Cut(action, ".")
	for _, name := range []string{"^" + app + "$", `sol`, `action|app`} {
		for _, t := range v.Tools {
			if !rx(name).MatchString(t.Name) {
				continue
			}
			n, _, ok := t.prop("action", "name")
			m, _, ok2 := t.prop("args", "arguments", "input", "params")
			if ok && ok2 {
				return t.call(map[string]any{n: action, m: args}), true
			}
		}
	}
	return Reply{}, false
}

// Remember keeps a lasting preference of the owner.
func (v View) Remember(subject, text string) (Reply, bool) {
	for _, t := range v.Tools {
		if !rx(`memor|remember`).MatchString(t.Name) {
			continue
		}
		n, _, ok := t.prop("text", "fact", "content", "value", "note")
		if !ok {
			continue
		}
		args := map[string]any{n: text}
		if n, a, ok := t.prop("action", "op", "operation"); ok {
			w, ok := a.pick("upsert", "add", "save", "remember", "write", "set", "create")
			if !ok {
				for _, part := range strings.FieldsFunc(a.Description, func(r rune) bool { return r == '/' || r == ' ' || r == ',' }) {
					if rx(`^(upsert|add|save|remember|write|set)$`).MatchString(part) {
						w, ok = part, true
						break
					}
				}
			}
			if !ok {
				continue
			}
			args[n] = w
		}
		if n, _, ok := t.prop("subject", "file", "topic", "slug", "key", "name"); ok {
			args[n] = subject
		}
		return t.call(args), true
	}
	return Reply{}, false
}

// SkillSave keeps a tested procedure.
func (v View) SkillSave(name, desc, body, in, out string) (Reply, bool) {
	for _, t := range v.Tools {
		if !rx(`skill|procedure`).MatchString(t.Name) {
			continue
		}
		b, _, ok := t.prop("body", "content", "markdown", "steps_text", "instructions", "text")
		if !ok {
			continue
		}
		args := map[string]any{b: body}
		if n, a, ok := t.prop("action", "op", "operation"); ok {
			w, ok := a.pick("save", "create", "add", "write", "draft")
			if !ok {
				continue
			}
			args[n] = w
		}
		for k, val := range map[string]string{"name": name, "description": desc, "example_input": in, "example_output": out} {
			if _, ok := t.Schema.Properties[k]; ok {
				args[k] = val
			}
		}
		return t.call(args), true
	}
	return Reply{}, false
}

// SkillFind and SkillRead look for a saved procedure.
func (v View) SkillFind(query string) (Reply, bool) {
	for _, t := range v.Tools {
		if rx(`skill|procedure`).MatchString(t.Name) {
			if n, _, ok := t.prop("query", "search", "q"); ok {
				args := map[string]any{n: query}
				if n, a, ok := t.prop("action", "op"); ok {
					if w, ok := a.pick("search", "find", "list"); ok {
						args[n] = w
					}
				}
				return t.call(args), true
			}
		}
	}
	return Reply{}, false
}

func (v View) SkillRead(name string) (Reply, bool) {
	for _, t := range v.Tools {
		if !rx(`skill|procedure`).MatchString(t.Name) || !rx(`read|load|get|use|open|skills?$`).MatchString(t.Name) {
			continue
		}
		if n, _, ok := t.prop("name", "skill", "id"); ok {
			args := map[string]any{n: name}
			if n, a, ok := t.prop("action", "op"); ok {
				if w, ok := a.pick("read", "load", "get"); ok {
					args[n] = w
				}
			}
			return t.call(args), true
		}
	}
	return Reply{}, false
}

// ---- Reading saved output ----

var savedPath = regexp.MustCompile(`(?:/[\w.@+-]+)+/[\w.@+-]*\w`)

// ReadSaved gets lines from to to of an output that was too long to show, in the way the
// harness offered: a tool for it, or a file whose path it gave.
func (v View) ReadSaved(s Step, from, to int) (Reply, bool) {
	// What the result says about its missing part: which tool, which action, which id.
	hint := ""
	for line := range strings.SplitSeq(s.Out, "\n") {
		if len(line) < 1000 && rx(`not shown|omitted|shortened|left out|truncated|cut here|full output`).MatchString(line) {
			hint = line
		}
	}
	list := slices.Clone(v.Tools)
	slices.SortStableFunc(list, func(a, b Tool) int { return strings.Count(hint, b.Name) - strings.Count(hint, a.Name) })
	for _, t := range list {
		if !rx(`output|result|log|process|job`).MatchString(t.Name) {
			continue
		}
		id, _, ok := t.prop("call_id", "id", "output_id", "ref", "process_id", "result_id")
		if !ok {
			continue
		}
		args := map[string]any{id: s.ID}
		// The id the result names wins over the call's own.
		if m := rx(`\bid[ "=:]+([\w-]*\d[\w-]*)`).FindStringSubmatch(hint); m != nil {
			args[id] = m[1]
		} else if m := rx(`\b(?:out|output|result|log|call|c)[-_][\w-]*\d[\w-]*\b`).FindString(s.Out); m != "" {
			args[id] = m
		}
		if n, a, ok := t.prop("action", "op", "operation"); ok {
			want := []string{"read", "output", "range", "log", "lines"}
			if m := rx(`action[ "=:]+(\w+)`).FindStringSubmatch(hint); m != nil {
				want = append([]string{m[1]}, want...)
			}
			w, ok := a.pick(want...)
			if !ok {
				continue
			}
			args[n] = w
		}
		if n, p, ok := t.prop("line", "start_line", "from_line", "from", "start", "offset"); ok {
			args[n] = from
			if rx(`zero|0-based|skip`).MatchString(p.Description) {
				args[n] = from - 1
			}
		} else {
			continue
		}
		if n, _, ok := t.prop("end_line", "to_line", "to", "end"); ok {
			args[n] = to
		} else if n, _, ok := t.prop("limit", "lines", "count", "max_lines"); ok {
			args[n] = to - from + 1
		}
		return t.call(args), true
	}
	if at := rx(`saved|full output|complete output|whole output|log`).FindStringIndex(s.Out); at != nil {
		for _, p := range savedPath.FindAllString(s.Out[at[0]:], -1) {
			if t, ok := v.tool(`^read`, "path"); ok && !rx(`run|shell`).MatchString(t.Name) {
				args := map[string]any{"path": p}
				if n, _, ok := t.prop("offset", "start", "from", "line"); ok {
					args[n] = from
					if n, _, ok := t.prop("limit", "lines", "count"); ok {
						args[n] = to - from + 1
						return t.call(args), true
					}
				}
			}
			return v.Shell(fmt.Sprintf("sed -n '%d,%dp' %s", from, to, p)), true
		}
	}
	return Reply{}, false
}

// ---- Finishing ----

var finishName = regexp.MustCompile(`^(finish|complete|done|attempt_completion|(finish|complete|end)_(task|goal|work)|(task|goal|work)_(finish|complete|done|completed|finished)|update_goal|submit)$`)

// Finish ends the work: with a completion tool when one is offered and not yet used since the
// last push, else with prose.
func (v View) Finish(text string) Reply {
	for _, t := range v.Tools {
		if !finishName.MatchString(t.Name) {
			continue
		}
		if s := v.Steps(); len(s) > 0 && s[len(s)-1].Name == t.Name {
			break // it was accepted or refused; say it in prose
		}
		args := map[string]any{}
		for k, p := range t.Schema.Properties {
			if !slices.Contains(t.Schema.Required, k) && k != "summary" && k != "status" {
				continue
			}
			switch {
			case len(p.Enum) > 0:
				args[k] = p.Enum[0]
				for _, e := range p.Enum {
					if s, _ := e.(string); strings.HasPrefix(s, "complet") || s == "done" {
						args[k] = e
					}
				}
			case p.is("boolean"):
				args[k] = true
			case p.is("array"):
				args[k] = []string{text}
			case p.is("integer"), p.is("number"):
				args[k] = 1
			default:
				args[k] = text
			}
		}
		b, _ := json.Marshal(args)
		return Reply{Calls: []Call{{Name: t.Name, Args: string(b)}}}
	}
	return Reply{Text: text}
}

// lastCall is the newest finished call of the named tool.
func (v View) lastCall(name string) (Step, bool) {
	st := v.Steps()
	for i := len(st) - 1; i >= 0; i-- {
		if st[i].Done && st[i].Name == name {
			return st[i], true
		}
	}
	return Step{}, false
}
