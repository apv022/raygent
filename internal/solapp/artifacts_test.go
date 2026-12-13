package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func newArtEnv(t *testing.T) (*env, *artifact.Store) {
	t.Helper()
	st, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := memsol.New()
	p := n.AddPerson("Alice")
	fc := fakecore.New("laptop", fakecore.Options{Artifacts: st})
	app := New(p.Devices[0].Client(raygent.AppID), Config{Core: fc, Artifacts: artifact.Local{Store: st}})
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	return &env{app, fc, p, srv}, st
}

// waitArtifact runs a chat prompt that makes the demo artifact and returns its event.
func waitArtifact(t *testing.T, e *env) (core.SessionID, core.ArtifactRef) {
	t.Helper()
	out := e.act(t, "raygent.start", `{"prompt":"build a wave simulator","mode":"chat"}`)
	id := core.SessionID(out["session"].(string))
	if mode := out["info"].(map[string]any)["mode"]; mode != "chat" {
		t.Fatalf("mode %v", mode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := e.core.Wait(ctx, id); err != nil {
		t.Fatal(err)
	}
	ch, _ := e.core.Events(ctx, id, 0)
	for ev := range ch {
		if ev.Type == core.EvToolStart || ev.Type == core.EvConfirm {
			t.Fatalf("a chat session used a tool: %+v", ev)
		}
		if ev.Type == core.EvArtifact {
			return id, *ev.Artifact
		}
		if ev.Type == core.EvDone {
			break
		}
	}
	t.Fatal("no artifact event")
	return "", core.ArtifactRef{}
}

func TestArtifactActionsAndRevisions(t *testing.T) {
	e, _ := newArtEnv(t)
	id, ref := waitArtifact(t, e)
	list := e.act(t, "raygent.artifacts", `{"session":"`+string(id)+`"}`)["artifacts"].([]any)
	if len(list) != 1 {
		t.Fatalf("list: %v", list)
	}
	got := e.act(t, "raygent.artifact", `{"id":"`+ref.ID+`"}`)
	if !strings.Contains(got["content"].(string), "Wave simulator") || got["rev"].(float64) != 1 {
		t.Fatalf("artifact: %v", got["rev"])
	}
	saved := e.act(t, "raygent.artifact_save", `{"id":"`+ref.ID+`","content":"<p>edited</p>"}`)["artifact"].(map[string]any)
	if saved["rev"].(float64) != 2 {
		t.Fatalf("save: %v", saved)
	}
	rest := e.act(t, "raygent.artifact_restore", `{"id":"`+ref.ID+`","rev":1}`)["artifact"].(map[string]any)
	if rest["rev"].(float64) != 3 {
		t.Fatalf("restore: %v", rest)
	}
	dup := e.act(t, "raygent.artifact_duplicate", `{"id":"`+ref.ID+`"}`)["artifact"].(map[string]any)
	if dup["id"] == ref.ID || dup["rev"].(float64) != 1 || dup["session"] != string(id) {
		t.Fatalf("duplicate: %v", dup)
	}
	e.act(t, "raygent.archive", `{"session":"`+string(id)+`","archived":true}`)
	if s, _ := e.core.Session(context.Background(), id); !s.Archived {
		t.Fatal("raygent.archive didn't archive")
	}
	md := e.act(t, "raygent.artifact_save", `{"session":"`+string(id)+`","title":"Notes","kind":"markdown","content":"# hi"}`)["artifact"].(map[string]any)
	if md["kind"] != "markdown" || md["session"] != string(id) {
		t.Fatalf("new markdown: %v", md)
	}
	if code, body := e.do(t, "POST", "/_sol/actions/raygent.artifact_save", `{"session":"nope","kind":"html","content":"x"}`, self); code == 200 {
		t.Fatalf("artifact for an unknown session: %s", body)
	}
	if code, _ := e.do(t, "POST", "/_sol/actions/raygent.artifact_save", `{"session":"`+string(id)+`","kind":"exe","content":"x"}`, self); code != 400 {
		t.Fatalf("bad kind: %d", code)
	}
	// Deleting the chat deletes its artifacts.
	e.act(t, "raygent.delete", `{"session":"`+string(id)+`"}`)
	if l := e.act(t, "raygent.artifacts", `{"session":"`+string(id)+`"}`)["artifacts"].([]any); len(l) != 0 {
		t.Fatalf("after delete: %v", l)
	}
}

func TestArtifactViewIsIsolated(t *testing.T) {
	e, _ := newArtEnv(t)
	_, ref := waitArtifact(t, e)
	path := "/api/artifacts/" + ref.ID + "/1/view"
	if code, _ := e.do(t, "GET", path, "", nil); code != 403 {
		t.Fatalf("a non-self caller read an artifact: %d", code)
	}
	r, _ := http.NewRequest("GET", e.srv.URL+path, nil)
	for k, v := range self {
		r.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	csp := resp.Header.Values("Content-Security-Policy")
	if resp.StatusCode != 200 || len(csp) != 1 {
		t.Fatalf("view: %d, CSP %q", resp.StatusCode, csp)
	}
	for _, want := range []string{"sandbox allow-scripts", "default-src 'none'", "connect-src 'none'", "form-action 'none'", "frame-ancestors 'self'"} {
		if !strings.Contains(csp[0], want) {
			t.Errorf("CSP lacks %q: %s", want, csp[0])
		}
	}
	// No same-origin, popups, forms or top navigation are granted.
	for _, bad := range []string{"allow-same-origin", "allow-popups", "allow-forms", "allow-top-navigation", "unsafe-eval"} {
		if strings.Contains(csp[0], bad) {
			t.Errorf("CSP grants %s", bad)
		}
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(body), "<canvas") || !strings.HasSuffix(strings.TrimSpace(string(body)), liveProbe[1:len(liveProbe)-1]) {
		t.Fatalf("view headers: %v", resp.Header)
	}
	if code, _ := e.do(t, "GET", "/api/artifacts/"+ref.ID+"/9/view", "", self); code != 400 {
		t.Fatalf("missing revision: %d", code)
	}
	if code, _ := e.do(t, "GET", "/api/artifacts/..%2f..%2fetc/1/view", "", self); code == 200 {
		t.Fatal("path traversal served")
	}
	// The app page itself only frames its own URLs.
	r2, _ := http.NewRequest("GET", e.srv.URL+"/", nil)
	for k, v := range self {
		r2.Header.Set(k, v)
	}
	resp2, err := http.DefaultClient.Do(r2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if !strings.Contains(strings.Join(resp2.Header.Values("Content-Security-Policy"), ";"), "frame-src 'self'") {
		t.Fatalf("app CSP: %v", resp2.Header.Values("Content-Security-Policy"))
	}
}

func TestModeArgument(t *testing.T) {
	e := newEnv(t)
	out := e.act(t, "raygent.start", `{"prompt":"hi"}`)
	if out["info"].(map[string]any)["mode"] != "coder" {
		t.Fatalf("default mode: %v", out["info"])
	}
	if code, body := e.do(t, "POST", "/_sol/actions/raygent.start", `{"prompt":"hi","mode":"root"}`, self); code != 400 {
		t.Fatalf("unknown mode: %d %s", code, body)
	}
	var list struct {
		Sessions []core.SessionInfo `json:"sessions"`
	}
	b, _ := json.Marshal(e.act(t, "raygent.sessions", `{}`))
	_ = json.Unmarshal(b, &list)
	if len(list.Sessions) == 0 || list.Sessions[0].Mode == "" {
		t.Fatalf("sessions lack a mode: %+v", list.Sessions)
	}
}
