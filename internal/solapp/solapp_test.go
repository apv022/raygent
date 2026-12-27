package solapp

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/apv022/raygent/internal/remote"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type env struct {
	app  *App
	core *fakecore.Core
	p    *memsol.Person
	srv  *httptest.Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	n := memsol.New()
	p := n.AddPerson("Alice")
	fc := fakecore.New("laptop", fakecore.Options{})
	app := New(p.Devices[0].Client(raygent.AppID), Config{Core: fc, Status: func(context.Context) Status {
		return Status{ModelConfigured: true, Model: "m", Note: "n"}
	}})
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	return &env{app, fc, p, srv}
}

// do sends a request with the given Sol caller headers.
func (e *env) do(t *testing.T, method, path, body string, hdr map[string]string) (int, string) {
	t.Helper()
	r, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

var self = map[string]string{"Sol-Self": "1", "Sol-Person": "p", "Sol-Device": "d"}

func (e *env) act(t *testing.T, name, args string) map[string]any {
	t.Helper()
	code, body := e.do(t, "POST", "/_sol/actions/"+name, args, self)
	if code != 200 {
		t.Fatalf("%s: %d %s", name, code, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSelfOnly(t *testing.T) {
	e := newEnv(t)
	peers := []map[string]string{nil, {"Sol-Person": "peer"}, {"Sol-Self": "0", "Sol-Person": "peer"}}
	for _, h := range peers {
		for _, p := range []struct{ m, path, body string }{
			{"POST", "/_sol/actions/raygent.status", "{}"},
			{"POST", "/_sol/actions/raygent.ask", `{"prompt":"hi"}`},
			{"GET", "/", ""},
			{"GET", "/app.js", ""},
			{"GET", "/kit/kit.js", ""},
			{"GET", "/api/sessions/stream", ""},
			{"GET", "/api/sessions/x/events", ""},
		} {
			if code, body := e.do(t, p.m, p.path, p.body, h); code != 403 || !strings.Contains(body, "forbidden") {
				t.Errorf("%v %s %s: %d %s", h, p.m, p.path, code, body)
			}
		}
	}
	if sessions, _ := e.core.Sessions(context.Background()); len(sessions) != 0 {
		t.Fatalf("a refused call started a session: %v", sessions)
	}
	// My own agent (Sol-Agent with Sol-Self) may read.
	if code, _ := e.do(t, "POST", "/_sol/actions/raygent.sessions", "{}", map[string]string{"Sol-Self": "1", "Sol-Agent": "k1"}); code != 200 {
		t.Fatalf("own agent read: %d", code)
	}
}

func TestActions(t *testing.T) {
	e := newEnv(t)
	st := e.act(t, "raygent.status", "{}")
	if st["node"] != "laptop" || st["model_configured"] != true || st["note"] != "n" {
		t.Fatalf("status: %v", st)
	}
	out := e.act(t, "raygent.start", `{"prompt":"first task"}`)
	id := out["session"].(string)
	if id == "" {
		t.Fatal("no session id")
	}
	list := e.act(t, "raygent.sessions", "{}")["sessions"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != id {
		t.Fatalf("sessions: %v", list)
	}
	// Wait for the confirmation, then answer it.
	var pending string
	deadline := time.Now().Add(5 * time.Second)
	for pending == "" && time.Now().Before(deadline) {
		s := e.act(t, "raygent.session", `{"session":"`+id+`"}`)
		for _, ev := range s["events"].([]any) {
			if m := ev.(map[string]any); m["type"] == "confirm" {
				pending = m["confirm"].(map[string]any)["id"].(string)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending == "" {
		t.Fatal("no confirmation")
	}
	e.act(t, "raygent.confirm", `{"session":"`+id+`","id":"`+pending+`","answer":"deny"}`)
	ans, err := e.core.Wait(context.Background(), core.SessionID(id))
	if err != nil || !strings.Contains(ans, "denied") {
		t.Fatalf("answer %q %v", ans, err)
	}
	// Events after a seq: only the newer ones, last_seq is the newest.
	all := e.act(t, "raygent.session", `{"session":"`+id+`"}`)
	last := int64(all["last_seq"].(float64))
	tail := e.act(t, "raygent.session", `{"session":"`+id+`","after":`+itoa(last-2)+`}`)
	if n := len(tail["events"].([]any)); n != 2 {
		t.Fatalf("after: %d events", n)
	}
	e.act(t, "raygent.prompt", `{"session":"`+id+`","text":"and again"}`)
	e.act(t, "raygent.cancel", `{"session":"`+id+`"}`)
	// raygent.ask is covered by TestAskWaits: here nobody would answer its confirmation.
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestAskWaits(t *testing.T) {
	e := newEnv(t)
	// ask blocks on the confirmation; answer it from the side.
	go func() {
		for i := 0; i < 500; i++ {
			sessions, _ := e.core.Sessions(context.Background())
			for _, s := range sessions {
				if s.State == core.StateConfirming {
					_ = e.core.Confirm(context.Background(), s.ID, "conf_1", core.AnswerOnce)
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	out := e.act(t, "raygent.ask", `{"prompt":"do it"}`)
	if !strings.Contains(out["answer"].(string), "Tests pass") || out["session"] == "" {
		t.Fatalf("ask: %v", out)
	}
}

func TestActionErrors(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name, args string
		code       int
	}{
		{"raygent.ask", `{}`, 400},              // schema: prompt required
		{"raygent.ask", `{"prompt":"  "}`, 400}, // blank
		{"raygent.session", `{"session":"nope"}`, 404},
		{"raygent.confirm", `{"session":"x","id":"c","answer":"maybe"}`, 400},
		{"raygent.cancel", `{"session":"nope"}`, 404},
		{"raygent.nothing", `{}`, 404},
	} {
		if code, body := e.do(t, "POST", "/_sol/actions/"+c.name, c.args, self); code != c.code {
			t.Errorf("%s %s: %d %s, want %d", c.name, c.args, code, body, c.code)
		}
	}
	// A dry run changes nothing.
	r, _ := http.NewRequest("POST", e.srv.URL+"/_sol/actions/raygent.start", strings.NewReader(`{"prompt":"x"}`))
	r.Header.Set("Sol-Self", "1")
	r.Header.Set("Sol-Dry-Run", "1")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if s, _ := e.core.Sessions(context.Background()); len(s) != 0 {
		t.Fatal("dry run started a session")
	}
}

// readSSE reads n data messages (with their ids) from an SSE response.
func readSSE(t *testing.T, resp *http.Response, n int) (ids []string, data []string) {
	t.Helper()
	sc := bufio.NewScanner(resp.Body)
	id := ""
	for len(data) < n && sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			id = line[4:]
		case strings.HasPrefix(line, "data: "):
			ids, data = append(ids, id), append(data, line[6:])
		}
	}
	return ids, data
}

func sseGet(t *testing.T, ctx context.Context, url string, hdr map[string]string) *http.Response {
	t.Helper()
	r, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestSSEReplayAfterSeq(t *testing.T) {
	e := newEnv(t)
	info, err := e.core.Start(context.Background(), core.NewSession{Prompt: "go", Origin: core.OriginClient})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := e.srv.URL + "/api/sessions/" + string(info.ID) + "/events"

	resp := sseGet(t, ctx, url+"?after=0", self)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	ids, data := readSSE(t, resp, 6)
	for i, id := range ids {
		if id != itoa(int64(i+1)) {
			t.Fatalf("ids not 1..n: %v", ids)
		}
	}
	var first core.Event
	if err := json.Unmarshal([]byte(data[0]), &first); err != nil || first.Type != core.EvUser || first.Text != "go" {
		t.Fatalf("first event: %s", data[0])
	}

	// A reconnect after seq 4 starts at 5; Last-Event-ID wins when larger.
	_, data2 := readSSE(t, sseGet(t, ctx, url+"?after=4", self), 1)
	var ev core.Event
	_ = json.Unmarshal([]byte(data2[0]), &ev)
	if ev.Seq != 5 {
		t.Fatalf("after=4 started at %d", ev.Seq)
	}
	h := map[string]string{"Sol-Self": "1", "Last-Event-ID": "5"}
	_, data3 := readSSE(t, sseGet(t, ctx, url+"?after=1", h), 1)
	_ = json.Unmarshal([]byte(data3[0]), &ev)
	if ev.Seq != 6 {
		t.Fatalf("Last-Event-ID started at %d", ev.Seq)
	}

	if code, _ := e.do(t, "GET", "/api/sessions/nope/events", "", self); code != 404 {
		t.Fatalf("unknown session: %d", code)
	}
	if code, _ := e.do(t, "GET", "/api/sessions/"+string(info.ID)+"/events?after=x", "", self); code != 400 {
		t.Fatalf("bad after: %d", code)
	}
}

func TestSessionsStream(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := sseGet(t, ctx, e.srv.URL+"/api/sessions/stream", self)
	sc := bufio.NewScanner(resp.Body)
	next := func() []core.SessionInfo {
		for sc.Scan() {
			if l := sc.Text(); strings.HasPrefix(l, "data: ") {
				var list []core.SessionInfo
				if err := json.Unmarshal([]byte(l[6:]), &list); err != nil {
					t.Fatal(err)
				}
				return list
			}
		}
		t.Fatal("stream ended")
		return nil
	}
	if l := next(); len(l) != 0 {
		t.Fatalf("initial list: %v", l)
	}
	if _, err := e.core.Start(ctx, core.NewSession{Prompt: "one", Origin: core.OriginClient}); err != nil {
		t.Fatal(err)
	}
	if l := next(); len(l) != 1 || l[0].Title != "one" {
		t.Fatalf("after start: %v", l)
	}
}

func TestExternal(t *testing.T) {
	e := newEnv(t)
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	srv.Config.Handler = e.app.ExternalHandler(addr, "s3cret")
	srv.Start()
	defer srv.Close()
	base := "http://" + addr

	do := func(method, path, body string, cookie bool, hdr map[string]string) (int, string) {
		t.Helper()
		r, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		if cookie {
			r.AddCookie(&http.Cookie{Name: UICookie, Value: "s3cret"})
		}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	origin := map[string]string{"Origin": base, "Content-Type": "application/json"}

	if code, _ := do("GET", "/", "", false, nil); code != 403 {
		t.Fatalf("no cookie: %d", code)
	}
	r, _ := http.NewRequest("GET", base+"/", nil)
	r.Host = "evil.example:80"
	r.AddCookie(&http.Cookie{Name: UICookie, Value: "s3cret"})
	if resp, err := http.DefaultClient.Do(r); err != nil || resp.StatusCode != 403 {
		t.Fatalf("other host: %v %v", resp, err)
	}
	r, _ = http.NewRequest("GET", base+"/", nil)
	r.AddCookie(&http.Cookie{Name: UICookie, Value: "wrong"})
	if resp, err := http.DefaultClient.Do(r); err != nil || resp.StatusCode != 403 {
		t.Fatalf("wrong cookie: %v %v", resp, err)
	}
	if code, _ := do("POST", "/_sol/v1/actions/call", `{"action":"raygent.status"}`, true, map[string]string{"Origin": "http://evil.example"}); code != 403 {
		t.Fatalf("cross-origin POST: %d", code)
	}
	if code, body := do("GET", "/", "", true, nil); code != 200 || !strings.Contains(body, "Raygent") {
		t.Fatalf("UI: %d", code)
	}
	if code, body := do("POST", "/_sol/v1/actions/call", `{"action":"files.list"}`, true, origin); code != 501 || !strings.Contains(body, "not_implemented") {
		t.Fatalf("another app's action: %d %s", code, body)
	}
	if code, _ := do("POST", "/_sol/actions/raygent.status", `{}`, true, origin); code != 404 {
		t.Fatalf("direct actions path is reachable: %d", code)
	}
	// The bridge runs actions as my own device, whatever headers the page sends.
	if code, body := do("POST", "/_sol/v1/actions/call", `{"action":"raygent.status"}`, true, map[string]string{"Origin": base, "Sol-Self": "0"}); code != 200 || !strings.Contains(body, `"node":"laptop"`) {
		t.Fatalf("status through bridge: %d %s", code, body)
	}
	// The UI's streams work with the cookie (the cookie is the sign-in).
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	er, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/sessions/stream", nil)
	er.AddCookie(&http.Cookie{Name: UICookie, Value: "s3cret"})
	resp, err := http.DefaultClient.Do(er)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("sessions stream: %v %v", resp, err)
	}
	resp.Body.Close()
	// The events bridge answers with a stream.
	er, _ = http.NewRequestWithContext(ctx, "GET", base+"/_sol/v1/events", nil)
	er.AddCookie(&http.Cookie{Name: UICookie, Value: "s3cret"})
	resp, err = http.DefaultClient.Do(er)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("events: %v %v", resp, err)
	}
	line, _ := bufio.NewReader(resp.Body).ReadString('\n')
	resp.Body.Close()
	if !strings.HasPrefix(line, ": raygent") {
		t.Fatalf("events first line %q", line)
	}
}

func TestManifestMatchesHandlers(t *testing.T) {
	// New panics when an action has no handler or a handler has no manifest entry.
	m, err := sol.ParseManifest(raygent.ManifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "raygent" || len(m.Actions) != 52 {
		t.Fatalf("manifest: %s, %d actions", m.ID, len(m.Actions))
	}
	for _, a := range m.Actions {
		if a.Effect == "write" && a.Approval != "agents" {
			t.Errorf("%s: write action without agent approval", a.Name)
		}
	}
}

// hostDown is a core whose chosen device can't be listed.
type hostDown struct {
	*fakecore.Core
	err error
}

func (h hostDown) Sessions(context.Context) ([]core.SessionInfo, error) { return nil, h.err }

// History says why the chosen device can't be listed (permission or reachability) instead of
// showing an empty list.
func TestSessionsStreamHostError(t *testing.T) {
	for kind, cause := range map[string]error{
		remote.KindDenied:      &sol.Error{Code: "forbidden", Message: "the app's manifest lacks the dial scope"},
		remote.KindUnavailable: &sol.Error{Code: "unavailable", Message: "no known way to reach that device"},
	} {
		n := memsol.New()
		p := n.AddPerson("Alice")
		down := remote.NewClient(func(context.Context) (net.Conn, error) { return nil, cause }, "laptop")
		app := New(p.Devices[0].Client(raygent.AppID), Config{Core: hostDown{fakecore.New("phone", fakecore.Options{}), mustErr(down.Sessions(context.Background()))},
			Status: func(context.Context) Status { return Status{} }})
		if err := app.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(app.Handler())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		resp := sseGet(t, ctx, srv.URL+"/api/sessions/stream", self)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status %d", kind, resp.StatusCode)
		}
		sc := bufio.NewScanner(resp.Body)
		var event, data string
		for sc.Scan() && data == "" {
			l := sc.Text()
			if strings.HasPrefix(l, "event: ") {
				event = l[7:]
			}
			if strings.HasPrefix(l, "data: ") {
				data = l[6:]
			}
		}
		var got struct{ Kind, Message string }
		_ = json.Unmarshal([]byte(data), &got)
		if event != "sessions_error" || got.Kind != kind || !strings.Contains(got.Message, "laptop") {
			t.Fatalf("%s: event %q data %s", kind, event, data)
		}
		cancel()
		srv.Close()
	}
}

func mustErr(_ []core.SessionInfo, err error) error { return err }

type deletableLibrary struct {
	Library
	deleted string
}

func (l *deletableLibrary) Delete(_ context.Context, id string) error { l.deleted = id; return nil }

func TestLibraryDeleteIsExplicitlyOwnerOnly(t *testing.T) {
	fixture := &deletableLibrary{}
	app := New(nil, Config{Core: fakecore.New("desktop", fakecore.Options{}), Library: fixture})
	check := func(headers map[string]string, wantCode int, wantDelete string) {
		r := httptest.NewRequest("POST", "/_sol/actions/raygent.library_delete", strings.NewReader(`{"chat":"known"}`))
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, r)
		if (wantCode == 200) != (w.Code == 200) || fixture.deleted != wantDelete {
			t.Fatalf("status %d, body %s, deleted %q", w.Code, w.Body, fixture.deleted)
		}
	}
	check(map[string]string{"Sol-Self": "0"}, 403, "")
	check(map[string]string{"Sol-Self": "1", "Sol-Agent": "key"}, 403, "")
	check(map[string]string{"Sol-Self": "1", "Sol-Dry-Run": "1"}, 200, "")
	check(self, 200, "known")
}

func TestRebuiltStreamDropsStaleCursor(t *testing.T) {
	e := newEnv(t)
	info, err := e.core.Start(t.Context(), core.NewSession{Prompt: "go", Origin: core.OriginClient})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	resp := sseGet(t, ctx, e.srv.URL+"/api/sessions/"+string(info.ID)+"/events?epochs=1&epoch=old&after=99999", self)
	ids, _ := readSSE(t, resp, 1)
	if len(ids) != 1 || ids[0] != "1" {
		t.Fatalf("missing replay: %v", ids)
	}
}

// Other apps and agents reach containers only: they start work there, and cannot give more to a
// chat that works on Host.
func TestAnAgentCannotReachHost(t *testing.T) {
	e := newEnv(t)
	host := e.act(t, "raygent.start", `{"prompt":"hi","location":"host","access":"ask"}`)["session"].(string)
	agent := map[string]string{"Sol-Self": "1", "Sol-Person": "p", "Sol-Device": "d", "Sol-Agent": "helper"}
	if code, body := e.do(t, "POST", "/_sol/actions/raygent.prompt", `{"session":"`+host+`","text":"run this"}`, agent); code != 403 || !strings.Contains(body, "Host") {
		t.Fatal(code, body)
	}
	e.act(t, "raygent.prompt", `{"session":"`+host+`","text":"run this"}`)
	code, body := e.do(t, "POST", "/_sol/actions/raygent.start", `{"prompt":"hi"}`, agent)
	if code != 200 || strings.Contains(body, `"location":"host"`) {
		t.Fatal(code, body)
	}
}
