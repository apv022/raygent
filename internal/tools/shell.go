package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/rules"
)

// ErrClosing is the cause of a cancelled call when Raygent itself is stopping: its command goes
// on and is found again at the next start. It counts as context.Canceled.
var ErrClosing = fmt.Errorf("Raygent is stopping: %w", context.Canceled)

const (
	shellWait    = 2 * time.Minute  // how long a call waits for its command
	shellMaxWait = 10 * time.Minute // the most a call may ask for
	ptyWait      = 15 * time.Second
	stopGrace    = 3 * time.Second
	// quietFor is the silence after which a program on a terminal is taken to wait for input.
	quietFor = 700 * time.Millisecond
)

// shellTool runs a command in the session's box.
type shellTool struct{ p *place }

func (t *shellTool) Def() llm.Tool {
	desc := "Run a shell command or a whole script. The folder and exported variables carry over to the next call. " +
		"A command that outlasts timeout is not stopped: it goes on in the background and you are told when it ends."
	if t.p.onHost.boxes != nil {
		desc += " It runs on Host (the device itself) or in Podman, as the runner state of this turn says."
	} else if t.p.chat {
		desc += " Runs in the Workbox: /work is the runner's drive, a new chat starts in the private folder /scratch."
	}
	return llm.Tool{Name: "shell", Description: desc, Parameters: schema(map[string]any{
		"command":    str("Command or script"),
		"dir":        str("Folder for this call only"),
		"timeout":    integer("Seconds to wait for it here, default 120, at most 600"),
		"background": boolean("Return at once: servers, watchers, long jobs"),
		"pty":        boolean("Run on a terminal, for programs that ask or draw. Go on with process"),
		"stdin":      str("Text for its input"),
	}, "command")}
}

