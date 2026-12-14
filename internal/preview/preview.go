// Package preview manages a local preview server (a page the agent built, served on a loopback
// port) separately from a blocking shell call: start it, wait until it answers over HTTP, stop it.
// Three rules from a real session where "running" was claimed for a server that had only timed out:
//
//   - A start succeeds only when the server has actually answered an HTTP request; the process
//     merely existing, or the start command having returned, is not success. A timeout, an early
//     exit or a refused probe is a failure with the reason, and the process is stopped.
//   - Ports are checked before anything launches: only unprivileged ports (1024-65535) and not
//     ones that belong to other services on this machine.
//   - The address is loopback only (127.0.0.1); the manager never builds a URL for anything else.
//
// Where the process runs is the Launcher's business (the Podman workbox, once its network is
// wired); with no Launcher a start fails closed, and nothing runs on the host by default.
package preview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Spec describes a preview server.
type Spec struct {
	Command []string // argv, run by the Launcher
	Dir     string
	Port    int
	// Path is probed for readiness ("/" by default).
	Path string
	// Contains, when set, must appear in the probe's body (e.g. the page title): a server that
	// answers with an error page is not the preview that was asked for.
	Contains string
	// ReadyTimeout bounds the wait; default 20 s.
	ReadyTimeout time.Duration
}

// Proc is a launched process.
type Proc interface {
	// Done is closed when the process exits; Err then says how.
	Done() <-chan struct{}
	Err() error
	// Output is the tail of what it printed (for failure messages); never shown on success.
	Output() string
	Stop() error
}

// Launcher starts a Spec's command somewhere safe.
type Launcher func(ctx context.Context, s Spec) (Proc, error)

// Status is what the owner and the model are told.
type Status struct {
	ID      string `json:"id"`
	Port    int    `json:"port"`
	URL     string `json:"url"` // http://127.0.0.1:<port><path>
	Ready   bool   `json:"ready"`
	Running bool   `json:"running"`
	HTTP    int    `json:"http_status,omitempty"`
}

// Manager owns the previews of one host.
type Manager struct {
	Launch Launcher
	Client *http.Client
	// Reserved are ports that must never be used (the Sol daemon, Raygent's own UI, ...).
	Reserved []int
	// ReadyTimeout is the default wait for an answer (20 s when zero).
	ReadyTimeout time.Duration

	mu    sync.Mutex
	n     int
	procs map[string]*entry
}

type entry struct {
	proc Proc
	st   Status
}

// ErrPort is returned for a port that is out of range or reserved.
var ErrPort = errors.New("bad port")

// CheckPort validates a port before launch.
func (m *Manager) CheckPort(p int) error {
	if p < 1024 || p > 65535 {
		return fmt.Errorf("%w: %d is outside 1024-65535", ErrPort, p)
	}
	for _, r := range m.Reserved {
		if r == p {
			return fmt.Errorf("%w: %d is reserved for another service here", ErrPort, p)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, e := range m.procs {
		if e.st.Port == p {
			select {
			case <-e.proc.Done():
			default:
				return fmt.Errorf("%w: %d is already used by preview %s", ErrPort, p, id)
			}
		}
	}
	return nil
}

func (m *Manager) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Start launches the preview and returns only once it has answered over HTTP.
func (m *Manager) Start(ctx context.Context, s Spec) (Status, error) {
	if err := m.CheckPort(s.Port); err != nil {
		return Status{}, err
	}
	if len(s.Command) == 0 {
		return Status{}, errors.New("no command to start")
	}
	if m.Launch == nil {
		return Status{}, errors.New("no sandbox to run a preview in; nothing was started (not on this host, not elsewhere)")
	}
	if s.Path == "" {
		s.Path = "/"
	}
	if !strings.HasPrefix(s.Path, "/") {
		return Status{}, errors.New("path must start with /")
	}
	if s.ReadyTimeout <= 0 {
		s.ReadyTimeout = m.ReadyTimeout
	}
	if s.ReadyTimeout <= 0 {
		s.ReadyTimeout = 20 * time.Second
	}
	proc, err := m.Launch(ctx, s)
	if err != nil {
		return Status{}, fmt.Errorf("could not start the preview: %w", err)
	}
	url := fmt.Sprintf("http://127.0.0.1:%d%s", s.Port, s.Path)
	deadline := time.NewTimer(s.ReadyTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var lastErr error
	for {
		code, body, err := m.probe(ctx, url)
		switch {
		case err == nil && code < 500 && (s.Contains == "" || strings.Contains(body, s.Contains)):
			m.mu.Lock()
			if m.procs == nil {
				m.procs = map[string]*entry{}
			}
			m.n++
			id := fmt.Sprintf("preview-%d", m.n)
			st := Status{ID: id, Port: s.Port, URL: url, Ready: true, Running: true, HTTP: code}
			m.procs[id] = &entry{proc: proc, st: st}
			m.mu.Unlock()
			return st, nil
		case err == nil && code < 500:
			lastErr = fmt.Errorf("answered HTTP %d but the page does not contain %q", code, s.Contains)
		case err == nil:
			lastErr = fmt.Errorf("answered HTTP %d", code)
		default:
			lastErr = err
		}
		select {
		case <-proc.Done():
			return Status{}, fmt.Errorf("the preview exited before it answered (%v). Output: %s", proc.Err(), tail(proc.Output()))
		case <-deadline.C:
			_ = proc.Stop()
			return Status{}, fmt.Errorf("the preview did not answer at %s within %s (last: %v); it was stopped, nothing is running", url, s.ReadyTimeout, lastErr)
		case <-ctx.Done():
			_ = proc.Stop()
			return Status{}, ctx.Err()
		case <-tick.C:
		}
	}
}

func (m *Manager) probe(ctx context.Context, url string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	return resp.StatusCode, string(b), nil
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		s = "…" + s[len(s)-400:]
	}
	return s
}

// List reports every preview and whether its process still runs.
func (m *Manager) List() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Status
	for _, e := range m.procs {
		st := e.st
		select {
		case <-e.proc.Done():
			st.Running, st.Ready = false, false
		default:
		}
		out = append(out, st)
	}
	return out
}

// Stop ends a preview; stopping one that already ended is not an error.
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	e := m.procs[id]
	delete(m.procs, id)
	m.mu.Unlock()
	if e == nil {
		return fmt.Errorf("no preview %q", id)
	}
	return e.proc.Stop()
}
