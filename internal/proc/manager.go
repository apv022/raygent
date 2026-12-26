package proc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Limits of the node-local logs: 128 MiB per process, the first and the last half of it.
const (
	logHead = 64 << 20
	logSeg  = 16 << 20
	logKeep = 4
	// keepDone is how long a finished process stays readable, and maxDone how many do.
	keepDone = 7 * 24 * time.Hour
	maxDone  = 400
	// maxLogs caps the logs of finished processes together.
	maxLogs = 2 << 30
	// MaxLive caps the live processes of one session.
	MaxLive = 32
)

// Options configure a Manager.
type Options struct {
	// Dir holds the registry and logs: node-local, private, out of reach of every shell.
	Dir string
	// Mask returns the ranges of b that hold secrets; they are overwritten before anything is
	// stored. nil masks nothing.
	Mask func(b []byte) [][2]int
	// OnChange is called when a process starts, changes or ends; OnExit once when a background
	// process has ended and nobody was looking.
	OnChange func(Info)
	OnExit   func(Info)
	Log      *slog.Logger
}

// Manager starts processes and keeps track of them. It is safe for concurrent use.
type Manager struct {
	o     Options
	mu    sync.Mutex
	procs map[string]*Process
	links map[string]*link
	open  map[string]*sync.Mutex // one connect at a time per box
	stop  bool
	ready chan struct{} // closed once Reattach has looked at every box
}

// New loads the registry in o.Dir. Live processes stay "running" until Reattach asks their boxes.
func New(o Options) (*Manager, error) {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	m := &Manager{o: o, procs: map[string]*Process{}, links: map[string]*link{}, open: map[string]*sync.Mutex{}, ready: make(chan struct{})}
	dirs, err := os.ReadDir(o.Dir)
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		dir := filepath.Join(o.Dir, d.Name())
		b, err := os.ReadFile(filepath.Join(dir, "info.json"))
		var i Info
		if err != nil || json.Unmarshal(b, &i) != nil || i.ID != d.Name() {
			_ = os.RemoveAll(dir)
			continue
		}
		p := m.newProcess(i)
		if err := p.openLogs(); err != nil {
			continue
		}
		p.gone = i.Done()
		m.procs[i.ID] = p
	}
	m.prune()
	return m, nil
}

// Process is one command as seen from Raygent.
type Process struct {
	m        *Manager
	dir      string
	out, err *Log

	mu     sync.Mutex
	change chan struct{} // closed and replaced on every change
	info   Info
	box    Box
	start  bool  // its keeper has not answered yet
	gone   bool  // the keeper has let go of it: nothing more will come
	seen   int64 // how far the model has read
	wait   int   // callers watching it right now
	after  State // what the script left behind
	ioMu   sync.Mutex
}

// State is what a script leaves for the next one: its directory and exported variables.
type State struct {
	Dir   string
	Env   map[string]string
	Unset []string
}

func (m *Manager) newProcess(i Info) *Process {
	return &Process{m: m, dir: filepath.Join(m.o.Dir, i.ID), change: make(chan struct{}), info: i}
}

func (p *Process) openLogs() (err error) {
	if p.out, err = openLog(filepath.Join(p.dir, "out"), logHead, logSeg, logKeep); err != nil {
		return err
	}
	p.err, err = openLog(filepath.Join(p.dir, "err"), logHead, logSeg, logKeep)
	return err
}

func (p *Process) save() {
	b, _ := json.Marshal(p.info)
	tmp := filepath.Join(p.dir, "info.tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(p.dir, "info.json"))
	}
}

func (p *Process) wakeLocked() {
	close(p.change)
	p.change = make(chan struct{})
}

// Info returns the process as it is now.
func (p *Process) Info() Info {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.info
}

// Out is the full output, Err stderr alone (with SplitStderr).
func (p *Process) Out() *Log { return p.out }
func (p *Process) Err() *Log { return p.err }

// After is what the script left behind, once it ended.
func (p *Process) After() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.after
}

// Seen returns how far the model has read, and moves that mark to to when to is larger.
func (p *Process) Seen(to int64) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	was := p.seen
	p.seen = max(p.seen, to)
	return was
}

