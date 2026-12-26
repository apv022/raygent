package proc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/apv022/raygent/internal/fileops"
)

// The keeper's spool per process. A connected client reads along, so this only has to cover a
// restart of Raygent.
const (
	spoolHead = 8 << 20
	spoolSeg  = 8 << 20
	spoolKeep = 4
	// lagLimit pauses a command whose client is this far behind, so nothing is dropped while
	// one is connected.
	lagLimit = 24 << 20
	// idleExit ends a keeper with no client and nothing to keep.
	idleExit = 3 * time.Second
	// keepResult is how long an unread result waits for its client.
	keepResult = 7 * 24 * time.Hour
	stopGrace  = 3 * time.Second
	// envProc marks every process of a command, however it detached.
	envProc = "RAYGENT_PROCESS_ID"
	// maxEnv caps the exported variables carried to the next command.
	maxEnv = 64 << 10
)

// Supported reports whether keepers can run on this system.
func Supported() bool { return true }

func helperMain(op string, args []string) error {
	switch op {
	case "serve":
		if len(args) != 1 {
			return errors.New("serve needs a folder")
		}
		return serve(args[0])
	case "readonly":
		return readOnlyExec(args)
	}
	return fmt.Errorf("unknown helper call %q", op)
}

// serve joins the keeper of dir, or becomes it when there is none.
func serve(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must be a private folder", dir)
	}
	sock := filepath.Join(dir, "keeper.sock")
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	for range 100 {
		if c, err := net.Dial("unix", sock); err == nil {
			lock.Close()
			return relay(c)
		}
		if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
			return keep(dir, sock)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the keeper of this box does not answer")
}

// relay copies between stdio and the keeper's socket.
func relay(c net.Conn) error {
	go func() {
		_, _ = io.Copy(c, os.Stdin)
		_ = c.(*net.UnixConn).CloseWrite()
	}()
	_, _ = io.Copy(os.Stdout, c)
	return nil
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { os.Stdin.Close(); return os.Stdout.Close() }

type keeper struct {
	dir     string
	self    string
	mu      sync.Mutex
	procs   map[string]*kproc
	clients atomic.Int32
	last    atomic.Int64 // when the last client left
}

func keep(dir, sock string) error {
	// Outlive the client: no terminal, no signals meant for it, no death on a closed pipe.
	_, _ = unix.Setsid()
	// Caught, not ignored: an ignored signal would stay ignored in every command.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP, syscall.SIGINT, syscall.SIGPIPE, syscall.SIGTERM)
	_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("-100"), 0)
	self, err := os.Executable()
	if err != nil {
		return err
	}
	k := &keeper{dir: dir, self: self, procs: map[string]*kproc{}}
	k.restore()
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	_ = os.Chmod(sock, 0o600)
	go k.reap()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go k.client(c)
		}
	}()
	// The process that started the keeper is its first client.
	go k.client(stdio{})
	for {
		time.Sleep(time.Second)
		if k.clients.Load() == 0 && time.Since(time.Unix(0, k.last.Load())) > idleExit && k.idle() {
			_ = os.Remove(sock)
			return nil
		}
	}
}

// idle reports whether nothing runs. Results nobody fetched stay on disk for the next keeper.
func (k *keeper) idle() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, p := range k.procs {
		if s := p.status(); !s.Gone {
			return false
		}
	}
	return true
}

// restore loads the results of an earlier keeper of this folder. What was still running then has
// no one to wait for it any more.
func (k *keeper) restore() {
	dirs, _ := os.ReadDir(k.dir)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(k.dir, d.Name())
		b, err := os.ReadFile(filepath.Join(dir, "status.json"))
		var s procStatus
		if err != nil || json.Unmarshal(b, &s) != nil || time.Since(s.EndedAt) > keepResult && s.Ended {
			_ = os.RemoveAll(dir)
			continue
		}
		if !s.Ended {
			s.Ended, s.Code, s.Reason, s.EndedAt = true, -1, "lost: its keeper stopped", time.Now()
		}
		s.Gone, s.Children = true, 0
		p := &kproc{k: k, id: d.Name(), dir: dir, st: s}
		p.cond = sync.NewCond(&p.mu)
		p.out, _ = openLog(filepath.Join(dir, "out"), spoolHead, spoolSeg, spoolKeep)
		p.err, _ = openLog(filepath.Join(dir, "err"), spoolHead, spoolSeg, spoolKeep)
		p.st.Bytes, p.st.ErrBytes = p.out.Size(), p.err.Size()
		k.procs[p.id] = p
	}
}

