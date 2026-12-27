package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/rules"
)

// hostKey is the box of commands on the device itself.
var hostKey = (&proc.HostBox{}).Key()

// processTool looks after commands that outlive their shell call.
type processTool struct{ p *place }

var processActions = []string{"list", "output", "wait", "input", "screen", "log", "stop"}

func (t *processTool) Def() llm.Tool {
	return llm.Tool{Name: "process", Description: "Commands still running or ended in this chat. output: what is new since you last looked. wait: until it ends or prints a line matching until. " +
		"input: type into a terminal (pty). screen: the terminal as it looks. log: any lines of the full output, by range or grep, also after it ended. stop: end it and everything it started.",
		Parameters: schema(map[string]any{
			"action":  map[string]any{"type": "string", "enum": processActions},
			"id":      str("p-..., needed except for list"),
			"input":   str("Text to type; a newline is Enter"),
			"keys":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Named keys after input: enter, ctrl-c, ctrl-d, up, tab, esc, f1"},
			"until":   str("Regular expression to wait for in new output"),
			"timeout": integer("Seconds, default 60 for wait, 10 for input"),
			"from":    integer("log: first line, negative counts from the end"),
			"lines":   integer("log: how many, default 200"),
			"grep":    str("log: only lines matching this regular expression"),
			"context": integer("log: lines around each match"),
		}, "action")}
}

// calmKeys steer or stop a program and cannot type or confirm anything.
var calmKeys = []string{"ctrl-c", "ctrl-d", "ctrl-z", "ctrl-\\", "ctrl-l", "esc", "up", "down", "left", "right", "home", "end", "pageup", "pagedown"}