// Watch blocks until until is satisfied, the time is up or ctx ends. until gets the state and the
// output size on every change, and once at the start. While someone watches, the end of the
// process is theirs to report and wakes nobody.
func (p *Process) Watch(ctx context.Context, d time.Duration, until func(Info, int64) bool) bool {
	var timeout <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		timeout = t.C
	}
	p.mu.Lock()
	p.wait++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.wait--
		p.mu.Unlock()
	}()
	for {
		p.mu.Lock()
		info, ch := p.info, p.change
		p.mu.Unlock()
		if until(info, p.out.Size()) {
			return true
		}
		select {
		case <-ch:
		case <-timeout:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// Report marks that the model has seen the end of the process. It returns the state.
func (p *Process) Report() Info {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.info.Done() && !p.info.Reported {
		p.info.Reported = true
		p.save()
	}
	return p.info
}

// Detach records that the command goes on without its call: from now on its end is announced.
func (p *Process) Detach() Info {
	p.mu.Lock()
	first := !p.info.Background
	p.info.Background = true
	p.save()
	i := p.info
	p.mu.Unlock()
	if first {
		p.m.changed(i)
		if i.Done() && !i.Reported {
			p.announce()
		}
	}
	return i
}

func (m *Manager) changed(i Info) {
	if m.o.OnChange != nil {
		m.o.OnChange(i)
	}
}

// announce tells the owner of the manager that a background process ended, unless someone is
// looking at it or has seen it already.
func (p *Process) announce() {
	p.mu.Lock()
	i, watched := p.info, p.wait > 0
	p.mu.Unlock()
	if i.Reported || !i.Background || !i.Done() || p.m.o.OnExit == nil {
		return
	}
	if watched {
		// The watcher returns within moments and reports it; look again in case it was cut off.
		time.AfterFunc(2*time.Second, p.announce)
		return
	}
	p.m.o.OnExit(i)
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "p-" + hex.EncodeToString(b)
}

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:6])
}

