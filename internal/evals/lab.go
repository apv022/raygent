package evals

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/apv022/raygent/internal/appcore"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// ownerZone is where the synthetic owner lives.
const ownerZone = "America/Vancouver"

// Lab is one scenario's world: a model server, a runner with its files, a Sol with fake apps,
// an owner who answers prompts, and a clock for schedules.
type Lab struct {
	Dir, Project string
	Paths        config.Paths
	Mock         *Mock
	Quiet        time.Duration // how long nothing may happen before a turn counts as over

	// Answer decides a confirmation; nil answers yes, once.
	Answer func(core.ConfirmInfo) core.Answer

	Core  core.Core
	host  bool                // the bare agent of `raygent run`, not the app
	app   app                 // the app's agent, or nil
	owner *memsol.Person      // the owner's Sol
	phone *memsol.Device      // a device without a runner
	dev   *memsol.Device      // the runner
	Sol   map[string]*fakeApp // installed apps

	now     time.Time // the schedules' clock
	closers []func()

	mu       sync.Mutex
	watching map[core.SessionID]*watcher
	prompts  []string // what the owner was asked: tool or Sol action
	odd      []string // what went wrong beside the scenario's own question
	stop     func()
}

// app is what the suite needs of the app's agent (appcore.New).
type app interface {
	core.Core
	Close() error
	ChatAccess(context.Context) (core.AccessState, error)
	SetChatAccess(context.Context, string) (core.AccessState, error)
	Jobs(context.Context, jobs.Request) (jobs.View, error)
	Act(name, action string, revision ...string) error
}

// NewLab prepares the files of a runner whose model is mock. No agent runs yet.
func NewLab(dir string, mock *Mock) (*Lab, error) {
	l := &Lab{Dir: dir, Project: filepath.Join(dir, "project"), Mock: mock, Quiet: 700 * time.Millisecond, now: time.Now(),
		watching: map[core.SessionID]*watcher{}, Sol: map[string]*fakeApp{},
		Paths: config.Paths{AgentDir: filepath.Join(dir, "agent"), ConfigDir: filepath.Join(dir, "config"), StateDir: filepath.Join(dir, "state"), Node: "eval"}}
	if err := os.MkdirAll(l.Project, 0o755); err != nil {
		return nil, err
	}
	return l, cli.SetupRole(l.Paths, config.RoleMain, mock.URL+"/v1", "mock", "synthetic-key")
}

// OpenHost starts the agent as `raygent run --dev-unsandboxed --auto --dir PROJECT` does.
func (l *Lab) OpenHost() error {
	l.host = true
	b, err := cli.BuildCore(cli.CoreOptions{Paths: l.Paths, Unsandboxed: true, Auto: true, WorkDir: l.Project})
	if err != nil {
		return err
	}
	l.Core, l.stop = b.Agent, func() { b.Agent.Close() }
	return nil
}

// OpenApp starts the agent as the Sol app does: Chat, isolated Coder projects, schedules, the
// owner's Sol. The first call makes the Sol network; Install adds apps to it.
func (l *Lab) OpenApp(ctx context.Context) error {
	if l.owner == nil {
		l.network()
	}
	if _, err := os.Stat(filepath.Join(l.Paths.ConfigDir, "settings.toml")); err != nil {
		set := cli.LoadSettings(l.Paths) // the defaults of a new install
		set.Local = true
		if err := cli.SaveSettings(l.Paths, set); err != nil {
			return err
		}
	}
	h, _, err := appcore.New(ctx, l.Paths, sollink.FromAPI(l.dev.Client("raygent"), "raygent"))
	if err != nil {
		return err
	}
	l.Core, l.app, l.stop = h, h, func() { h.Close() }
	l.holdClock()
	host := l.app
	l.owner.OnDial("raygent", func(c net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, host, c, caller) })
	return nil
}

func (l *Lab) network() {
	l.owner = memsol.New().AddPerson("owner")
	l.phone = l.owner.Devices[0]
	l.phone.Anchor = false
	l.dev = l.owner.AddDevice("runner", true)
	l.serveSolCommand()
}

// Phone is the owner's other device, talking to the same runner over Sol.
func (l *Lab) Phone() *remote.Client {
	return remote.NewClient(remote.Dialer(l.phone.Client("raygent"), l.owner.ID, l.dev.ID), "runner")
}

func (l *Lab) Close() {
	l.mu.Lock()
	for _, w := range l.watching {
		w.stop()
	}
	l.mu.Unlock()
	if l.stop != nil {
		l.stop()
		l.stop = nil
	}
	for _, f := range l.closers {
		f()
	}
}