func (k *keeper) get(id string) (*kproc, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if p := k.procs[id]; p != nil {
		return p, nil
	}
	return nil, errors.New("no such process")
}

func (k *keeper) client(rwc io.ReadWriteCloser) {
	k.clients.Add(1)
	c := newConn(rwc)
	ctx, stop := context.WithCancel(context.Background())
	defer func() {
		stop()
		k.last.Store(time.Now().UnixNano())
		k.clients.Add(-1)
		rwc.Close()
	}()
	for {
		typ, b, err := c.read()
		if err != nil {
			return
		}
		var q request
		if typ != frameJSON || json.Unmarshal(b, &q) != nil {
			return
		}
		switch q.Op {
		case "start", "file", "signal":
			go k.answer(ctx, c, q)
		default: // in order: keystrokes and the end of input must not swap
			k.answer(ctx, c, q)
		}
	}
}

func (k *keeper) answer(ctx context.Context, c *conn, q request) {
	r := reply{ID: q.ID}
	if err := k.do(ctx, c, q, &r); err != nil {
		r.Error = err.Error()
		if errors.Is(err, ErrNoReadOnly) {
			r.Code = codeLandlock
		}
	}
	_ = c.json(r)
}

func (k *keeper) do(ctx context.Context, c *conn, q request, r *reply) error {
	switch q.Op {
	case "hello":
		r.Proto, r.Pid = protoVersion, os.Getpid()
		return nil
	case "list":
		k.mu.Lock()
		defer k.mu.Unlock()
		for _, p := range k.procs {
			r.Procs = append(r.Procs, p.status())
		}
		return nil
	case "file":
		if q.Limit > 0 {
			var stop context.CancelFunc
			ctx, stop = context.WithTimeout(ctx, time.Duration(q.Limit)*time.Millisecond)
			defer stop()
		}
		r.File = fileops.Serve(ctx, q.File)
		return nil
	case "start":
		p, err := k.start(q.Proc, q.Start)
		if err != nil {
			return err
		}
		r.Pid = p.st.Pid
		go p.follow(ctx, c, 0, 0)
		return nil
	}
	p, err := k.get(q.Proc)
	if err != nil {
		return err
	}
	switch q.Op {
	case "follow":
		go p.follow(ctx, c, q.Offset, q.ErrOff)
	case "write":
		return p.write(q.Data)
	case "eof":
		return p.eof()
	case "resize":
		return p.resize(q.Cols, q.Rows)
	case "signal":
		return p.stop(q.Signal, time.Duration(q.Grace)*time.Millisecond, q.Reason)
	case "forget":
		if s := p.status(); !s.Gone {
			return errors.New("still running")
		}
		k.mu.Lock()
		delete(k.procs, p.id)
		k.mu.Unlock()
		p.out.Close()
		p.err.Close()
		return os.RemoveAll(p.dir)
	default:
		return fmt.Errorf("unknown request %q", q.Op)
	}
	return nil
}

// kproc is one command and everything it started.
type kproc struct {
	k   *keeper
	id  string
	dir string

	mu       sync.Mutex
	cond     *sync.Cond
	st       procStatus
	out, err *Log
	acked    map[*conn]int64 // how far each client has read
	in       *os.File        // stdin pipe or terminal
	pty      bool
	inMu     sync.Mutex
	open     int // output readers still going
	lastOut  time.Time
	exited   bool // the leader is reaped
}

func (p *kproc) status() procStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st
}

func (p *kproc) save() {
	b, _ := json.Marshal(p.st)
	tmp := filepath.Join(p.dir, "status.tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(p.dir, "status.json"))
	}
}

// The script runs through eval with the state saved on the way out, also when it calls exit.
// $1 is the script and $2 the state file; both are gone from the script's own arguments.
// It is one line, so the line numbers in error messages are the script's own.
const scriptWrap = `__raygent_state=$2; __raygent_script=$1; shift 2; trap '__raygent_rc=$?; trap - EXIT; { pwd; printf "\0"; command env -0; } >"$__raygent_state" 2>/dev/null; exit $__raygent_rc' EXIT; eval "$__raygent_script"`

