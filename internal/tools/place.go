package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/fileops"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/sandbox"
)

// place is where one kind of session works: this machine itself (Host), a Coder container or the
// Chat Workbox (Podman). The shell, process and file tools are the same everywhere; only the place
// differs, and at says which one a session is in now (docs/EXECUTION.md).
//
// In a container the file tools run inside it, next to the shell, so its mounts are the boundary
// for both and a link leads no further than the shell gets. On this machine they run here, with
// the paths resolved first and the private files refused.
type place struct {
	cfg   *Config
	chat  bool
	start string // where a new session's shell is
	boxes boxes  // nil: no shell here, only this machine's files

	onHost *place // the same tools on the device itself, for sessions the owner put there
	local  bool   // this is that place
}

// at is the place of a session's calls now. A session on Host never falls back to a container,
// nor one in a container to Host: where its place cannot be had, its calls fail with the reason.
func (p *place) at(s *Session) *place {
	if p.onHost == nil || s == nil || s.OnHost == nil || !s.OnHost() {
		return p
	}
	h := *p.onHost
	h.start = cmp.Or(s.Folder, h.start)
	return &h
}

// hostPlace is the device as its ordinary user.
func (c *Config) hostPlace() *place {
	p := &place{cfg: c, local: true, start: c.HostDir}
	if c.Host != nil {
		p.boxes = c.Host
	}
	if p.start == "" {
		p.start, _ = os.UserHomeDir()
	}
	return p
}

// unavailable is why nothing can work here, nil when it can.
func (p *place) unavailable() error {
	if p.local && p.boxes == nil {
		return fmt.Errorf("the Host shell is not available on this device: %s. Nothing was run, and nothing ran in Podman instead", cmp.Or(p.cfg.NoHost, "it is not set up"))
	}
	return nil
}

type boxes interface {
	Box(ctx context.Context, session string) (proc.Box, error)
	Mount(session string) string
}

// host reports whether paths are this machine's own. The Chat Workbox never is: without its box
// it has no files at all.
func (p *place) host() bool {
	return p.local || !p.chat && (p.boxes == nil || p.boxes.Mount("") == sandbox.HostMount)
}

// dir is the session's working folder.
func (p *place) dir(s *Session) string {
	if d := s.ShellDir(); d != "" {
		return d
	}
	return p.start
}

var errNoBox = errors.New("no runner is configured here. Nothing was run")

func (p *place) box(ctx context.Context, session string) (proc.Box, error) {
	if err := p.unavailable(); err != nil {
		return nil, err
	}
	if p.boxes == nil {
		return nil, errNoBox
	}
	if p.cfg.Procs == nil {
		return nil, errors.New("no process manager is set up")
	}
	return p.boxes.Box(ctx, session)
}

// path is what a file argument means: the path the tool uses, and the one the rules decide on.
// Rules are written for this machine's paths, so /work in a container is judged as the folder
// mounted there.
func (p *place) path(s *Session, arg string, write bool) (use, rule string, err error) {
	if strings.TrimSpace(arg) == "" {
		return "", "", errors.New("path is empty")
	}
	if strings.ContainsRune(arg, 0) {
		return "", "", errors.New("path contains a NUL byte")
	}
	if err := p.unavailable(); err != nil {
		return "", "", err
	}
	if p.host() {
		if arg == "~" || strings.HasPrefix(arg, "~/") {
			if h, err := os.UserHomeDir(); err == nil {
				arg = h + arg[1:]
			}
		}
		r, err := ResolvePath(cmp.Or(p.dir(s), p.cfg.base()), arg)
		if err != nil {
			return "", "", err
		}
		if err := p.cfg.checkHost(r, write); err != nil {
			return "", "", err
		}
		return r, r, nil
	}
	use = arg
	if !path.IsAbs(arg) && !strings.HasPrefix(arg, "~") {
		use = path.Join(p.dir(s), arg)
	}
	use = path.Clean(use)
	id := ""
	if s != nil {
		id = s.ID
	}
	return use, p.seenFrom(id, use), nil
}

// seenFrom maps a path in a container to this machine's, following links the way the container
// would. Paths outside the mount have no counterpart and stay as they are.
func (p *place) seenFrom(session, box string) string {
	root := ""
	if p.boxes != nil {
		root = p.boxes.Mount(session)
	}
	if root == "" {
		return box
	}
	todo := strings.Split(strings.Trim(box, "/"), "/")
	at := "/"
	for links := 0; len(todo) > 0; {
		c := todo[0]
		todo = todo[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			at = path.Dir(at)
			continue
		}
		next := path.Join(at, c)
		if rel, ok := strings.CutPrefix(next, "/work/"); ok && links < 40 {
			if to, err := os.Readlink(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
				links++
				if path.IsAbs(to) {
					at = "/"
				}
				todo = append(strings.Split(strings.Trim(to, "/"), "/"), todo...)
				continue
			}
		}
		at = next
	}
	if at == "/work" {
		return root
	}
	if rel, ok := strings.CutPrefix(at, "/work/"); ok {
		return filepath.Join(root, filepath.FromSlash(rel))
	}
	return at
}

