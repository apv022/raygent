package devserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func start(t *testing.T) (*Server, func(name, args string) (int, map[string]any)) {
	t.Helper()
	s, err := New(context.Background(), Options{Delay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, func(name, args string) (int, map[string]any) {
		t.Helper()
		resp, err := http.Post(srv.URL+"/_sol/actions/"+name, "application/json", strings.NewReader(args))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return resp.StatusCode, out
	}
}

func models(out map[string]any) string {
	var l []string
	for _, m := range out["models"].([]any) {
		l = append(l, m.(string))
	}
	return strings.Join(l, ",")
}

// raygent.models with base_url lists that endpoint's catalog, through the real credential
// rule: the saved key only for its saved endpoint, a typed key for the endpoint it was typed for.
func TestModelDiscoveryPerEndpoint(t *testing.T) {
	s, act := start(t)
	p := s.Providers
	cases := []struct {
		args, want        string
		unsupported, auth bool
		err               bool
	}{
		{`{"role":"main","base_url":"` + p.A + `"}`, "alpha-coder-2026-12,alpha-large,alpha-mini", false, false, false},
		{`{"role":"cheap","base_url":"` + p.B + `"}`, "beta-1,beta-2,beta-vision-preview-with-a-very-long-model-identifier", false, false, false},
		{`{"role":"cheap","base_url":"` + p.A + `"}`, "alpha-coder-2026-12,alpha-large,alpha-mini", false, false, false}, // main's saved endpoint and key
		{`{"role":"main","base_url":"` + p.A + `","key":"wrong"}`, "", false, true, true},
		{`{"role":"main","base_url":"` + p.Unsupported + `"}`, "", true, false, true},
		{`{"role":"main","base_url":"` + p.Empty + `"}`, "", false, false, false},
	}
	for _, c := range cases {
		code, out := act("raygent.models", c.args)
		if code != 200 {
			t.Fatalf("%s: %d %v", c.args, code, out)
		}
		if got := models(out); got != c.want || (out["error"] != nil) != c.err || out["unsupported"] == true != c.unsupported || out["auth"] == true != c.auth {
			t.Errorf("%s: %q %v", c.args, got, out)
		}
		if strings.Contains(c.args, p.A) && out["base_url"] != p.A {
			t.Errorf("the answer isn't tagged with its endpoint: %v", out)
		}
	}
	// Listing saved nothing.
	_, st := act("raygent.settings", `{}`)
	if st["cheap"] != nil || st["main"].(map[string]any)["base_url"] != p.A {
		t.Fatalf("settings changed: %v", st)
	}
}

// raygent.coder_prepare never starts anything; an unreachable device fails with the reason.
func TestCoderPrepare(t *testing.T) {
	_, act := start(t)
	_, before := act("raygent.sessions", `{}`)
	n := len(before["sessions"].([]any))

	code, out := act("raygent.coder_prepare", `{"device":"","draft":"List the files"}`)
	if code != 200 || out["draft"] != "List the files" || out["remote"] != false || out["folder"] == "" {
		t.Fatalf("this device: %d %v", code, out)
	}
	if code, out = act("raygent.coder_prepare", `{"device":"nope"}`); code == 200 {
		t.Fatalf("unknown device accepted: %v", out)
	}
	if code, out = act("raygent.coder_prepare", `{"folder":"/does/not/exist"}`); code == 200 {
		t.Fatalf("missing folder accepted: %v", out)
	}
	// A chat carries its title and last exchange as text, nothing else.
	_, st := act("raygent.start", `{"prompt":"Explain pairing","mode":"chat"}`)
	chat := st["session"].(string)
	time.Sleep(200 * time.Millisecond)
	code, out = act("raygent.coder_prepare", `{"session":"`+chat+`"}`)
	if code != 200 || !strings.Contains(out["draft"].(string), "I asked: Explain pairing") {
		t.Fatalf("carry: %d %v", code, out)
	}
	// The synthetic desktop is offline: explicit failure, and nothing runs here after it.
	code, out = act("raygent.coder_prepare", `{"device":"dev-desktop"}`)
	if code == 200 || !strings.Contains(out["error"].(map[string]any)["message"].(string), "not reachable") {
		t.Fatalf("offline desktop: %d %v", code, out)
	}
	if _, st := act("raygent.settings", `{}`); st["host"] != "" {
		t.Fatalf("the unreachable device was kept: %v", st["host"])
	}
	// Chosen in Settings and offline: preparing fails, and so does starting; nothing runs here.
	act("raygent.save_settings", `{"host":{"id":"dev-desktop","name":"Desk"}}`)
	if code, out = act("raygent.coder_prepare", `{}`); code == 200 {
		t.Fatalf("prepare with the saved desktop offline: %v", out)
	}
	if code, out = act("raygent.start", `{"prompt":"touch marker","mode":"coder"}`); code == 200 {
		t.Fatalf("a task started with the desktop offline: %v", out)
	}
	if code, out = act("raygent.start", `{"prompt":"hi","mode":"chat"}`); code == 200 {
		t.Fatalf("a chat started with the desktop offline: %v", out)
	}
	act("raygent.save_settings", `{"host":{"id":"","name":""}}`)
	_, after := act("raygent.sessions", `{}`)
	if len(after["sessions"].([]any)) != n+1 {
		t.Fatalf("sessions %d → %d: prepare started something", n, len(after["sessions"].([]any)))
	}
}
