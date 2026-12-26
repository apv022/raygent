package fakecore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// Background processes of the demo: text that grows, a terminal that echoes, an interrupt that
// ends it. Nothing is ever run.

type proc struct {
	info core.ProcessInfo
	log  string
	more string // a line added now and then while it runs
	n    int
}

func (c *Core) spawn(s *session, command string, pty bool, out, more string) *proc {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.procs++
	p := &proc{log: out, more: more, info: core.ProcessInfo{ID: fmt.Sprintf("p%d", c.procs), Command: command, State: "running", PTY: pty, Started: c.clock().Add(-3 * time.Minute)}}
	s.procs = append(s.procs, p)
	c.procChanged(s, p)
	if more != "" {
		go c.chatter(s, p)
	}
	return p
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// procChanged emits the process and refreshes the session's list; c.mu is held.
func (c *Core) procChanged(s *session, p *proc) {
	p.info.Bytes, p.info.Tail = int64(len(p.log)), tail(p.log, 3)
	i := p.info
	c.emit(s, core.Event{Type: core.EvProcess, Process: &i})
	s.info.Processes = nil
	for _, q := range s.procs {
		if q.info.State == "running" {
			s.info.Processes = append(s.info.Processes, q.info)
		}
	}
}

func (c *Core) chatter(s *session, p *proc) {
	for range 100000 {
		time.Sleep(1200 * time.Millisecond)
		c.mu.Lock()
		if p.info.State != "running" {
			c.mu.Unlock()
			return
		}
		p.n++
		p.log += fmt.Sprintf(p.more, p.n/10%10, p.n%10)
		p.info.Bytes, p.info.Tail = int64(len(p.log)), tail(p.log, 3)
		c.mu.Unlock()
	}
}

func (c *Core) endProc(s *session, p *proc, state string, code int) {
	p.info.State, p.info.ExitCode, p.info.Ended = state, &code, c.clock()
	c.procChanged(s, p)
	n := core.Notice{ID: "process:" + p.info.ID, Kind: "process", Source: p.info.ID, Title: fmt.Sprintf("%s ended", p.info.Command), Text: fmt.Sprintf("Exit code %d.", code)}
	c.emit(s, core.Event{Type: core.EvNotice, Notice: &n})
}

// Processes implements core.ProcessController.
func (c *Core) Processes(_ context.Context, q core.ProcessRequest) (core.ProcessView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var v core.ProcessView
	if q.Op == "list" {
		for id, s := range c.sessions {
			if q.Session != "" && q.Session != id {
				continue
			}
			for _, p := range s.procs {
				v.Processes = append(v.Processes, core.SessionProcess{ProcessInfo: p.info, Session: id})
			}
		}
		return v, nil
	}
	s, ok := c.sessions[q.Session]
	if !ok {
		return v, ErrNotFound
	}
	var p *proc
	for _, x := range s.procs {
		if x.info.ID == q.ID {
			p = x
		}
	}
	if p == nil {
		return v, errors.New("that process is gone")
	}
	if q.Op != "read" && p.info.State != "running" {
		return v, errors.New("that process has already ended")
	}
	switch q.Op {
	case "read":
		v.LogChunk = chunk(p.log, q.After, q.Max)
	case "input":
		if !p.info.PTY {
			return v, errors.New("this process takes no input")
		}
		p.log += strings.NewReplacer("\r", "\r\n").Replace(q.Input)
		if strings.HasSuffix(q.Input, "\r") || strings.HasSuffix(q.Input, "\n") {
			if strings.TrimSpace(q.Input) == "exit()" {
				c.endProc(s, p, "exited", 0)
			} else {
				p.log += fmt.Sprintf("'%s'\r\n>>> ", strings.TrimSpace(q.Input))
			}
		}
	case "interrupt":
		p.log += "^C\n"
		c.endProc(s, p, "exited", 130)
	case "stop":
		c.endProc(s, p, "killed", 143)
	}
	v.Processes = []core.SessionProcess{{ProcessInfo: p.info, Session: q.Session}}
	return v, nil
}
