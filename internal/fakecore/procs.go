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

var (
	_ core.ProcessKeeper = (*Core)(nil)
	_ core.ProcessTyper  = (*Core)(nil)
)

// Processes implements core.ProcessKeeper.
func (c *Core) Processes(_ context.Context, id core.SessionID) ([]core.ProcessInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sessions[id]
	if !ok {
		return nil, ErrNotFound
	}
	out := []core.ProcessInfo{}
	for _, p := range s.procs {
		out = append(out, p.info)
	}
	return out, nil
}

// find is called with c.mu held.
func (c *Core) find(id core.SessionID, process string) (*session, *proc, error) {
	if s := c.sessions[id]; s != nil {
		for _, p := range s.procs {
			if p.info.ID == process {
				return s, p, nil
			}
		}
	}
	return nil, nil, core.ErrNoProcess
}

// ProcessLog implements core.ProcessKeeper.
func (c *Core) ProcessLog(_ context.Context, id core.SessionID, q core.ProcessQuery) (core.ProcessLog, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, p, err := c.find(id, q.ID)
	if err != nil {
		return core.ProcessLog{}, err
	}
	from := q.After
	if from == 0 {
		from = -32 << 10
	} else if from < 0 {
		from = 0
	}
	l := core.CutLog(p.log, from, 64<<10)
	return core.ProcessLog{Process: p.info, Text: l.Text, Next: l.Next, Cut: l.From > 0 && q.After == 0}, nil
}

// StopProcess implements core.ProcessKeeper.
func (c *Core) StopProcess(_ context.Context, id core.SessionID, process string) (core.ProcessInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, p, err := c.find(id, process)
	if err != nil {
		return core.ProcessInfo{}, err
	}
	if p.info.State == "running" {
		c.endProc(s, p, "killed", 143)
	}
	return p.info, nil
}

// TypeProcess implements core.ProcessTyper.
func (c *Core) TypeProcess(_ context.Context, id core.SessionID, process, input string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, p, err := c.find(id, process)
	switch {
	case err != nil:
		return err
	case p.info.State != "running":
		return errors.New("that command has already ended")
	case input == "\x03":
		p.log += "^C\n"
		c.endProc(s, p, "exited", 130)
		return nil
	case !p.info.PTY:
		return errors.New("this command takes no input")
	}
	p.log += strings.ReplaceAll(input, "\r", "\n")
	if strings.HasSuffix(input, "\r") {
		if strings.TrimSpace(input) == "exit()" {
			c.endProc(s, p, "exited", 0)
		} else {
			p.log += fmt.Sprintf("'%s'\n>>> ", strings.TrimSpace(input))
		}
	}
	return nil
}
