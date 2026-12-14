package preview

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProc is a process whose server is an in-test HTTP listener.
type fakeProc struct {
	done chan struct{}
	once sync.Once
	srv  *http.Server
	err  error
	out  string
}

func (p *fakeProc) Done() <-chan struct{} { return p.done }
func (p *fakeProc) Err() error            { return p.err }
func (p *fakeProc) Output() string        { return p.out }
func (p *fakeProc) Stop() error {
	p.once.Do(func() {
		if p.srv != nil {
			_ = p.srv.Close()
		}
		close(p.done)
	})
	return nil
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// serving launches a "process" that starts answering after delay.
func serving(delay time.Duration, body string, code int) Launcher {
	return func(_ context.Context, s Spec) (Proc, error) {
		p := &fakeProc{done: make(chan struct{})}
		go func() {
			time.Sleep(delay)
			l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.Port))
			if err != nil {
				return
			}
			p.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				fmt.Fprint(w, body)
			})}
			go p.srv.Serve(l)
		}()
		return p, nil
	}
}

func TestStartReturnsOnlyAfterAnHTTPAnswer(t *testing.T) {
	port := freePort(t)
	m := &Manager{Launch: serving(300*time.Millisecond, "<title>Wave Field</title>", 200)}
	st, err := m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: port, Contains: "Wave Field"})
	if err != nil || !st.Ready || !st.Running || st.HTTP != 200 || st.URL != fmt.Sprintf("http://127.0.0.1:%d/", port) {
		t.Fatalf("%+v %v", st, err)
	}
	if l := m.List(); len(l) != 1 || !l[0].Running {
		t.Fatalf("list: %+v", l)
	}
	if err := m.Stop(st.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := http.Get(st.URL); err == nil {
		t.Fatal("the server still answers after Stop")
	}
	if len(m.List()) != 0 {
		t.Fatal("a stopped preview is still listed")
	}
}

// The wave-demo failure: the command "ran" but never served. That is a failure, not "running".
func TestTimeoutIsNotSuccessAndStopsTheProcess(t *testing.T) {
	var proc *fakeProc
	m := &Manager{Launch: func(context.Context, Spec) (Proc, error) {
		proc = &fakeProc{done: make(chan struct{})}
		return proc, nil
	}}
	_, err := m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: freePort(t), ReadyTimeout: 400 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "did not answer") || !strings.Contains(err.Error(), "nothing is running") {
		t.Fatalf("timeout: %v", err)
	}
	select {
	case <-proc.done:
	default:
		t.Fatal("the process was left running")
	}
	if len(m.List()) != 0 {
		t.Fatal("a failed start is listed as a preview")
	}
}

func TestEarlyExitAndWrongPageAndServerError(t *testing.T) {
	m := &Manager{Launch: func(context.Context, Spec) (Proc, error) {
		p := &fakeProc{done: make(chan struct{}), err: errors.New("exit status 1"), out: "Error: address already in use"}
		close(p.done)
		return p, nil
	}}
	_, err := m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: freePort(t)})
	if err == nil || !strings.Contains(err.Error(), "exited before it answered") || !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("early exit: %v", err)
	}
	m = &Manager{Launch: serving(0, "<title>Other</title>", 200)}
	_, err = m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: freePort(t), Contains: "Wave Field", ReadyTimeout: 500 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), `does not contain "Wave Field"`) {
		t.Fatalf("wrong page: %v", err)
	}
	m = &Manager{Launch: serving(0, "boom", 500)}
	_, err = m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: freePort(t), ReadyTimeout: 500 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("server error: %v", err)
	}
}

func TestBadPortsAreRejectedBeforeLaunch(t *testing.T) {
	launched := false
	m := &Manager{Reserved: []int{7777}, Launch: func(context.Context, Spec) (Proc, error) { launched = true; return nil, errors.New("x") }}
	for _, p := range []int{0, -1, 80, 1023, 65536, 99999, 7777} {
		_, err := m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: p})
		if !errors.Is(err, ErrPort) {
			t.Errorf("port %d: %v", p, err)
		}
	}
	if launched {
		t.Fatal("a bad port reached the launcher")
	}
	// No launcher: fail closed with the reason.
	_, err := (&Manager{}).Start(context.Background(), Spec{Command: []string{"serve"}, Port: 8123})
	if err == nil || !strings.Contains(err.Error(), "nothing was started") {
		t.Fatalf("no sandbox: %v", err)
	}
	if _, err := m.Start(context.Background(), Spec{Port: 8123}); err == nil {
		t.Fatal("an empty command was accepted")
	}
}

func TestPortInUseByAnotherPreview(t *testing.T) {
	port := freePort(t)
	m := &Manager{Launch: serving(0, "ok", 200)}
	st, err := m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(st.ID)
	if _, err := m.Start(context.Background(), Spec{Command: []string{"serve"}, Port: port}); !errors.Is(err, ErrPort) {
		t.Fatalf("second preview on the same port: %v", err)
	}
}