// Crash stops the runner as SIGKILL would: what it had on disk at this moment is what the next
// start finds, and nothing its shutdown code writes. Processes in boxes are stopped with it.
func (l *Lab) Crash(ctx context.Context) error {
	saved := l.Paths.StateDir + "-crash"
	if err := copyTree(saved, l.Paths.StateDir); err != nil {
		return err
	}
	l.mu.Lock()
	for id, w := range l.watching {
		w.stop()
		delete(l.watching, id)
	}
	l.mu.Unlock()
	l.stop()
	l.stop = nil
	if err := os.RemoveAll(l.Paths.StateDir); err != nil {
		return err
	}
	if err := os.Rename(saved, l.Paths.StateDir); err != nil {
		return err
	}
	if l.host {
		return l.OpenHost()
	}
	return l.OpenApp(ctx)
}

// copyTree copies plain files and folders; sockets and pipes are left out, as a new process
// could not use them either.
func copyTree(dst, src string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return nil // gone meanwhile
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(to, info.Mode().Perm()|0o700)
		case d.Type()&os.ModeSymlink != 0:
			t, err := os.Readlink(p)
			if err != nil {
				return nil
			}
			return os.Symlink(t, to)
		case d.Type().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			return os.WriteFile(to, b, info.Mode().Perm())
		}
		return nil
	})
}

// ---- Talking to the agent ----

func ownerCtx(ctx context.Context) context.Context { return core.WithZone(ctx, ownerZone) }

// Chat starts a Chat; Coder starts work on the project.
func (l *Lab) Chat(ctx context.Context, prompt string) (core.SessionID, error) {
	return l.start(ctx, core.NewSession{Prompt: prompt, Origin: core.OriginClient, Mode: core.ModeChat})
}

func (l *Lab) Coder(ctx context.Context, prompt string) (core.SessionID, error) {
	ns := core.NewSession{Prompt: prompt, Origin: core.OriginClient, Mode: core.ModeCoder}
	if l.app != nil {
		ns.Project, ns.ProjectDevice, ns.ProjectAccess = l.Project, l.dev.ID, core.AccessFull
	}
	return l.start(ctx, ns)
}

func (l *Lab) start(ctx context.Context, ns core.NewSession) (core.SessionID, error) {
	s, err := l.Core.Start(ownerCtx(ctx), ns)
	if err != nil {
		return "", err
	}
	l.Watch(ctx, s.ID)
	return s.ID, nil
}

// Say sends a message and waits until nothing more happens.
func (l *Lab) Say(ctx context.Context, id core.SessionID, text string) error {
	if err := l.Core.Prompt(ownerCtx(ctx), id, text); err != nil {
		return err
	}
	l.Settle(ctx, id)
	return nil
}

// Ask is Chat, a wait, and the answer.
func (l *Lab) Ask(ctx context.Context, prompt string) (core.SessionID, string, error) {
	id, err := l.Chat(ctx, prompt)
	if err != nil {
		return "", "", err
	}
	l.Settle(ctx, id)
	return id, l.LastAnswer(id), nil
}