// file is do for the model.
func (p *place) file(ctx context.Context, s *Session, q fileops.Request) Result {
	r, err := p.do(ctx, s, q)
	if err != nil {
		return errorf("%v", err)
	}
	return Result{Output: r.Text, IsError: r.Error}
}

// do runs one file operation where the session's files are.
func (p *place) do(ctx context.Context, s *Session, q fileops.Request) (r fileops.Result, err error) {
	q.Dir = cmp.Or(p.dir(s), p.cfg.base())
	if p.host() {
		q.NoFollow = true
		q.Check = func(f string) (string, error) {
			r, err := ResolvePath("/", f)
			if err == nil {
				err = p.cfg.checkHost(r, true)
			}
			return r, err
		}
		q.Allow = func(f string) bool {
			return p.cfg.checkHost(f, false) == nil && (s == nil || s.CanRead == nil || s.CanRead(f))
		}
		at := q.Path
		if at == "" {
			at = q.Dir
		}
		err = p.cfg.fsAs(at, func() error { r = fileops.Do(ctx, q); return nil })
		return r, err
	}
	ctx, stop := context.WithTimeout(ctx, 90*time.Second)
	defer stop()
	box, err := p.box(ctx, s.ID)
	if err != nil {
		return r, err
	}
	b, err := json.Marshal(q)
	if err != nil {
		return r, err
	}
	if b, err = p.cfg.Procs.File(ctx, box, b); err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("the box gave no answer that makes sense: %w", err)
	}
	return r, nil
}

// placeOf is where a kind of session works.
func (s *Set) placeOf(sess *Session, chat bool) *place {
	if t, ok := s.Lookup("read", chat).(boxed); ok {
		return t.where().at(sess)
	}
	if sess != nil && sess.OnHost != nil && sess.OnHost() {
		return s.cfg.hostPlace()
	}
	return &place{cfg: &s.cfg, chat: chat, start: s.cfg.base()}
}

// ShellFolder is the session's working folder, as its shell sees it.
func (s *Set) ShellFolder(sess *Session, chat bool) string { return s.placeOf(sess, chat).dir(sess) }

// ReadRaw returns a whole file where the session works, for the engine's own work on calls the
// rules already allowed. A missing file is os.ErrNotExist.
func (s *Set) ReadRaw(ctx context.Context, sess *Session, chat bool, path string, limit int) ([]byte, error) {
	p := s.placeOf(sess, chat)
	use, _, err := p.path(sess, path, false)
	if err != nil {
		return nil, err
	}
	r, err := p.do(ctx, sess, fileops.Request{Op: "raw", Path: use, Limit: limit})
	switch {
	case err != nil:
		return nil, err
	case r.Missing:
		return nil, fmt.Errorf("%s: %w", path, os.ErrNotExist)
	case r.Error:
		return nil, errors.New(r.Text)
	}
	return r.Data, nil
}

// WriteRaw replaces a whole file where the session works, like ReadRaw.
func (s *Set) WriteRaw(ctx context.Context, sess *Session, chat bool, path string, data []byte) error {
	p := s.placeOf(sess, chat)
	use, _, err := p.path(sess, path, true)
	if err != nil {
		return err
	}
	if data == nil {
		data = []byte{}
	}
	r, err := p.do(ctx, sess, fileops.Request{Op: "write", Path: use, Data: data})
	if err == nil && r.Error {
		err = errors.New(r.Text)
	}
	return err
}

// HostStart is where a session on Host starts without a project.
func (c *Config) HostStart() string { return c.hostPlace().start }

// HostPath is a path of the device as the file tools would use it, dir being where it starts.
func (s *Set) HostPath(dir, name string) (string, error) {
	p := s.cfg.hostPlace()
	p.start = dir
	r, _, err := p.path(nil, name, false)
	return r, err
}

// checkHost refuses the files no tool may touch on this machine: keys, the rules, the state of
// sessions and commands, and Sol's own. p must be resolved.
func (c *Config) checkHost(p string, write bool) error {
	if err := checkReadable(c.SecretsPath, p); err != nil {
		return err
	}
	private := append([]string(nil), c.Private...)
	for _, d := range []string{c.AgentDir, c.stateDir()} {
		if d == "" {
			continue
		}
		private = append(private, filepath.Join(d, "rules"))
		for _, n := range []string{"sessions", "metrics", "coder-projects"} {
			private = append(private, filepath.Join(d, n))
		}
		if write {
			if err := checkWritable(d, p); err != nil {
				return err
			}
		}
	}
	for _, d := range private {
		if d == "" {
			continue
		}
		if r, err := ResolvePath("/", d); err == nil {
			d = r
		}
		// A work folder inside such a folder (Raygent as a Sol app) is still the work folder.
		open := func(w string) bool { return w != d && within(d, w) && within(w, p) }
		if within(d, p) && !open(c.base()) && !open(c.workspace()) {
			return fmt.Errorf("refused: %s is private to Raygent (hard floor)", d)
		}
	}
	return nil
}