func (t *processTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct {
		Action  string   `json:"action"`
		ID      string   `json:"id"`
		Input   string   `json:"input"`
		Keys    []string `json:"keys"`
		Until   string   `json:"until"`
		Timeout float64  `json:"timeout"`
		From    int64    `json:"from"`
		Lines   int64    `json:"lines"`
		Grep    string   `json:"grep"`
		Context int      `json:"context"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Action == "" && a.ID == "" {
		a.Action = "list"
	}
	if !slices.Contains(processActions, a.Action) {
		return nil, fmt.Errorf("unknown action %q. Use one of %s", a.Action, strings.Join(processActions, ", "))
	}
	if a.Action != "list" && a.ID == "" {
		return nil, errors.New("id is required. The list action shows the processes of this chat")
	}
	if a.Action != "input" && (a.Input != "" || len(a.Keys) > 0) {
		return nil, errors.New("input and keys go with the input action")
	}
	if a.Timeout < 0 {
		return nil, errors.New("timeout must not be negative")
	}
	most := min(time.Duration(a.Timeout*float64(time.Second)), shellMaxWait)
	var until *regexp.Regexp
	if a.Until != "" {
		var err error
		if until, err = regexp.Compile("(?m)" + a.Until); err != nil {
			until = regexp.MustCompile(regexp.QuoteMeta(a.Until))
		}
	}
	pr := &Prepared{Effect: EffectRead, Folder: true, NoRule: "a look at this chat's own commands"}
	run := func(f func(context.Context, *proc.Process) Result) {
		pr.Run = func(ctx context.Context) Result {
			if t.p.cfg.Procs == nil {
				return errorf("no process manager is set up")
			}
			ready, stop := context.WithTimeout(ctx, 20*time.Second)
			defer stop()
			t.p.cfg.Procs.Ready(ready)
			p, err := t.p.cfg.Procs.Get(s.ID, a.ID)
			if err != nil {
				return errorf("%v", err)
			}
			return f(ctx, p)
		}
	}
	state := func(p *proc.Process, from int64) Result {
		if i := p.Info(); i.Done() {
			return finished(p, p.Report(), from, "")
		}
		return running(p, from, "", true)
	}
	switch a.Action {
	case "list":
		pr.Run = func(context.Context) Result { return t.list(s) }
	case "output":
		run(func(_ context.Context, p *proc.Process) Result {
			r := state(p, p.Seen(0))
			r.IsError = false
			return r
		})
	case "wait":
		if most == 0 {
			most = time.Minute
		}
		run(func(ctx context.Context, p *proc.Process) Result {
			from := p.Seen(0)
			at := from
			hit := until == nil
			l := live{p: p, out: Output(ctx), sent: from}
			ok := p.Watch(ctx, most, func(i proc.Info, size int64) bool {
				l.done(i, size)
				if until != nil && size > at {
					b, _ := p.Out().Range(max(from, at-4096), size)
					hit = hit || until.MatchString(proc.Plain(b))
					at = size
				}
				return i.Done() || until != nil && hit
			})
			r := state(p, from)
			if !ok && ctx.Err() == nil && until != nil {
				r.Output += fmt.Sprintf("\n[no line matched within %s]", most)
			}
			return r
		})
	case "input":
		if a.Input == "" && len(a.Keys) == 0 {
			return nil, errors.New("give input, keys or both")
		}
		if err := t.p.at(s).clean(a.Input); err != nil {
			return nil, err
		}
		keys, err := proc.Keys(a.Keys)
		if err != nil {
			return nil, err
		}
		typed := 0
		calm := a.Input == ""
		for _, k := range a.Keys {
			if utf8.RuneCountInString(k) == 1 {
				typed++
			}
			calm = calm && slices.Contains(calmKeys, strings.ToLower(k))
		}
		if typed > 1 {
			return nil, errors.New("send text with input; keys are for named keys")
		}
		if !calm {
			// What is typed into a shell or a prompt is a command like any other.
			pr.NoRule, pr.Rule, pr.Effect = "", rules.Call{Tool: "shell"}, EffectChange
			cmds := scanShell(a.Input)
			pr.Refuse = t.p.at(s).refusal(s, cmds)
			if len(outwardOf(cmds)) > 0 {
				pr.Effect = EffectExternal
			} else if len(elevated(cmds)) > 0 {
				pr.Effect = EffectAdmin
			}
		} else {
			pr.Effect = EffectChange
		}
		if most == 0 {
			most = 10 * time.Second
		}
		// A program outlives a move of its chat. It can be read and stopped then, but typing into
		// it would act in a place that the chat no longer shows.
		elsewhere := func(p *proc.Process) string {
			host := p.Info().Box == hostKey
			if t.p.onHost.boxes == nil || host == t.p.at(s).host() {
				return ""
			}
			return a.ID + " runs where this chat worked before it was moved. Stop it and start it again here, or ask the owner to move the chat back."
		}
		if t.p.cfg.Procs != nil {
			if p, err := t.p.cfg.Procs.Get(s.ID, a.ID); err == nil && pr.Refuse == "" {
				pr.Refuse = elsewhere(p)
			}
		}
		run(func(ctx context.Context, p *proc.Process) Result {
			if why := elsewhere(p); why != "" {
				return errorf("%s", why)
			}
			before := p.Out().Size()
			from := p.Seen(before)
			data := []byte(a.Input)
			if p.Info().PTY {
				data = []byte(strings.ReplaceAll(a.Input, "\n", "\r"))
			}
			if len(a.Keys) == 1 && strings.EqualFold(a.Keys[0], "ctrl-c") && !p.Info().PTY {
				if err := p.Interrupt(ctx); err != nil {
					return errorf("%v", err)
				}
			} else if err := p.Write(ctx, append(data, keys...)); err != nil {
				return errorf("%v", err)
			}
			var found func(int64) bool
			if until != nil {
				found = func(size int64) bool {
					b, _ := p.Out().Range(before, size)
					return until.MatchString(proc.Plain(b))
				}
			}
			settle(ctx, p, before, most, 3*time.Second, found)
			return state(p, from)
		})
	case "screen":
		run(func(_ context.Context, p *proc.Process) Result {
			if !p.Info().PTY {
				return errorf("%s has no terminal. Use output or log", a.ID)
			}
			text, row, col := proc.Screen(p.Out(), 0, 0)
			p.Seen(p.Out().Size())
			how := "cursor at line " + fmt.Sprint(row) + ", column " + fmt.Sprint(col)
			if i := p.Info(); i.Done() {
				how = strings.Trim(How(p.Report()), "[]")
			}
			return Result{Output: text + "\n[" + how + "]"}
		})
	case "log":
		run(func(_ context.Context, p *proc.Process) Result {
			if a.Grep != "" {
				out, err := proc.Grep(p.Out(), a.Grep, a.Context, int(a.Lines))
				if err != nil {
					return errorf("%v", err)
				}
				return Result{Output: out}
			}
			from := a.From
			if from == 0 {
				from = -max(a.Lines, 200)
				if a.Lines > 0 {
					from = -a.Lines
				}
			}
			return Result{Output: proc.LogLines(p.Out(), from, a.Lines)}
		})
	case "stop":
		pr.Effect = EffectChange // its own process: no rule
		run(func(ctx context.Context, p *proc.Process) Result {
			if i := p.Info(); i.Done() && i.Children == 0 {
				return finished(p, p.Report(), p.Seen(0), "It had already ended.\n")
			}
			from := p.Seen(0)
			err := p.Stop(ctx, stopGrace, "stopped by you")
			p.Watch(ctx, 5*time.Second, func(i proc.Info, _ int64) bool { return i.Done() && i.Children == 0 })
			i := p.Report()
			if !i.Done() || i.Children > 0 {
				return errorf("%s was told to stop but still runs (%v)", a.ID, err)
			}
			r := finished(p, i, from, "")
			r.IsError = false
			return r
		})
	}
	return pr, nil
}

func (t *processTool) list(s *Session) Result {
	if t.p.cfg.Procs == nil {
		return errorf("no process manager is set up")
	}
	all := t.p.cfg.Procs.List(s.ID, false)
	var b strings.Builder
	hidden := 0
	for n, i := range slices.Backward(all) {
		// Everything that runs, and the last few that ended.
		if i.Done() && i.Children == 0 && len(all)-n > 20 {
			hidden++
			continue
		}
		cmd, _, more := strings.Cut(i.Command, "\n")
		if r := []rune(cmd); len(r) > 100 || more {
			cmd = string(r[:min(len(r), 100)]) + "…"
		}
		how := "running for " + time.Since(i.Started).Round(time.Second).String()
		if i.Done() {
			how = strings.ReplaceAll(strings.Trim(How(i), "[]"), "]\n[", ", ") + " after " + i.Ended.Sub(i.Started).Round(100*time.Millisecond).String()
			if i.Children > 0 {
				how += fmt.Sprintf(", %d processes it started still run", i.Children)
			}
		}
		if i.PTY {
			how += ", terminal"
		}
		fmt.Fprintf(&b, "%s  %s, %s of output: %s\n", i.ID, how, proc.Size(i.Bytes), cmd)
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "%d older ones ended\n", hidden)
	}
	if b.Len() == 0 {
		return Result{Output: "no commands in this chat yet"}
	}
	return Result{Output: strings.TrimRight(b.String(), "\n")}
}
