// Package coding owns native coding sessions on the selected host. A client
// disconnect only cancels a watch. No request is ever replayed on startup.
package coding

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Request addresses exactly one host. Token is stable across uncertain retries.
type Request struct {
	Host, Op, ID, Token, Runner, Project, Prompt string
	After                                        int64
}

// Job is the bounded, owner-only transcript. It contains no request prompt or usage data.
type Job struct {
	ID, Runner, Project, Native, State, Output string
	Updated                                    int64
}

// View is a list with the selected detail and a cursor for the next change.
type View struct {
	Jobs    []Job
	Detail  *Job
	Version int64
}

// Service is implemented by the host and its Sol client.
type Service interface {
	Coding(context.Context, Request) (View, error)
}

// Run starts exactly one provider process. The callback records only displayable events.
type Run func(context.Context, Job, string, func(native, text, state string)) error

type record struct {
	Jobs    map[string]Job
	Seen    map[string]string
	Version int64
}

// Manager serializes launches and persists intent before any provider sees it.
type Manager struct {
	sync.Mutex
	path   string
	run    Run
	data   record
	wake   chan struct{}
	active map[string]context.CancelFunc
	fault  error
}

var valid = regexp.MustCompile("^[a-zA-Z0-9_-]{8,100}$")
var project = regexp.MustCompile("^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,79}$")

// Open reads local checkpoints. An interrupted host never resumes on its own.
func Open(dir string, run Run) *Manager {
	m := &Manager{path: filepath.Join(dir, "sessions.json"), run: run, wake: make(chan struct{}), active: map[string]context.CancelFunc{}, data: record{map[string]Job{}, map[string]string{}, 1}}
	b, e := os.ReadFile(m.path)
	if errors.Is(e, os.ErrNotExist) {
		return m
	}
	if e != nil || json.Unmarshal(b, &m.data) != nil || m.data.Jobs == nil || m.data.Seen == nil {
		m.fault = errors.New("coding history unavailable")
		return m
	}
	for id, j := range m.data.Jobs {
		if busy(j.State) {
			j.State = "interrupted"
			m.data.Jobs[id] = j
			m.data.Version++
		}
	}
	return m
}
func busy(s string) bool { return s == "active" || s == "stopping" || s == "blocked" }
func (m *Manager) save(j Job) error {
	j.Updated = time.Now().UnixMilli()
	m.data.Jobs[j.ID] = j
	m.data.Version++
	close(m.wake)
	m.wake = make(chan struct{})
	b, e := json.Marshal(m.data)
	if e == nil {
		e = os.MkdirAll(filepath.Dir(m.path), 0700)
	}
	if e == nil {
		e = os.WriteFile(m.path+".tmp", b, 0600)
	}
	if e == nil {
		e = os.Rename(m.path+".tmp", m.path)
	}
	if e != nil {
		m.fault = errors.New("cannot save local session checkpoint")
	}
	return m.fault
}
func (m *Manager) view(id string) View {
	v := View{Version: m.data.Version, Jobs: []Job{}}
	for _, j := range m.data.Jobs {
		if j.ID == id {
			detail := j
			v.Detail = &detail
		}
		j.Output = ""
		v.Jobs = append(v.Jobs, j)
	}
	sort.Slice(v.Jobs, func(i, j int) bool { return v.Jobs[i].Updated > v.Jobs[j].Updated })
	return v
}

// Coding handles explicit owner controls and blocking watches.
func (m *Manager) Coding(ctx context.Context, q Request) (View, error) {
	m.Lock()
	defer m.Unlock()
	if m.fault != nil {
		return View{}, m.fault
	}
	j, ok := m.data.Jobs[q.ID]
	switch q.Op {
	case "list":
	case "watch":
		if q.After == m.data.Version {
			wake := m.wake
			m.Unlock()
			select {
			case <-ctx.Done():
				m.Lock()
				return View{}, ctx.Err()
			case <-wake:
			case <-time.After(20 * time.Second):
			}
			m.Lock()
		}
	case "stop":
		if !ok {
			return View{}, errors.New("unknown session")
		}
		if cancel := m.active[j.ID]; cancel != nil {
			j.State = "stopping"
			cancel()
			if err := m.save(j); err != nil {
				return View{}, err
			}
		}
	case "start", "resume":
		if !valid.MatchString(q.Token) || strings.TrimSpace(q.Prompt) == "" || len(q.Prompt) > 64000 {
			return View{}, errors.New("request ID and prompt required")
		}
		if id, seen := m.data.Seen[q.Token]; seen {
			return m.view(id), nil
		}
		if q.Op == "start" {
			if !project.MatchString(q.Project) || (q.Runner != "codex" && q.Runner != "claude") {
				return View{}, errors.New("choose a runner and a single workspace subfolder")
			}
			j = Job{ID: q.Token, Runner: q.Runner, Project: q.Project}
		} else if !ok || !valid.MatchString(j.Native) || busy(j.State) || j.State == "interrupted" {
			return View{}, errors.New("cannot resume without a confirmed idle native session")
		}
		for _, other := range m.data.Jobs {
			if other.Project == j.Project && (busy(other.State) || other.State == "interrupted") {
				return View{}, errors.New("project already has a writer or unconfirmed interruption")
			}
		}
		if ctx.Err() != nil {
			return View{}, ctx.Err()
		}
		if m.run == nil {
			return View{}, errors.New("native runners disabled")
		}
		m.data.Seen[q.Token] = j.ID
		j.State = "active"
		if err := m.save(j); err != nil {
			return View{}, err
		}
		runctx, cancel := context.WithCancel(context.Background())
		m.active[j.ID] = cancel
		go m.execute(runctx, j, q.Prompt)
		return m.view(j.ID), nil
	default:
		return View{}, errors.New("unknown coding operation")
	}
	return m.view(q.ID), nil
}
func (m *Manager) execute(ctx context.Context, j Job, prompt string) {
	err := m.run(ctx, j, prompt, func(native, text, state string) {
		m.Lock()
		defer m.Unlock()
		row := m.data.Jobs[j.ID]
		if valid.MatchString(native) && row.Native == "" {
			row.Native = native
		}
		if text != "" {
			row.Output += text + "\n"
			if len(row.Output) > 32768 {
				row.Output = row.Output[len(row.Output)-32768:]
			}
		}
		if state == "blocked" && row.State != "stopping" {
			row.State = state
		}
		if m.save(row) != nil {
			m.active[j.ID]()
		}
	})
	m.Lock()
	defer m.Unlock()
	row := m.data.Jobs[j.ID]
	switch {
	case errors.Is(err, ErrUnknown):
		row.State = "interrupted"
	case ctx.Err() != nil:
		row.State = "stopped"
	case row.State == "blocked":
		row.State = "approval needed"
	case err != nil:
		row.State = "failed"
		row.Output += "Runner failed. Check the local image, native sign-in and quota.\n"
	default:
		row.State = "finished"
	}
	m.active[j.ID]()
	delete(m.active, j.ID)
	m.save(row)
}

// Close requests cancellation without starting any recovery process.
func (m *Manager) Close() {
	m.Lock()
	defer m.Unlock()
	for _, cancel := range m.active {
		cancel()
	}
}