func shellPath() string {
	for _, s := range []string{"/bin/bash", "/usr/bin/bash", "/usr/local/bin/bash", "/bin/sh", "/system/bin/sh"} {
		if st, err := os.Stat(s); err == nil && !st.IsDir() {
			return s
		}
	}
	return "/bin/sh"
}

// quiet keeps programs without a terminal from paging, prompting, colouring or drawing bars.
var quiet = map[string]string{
	"TERM": "dumb", "NO_COLOR": "1", "PAGER": "cat", "GIT_PAGER": "cat", "GH_PAGER": "cat", "MANPAGER": "cat",
	"GIT_TERMINAL_PROMPT": "0", "GIT_EDITOR": "false", "GIT_SEQUENCE_EDITOR": "false", "DEBIAN_FRONTEND": "noninteractive",
	"CI": "true", "PIP_NO_INPUT": "1", "PIP_PROGRESS_BAR": "off", "CARGO_TERM_PROGRESS_WHEN": "never",
	"npm_config_progress": "false", "npm_config_yes": "true",
}

var common = map[string]string{
	"LANG": "C.UTF-8", "PYTHONUNBUFFERED": "1", "PIP_DISABLE_PIP_VERSION_CHECK": "1", "PIP_ROOT_USER_ACTION": "ignore",
	"npm_config_fund": "false", "npm_config_audit": "false", "npm_config_update_notifier": "false",
}

