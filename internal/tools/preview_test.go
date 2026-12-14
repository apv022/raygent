package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/preview"
)

type testProc struct {
	done chan struct{}
	once sync.Once
	srv  *http.Server
}

func (p *testProc) Done() <-chan struct{} { return p.done }
func (p *testProc) Err() error            { return nil }
func (p *testProc) Output() string        { return "" }
func (p *testProc) Stop() error {
	p.once.Do(func() {
		if p.srv != nil {
			_ = p.srv.Close()
		}
		close(p.done)
	})
	return nil
}

// launcher serves a page on the port (answers=true) or listens and never answers.
func launcher(answers bool) preview.Launcher {
	return func(_ context.Context, s preview.Spec) (preview.Proc, error) {
		p := &testProc{done: make(chan struct{})}
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.Port))
		if err != nil {
			return nil, err
		}
		p.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !answers {
				<-r.Context().Done()
				return
			}
			fmt.Fprint(w, "<title>Wave demo</title>")
		})}
		go p.srv.Serve(l)
		return p, nil
	}
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func callTool(t *testing.T, tl Tool, args string) Result {
	t.Helper()
	p, err := tl.Prepare(nil, args)
	if err != nil {
		t.Fatal(err)
	}
	return p.Run(context.Background())
}

func previewTools(m *preview.Manager) (start, stop Tool) {
	s := NewSet(Config{Previews: m})
	for _, tl := range s.ForGrants([]string{GrantRun}) {
		switch tl.Def().Name {
		case "preview_start":
			start = tl
		case "preview_stop":
			stop = tl
		}
	}
	return
}

// With a real local HTTP server the tool says started only after an answer, with the loopback
// URL; stop ends it. With one that never answers, or one interrupted, it says NOT started and
// nothing keeps running.
func TestPreviewToolsStartAnsweringAndNeverClaimDeadOnes(t *testing.T) {
	port := freePort(t)
	m := &preview.Manager{Launch: launcher(true)}
	start, stop := previewTools(m)
	if start == nil || stop == nil {
		t.Fatal("preview tools are part of the run grant")
	}
	r := callTool(t, start, fmt.Sprintf(`{"command":["python3","-m","http.server"],"port":%d,"contains":"Wave demo"}`, port))
	if r.IsError || !strings.Contains(r.Output, fmt.Sprintf("http://127.0.0.1:%d/", port)) || !strings.Contains(r.Output, "preview-1") {
		t.Fatalf("start: %+v", r)
	}
	if got := callTool(t, stop, `{"id":"preview-1"}`); got.IsError {
		t.Fatalf("stop: %+v", got)
	}
	if _, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port)); err == nil {
		t.Fatal("still serving after stop")
	}

	// Never answers: timeout is not success.
	dead := &preview.Manager{Launch: launcher(false), ReadyTimeout: 400 * time.Millisecond}
	ds, _ := previewTools(dead)
	port2 := freePort(t)
	r = callTool(t, ds, fmt.Sprintf(`{"command":["server"],"port":%d}`, port2))
	if !r.IsError || !strings.Contains(r.Output, "NOT started") || strings.Contains(r.Output, "started and answering") {
		t.Fatalf("a silent server was reported started: %+v", r)
	}
	if len(dead.List()) != 0 {
		t.Fatal("a preview that never answered is listed")
	}
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port2), 200*time.Millisecond); err == nil {
		c.Close()
		t.Fatal("the silent server was left running")
	}

	// Interrupt (cancelled task) while waiting: not started either.
	port3 := freePort(t)
	p, _ := ds.Prepare(nil, fmt.Sprintf(`{"command":["server"],"port":%d}`, port3))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	long := &preview.Manager{Launch: launcher(false), ReadyTimeout: 10 * time.Second}
	ls, _ := previewTools(long)
	p, _ = ls.Prepare(nil, fmt.Sprintf(`{"command":["server"],"port":%d}`, port3))
	if r := p.Run(ctx); !r.IsError || !strings.Contains(r.Output, "NOT started") {
		t.Fatalf("interrupted: %+v", r)
	}
	if len(long.List()) != 0 {
		t.Fatal("an interrupted start is listed")
	}

	// Bad ports and no support fail before anything starts.
	for _, bad := range []int{80, 70000, 7777} {
		m2 := &preview.Manager{Launch: launcher(true), Reserved: []int{7777}}
		s2, _ := previewTools(m2)
		if r := callTool(t, s2, fmt.Sprintf(`{"command":["x"],"port":%d}`, bad)); !r.IsError || !strings.Contains(r.Output, "NOT started") {
			t.Errorf("port %d: %+v", bad, r)
		}
	}
	none, _ := previewTools(nil)
	if r := callTool(t, none, `{"command":["x"],"port":9000}`); !r.IsError {
		t.Fatalf("no manager: %+v", r)
	}
}
