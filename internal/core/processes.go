package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/tools"
)

// Commands outlive the call, the turn and Raygent itself (internal/proc). This file joins them
// to the chats: a chat lists its live ones, their end wakes it once, the owner can read and stop
// them, and they stop with the chat or with its access. docs/SHELL.md has the whole picture.

// againer finds the box of a process of an earlier run, without starting or checking anything.
type againer interface {
	Again(session, key string) proc.Box
}

// openProcesses starts the process manager. Only the process that holds the state directory's
// lock keeps commands for the next start; any other (a one-shot in the terminal) has its own
// list and ends what it started when it closes.
func (a *Agent) openProcesses() (*proc.Manager, error) {
	// Below sessions, which every box hides and no file tool enters.
	dir := filepath.Join(a.state, "sessions", ".processes")
	if a.stateLock == nil {
		a.procDir = fmt.Sprintf("%s-%d-%s", dir, os.Getpid(), randomHex(4))
		dir = a.procDir
	} else if old, err := filepath.Glob(dir + "-*"); err == nil {
		for _, d := range old { // left by a one-shot that was killed
			if st, err := os.Stat(d); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
				_ = os.RemoveAll(d)
			}
		}
	}
	return proc.New(proc.Options{Dir: dir, Mask: a.red.Ranges, OnChange: a.processChanged, OnExit: a.processEnded, Log: a.log})
}

// reattach joins the commands that were running when Raygent last stopped, and reports the ones
// that ended in between.
func (a *Agent) reattach() {
	if a.procs == nil {
		return
	}
	for _, i := range a.procs.List("", true) {
		if s, err := a.get(SessionID(i.Session)); err == nil {
			s.mu.Lock()
			s.info.Processes = append(s.info.Processes, a.processInfo(i, false))
			s.mu.Unlock()
		}
	}
	go a.procs.Reattach(func(i proc.Info) proc.Box {
		s, err := a.get(SessionID(i.Session))
		if err != nil {
			return nil
		}
		var at any = a.toolCfg.Sandbox
		if s.snapshot().Mode == ModeChat {
			at = a.toolCfg.Runner
		}
		if b, ok := at.(againer); ok {
			return b.Again(i.Session, i.Box)
		}
		return nil
	})
}

// closeProcesses lets go of the running commands, or ends them when nobody will look for them.
func (a *Agent) closeProcesses() {
	if a.procs == nil {
		return
	}
	if a.stateLock == nil {
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		var wg sync.WaitGroup
		seen := map[string]bool{}
		for _, i := range a.procs.List("", false) {
			if !seen[i.Session] {
				seen[i.Session] = true
				wg.Go(func() { _ = a.procs.Forget(ctx, i.Session) })
			}
		}
		wg.Wait()
		defer os.RemoveAll(a.procDir)
	}
	a.procs.Close()
}

// live reports whether something of a process still runs, also when only its children do.
func live(i proc.Info) bool { return !i.Done() || i.Children > 0 }

func (a *Agent) processInfo(i proc.Info, tail bool) ProcessInfo {
	p := ProcessInfo{ID: i.ID, Command: a.red.String(oneLine(i.Command, 200)), State: i.State, PTY: i.PTY, ExitCode: i.ExitCode, Started: i.Started, Ended: i.Ended, Bytes: i.Bytes}
	if i.Done() && i.Children > 0 {
		p.State, p.ExitCode, p.Ended = proc.Running, nil, time.Time{} // a server started with &
	}
	if tail {
		if pr, err := a.procs.Get(i.Session, i.ID); err == nil {
			size := pr.Out().Size()
			b, _ := pr.Out().Range(max(0, size-2000), size)
			lines := strings.Split(strings.TrimRight(proc.Plain(b), "\n"), "\n")
			p.Tail = a.red.String(strings.Join(lines[max(0, len(lines)-5):], "\n"))
		}
	}
	return p
}

// processChanged keeps the chat's list current and tells its clients. A command that starts and
// ends within its call is that call's business alone.
func (a *Agent) processChanged(i proc.Info) {
	if !i.Background && !i.PTY {
		return
	}
	s, err := a.get(SessionID(i.Session))
	if err != nil {
		return
	}
	tail := a.processInfo(i, true).Tail
	s.mu.Lock()
	defer s.mu.Unlock()
	// Two changes may arrive the wrong way round, so what holds is the state now.
	if pr, err := a.procs.Get(i.Session, i.ID); err == nil {
		i = pr.Info()
	}
	p := a.processInfo(i, false)
	p.Tail = tail
	at := slices.IndexFunc(s.info.Processes, func(x ProcessInfo) bool { return x.ID == i.ID })
	list := slices.Clone(s.info.Processes) // snapshots share the old one
	switch {
	case live(i) && at < 0:
		list = append(list, p)
	case live(i):
		list[at] = p
	case at >= 0:
		list = slices.Delete(list, at, at+1)
	default:
		return // its end is told already
	}
	s.info.Processes = list
	s.emitLocked(Event{Type: EvProcess, Process: &p})
}

// processEnded wakes the chat of a background command that ended while nobody watched. The
// notice id is the command's own, so it arrives once, also across restarts; until the chat has
// it on disk the command counts as unreported and the next start tells again.
func (a *Agent) processEnded(i proc.Info) {
	p, err := a.procs.Get(i.Session, i.ID)
	if err != nil {
		return
	}
	err = a.Notify(context.Background(), SessionID(i.Session), a.processNotice(p, ""), true)
	switch {
	case err == nil || errors.Is(err, ErrNoSession) || errors.Is(err, ErrNotOwner):
		p.Report()
	case !errors.Is(err, errClosed):
		a.log.Error("could not tell a chat that its command ended", "session", i.Session, "process", i.ID, "err", err)
	}
}

