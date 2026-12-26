package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/apv022/raygent/internal/core"
)

// term is the terminal client of `raygent run`.
type term struct {
	env         Env
	in          *bufio.Reader
	interactive bool
	lastSeq     int64
	lines       chan string
}

func newTerm(env Env) *term {
	t := &term{env: env, interactive: env.Stdin != nil && isTerminal(env.Stdin), lines: make(chan string)}
	if env.Stdin != nil {
		t.in = bufio.NewReader(env.Stdin)
		go func() {
			defer close(t.lines)
			for {
				s, err := t.in.ReadString('\n')
				if s != "" || err == nil {
					t.lines <- strings.TrimSpace(s)
				}
				if err != nil {
					return
				}
			}
		}()
	} else {
		close(t.lines)
	}
	return t
}

func (t *term) ask(prompt string) (string, bool) {
	fmt.Fprint(t.env.Stderr, prompt)
	s, ok := <-t.lines
	return s, ok
}

func joinArgs(a []string) string { return strings.TrimSpace(strings.Join(a, " ")) }

// follow prints the session's events until its current task ends.
func (t *term) follow(ctx context.Context, c core.Core, id core.SessionID) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := c.Events(ctx, id, t.lastSeq)
	if err != nil {
		return err
	}
	out, errw := t.env.Stdout, t.env.Stderr
	inText := false
	endText := func() {
		if inText {
			fmt.Fprintln(out)
			inText = false
		}
	}
	var taskErr error
	finished := false
	for {
		var e core.Event
		var ok bool
		select {
		case e, ok = <-ch:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
		if !ok {
			return context.Cause(ctx)
		}
		t.lastSeq = e.Seq
		switch e.Type {
		case core.EvText:
			io.WriteString(out, e.Text)
			inText = true
		case core.EvReasoning:
			// not shown
		case core.EvToolStart:
			endText()
			fmt.Fprintf(errw, "\x1b[2m▸ %s %s\x1b[0m\n", e.Call.Tool, clip(e.Call.Arguments, 300))
		case core.EvToolResult:
			mark := "✓"
			if e.Result.IsError {
				mark = "✗"
			}
			fmt.Fprintf(errw, "\x1b[2m  %s %s\x1b[0m\n", mark, clip(strings.TrimSpace(e.Result.Output), 400))
		case core.EvToolDenied:
			endText()
			fmt.Fprintf(errw, "\x1b[31m✗ denied %s %s: %s (%s)\x1b[0m\n", e.Call.Tool, clip(e.Call.Arguments, 200), e.Decision.Reason, strings.Join(e.Decision.Rules, ","))
		case core.EvConfirm:
			endText()
			ci := e.Confirm
			fmt.Fprintf(errw, "\x1b[33m? confirm %s %s\n  %s [%s]\x1b[0m\n", ci.Call.Tool, clip(ci.Call.Arguments, 400), ci.Reason, strings.Join(ci.Rules, ","))
			a := core.AnswerDeny
			if ci.Match != "" {
				fmt.Fprintf(errw, "\x1b[2m  always would save: %s\x1b[0m\n", ci.Match)
			}
			if s, ok := t.ask("  [o]nce / [t]ask / [a]lways / [d]eny > "); ok {
				switch strings.ToLower(s) {
				case "o", "once", "y", "yes":
					a = core.AnswerOnce
				case "t", "task":
					a = core.AnswerTask
				case "a", "always":
					a = core.AnswerAlways
				}
			}
			if err := c.Confirm(ctx, id, ci.ID, a); err != nil {
				fmt.Fprintln(errw, "confirm:", err)
			}
		case core.EvTainted:
			fmt.Fprintf(errw, "\x1b[33m! session tainted: %s\x1b[0m\n", e.Text)
		case core.EvCompacted:
			fmt.Fprintln(errw, "\x1b[2m(context compacted)\x1b[0m")
		case core.EvError:
			endText()
			taskErr = errors.New(e.Text)
			finished = true
		case core.EvContinue, core.EvRetry, core.EvNotice:
			endText()
			text := e.Text
			if e.Notice != nil {
				text = e.Notice.Title
			}
			fmt.Fprintf(errw, "\x1b[2m· %s\x1b[0m\n", clip(text, 300))
		case core.EvDone:
			endText()
			if e.Outcome == core.OutcomePaused { // not streamed: the runner wrote it
				fmt.Fprintln(out, e.Text)
				taskErr = errors.New("the work is paused")
			}
			if e.Usage != nil {
				cost := ""
				if e.Usage.CostUSD != nil {
					cost = fmt.Sprintf(", $%.4f", *e.Usage.CostUSD)
				}
				fmt.Fprintf(errw, "\x1b[2m[%d in, %d out%s]\x1b[0m\n", e.Usage.Input, e.Usage.Output, cost)
			}
			finished = true
		case core.EvState:
			if finished && (e.State == core.StateIdle || e.State == core.StateFailed || e.State == core.StatePaused) {
				return taskErr
			}
		}
	}
}

func clip(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", "⏎")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