// Start runs a command and returns at once. The caller decides how long to watch it.
func (m *Manager) Start(ctx context.Context, box Box, s Spec) (*Process, error) {
	if s.Command == "" {
		return nil, errors.New("command is empty")
	}
	if n := len(m.List(s.Session, true)); n >= MaxLive {
		return nil, fmt.Errorf("%d processes of this chat are still running. Stop some first", n)
	}
	l, err := m.link(ctx, box, true)
	if err != nil {
		return nil, err
	}
	label := s.Label
	if label == "" {
		label = s.Command
	}
	p := m.newProcess(Info{ID: newID(), Session: s.Session, Box: box.Key(), Command: label, Dir: s.Dir, State: Running, PTY: s.PTY, Split: s.SplitStderr, Started: time.Now()})
	p.box, p.start = box, true
	if err := os.Mkdir(p.dir, 0o700); err != nil {
		return nil, err
	}
	if err := p.openLogs(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.save()
	p.mu.Unlock()
	m.mu.Lock()
	m.procs[p.info.ID] = p
	many := len(m.procs) > maxDone+50
	m.mu.Unlock()
	if many {
		m.prune()
	}
	uid, gid := box.User()
	q := request{Op: "start", Proc: p.info.ID, Start: &startRequest{
		Command: s.Command, Dir: s.Dir, BaseEnv: box.Env(), Env: s.Env, Unset: s.Unset, PTY: s.PTY, Cols: s.Cols, Rows: s.Rows,
		Stdin: s.Stdin, OpenStdin: s.OpenStdin, SplitStderr: s.SplitStderr, TimeoutMS: s.Timeout.Milliseconds(), ReadOnly: s.ReadOnly, UID: uid, GID: gid,
	}}
	r, err := l.call(ctx, q)
	if errors.Is(err, ErrGone) {
		// The box had stopped and nobody had noticed yet. The id shows whether this command
		// began there: only one that did not is started in the new one.
		if l, err = m.link(ctx, box, true); err == nil {
			var known reply
			if known, err = l.call(ctx, request{Op: "list"}); err == nil {
				if i := slices.IndexFunc(known.Procs, func(s procStatus) bool { return s.Proc == p.info.ID }); i >= 0 {
					r.Pid = known.Procs[i].Pid
					_, err = l.call(ctx, request{Op: "follow", Proc: p.info.ID})
				} else {
					r, err = l.call(ctx, q)
				}
			}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			// The answer may still come: make sure nothing is left running unseen.
			go func() {
				c, stop := context.WithTimeout(context.Background(), 20*time.Second)
				defer stop()
				_, _ = l.call(c, request{Op: "signal", Proc: p.info.ID, Signal: "KILL"})
			}()
		}
		m.drop(p)
		return nil, err
	}
	p.mu.Lock()
	p.info.Pid, p.start = r.Pid, false
	p.save()
	i := p.info
	p.mu.Unlock()
	select {
	case <-l.dead: // it dropped in between, when this one did not count yet
		go m.rejoin(box)
	default:
	}
	m.changed(i)
	return p, nil
}

func (m *Manager) drop(p *Process) {
	m.mu.Lock()
	delete(m.procs, p.info.ID)
	m.mu.Unlock()
	p.out.Close()
	p.err.Close()
	_ = os.RemoveAll(p.dir)
}

// Get returns a process of a session.
func (m *Manager) Get(session, id string) (*Process, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.procs[id]; p != nil && p.info.Session == session {
		return p, nil
	}
	return nil, fmt.Errorf("no process %q in this chat. List them with the list action", id)
}

// List returns a session's processes, oldest first. live leaves out what has ended for good.
func (m *Manager) List(session string, live bool) []Info {
	m.mu.Lock()
	ps := make([]*Process, 0, 8)
	for _, p := range m.procs {
		if session == "" || p.info.Session == session {
			ps = append(ps, p)
		}
	}
	m.mu.Unlock()
	var out []Info
	for _, p := range ps {
		i := p.Info()
		if !live || !i.Done() || i.Children > 0 {
			i.Bytes = p.out.Size()
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Started.Before(out[b].Started) })
	return out
}

// send passes one request for a live process to its keeper.
func (p *Process) send(ctx context.Context, q request) error {
	p.mu.Lock()
	box, gone := p.box, p.gone
	p.mu.Unlock()
	if gone {
		return errors.New("it has already ended")
	}
	if box == nil {
		return ErrGone
	}
	l, err := p.m.link(ctx, box, false)
	if err != nil {
		return err
	}
	q.Proc = p.info.ID
	_, err = l.call(ctx, q)
	return err
}

// Write sends input. Interrupt is ctrl-c. Stop ends the whole tree, gently first; Kill at once.
func (p *Process) Write(ctx context.Context, b []byte) error {
	p.ioMu.Lock()
	defer p.ioMu.Unlock()
	return p.send(ctx, request{Op: "write", Data: b})
}
func (p *Process) CloseInput(ctx context.Context) error {
	p.ioMu.Lock()
	defer p.ioMu.Unlock()
	return p.send(ctx, request{Op: "eof"})
}
func (p *Process) Resize(ctx context.Context, cols, rows int) error {
	return p.send(ctx, request{Op: "resize", Cols: cols, Rows: rows})
}
func (p *Process) Interrupt(ctx context.Context) error {
	return p.send(ctx, request{Op: "signal", Signal: "INT"})
}
func (p *Process) Stop(ctx context.Context, grace time.Duration, reason string) error {
	return p.send(ctx, request{Op: "signal", Signal: "TERM", Grace: int(grace.Milliseconds()), Reason: reason})
}
func (p *Process) Kill(ctx context.Context, reason string) error {
	return p.send(ctx, request{Op: "signal", Signal: "KILL", Reason: reason})
}

// StopSession ends everything a session left running, without announcing it. Records and logs
// stay. It returns how many it stopped, and an error when some did not end in time.
func (m *Manager) StopSession(ctx context.Context, session, reason string) (int, error) {
	ps := m.ofSession(session)
	var wg sync.WaitGroup
	var n, left atomic.Int32
	for _, p := range ps {
		p.mu.Lock()
		p.info.Reported = true
		p.save()
		i := p.info
		p.mu.Unlock()
		if i.Done() && i.Children == 0 {
			continue
		}
		n.Add(1)
		wg.Go(func() {
			err := p.Kill(ctx, reason)
			if !p.Watch(ctx, 5*time.Second, func(i Info, _ int64) bool { return i.Done() && i.Children == 0 }) {
				left.Add(1)
				m.o.Log.Warn("a process did not stop", "id", i.ID, "err", err)
			}
		})
	}
	wg.Wait()
	if k := left.Load(); k > 0 {
		return int(n.Load()), fmt.Errorf("%d processes did not confirm that they stopped", k)
	}
	return int(n.Load()), nil
}

// Forget stops everything of a session and drops its records and logs.
func (m *Manager) Forget(ctx context.Context, session string) error {
	_, err := m.StopSession(ctx, session, "stopped with its chat")
	for _, p := range m.ofSession(session) {
		m.drop(p)
	}
	return err
}

func (m *Manager) ofSession(session string) []*Process {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ps []*Process
	for _, p := range m.procs {
		if p.info.Session == session {
			ps = append(ps, p)
		}
	}
	return ps
}

// File runs a file operation inside the box.
func (m *Manager) File(ctx context.Context, box Box, req []byte) ([]byte, error) {
	l, err := m.link(ctx, box, true)
	if err != nil {
		return nil, err
	}
	limit := 0
	if d, ok := ctx.Deadline(); ok {
		limit = int(time.Until(d).Milliseconds())
	}
	r, err := l.call(ctx, request{Op: "file", File: req, Limit: limit})
	return r.File, err
}

// link is the connection to one box's keeper.
type link struct {
	m    *Manager
	key  string
	c    *conn
	mu   sync.Mutex
	next int64
	wait map[int64]chan reply
	dead chan struct{}
}

func (m *Manager) link(ctx context.Context, box Box, start bool) (*link, error) {
	key := box.Key()
	m.mu.Lock()
	if m.stop {
		m.mu.Unlock()
		return nil, errors.New("Raygent is stopping")
	}
	gate := m.open[key]
	if gate == nil {
		gate = &sync.Mutex{}
		m.open[key] = gate
	}
	m.mu.Unlock()
	gate.Lock()
	defer gate.Unlock()
	m.mu.Lock()
	l := m.links[key]
	m.mu.Unlock()
	if l != nil {
		select {
		case <-l.dead:
		default:
			return l, nil
		}
	}
	rwc, err := box.Connect(ctx, start)
	if err != nil {
		return nil, err
	}
	l = &link{m: m, key: key, c: newConn(rwc), wait: map[int64]chan reply{}, dead: make(chan struct{})}
	go l.read(box)
	hctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	r, err := l.call(hctx, request{Op: "hello"})
	if err == nil && r.Proto != protoVersion {
		err = fmt.Errorf("the box runs a keeper of another version (%d). Stop its processes or restart the box", r.Proto)
	}
	if err != nil {
		rwc.Close()
		return nil, fmt.Errorf("the box did not answer: %w", err)
	}
	m.mu.Lock()
	m.links[key] = l
	m.mu.Unlock()
	return l, nil
}

func (l *link) call(ctx context.Context, q request) (reply, error) {
	ch := make(chan reply, 1)
	l.mu.Lock()
	l.next++
	q.ID = l.next
	l.wait[q.ID] = ch
	l.mu.Unlock()
	defer func() { l.mu.Lock(); delete(l.wait, q.ID); l.mu.Unlock() }()
	if err := l.c.json(q); err != nil {
		return reply{}, ErrGone
	}
	select {
	case r := <-ch:
		switch r.Code {
		case codeLandlock:
			return r, ErrNoReadOnly
		case codeNoDir:
			return r, fmt.Errorf("%w: %s", ErrNoDir, r.Error)
		}
		if r.Error != "" {
			return r, errors.New(r.Error)
		}
		return r, nil
	case <-l.dead:
		return reply{}, ErrGone
	case <-ctx.Done():
		return reply{}, ctx.Err()
	}
}

// read takes in replies, output and ends until the connection drops, then settles what ran there.
func (l *link) read(box Box) {
	defer func() {
		l.c.rwc.Close()
		close(l.dead)
		l.m.lostLink(box, l)
	}()
	for {
		typ, b, err := l.c.read()
		if err != nil {
			return
		}
		switch typ {
		case frameData:
			stream, id, off, data, ok := splitData(b)
			if !ok {
				return
			}
			if p := l.m.byID(id, l.key); p != nil {
				p.receive(stream, off, data)
			}
		case frameJSON:
			var r reply
			if json.Unmarshal(b, &r) != nil {
				return
			}
			if r.ID != 0 {
				l.mu.Lock()
				ch := l.wait[r.ID]
				l.mu.Unlock()
				if ch != nil {
					select {
					case ch <- r:
					default:
					}
				}
			} else if r.Status != nil {
				if p := l.m.byID(r.Proc, l.key); p != nil {
					p.settle(*r.Status)
					if r.Status.Gone {
						go func() {
							ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
							defer stop()
							_, _ = l.call(ctx, request{Op: "forget", Proc: r.Proc})
						}()
					}
				}
			}
		}
	}
}

// byID finds a process, only for the box it was started in.
func (m *Manager) byID(id, box string) *Process {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.procs[id]; p != nil && p.info.Box == box {
		return p
	}
	return nil
}

// maskOverlap is how much earlier output is looked at again for a secret split over two pieces.
const maskOverlap = 512

func (p *Process) receive(stream byte, off int64, b []byte) {
	l := p.out
	if stream == 2 {
		l = p.err
	}
	size := l.Size()
	switch {
	case off > size:
		l.Skip(off)
	case off < size:
		if off+int64(len(b)) <= size {
			return
		}
		b = b[size-off:]
	}
	start := l.Size()
	if mask := p.m.o.Mask; mask != nil {
		from := max(0, start-maskOverlap)
		prev, _ := l.Range(from, start)
		if from = start - int64(len(prev)); true {
			joined := append(prev, b...)
			for _, r := range mask(joined) {
				for i := r[0]; i < r[1] && i < len(joined); i++ {
					if joined[i] != '\n' && joined[i] != '\r' {
						joined[i] = '*'
					}
				}
				if at := from + int64(r[0]); at < start {
					l.patchAt(joined[r[0]:min(r[1], len(prev))], at)
				}
			}
			b = joined[len(prev):]
		}
	}
	if _, err := l.Write(b); err != nil {
		p.m.o.Log.Error("process log", "id", p.info.ID, "err", err)
	}
	p.mu.Lock()
	p.info.Bytes = p.out.Size()
	p.wakeLocked()
	p.mu.Unlock()
}

// settle records what the keeper says about the end.
func (p *Process) settle(s procStatus) {
	p.mu.Lock()
	first := !p.info.Done()
	if first {
		code := s.Code
		p.info.ExitCode, p.info.Signal, p.info.Reason, p.info.Ended = &code, s.Signal, s.Reason, time.Now()
		if !s.EndedAt.IsZero() && s.EndedAt.Before(p.info.Ended) && s.EndedAt.After(p.info.Started) {
			p.info.Ended = s.EndedAt
		}
		switch {
		case len(s.Reason) >= 4 && s.Reason[:4] == "lost":
			p.info.State, p.info.ExitCode = Lost, nil
		case s.Reason != "" || s.Signal != "":
			p.info.State = Killed
		default:
			p.info.State = Exited
		}
		p.after = State{Dir: s.Dir, Env: s.Env, Unset: s.Unset}
	}
	changed := first || p.info.Children != s.Children
	p.info.Children, p.gone = max(0, s.Children), s.Gone
	p.info.Bytes = p.out.Size()
	if changed || s.Gone {
		p.save()
	}
	p.wakeLocked()
	i := p.info
	p.mu.Unlock()
	if s.Gone {
		p.out.Close()
		p.err.Close()
	}
	if changed {
		p.m.changed(i)
	}
	if first {
		p.announce()
	}
}

// lose settles a process whose end nobody saw.
func (p *Process) lose(why string) {
	if p.Info().Done() {
		p.mu.Lock()
		was := p.info.Children
		p.info.Children, p.gone = 0, true
		p.save()
		p.wakeLocked()
		i := p.info
		p.mu.Unlock()
		if was > 0 {
			p.m.changed(i)
		}
		return
	}
	p.settle(procStatus{Ended: true, Gone: true, Reason: "lost: " + why, EndedAt: time.Now()})
}

// lostLink runs when a connection drops: the keeper may live on (then it is joined again) or be
// gone with everything in it.
func (m *Manager) lostLink(box Box, l *link) {
	m.mu.Lock()
	if m.links[l.key] == l {
		delete(m.links, l.key)
	}
	stop := m.stop
	m.mu.Unlock()
	if !stop {
		m.rejoin(box)
	}
}

func (m *Manager) unsettled(key string) []*Process {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Process
	for _, p := range m.procs {
		p.mu.Lock()
		if p.info.Box == key && !p.gone && !p.start {
			out = append(out, p)
		}
		p.mu.Unlock()
	}
	return out
}

// rejoin asks a box's keeper about every process this side still counts as live, and follows
// the ones it knows from where the log ends.
func (m *Manager) rejoin(box Box) {
	ps := m.unsettled(box.Key())
	if len(ps) == 0 {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), 60*time.Second)
	defer stop()
	var l *link
	var err error
	var known reply
	for try := range 3 {
		if l, err = m.link(ctx, box, false); err == nil {
			if known, err = l.call(ctx, request{Op: "list"}); err == nil {
				break
			}
		}
		if errors.Is(err, ErrGone) && try > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	m.mu.Lock()
	stopped := m.stop
	m.mu.Unlock()
	if stopped {
		return
	}
	for _, p := range ps {
		i := slices.IndexFunc(known.Procs, func(s procStatus) bool { return s.Proc == p.info.ID })
		if err != nil || i < 0 {
			why := "the box stopped"
			if err == nil {
				why = "its box restarted"
			}
			p.lose(why)
			continue
		}
		p.mu.Lock()
		p.box = box
		p.mu.Unlock()
		if _, e := l.call(ctx, request{Op: "follow", Proc: p.info.ID, Offset: p.out.Size(), ErrOff: p.err.Size()}); e != nil && !errors.Is(e, ErrGone) {
			p.lose(e.Error())
		}
	}
}

// Ready waits until the processes of an earlier run have been looked for, or ctx ends.
func (m *Manager) Ready(ctx context.Context) {
	select {
	case <-m.ready:
	case <-ctx.Done():
	}
}

// Reattach joins the boxes of processes that were live when Raygent last stopped. It is called
// once, also when there is nothing to join. box finds the
// box of a process again, nil when it is no more. Ends that were never announced are announced.
func (m *Manager) Reattach(box func(Info) Box) {
	defer close(m.ready)
	m.mu.Lock()
	var ps []*Process
	for _, p := range m.procs {
		ps = append(ps, p)
	}
	m.mu.Unlock()
	boxes := map[string]Box{}
	for _, p := range ps {
		p.mu.Lock()
		i, gone := p.info, p.gone
		p.mu.Unlock()
		if !i.Reported && !i.Background { // its call was cut off by the restart
			p.mu.Lock()
			p.info.Background = true
			p.save()
			p.mu.Unlock()
		}
		if gone {
			p.announce()
			continue
		}
		b, ok := boxes[i.Box]
		if !ok {
			b = box(i)
			boxes[i.Box] = b
		}
		if b == nil {
			p.lose("its box is no longer set up")
		}
	}
	var wg sync.WaitGroup
	for _, b := range boxes {
		if b != nil {
			wg.Add(1)
			go func() { defer wg.Done(); m.rejoin(b) }()
		}
	}
	wg.Wait()
}

// Close lets go of every box. Processes keep running and are found again by the next Reattach.
func (m *Manager) Close() {
	m.mu.Lock()
	m.stop = true
	links := m.links
	m.links = map[string]*link{}
	m.mu.Unlock()
	for _, l := range links {
		l.c.rwc.Close()
	}
}

// prune drops old finished processes and their logs.
func (m *Manager) prune() {
	m.mu.Lock()
	var done []*Process
	for _, p := range m.procs {
		p.mu.Lock()
		if p.gone && p.info.Reported {
			done = append(done, p)
		} else if p.gone && time.Since(p.info.Ended) > keepDone {
			done = append(done, p)
		}
		p.mu.Unlock()
	}
	m.mu.Unlock()
	sort.Slice(done, func(a, b int) bool { return done[a].info.Ended.After(done[b].info.Ended) })
	var total int64
	for n, p := range done {
		total += min(p.info.Bytes, logHead+logKeep*logSeg)
		if n >= maxDone || total > maxLogs || time.Since(p.info.Ended) > keepDone {
			m.drop(p)
		}
	}
}