func (a *Agent) processNotice(p *proc.Process, by string) Notice {
	i := p.Info()
	how := strings.ReplaceAll(strings.Trim(tools.How(i), "[]"), "]\n[", ", ")
	if by != "" {
		how = by
	}
	size := p.Out().Size()
	from := p.Seen(size)
	text := proc.Excerpt(p.Out(), i.ID, from, size, 6<<10, 80)
	if text == "" {
		text = "(no new output)"
	}
	return Notice{ID: "process-" + i.ID, Kind: "process", Source: i.ID, Text: text,
		Title: fmt.Sprintf("%s ended after %s, %s: %s", i.ID, i.Ended.Sub(i.Started).Round(time.Second), how, a.red.String(oneLine(i.Command, 160)))}
}

// stopProcesses ends the commands of a session, without a word to the chat.
func (a *Agent) stopProcesses(ctx context.Context, id SessionID, why string) error {
	if a.procs == nil {
		return nil
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	_, err := a.procs.StopSession(ctx, string(id), why)
	for _, i := range a.procs.List(string(id), false) {
		a.processChanged(i) // who asked for the stop sees the list without them
	}
	return err
}

// stopChatProcesses ends what every Chat session left running; the containers stop after it.
func (a *Agent) stopChatProcesses(ctx context.Context, why string) {
	if a.procs == nil {
		return
	}
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for _, i := range a.procs.List("", true) {
		if s, err := a.get(SessionID(i.Session)); err == nil && !seen[i.Session] && s.snapshot().Mode == ModeChat {
			seen[i.Session] = true
			wg.Go(func() { _ = a.stopProcesses(ctx, SessionID(i.Session), why) })
		}
	}
	wg.Wait()
}

var _ ProcessKeeper = (*Agent)(nil)

// ErrNoProcess is returned for a process the chat does not have.
var ErrNoProcess = errors.New("no such process in this chat")

func (a *Agent) process(id SessionID, pid string) (*proc.Process, error) {
	if _, err := a.owned(id); err != nil {
		return nil, err
	}
	if a.procs == nil {
		return nil, ErrNoProcess
	}
	p, err := a.procs.Get(string(id), pid)
	if err != nil {
		return nil, ErrNoProcess
	}
	return p, nil
}

// Processes lists the commands of a chat that ran in the background or on a terminal, and every
// one still running, newest first.
func (a *Agent) Processes(_ context.Context, id SessionID) ([]ProcessInfo, error) {
	if _, err := a.owned(id); err != nil {
		return nil, err
	}
	out := []ProcessInfo{}
	if a.procs == nil {
		return out, nil
	}
	for _, i := range slices.Backward(a.procs.List(string(id), false)) {
		if live(i) || i.Background || i.PTY {
			out = append(out, a.processInfo(i, true))
		}
	}
	return out, nil
}

// maxLogPage is the most of a log one answer holds.
const maxLogPage = 64 << 10

// ProcessLog reads the output of a command, running or ended.
func (a *Agent) ProcessLog(_ context.Context, id SessionID, q ProcessQuery) (ProcessLog, error) {
	p, err := a.process(id, q.ID)
	if err != nil {
		return ProcessLog{}, err
	}
	log := p.Out()
	size := log.Size()
	out := ProcessLog{Process: a.processInfo(p.Info(), false), Next: size, Lines: log.Lines()}
	switch {
	case q.Screen:
		if !out.Process.PTY {
			return ProcessLog{}, errors.New("this command has no terminal")
		}
		out.Text, _, _ = proc.Screen(log, 0, 0)
	case q.Grep != "":
		if out.Text, err = proc.Grep(log, q.Grep, 0, int(q.Count)); err != nil {
			return ProcessLog{}, err
		}
	case q.From != 0 || q.Count != 0:
		out.Text = proc.LogLines(log, q.From, q.Count)
	default:
		from := q.After
		if from < 0 {
			from = 0
		} else if from == 0 { // the end of it, from a line start
			if from = max(0, size-maxLogPage/2); from > 0 {
				from, _ = log.Offset(log.LineAt(from) + 2)
				out.Cut = true
			}
		}
		b, cut := log.Range(from, min(size, from+maxLogPage))
		out.Cut = out.Cut || cut > 0
		out.Next = min(size, from+maxLogPage)
		if i := strings.LastIndexByte(string(b), '\n'); i >= 0 && out.Next < size {
			out.Next -= int64(len(b) - i - 1)
			b = b[:i+1]
		}
		out.Text = proc.Plain(b)
	}
	out.Text = a.red.String(out.Text)
	return out, nil
}

// StopProcess ends a command and everything it started, on the owner's word. The chat hears of
// it with its next task and is not woken for it.
func (a *Agent) StopProcess(ctx context.Context, id SessionID, pid string) (ProcessInfo, error) {
	p, err := a.process(id, pid)
	if err != nil {
		return ProcessInfo{}, err
	}
	if i := p.Info(); !live(i) {
		return a.processInfo(i, true), nil
	}
	ready, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	a.procs.Ready(ready)
	// Watching keeps the end from waking the chat.
	done := make(chan error, 1)
	go func() { done <- p.Stop(ready, 3*time.Second, "stopped by the owner") }()
	p.Watch(ready, 8*time.Second, func(i proc.Info, _ int64) bool { return !live(i) })
	i := p.Info()
	if live(i) {
		select {
		case err = <-done:
		default:
		}
		return a.processInfo(i, true), errors.Join(errors.New("the command did not confirm that it stopped"), err)
	}
	if !p.Report().Reported || i.Background {
		_ = a.Notify(ctx, id, a.processNotice(p, "stopped by the owner"), false)
	}
	return a.processInfo(i, true), nil
}