// buildEnv layers the box's environment, the defaults and the session's own variables.
func buildEnv(id string, q *startRequest) []string {
	base := q.BaseEnv
	if base == nil {
		base = os.Environ()
	}
	m := map[string]string{}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	for k, v := range common {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	if q.PTY {
		m["TERM"] = "xterm-256color"
	} else {
		for k, v := range quiet {
			if _, own := q.Env[k]; !own {
				m[k] = v
			}
		}
	}
	for k, v := range q.Env {
		m[k] = v
	}
	for _, k := range q.Unset {
		delete(m, k)
	}
	if m["PATH"] == "" {
		m["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	m[envProc] = id
	delete(m, "PWD")
	delete(m, "OLDPWD")
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

func safeID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	return strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

func (k *keeper) start(id string, q *startRequest) (*kproc, error) {
	if !safeID(id) || q == nil {
		return nil, errors.New("bad process id")
	}
	if st, err := os.Stat(q.Dir); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("working directory does not exist: %s", q.Dir)
	}
	dir := filepath.Join(k.dir, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	p := &kproc{k: k, id: id, dir: dir, acked: map[*conn]int64{}, pty: q.PTY, lastOut: time.Now(), st: procStatus{Proc: id}}
	p.cond = sync.NewCond(&p.mu)
	fail := func(err error) (*kproc, error) {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	var err error
	if p.out, err = openLog(filepath.Join(dir, "out"), spoolHead, spoolSeg, spoolKeep); err != nil {
		return fail(err)
	}
	if p.err, err = openLog(filepath.Join(dir, "err"), spoolHead, spoolSeg, spoolKeep); err != nil {
		return fail(err)
	}
	env := buildEnv(id, q)
	state, stateFile, err := p.stateFile(q.UID, q.GID)
	if err != nil {
		return fail(err)
	}
	sh := shellPath()
	argv := []string{sh, "-c", scriptWrap, filepath.Base(sh), q.Command, state}
	if q.ReadOnly {
		if landlockABI() < 1 {
			return fail(ErrNoReadOnly)
		}
		argv = append([]string{k.self, helperArg, "readonly", state}, argv...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = q.Dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if q.UID > 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(q.UID), Gid: uint32(q.GID), Groups: []uint32{}}
	}
	var mine, theirs []*os.File
	closeAll := func(fs []*os.File) {
		for _, f := range fs {
			if f != nil {
				f.Close()
			}
		}
	}
	var stdout, stderr *os.File
	if q.PTY {
		master, slave, err := openPTY(q.Cols, q.Rows)
		if err != nil {
			stateFile.Close()
			return fail(fmt.Errorf("no terminal: %w", err))
		}
		if q.UID > 0 {
			_ = slave.Chown(q.UID, q.GID)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.SysProcAttr.Setctty, cmd.SysProcAttr.Ctty = true, 0
		p.in, stdout = master, master
		mine, theirs = append(mine, master), append(theirs, slave)
	} else {
		r, w, err := os.Pipe()
		if err != nil {
			stateFile.Close()
			return fail(err)
		}
		cmd.Stdout, cmd.Stderr, stdout = w, w, r
		mine, theirs = append(mine, r), append(theirs, w)
		if q.SplitStderr {
			er, ew, err := os.Pipe()
			if err != nil {
				closeAll(append(append(mine, theirs...), stateFile))
				return fail(err)
			}
			cmd.Stderr, stderr = ew, er
			mine, theirs = append(mine, er), append(theirs, ew)
		}
		if q.OpenStdin || len(q.Stdin) > 0 {
			ir, iw, err := os.Pipe()
			if err != nil {
				closeAll(append(append(mine, theirs...), stateFile))
				return fail(err)
			}
			cmd.Stdin, p.in = ir, iw
			mine, theirs = append(mine, iw), append(theirs, ir)
		}
	}
	if err := cmd.Start(); err != nil {
		closeAll(append(append(mine, theirs...), stateFile))
		return fail(err)
	}
	closeAll(theirs)
	p.st.Pid = cmd.Process.Pid
	p.open = 1
	k.mu.Lock()
	k.procs[id] = p
	k.mu.Unlock()
	p.mu.Lock()
	p.save()
	p.mu.Unlock()
	go p.collect(stdout, 1, stderr == nil)
	if stderr != nil {
		p.mu.Lock()
		p.open++
		p.mu.Unlock()
		go p.collect(stderr, 2, true)
	}
	if len(q.Stdin) > 0 || !q.OpenStdin && p.in != nil && !q.PTY {
		go func() {
			_ = p.write(q.Stdin)
			if !q.OpenStdin && !q.PTY {
				_ = p.eof()
			}
		}()
	}
	if q.TimeoutMS > 0 {
		d := time.Duration(q.TimeoutMS) * time.Millisecond
		time.AfterFunc(d, func() { _ = p.stop("TERM", stopGrace, "stopped at its time limit of "+d.String()) })
	}
	go p.wait(cmd, env, stateFile)
	return p, nil
}

// stateFile is where the script leaves its directory and variables. A command that runs as
// another user cannot enter the keeper's folder, so its file is its own, in the temporary folder.
func (p *kproc) stateFile(uid, gid int) (string, *os.File, error) {
	if uid <= 0 {
		name := filepath.Join(p.dir, "state")
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		return name, f, err
	}
	f, err := os.CreateTemp("", "raygent-state-")
	if err != nil {
		return "", nil, err
	}
	if err := f.Chown(uid, gid); err != nil {
		f.Close()
		_ = os.Remove(f.Name())
		return "", nil, err
	}
	return f.Name(), f, nil
}

// collect moves one output stream into the spool until every writer has closed it.
func (p *kproc) collect(f *os.File, stream byte, merged bool) {
	defer func() {
		f.Close()
		p.mu.Lock()
		p.open--
		p.cond.Broadcast()
		p.mu.Unlock()
	}()
	buf := make([]byte, 64<<10)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			_, _ = p.out.Write(buf[:n])
			if stream == 2 {
				_, _ = p.err.Write(buf[:n])
			}
			p.mu.Lock()
			p.lastOut = time.Now()
			p.st.Bytes, p.st.ErrBytes = p.out.Size(), p.err.Size()
			p.cond.Broadcast()
			// A client that is far behind slows the command down rather than losing output;
			// one that stopped reading does not.
			for deadline := time.Now().Add(10 * time.Second); p.lagging() && time.Now().Before(deadline); {
				t := time.AfterFunc(time.Second, p.cond.Broadcast)
				p.cond.Wait()
				t.Stop()
			}
			if p.lagging() {
				clear(p.acked) // stalled; it counts again once it reads on
			}
			p.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (p *kproc) lagging() bool {
	if len(p.acked) == 0 {
		return false
	}
	best := int64(0)
	for _, off := range p.acked {
		best = max(best, off)
	}
	return p.st.Bytes-best > lagLimit
}

// wait records how the command ended, then stays until nothing of it is left.
func (p *kproc) wait(cmd *exec.Cmd, env []string, state *os.File) {
	err := cmd.Wait()
	ended := time.Now()
	st := procStatus{}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		st.Signal, st.Code = signalName(ws.Signal()), 128+int(ws.Signal())
	} else {
		st.Code = cmd.ProcessState.ExitCode()
	}
	_ = err
	st.Dir, st.Env, st.Unset = readState(state, env)
	state.Close()
	_ = os.Remove(state.Name())

	p.mu.Lock()
	p.exited = true
	// The last output is still in the pipe: wait for its end, or for a short silence when
	// something the command left running holds it open.
	for limit := ended.Add(2 * time.Second); p.open > 0 && time.Now().Before(limit); {
		quiet := time.Since(p.lastOut)
		if since := time.Since(ended); since > 60*time.Millisecond && quiet > 60*time.Millisecond {
			break
		}
		t := time.AfterFunc(20*time.Millisecond, p.cond.Broadcast)
		p.cond.Wait()
		t.Stop()
	}
	p.mu.Unlock()
	children := len(p.tree())
	p.mu.Lock()
	p.st.Ended, p.st.EndedAt, p.st.Code, p.st.Signal = true, ended, st.Code, st.Signal
	p.st.Dir, p.st.Env, p.st.Unset, p.st.Children = st.Dir, st.Env, st.Unset, children
	p.st.Bytes, p.st.ErrBytes = p.out.Size(), p.err.Size()
	p.st.Gone = p.open == 0 && children == 0
	p.save()
	p.cond.Broadcast()
	p.mu.Unlock()
	for d := 200 * time.Millisecond; !p.status().Gone; d = min(2*d, 2*time.Second) {
		time.Sleep(d)
		children := len(p.tree())
		p.mu.Lock()
		// A pipe held by nobody we can see does not keep the record open.
		if gone := children == 0; gone || children != p.st.Children {
			p.st.Children, p.st.Gone = children, gone
			p.save()
			p.cond.Broadcast()
		}
		p.mu.Unlock()
	}
}

// follow sends everything from the given offsets on, and how the process ends, to one client.
func (p *kproc) follow(ctx context.Context, c *conn, off, eoff int64) {
	stop := context.AfterFunc(ctx, func() { p.mu.Lock(); p.cond.Broadcast(); p.mu.Unlock() })
	defer stop()
	p.mu.Lock()
	if p.acked == nil {
		p.acked = map[*conn]int64{}
	}
	p.acked[c] = off
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.acked, c)
		p.cond.Broadcast()
		p.mu.Unlock()
	}()
	buf := make([]byte, 64<<10)
	send := func(l *Log, stream byte, from int64) (int64, bool) {
		n, at, err := l.ReadAt(buf, from)
		if n == 0 {
			return at, err == nil || err == io.EOF
		}
		return at + int64(n), c.data(stream, p.id, at, buf[:n]) == nil
	}
	var sentEnd bool
	var sentChildren int
	for {
		p.mu.Lock()
		for ctx.Err() == nil && off >= p.st.Bytes && eoff >= p.st.ErrBytes && (!p.st.Ended || sentEnd && !p.st.Gone && sentChildren == p.st.Children) {
			p.cond.Wait()
		}
		s := p.st
		p.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		ok := true
		if off < s.Bytes {
			off, ok = send(p.out, 1, off)
			p.mu.Lock()
			p.acked[c] = off
			p.cond.Broadcast()
			p.mu.Unlock()
		}
		if ok && eoff < s.ErrBytes {
			eoff, ok = send(p.err, 2, eoff)
		}
		if !ok {
			return
		}
		if off < s.Bytes || eoff < s.ErrBytes || !s.Ended {
			continue
		}
		if c.json(reply{Proc: p.id, Status: &s}) != nil || s.Gone {
			return
		}
		sentEnd, sentChildren = true, s.Children
	}
}

func (p *kproc) write(b []byte) error {
	p.mu.Lock()
	in, ended := p.in, p.st.Ended
	p.mu.Unlock()
	if ended {
		return errors.New("it has already ended")
	}
	if in == nil {
		return errors.New("its input is closed. Start it with pty true to talk to it")
	}
	p.inMu.Lock()
	defer p.inMu.Unlock()
	for len(b) > 0 {
		_ = in.SetWriteDeadline(time.Now().Add(5 * time.Second))
		n, err := in.Write(b)
		b = b[n:]
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return fmt.Errorf("it is not reading its input: %d bytes were not taken", len(b))
			}
			return err
		}
	}
	return nil
}

func (p *kproc) eof() error {
	if p.pty {
		return p.write([]byte{4}) // ctrl-d
	}
	p.mu.Lock()
	in := p.in
	p.in = nil
	p.mu.Unlock()
	if in == nil {
		return nil
	}
	p.inMu.Lock()
	defer p.inMu.Unlock()
	return in.Close()
}

func (p *kproc) resize(cols, rows int) error {
	p.mu.Lock()
	in := p.in
	p.mu.Unlock()
	if !p.pty || in == nil {
		return errors.New("it has no terminal")
	}
	return setSize(in, cols, rows)
}

// stop signals the command. INT goes to what runs in front, like ctrl-c. The others go to
// everything the command started, wherever it moved to, and KILL follows after grace.
func (p *kproc) stop(sig string, grace time.Duration, reason string) error {
	p.mu.Lock()
	pid, exited, gone := p.st.Pid, p.exited, p.st.Gone
	if gone {
		p.mu.Unlock()
		return errors.New("it has already ended")
	}
	if sig != "INT" && !p.st.Ended && p.st.Reason == "" {
		p.st.Reason = reason
	}
	in := p.in
	p.mu.Unlock()
	until := time.Now().Add(grace + 5*time.Second)
	switch sig {
	case "INT":
		target := pid
		if p.pty && in != nil {
			if rc, err := in.SyscallConn(); err == nil {
				_ = rc.Control(func(fd uintptr) {
					if fg, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP); err == nil && fg > 0 {
						target = fg
					}
				})
			}
		}
		if exited && target == pid {
			return p.signalTree(syscall.SIGINT)
		}
		return unix.Kill(-target, syscall.SIGINT)
	case "HUP":
		return p.signalTree(syscall.SIGHUP)
	case "TERM":
		_ = p.signalTree(syscall.SIGTERM)
		if grace <= 0 {
			grace = stopGrace
		}
		for end := time.Now().Add(grace); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
			if len(p.tree()) == 0 {
				return nil
			}
		}
		fallthrough
	case "KILL":
		// A tree can grow while it is being killed: freeze it first, and trust only a second
		// look that finds nothing either.
		for empty := 0; empty < 2; time.Sleep(10 * time.Millisecond) {
			if len(p.tree()) == 0 {
				empty++
				continue
			}
			if empty = 0; time.Now().After(until) {
				return errors.New("some of its processes did not stop")
			}
			_ = p.signalTree(syscall.SIGSTOP)
			_ = p.signalTree(syscall.SIGKILL)
		}
		return nil
	}
	return errors.New("unknown signal")
}