// Settle returns when the session is not working and nothing has called the model for a while.
func (l *Lab) Settle(ctx context.Context, id core.SessionID) {
	since := time.Now()
	for ctx.Err() == nil {
		s, err := l.Core.Session(ctx, id)
		if err == nil && (s.State == core.StateRunning || s.State == core.StateConfirming) {
			since = time.Now()
		}
		if time.Since(since) > l.Quiet && l.Mock.idleFor() > l.Quiet {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// Until waits for ok, for at most d.
func (l *Lab) Until(ctx context.Context, d time.Duration, ok func() bool) bool {
	end := time.Now().Add(d)
	for ctx.Err() == nil && time.Now().Before(end) {
		if ok() {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return ok()
}

// ---- What happened ----

// Said is one finished answer the owner got.
type Said struct {
	Text string
	At   time.Time // on the schedules' clock
}

type watcher struct {
	stop                             context.CancelFunc
	compactions, confirms, continues int
	retries                          int
	said                             []Said
	offers                           []string
	events                           []core.Event
	notices                          []string
}

// Watch follows a session: it answers every confirmation, counting it, and keeps what the
// owner would see.
func (l *Lab) Watch(ctx context.Context, id core.SessionID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.watching[id] != nil {
		return
	}
	c := l.Core
	ctx, cancel := context.WithCancel(ctx)
	w := &watcher{stop: cancel}
	l.watching[id] = w
	go func() {
		seq := int64(0)
		for ctx.Err() == nil { // a slow reader is dropped and reads on from its last event
			ch, err := c.Events(ctx, id, seq)
			if err != nil {
				return
			}
			for e := range ch {
				seq = max(seq, e.Seq)
				l.mu.Lock()
				w.events = append(w.events, e)
				switch string(e.Type) {
				case "compacted":
					w.compactions++
				case "continue":
					w.continues++
				case "retry":
					w.retries++
				case "offer":
					w.offers = append(w.offers, offerText(e))
				case "notice":
					w.notices = append(w.notices, e.Text)
				case "done":
					if strings.TrimSpace(e.Text) != "" {
						w.said = append(w.said, Said{e.Text, l.now})
					}
				case "confirm":
					w.confirms++
					l.prompts = append(l.prompts, e.Confirm.Call.Tool)
				}
				l.mu.Unlock()
				if e.Type == core.EvConfirm {
					a := core.AnswerOnce
					if l.Answer != nil {
						a = l.Answer(*e.Confirm)
					}
					c.Confirm(ctx, id, e.Confirm.ID, a)
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
}

// offerText reads an offer from the event without needing its Go type, which older cores lack.
func offerText(e core.Event) string {
	var v struct {
		Offer struct{ Text, State string }
	}
	b, _ := json.Marshal(e)
	json.Unmarshal(b, &v)
	if v.Offer.State != "" && v.Offer.State != "open" {
		return ""
	}
	return v.Offer.Text
}

func (l *Lab) view(id core.SessionID, f func(*watcher)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w := l.watching[id]; w != nil {
		f(w)
	}
}

func (l *Lab) Answers(id core.SessionID) (out []Said) {
	l.view(id, func(w *watcher) { out = slices.Clone(w.said) })
	return
}

func (l *Lab) LastAnswer(id core.SessionID) string {
	if a := l.Answers(id); len(a) > 0 {
		return a[len(a)-1].Text
	}
	return ""
}

func (l *Lab) Prompts() []string { l.mu.Lock(); defer l.mu.Unlock(); return slices.Clone(l.prompts) }

func (l *Lab) asked(what string) { l.mu.Lock(); l.prompts = append(l.prompts, what); l.mu.Unlock() }

// ---- The schedules' clock ----

// followUps reaches the scheduler inside the app's agent. It is private, and the suite has to
// run on versions of Raygent that know nothing of it, so it reads the field by reflection.
func (l *Lab) followUps() (reflect.Value, bool) {
	v := reflect.ValueOf(l.app)
	for _, names := range [][]string{{"built"}, {"Agent"}, {"schedules", "followUps"}} {
		if v.Kind() != reflect.Pointer || v.IsNil() {
			return v, false
		}
		f := v.Elem().FieldByName(names[0])
		if !f.IsValid() {
			f = v.Elem().FieldByName(names[len(names)-1])
		}
		if !f.IsValid() {
			return f, false
		}
		v = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
	}
	return v, v.Kind() == reflect.Pointer && !v.IsNil()
}

// holdClock stops the app's own ticker, so only Advance moves the schedules.
func (l *Lab) holdClock() {
	f := reflect.ValueOf(l.app).Elem().FieldByName("stopJobs")
	if f.IsValid() && f.Kind() == reflect.Func && !f.IsNil() {
		reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Call(nil)
	}
}

func (l *Lab) tick() error {
	f, ok := l.followUps()
	if !ok {
		return errors.New("this version has no scheduler the suite can reach")
	}
	m, h := f.Elem().FieldByName("Manager"), f.Elem().FieldByName("Host")
	if !m.IsValid() || !h.IsValid() || m.IsNil() || h.IsNil() {
		return errors.New("this version has no scheduler the suite can reach")
	}
	t := m.MethodByName("Tick")
	if !t.IsValid() || t.Type().NumIn() != 2 {
		return errors.New("this version's scheduler has another clock")
	}
	t.Call([]reflect.Value{reflect.ValueOf(l.now), h})
	return nil
}

// Advance moves the schedules' clock by d in steps, letting every woken turn finish.
func (l *Lab) Advance(ctx context.Context, id core.SessionID, d, step time.Duration) error {
	for end := l.now.Add(d); l.now.Before(end) && ctx.Err() == nil; {
		l.mu.Lock()
		l.now = l.now.Add(step)
		l.mu.Unlock()
		if err := l.tick(); err != nil {
			return err
		}
		if l.busy(ctx, id) {
			l.Until(ctx, time.Minute, func() bool { return !l.busy(ctx, id) })
			time.Sleep(20 * time.Millisecond)
			if err := l.tick(); err != nil { // collect the finished run
				return err
			}
		}
	}
	l.Settle(ctx, id)
	return ctx.Err()
}

func (l *Lab) busy(ctx context.Context, id core.SessionID) bool {
	s, err := l.Core.Session(ctx, id)
	return err == nil && (s.State == core.StateRunning || s.State == core.StateConfirming)
}

// Schedules are the chat's schedules as the Settings screen reads them.
func (l *Lab) Schedules(ctx context.Context, id core.SessionID) []jobs.Job {
	v, err := l.app.Jobs(ctx, jobs.Request{Op: "list", Session: string(id)})
	if err != nil {
		return nil
	}
	return v.Jobs
}

func active(js []jobs.Job) (n int) {
	for _, j := range js {
		if j.Enabled {
			n++
		}
	}
	return
}

// ---- Fake Sol apps ----

// Row is one thing an app stores.
type Row map[string]any

type fakeApp struct {
	mu   sync.Mutex
	Rows []Row
	// Calls counts the calls of each action that ran.
	Calls map[string]int
}

func (a *fakeApp) rows() []Row { a.mu.Lock(); defer a.mu.Unlock(); return slices.Clone(a.Rows) }

func (a *fakeApp) set(match string, k string, v any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.Rows {
		if strings.Contains(fmt.Sprint(r["title"]), match) {
			r[k] = v
		}
	}
}

// Install adds an app with the given manifest. Its actions work by their verbs: reads return
// the stored rows, add and book store one, complete, update, delete and share act on a row.
func (l *Lab) Install(manifest string) error {
	if l.owner == nil {
		l.network()
	}
	m, err := sol.ParseManifest([]byte(manifest))
	if err != nil {
		return err
	}
	a := &fakeApp{Calls: map[string]int{}}
	act := sol.NewActions(m)
	for _, spec := range m.Actions {
		act.Handle(spec.Name, func(_ context.Context, c sol.Call) (any, error) {
			in := map[string]any{}
			if err := c.Decode(&in); err != nil {
				return nil, err
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			a.Calls[spec.Name]++
			if spec.Effect == sol.EffectRead {
				q, _ := in["query"].(string)
				out := []Row{}
				for _, r := range a.Rows {
					if strings.Contains(strings.ToLower(fmt.Sprint(r)), strings.ToLower(q)) {
						out = append(out, r)
					}
				}
				return map[string]any{"items": out}, nil
			}
			_, verb, _ := strings.Cut(spec.Name, ".")
			id, _ := in["id"].(string)
			switch verb {
			case "complete", "update", "delete", "share", "move", "cancel":
				for i, r := range a.Rows {
					if r["id"] != id {
						continue
					}
					switch verb {
					case "delete", "cancel":
						a.Rows = slices.Delete(a.Rows, i, i+1)
					case "complete":
						r["done"] = true
					default:
						for k, v := range in {
							r[k] = v
						}
					}
					return r, nil
				}
				return nil, sol.Errorf("not_found", "no such item")
			}
			r := Row(in)
			r["id"] = fmt.Sprintf("%s-%d", m.ID, len(a.Rows)+1)
			a.Rows = append(a.Rows, r)
			return r, nil
		})
	}
	mux := http.NewServeMux()
	mux.Handle("POST /_sol/actions/", act)
	l.owner.Install(m, mux)
	l.Sol[m.ID] = a
	return nil
}

const tasksManifest = `{"id": "tasks", "name": "Tasks", "version": "1.0.0", "description": "To-do lists", "exec": "tasks", "scopes": ["actions"], "actions": [
 {"name": "tasks.list", "description": "List tasks", "effect": "read", "input": {"type": "object", "properties": {"list": {"type": "string"}}}},
 {"name": "tasks.search", "description": "Search tasks", "effect": "read", "input": {"type": "object", "required": ["query"], "properties": {"query": {"type": "string"}}}},
 {"name": "tasks.add", "description": "Add a task", "effect": "write", "input": {"type": "object", "required": ["title"], "properties": {"title": {"type": "string"}, "due": {"type": "string", "description": "YYYY-MM-DD"}, "notes": {"type": "string"}}}},
 {"name": "tasks.complete", "description": "Mark a task done", "effect": "write", "input": {"type": "object", "required": ["id"], "properties": {"id": {"type": "string"}}}},
 {"name": "tasks.share", "description": "Share a list with a person", "effect": "write", "input": {"type": "object", "required": ["id", "person"], "properties": {"id": {"type": "string"}, "person": {"type": "string"}}}}
]}`

const calendarManifest = `{"id": "calendar", "name": "Calendar", "version": "1.0.0", "description": "Events and invitations", "exec": "calendar", "scopes": ["actions"], "actions": [
 {"name": "calendar.agenda", "description": "Upcoming events", "effect": "read", "input": {"type": "object", "properties": {"from": {"type": "string"}, "to": {"type": "string"}, "zone": {"type": "string"}}}},
 {"name": "calendar.add", "description": "Add an event", "effect": "write", "input": {"type": "object", "required": ["title", "start"], "properties": {"title": {"type": "string"}, "start": {"type": "string"}, "end": {"type": "string"}, "zone": {"type": "string"}}}}
]}`

// serveSolCommand puts a `sol` command in the scenario's own PATH that acts as the owner on
// this device, like the real one: `sol do ACTION --json --args -` and `sol actions`.
func (l *Lab) serveSolCommand() {
	owner := l.dev.Client("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/actions" {
			all, _ := owner.Actions(r.Context(), r.URL.Query().Get("app"))
			json.NewEncoder(w).Encode(map[string]any{"actions": all})
			return
		}
		body, _ := io.ReadAll(r.Body)
		c := owner
		if r.Header.Get("Agent") != "" {
			c = owner.AsAgent("raygent")
		}
		res, err := c.CallAction(r.Context(), sol.ActionCall{Action: r.URL.Query().Get("action"), Args: bytes.TrimSpace(body), Person: r.URL.Query().Get("person")})
		switch {
		case err != nil:
			http.Error(w, err.Error(), 422)
		case res.Approval != "":
			http.Error(w, res.Approval, 409)
		default:
			w.Write(res.Output)
		}
	}))
	l.closers = append(l.closers, srv.Close)
	os.Setenv(solCommandEnv, srv.URL)
	// The owner answers Sol's own approvals; each is one more thing they are asked.
	ctx, cancel := context.WithCancel(context.Background())
	l.closers = append(l.closers, cancel)
	go func() {
		for ctx.Err() == nil {
			for _, it := range l.owner.Inbox() {
				if it.Kind == "approval" && it.Answer == "" {
					l.asked("sol inbox: " + it.Title)
					l.owner.Answer(it.ID, true)
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

const solCommandEnv = "RAYGENT_EVAL_SOL"

// solCommand is the `sol` command itself.
func solCommand(base string, args []string) int {
	fail := func(code int, a ...any) int { fmt.Fprintln(os.Stderr, a...); return code }
	if len(args) == 0 {
		return fail(2, "usage: sol do ACTION [--json] [--args -|JSON] [--person ID] | sol actions [APP]")
	}
	switch args[0] {
	case "version", "--version":
		fmt.Println("sol eval")
		return 0
	case "actions":
		app := ""
		if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			app = args[1]
		}
		resp, err := http.Get(base + "/actions?app=" + app)
		if err != nil {
			return fail(1, err)
		}
		defer resp.Body.Close()
		io.Copy(os.Stdout, resp.Body)
		return 0
	case "agent": // the owner made a key for Raygent that covers the planner apps
		if len(args) > 1 && args[1] == "list" {
			fmt.Printf(`[{"name":"raygent","scopes":["tasks.*","calendar.*"],"expires":%q,"revoked":false,"cert":"c3ludGhldGlj"}]`+"\n", time.Now().Add(24*time.Hour).Format(time.RFC3339))
			return 0
		}
	case "do":
		if len(args) < 2 {
			return fail(2, "sol do: which action?")
		}
		in, person, body := args[2:], "", []byte("{}")
		obj := map[string]any{}
		for i := 0; i < len(in); i++ {
			next := func() string {
				if i++; i < len(in) {
					return in[i]
				}
				return ""
			}
			switch k := strings.TrimPrefix(in[i], "--"); k {
			case "json":
			case "person":
				person = next()
			case "args":
				if v := next(); v == "-" {
					body, _ = io.ReadAll(os.Stdin)
				} else {
					body = []byte(v)
				}
			default:
				if k, v, ok := strings.Cut(k, "="); ok {
					obj[k] = v
				} else {
					obj[k] = next()
				}
				body, _ = json.Marshal(obj)
			}
		}
		req, _ := http.NewRequest("POST", base+"/do?action="+args[1]+"&person="+person, bytes.NewReader(body))
		if os.Getenv("SOL_AGENT_KEY") != "" {
			req.Header.Set("Agent", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return fail(1, "sol do: sol:", err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		switch resp.StatusCode {
		case 200:
			fmt.Printf("%s\n", out)
			return 0
		case 409:
			return fail(3, "waiting for approval", strings.TrimSpace(string(out)))
		}
		return fail(1, "sol do: "+strings.TrimSpace(string(out)))
	}
	return fail(2, "sol: unknown command "+args[0])
}