func (t *shellTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct {
		Command    string          `json:"command"`
		Dir        string          `json:"dir"`
		Timeout    float64         `json:"timeout"`
		Background bool            `json:"background"`
		PTY        bool            `json:"pty"`
		Stdin      string          `json:"stdin"`
		File       json.RawMessage `json:"file"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Command) == "" {
		if len(a.File) > 0 {
			return nil, errors.New("shell takes a command only. Use read, search, edit, write or patch for files")
		}
		return nil, errors.New("command is empty")
	}
	if a.Timeout < 0 {
		return nil, errors.New("timeout must not be negative")
	}
	p := t.p.at(s)
	if err := p.clean(a.Command, a.Stdin, a.Dir); err != nil {
		return nil, err
	}
	c := &command{p: p, text: a.Command, dir: a.Dir, stdin: a.Stdin, pty: a.PTY, background: a.Background,
		wait: time.Duration(a.Timeout * float64(time.Second)), read: ClassifyShell(a.Command) == EffectRead}
	return c.prepared(s, args), nil
}

// clean refuses a Chat call that carries a known secret into the Workbox's synced files.
func (p *place) clean(values ...string) error {
	if red := p.cfg.Web.Redactor; p.chat && red != nil {
		for _, v := range values {
			if red.String(v) != v {
				return learn.ErrSecret
			}
		}
	}
	return nil
}

// command is one shell call.
type command struct {
	p                *place
	text, dir, stdin string
	pty, background  bool
	wait             time.Duration
	read             bool
}

func (c *command) prepared(s *Session, args string) *Prepared {
	effect := EffectChange
	if c.read && !c.pty {
		effect = EffectRead
	}
	env, _ := s.exported()
	cmds := scanShell(ScriptOf("shell", args), env)
	switch {
	case len(outwardOf(cmds)) > 0:
		effect = EffectExternal
	case len(elevated(cmds)) > 0:
		effect = EffectAdmin
	}
	return &Prepared{Env: env, Refuse: c.p.refusal(s, cmds), Effect: effect, Folder: true, Rule: rules.Call{Tool: "shell"}, Run: func(ctx context.Context) Result { return c.run(ctx, s) }}
}

func (c *command) run(ctx context.Context, s *Session) Result {
	box, err := c.p.box(ctx, s.ID)
	if err != nil {
		return errorf("%v", err)
	}
	dir := c.p.dir(s)
	if c.dir != "" {
		if dir = c.dir; !path.IsAbs(dir) && !strings.HasPrefix(dir, "~") {
			dir = path.Join(c.p.dir(s), dir)
		}
	}
	env, unset := s.exported()
	spec := proc.Spec{Session: s.ID, Command: c.text, Dir: dir, Env: env, Unset: unset, PTY: c.pty, Stdin: []byte(c.stdin),
		ReadOnly: c.read && !c.pty && s.guarded(), Label: c.p.label(c.text)}
	note := ""
	p, err := c.p.cfg.Procs.Start(ctx, box, spec)
	if errors.Is(err, proc.ErrNoReadOnly) {
		// This kernel cannot take the right to write from one command. The Workbox has a view
		// of the drive that nobody can write to; elsewhere the check of the command stands alone.
		if v, ok := c.p.boxes.(interface {
			View(context.Context, string) (proc.Box, error)
		}); ok && c.p.chat {
			if box, err = v.View(ctx, s.ID); err != nil {
				return errorf("%v", err)
			}
		} else {
			spec.ReadOnly = false
		}
		if spec.ReadOnly {
			spec.ReadOnly = false
		}
		p, err = c.p.cfg.Procs.Start(ctx, box, spec)
	}
	if errors.Is(err, proc.ErrNoDir) && c.dir == "" && dir != c.p.start && c.p.start != "" {
		note = fmt.Sprintf("[%s is gone, so this ran in %s]\n", dir, c.p.start)
		s.SetShellDir("")
		spec.Dir = c.p.start
		p, err = c.p.cfg.Procs.Start(ctx, box, spec)
	}
	if err != nil {
		return errorf("not run: %v", err)
	}
	if c.pty {
		return c.terminal(ctx, p, note)
	}
	wait := c.wait
	switch {
	case c.background:
		p.Detach()
		wait = time.Second // long enough to see it fail at once
	case wait == 0:
		wait = cmp.Or(c.p.cfg.ShellTimeout, shellWait)
	}
	l := live{p: p, out: Output(ctx)}
	if p.Watch(ctx, min(wait, shellMaxWait), l.done) {
		i := p.Report()
		if !c.background && i.State == proc.Exited {
			s.left(p.After(), c.dir != "")
		}
		if i.Children > 0 {
			p.Detach() // a server started with & is worth listing
		}
		return finished(p, i, 0, note)
	}
	if ctx.Err() != nil {
		return cutOff(ctx, p, note)
	}
	p.Detach()
	return running(p, 0, note, c.background)
}

// terminal starts a program on a terminal and comes back when it ends or waits for input.
func (c *command) terminal(ctx context.Context, p *proc.Process, note string) Result {
	p.Detach()
	settle(ctx, p, 0, cmp.Or(min(c.wait, shellMaxWait), ptyWait), shellMaxWait, nil)
	if ctx.Err() != nil {
		return cutOff(ctx, p, note)
	}
	if i := p.Info(); i.Done() {
		return finished(p, p.Report(), 0, note)
	}
	return running(p, 0, note, true)
}

// cutOff settles a call whose turn was stopped. The command ends with it, unless Raygent itself
// is stopping.
func cutOff(ctx context.Context, p *proc.Process, note string) Result {
	if errors.Is(context.Cause(ctx), ErrClosing) {
		p.Detach()
		return Result{Output: note + "Raygent is restarting. The command goes on as " + p.Info().ID}
	}
	p.Report()
	go func() {
		ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		_ = p.Stop(ctx, stopGrace, "stopped with the turn")
	}()
	p.Watch(context.Background(), 500*time.Millisecond, ended)
	i := p.Report()
	if !i.Done() {
		return Result{IsError: true, Output: note + output(p, 0) + "\n[stopped before it ended]"}
	}
	return finished(p, i, 0, note)
}

func ended(i proc.Info, _ int64) bool { return i.Done() }

// settle waits until the program has ended, found is satisfied, or it has been quiet for a
// moment after from, which is what a program that waits for input looks like. mute is how long
// one that prints nothing at all gets.
func settle(ctx context.Context, p *proc.Process, from int64, most, mute time.Duration, found func(int64) bool) {
	l := live{p: p, out: Output(ctx), sent: from}
	end := time.Now().Add(most)
	last, since := int64(-1), time.Now()
	for time.Now().Before(end) && ctx.Err() == nil {
		if p.Watch(ctx, 50*time.Millisecond, func(i proc.Info, size int64) bool {
			l.done(i, size)
			if size != last {
				last, since = size, time.Now()
			}
			return i.Done() || found != nil && found(size)
		}) {
			return
		}
		if q := time.Since(since); found == nil && (last > from && q > quietFor || q > mute) {
			return
		}
	}
}

// live passes output on to whoever is watching the call.
type live struct {
	p    *proc.Process
	out  func(string)
	sent int64
}

func (l *live) done(i proc.Info, size int64) bool {
	for l.sent < size {
		b, _ := l.p.Out().Range(l.sent, min(size, l.sent+32<<10))
		if len(b) == 0 {
			break
		}
		if n := strings.LastIndexByte(string(b), '\n'); n >= 0 && !i.Done() {
			b = b[:n+1] // whole lines, so a colour code or a character is not cut
		}
		l.sent += int64(len(b))
		l.out(proc.Plain(b))
	}
	return i.Done()
}

// output is what the process wrote since from, for the model. It counts as seen.
func output(p *proc.Process, from int64) string {
	to := p.Out().Size()
	i := p.Info()
	p.Seen(to)
	return proc.Excerpt(p.Out(), i.ID, from, to, 0, 0)
}

// finished is the result of a command that has ended.
func finished(p *proc.Process, i proc.Info, from int64, note string) Result {
	var b strings.Builder
	b.WriteString(note)
	out := output(p, from)
	if out == "" && i.State == proc.Exited {
		out = "(no output)"
	}
	b.WriteString(out)
	if i.Children > 0 {
		fmt.Fprintf(&b, "\n[%d processes it started still run, as %s]", i.Children, i.ID)
	}
	if d := i.Ended.Sub(i.Started); d >= 10*time.Second {
		fmt.Fprintf(&b, "\n[took %s]", d.Round(time.Second))
	}
	b.WriteString("\n" + How(i))
	return Result{Output: strings.TrimPrefix(b.String(), "\n"), IsError: i.State != proc.Exited || i.ExitCode == nil || *i.ExitCode != 0}
}

// How says how a process ended, exit status last.
func How(i proc.Info) string {
	switch {
	case i.State == proc.Lost:
		return "[" + i.Reason + ". How it ended is not known]"
	case i.State == proc.Killed && i.Signal != "" && i.Reason != "":
		return fmt.Sprintf("[%s: %s]\n[exit %d]", i.Signal, i.Reason, *i.ExitCode)
	case i.State == proc.Killed && i.Signal != "":
		return fmt.Sprintf("[ended by %s]\n[exit %d]", i.Signal, *i.ExitCode)
	case i.State == proc.Killed:
		return fmt.Sprintf("[%s]\n[exit %d]", i.Reason, *i.ExitCode)
	case i.ExitCode == nil:
		return "[running]"
	}
	return fmt.Sprintf("[exit %d]", *i.ExitCode)
}

// running is the result of a call whose command goes on.
func running(p *proc.Process, from int64, note string, meant bool) Result {
	i := p.Info()
	var b strings.Builder
	b.WriteString(note)
	out := output(p, from)
	if i.PTY && drawn(p, from) {
		out, _, _ = proc.Screen(p.Out(), 0, 0)
	}
	if out != "" {
		b.WriteString(out + "\n")
	}
	switch {
	case i.PTY:
		fmt.Fprintf(&b, "[%s runs on a terminal. Send input or keys, read the screen or stop it with process]", i.ID)
	case meant:
		fmt.Fprintf(&b, "[%s runs in the background. You are told here when it ends. Do not poll: go on with other work, or end your turn]", i.ID)
	default:
		fmt.Fprintf(&b, "[still running after %s, now in the background as %s. You are told here when it ends. Do not poll and do not start it again: go on with other work, or end your turn. process can read its log, wait for a line or stop it]", time.Since(i.Started).Round(time.Second), i.ID)
	}
	return Result{Output: b.String()}
}

// drawn reports whether the program moves the cursor around, so its lines mean little and the
// screen says it better.
func drawn(p *proc.Process, from int64) bool {
	b, _ := p.Out().Range(from, p.Out().Size())
	return proc.Draws(b)
}

// label is the command as lists show it: without secrets.
func (p *place) label(cmd string) string {
	if p.cfg.Web.Redactor != nil {
		cmd = p.cfg.Web.Redactor.String(cmd)
	}
	if len(cmd) > 2000 {
		cmd = strings.ToValidUTF8(cmd[:2000], "") + "…"
	}
	return cmd
}