func (p *kproc) signalTree(sig syscall.Signal) error {
	pids := p.tree()
	if len(pids) == 0 {
		return errors.New("it has already ended")
	}
	for _, pid := range pids {
		_ = unix.Kill(pid, sig)
	}
	return nil
}

type procStat struct {
	pid, ppid, sid int
	zombie         bool
}

func readStat(pid int) (procStat, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	i := bytes.LastIndexByte(b, ')')
	if err != nil || i < 0 {
		return procStat{}, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 4 {
		return procStat{}, false
	}
	ppid, _ := strconv.Atoi(f[1])
	sid, _ := strconv.Atoi(f[3])
	return procStat{pid, ppid, sid, f[0] == "Z" || f[0] == "X"}, true
}

func allProcs() []procStat {
	d, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	var out []procStat
	for _, n := range names {
		if pid, err := strconv.Atoi(n); err == nil {
			if s, ok := readStat(pid); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// tree lists the live processes of the command: its session, what descends from them, and
// anything that detached but still carries the command's mark in its environment.
func (p *kproc) tree() []int {
	all := allProcs()
	leader, self := p.status().Pid, os.Getpid()
	mark := []byte(envProc + "=" + p.id)
	in := map[int]bool{}
	for _, s := range all {
		if s.pid == self || s.pid == 1 {
			continue
		}
		if s.sid == leader || s.pid == leader {
			in[s.pid] = true
		} else if b, err := os.ReadFile("/proc/" + strconv.Itoa(s.pid) + "/environ"); err == nil && slices.ContainsFunc(bytes.Split(b, []byte{0}), func(v []byte) bool { return bytes.Equal(v, mark) }) {
			in[s.pid] = true
		}
	}
	for again := true; again; {
		again = false
		for _, s := range all {
			if !in[s.pid] && in[s.ppid] && s.pid != self {
				in[s.pid], again = true, true
			}
		}
	}
	var out []int
	for _, s := range all {
		if in[s.pid] && !s.zombie {
			out = append(out, s.pid)
		}
	}
	slices.Sort(out)
	return out
}

// reap collects the orphans that commands leave to the keeper. A zombie that someone here waits
// for is gone within moments, so only one that stays is an orphan.
func (k *keeper) reap() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGCHLD)
	self := os.Getpid()
	seen := map[int]time.Time{}
	for {
		if len(seen) == 0 {
			<-ch
		}
		time.Sleep(500 * time.Millisecond)
		now := map[int]time.Time{}
		for _, s := range allProcs() {
			if !s.zombie || s.ppid != self {
				continue
			}
			first, ok := seen[s.pid]
			switch {
			case !ok:
				now[s.pid] = time.Now()
			case time.Since(first) < 2*time.Second:
				now[s.pid] = first
			default:
				var ws syscall.WaitStatus
				_, _ = syscall.Wait4(s.pid, &ws, syscall.WNOHANG, nil)
			}
		}
		seen = now
	}
}

// readState reads what the script left: its directory, then its exported variables.
func readState(f *os.File, before []string) (dir string, set map[string]string, unset []string) {
	b, err := io.ReadAll(io.NewSectionReader(f, 0, 4<<20))
	if err != nil {
		return "", nil, nil
	}
	head, rest, ok := bytes.Cut(b, []byte{0})
	if !ok {
		return "", nil, nil
	}
	dir = strings.TrimSuffix(strings.TrimPrefix(string(head), "\n"), "\n")
	if !filepath.IsAbs(dir) {
		dir = ""
	}
	if len(rest) == 0 { // env could not run: keep the variables as they were
		return dir, nil, nil
	}
	was := map[string]string{}
	for _, kv := range before {
		k, v, _ := strings.Cut(kv, "=")
		was[k] = v
	}
	now, size := map[string]string{}, 0
	for _, kv := range bytes.Split(rest, []byte{0}) {
		k, v, ok := strings.Cut(string(kv), "=")
		if !ok || k == "" {
			continue
		}
		switch k {
		case "_", "SHLVL", "PWD", "OLDPWD", envProc, "LINES", "COLUMNS":
			continue
		}
		now[k] = v
		if old, had := was[k]; !had || old != v {
			if size += len(k) + len(v); size > maxEnv {
				continue
			}
			if set == nil {
				set = map[string]string{}
			}
			set[k] = v
		}
	}
	for k := range was {
		if _, ok := now[k]; !ok && k != envProc && k != "SHLVL" && k != "_" {
			unset = append(unset, k)
		}
	}
	slices.Sort(unset)
	return dir, set, unset
}

func signalName(s syscall.Signal) string {
	if n := unix.SignalName(s); n != "" {
		return n
	}
	return "signal " + strconv.Itoa(int(s))
}

func openPTY(cols, rows int) (master, slave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(fd), "ptmx")
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		master.Close()
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	sfd, err := unix.Open("/dev/pts/"+strconv.Itoa(n), unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave = os.NewFile(uintptr(sfd), "pts")
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}
	if err = setSize(slave, cols, rows); err != nil {
		master.Close()
		slave.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

func setSize(f *os.File, cols, rows int) error {
	if cols < 2 || rows < 2 || cols > 1000 || rows > 1000 {
		return errors.New("the size must be 2 to 1000 columns and rows")
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var ierr error
	err = rc.Control(func(fd uintptr) {
		ierr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(cols), Row: uint16(rows)})
	})
	return errors.Join(err, ierr)
}
