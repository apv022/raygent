package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary is its own stdio server.
func TestMain(m *testing.M) {
	if os.Getenv("MCP_TEST_SERVER") == "1" {
		serveStdio()
		return
	}
	os.Exit(m.Run())
}

func answer(m message) *message {
	out := &message{JSONRPC: "2.0", ID: m.ID}
	p, _ := json.Marshal(m.Params)
	switch m.Method {
	case "initialize":
		out.Result = json.RawMessage(`{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"t","version":"1"}}`)
	case "tools/list":
		if strings.Contains(string(p), "page2") {
			out.Result = json.RawMessage(`{"tools":[{"name":"send","description":"sends"}]}`)
		} else {
			out.Result = json.RawMessage(`{"tools":[{"name":"look","description":"looks","annotations":{"readOnlyHint":true}}],"nextCursor":"page2"}`)
		}
	case "tools/call":
		var c struct {
			Name      string
			Arguments map[string]string
		}
		_ = json.Unmarshal(p, &c)
		if c.Name == "fail" {
			out.Result = json.RawMessage(`{"content":[{"type":"text","text":"no"}],"isError":true}`)
		} else {
			out.Result = json.RawMessage(fmt.Sprintf(`{"content":[{"type":"text","text":"%s %s secret=[%s]"},{"type":"image","mimeType":"image/png","data":"x"}]}`, c.Name, c.Arguments["q"], os.Getenv("SOL_API")+os.Getenv("TOKEN_FOR_IT")))
		}
	default:
		return nil
	}
	return out
}

func serveStdio() {
	sc := bufio.NewScanner(os.Stdin)
	fmt.Println("starting up") // noise on stdout must not hurt
	fmt.Println(`{"jsonrpc":"2.0","id":"s1","method":"roots/list"}`)
	for sc.Scan() {
		var m message
		_ = json.Unmarshal(sc.Bytes(), &m)
		if strings.Contains(sc.Text(), "crash") {
			fmt.Fprintln(os.Stderr, "boom")
			os.Exit(3)
		}
		if r := answer(m); r != nil {
			b, _ := json.Marshal(r)
			fmt.Println(string(b))
		}
	}
}

func check(t *testing.T, m *Manager) {
	t.Helper()
	ctx := t.Context()
	if m.ReadOnly("s", "look") {
		t.Fatal("trusted an annotation it never saw")
	}
	ts, err := m.Tools(ctx, "s")
	if err != nil || len(ts) != 2 {
		t.Fatal(ts, err)
	}
	if !m.ReadOnly("s", "look") || m.ReadOnly("s", "send") {
		t.Fatal("annotations")
	}
	out, failed, err := m.Call(ctx, "s", "look", json.RawMessage(`{"q":"here"}`))
	if err != nil || failed || !strings.HasPrefix(out, "look here") || !strings.Contains(out, "not shown") {
		t.Fatal(out, failed, err)
	}
	if out, failed, err = m.Call(ctx, "s", "fail", nil); err != nil || !failed || out != "no" {
		t.Fatal(out, failed, err)
	}
}

func TestStdio(t *testing.T) {
	t.Setenv("SOL_API", "leak")
	m := New(Server{Name: "s", Command: os.Args[0], Env: []string{"MCP_TEST_SERVER=1", "TOKEN_FOR_IT=tok"}})
	defer m.Close()
	check(t, m)
	out, _, _ := m.Call(t.Context(), "s", "look", nil)
	if strings.Contains(out, "leak") || !strings.Contains(out, "tok") {
		t.Fatal("environment:", out)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			q := fmt.Sprint("n", i)
			if out, _, err := m.Call(t.Context(), "s", "look", json.RawMessage(`{"q":"`+q+`"}`)); err != nil || !strings.Contains(out, "look "+q+" ") {
				t.Error(out, err)
			}
		})
	}
	wg.Wait()
	if _, _, err := m.Call(t.Context(), "s", "crash", nil); err == nil || !strings.Contains(err.Error(), "unknown") || !strings.Contains(err.Error(), "boom") {
		t.Fatal(err)
	}
	start := time.Now()
	if out, _, err := m.Call(t.Context(), "s", "look", json.RawMessage(`{"q":"again"}`)); err != nil || !strings.Contains(out, "again") {
		t.Fatal("no restart after a crash:", out, err)
	}
	if time.Since(start) < restartGap/2 {
		t.Fatal("restarted without a pause")
	}
}

func TestHTTP(t *testing.T) {
	var mu sync.Mutex
	valid, inits, calls := "one", 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "who", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete {
			return
		}
		var m message
		_ = json.NewDecoder(r.Body).Decode(&m)
		if m.Method == "initialize" {
			inits++
			w.Header().Set("Mcp-Session-Id", valid)
		} else if r.Header.Get("Mcp-Session-Id") != valid {
			http.Error(w, "no session", http.StatusNotFound)
			return
		}
		if m.Method == "tools/call" {
			calls++
		}
		a := answer(m)
		if a == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		b, _ := json.Marshal(a)
		if m.Method != "tools/call" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(b)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, ": hi\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\ndata: %s\n\n", b)
	}))
	defer srv.Close()
	m := New(Server{Name: "s", URL: srv.URL, Token: "tok"})
	defer m.Close()
	check(t, m)
	mu.Lock()
	valid = "two"
	before := calls
	mu.Unlock()
	if _, _, err := m.Call(t.Context(), "s", "look", nil); err == nil {
		t.Fatal("an expired session worked")
	}
	if calls != before {
		t.Fatal("the call reached the server")
	}
	if _, _, err := m.Call(t.Context(), "s", "look", nil); err != nil || inits != 2 {
		t.Fatal("no new session:", inits, err)
	}
	if _, err := New(Server{Name: "s", URL: srv.URL}).Tools(t.Context(), "s"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatal(err)
	}
}
