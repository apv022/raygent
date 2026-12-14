package appcore

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// noAppOn is a phone's Sol API where some devices have no Raygent app (what their Sol answers).
type noAppOn struct {
	sol.API
	devices map[string]bool
}

func (n noAppOn) Dial(ctx context.Context, r sol.DialRequest) (net.Conn, error) {
	if n.devices[r.Device] {
		return nil, sol.Errorf("not_found", "app does not accept streams")
	}
	return n.API.Dial(ctx, r)
}

func phonePaths(t *testing.T) config.Paths {
	dir := t.TempDir()
	return config.Paths{AgentDir: dir + "/agent", ConfigDir: dir + "/config", StateDir: dir + "/state", Node: "phone"}
}

func provider(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); http.Error(w, "no", 418) }))
	t.Cleanup(s.Close)
	return s, &calls
}

// A fresh phone has no choice yet: it finds the paired laptop that runs Raygent (skipping the
// tablet that has no Raygent app), remembers it as an automatic pick, and a local model on the
// phone is never called. An explicit choice is never replaced by discovery.
func TestClientDiscoversRunnerAndKeepsExplicitChoice(t *testing.T) {
	t.Setenv("RAYGENT_CLIENT_ONLY", "1")
	ctx := context.Background()
	prov, calls := provider(t)
	paths := phonePaths(t)
	if err := cli.SetupRole(paths, config.RoleMain, prov.URL, "synthetic-model", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	me := memsol.New().AddPerson("me")
	laptop := me.Devices[0]
	tablet := me.AddDevice("tablet", false)
	phone := me.AddDevice("phone", false)
	host := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, host, conn, caller) })
	api := noAppOn{phone.Client("raygent"), map[string]bool{tablet.ID: true}}

	h, _, err := New(ctx, paths, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, ok := h.c.(*remote.Client); !ok || h.built != nil {
		t.Fatalf("core is %T, built %v", h.c, h.built != nil)
	}
	st := cli.LoadSettings(paths)
	if st.Host != laptop.ID || !st.HostAuto {
		t.Fatalf("settings: %+v (laptop %s)", st, laptop.ID)
	}
	if _, err := h.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient}); err != nil {
		t.Fatal(err)
	}
	devs := h.devices()
	states := map[any]any{}
	for _, d := range devs {
		states[d["name"]] = d["state"]
	}
	if states[laptop.Name] != remote.StateReady || states["tablet"] != remote.StateNoApp {
		t.Fatalf("device states: %v", states)
	}

	// The person picks the tablet: that is kept, and fails clearly, though the laptop works.
	if err := h.SaveSettings(ctx, settingsHost(tablet.ID, "tablet")); err != nil {
		t.Fatal(err)
	}
	if st := cli.LoadSettings(paths); st.Host != tablet.ID || st.HostAuto {
		t.Fatalf("explicit choice: %+v", st)
	}
	_, err = h.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient})
	if err == nil || !strings.Contains(err.Error(), "not installed on tablet") || strings.Contains(err.Error(), "stream") {
		t.Fatalf("explicit tablet: %v", err)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("the phone's own provider got %d calls", n)
	}
}

// No runner at all: every call explains why and keeps nothing running on the phone.
func TestClientWithNoRunnerFailsClearly(t *testing.T) {
	t.Setenv("RAYGENT_CLIENT_ONLY", "1")
	ctx := context.Background()
	prov, calls := provider(t)
	paths := phonePaths(t)
	if err := cli.SetupRole(paths, config.RoleMain, prov.URL, "synthetic-model", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	me := memsol.New().AddPerson("me")
	tablet := me.AddDevice("tablet", false)
	phone := me.AddDevice("phone", false)
	api := noAppOn{phone.Client("raygent"), map[string]bool{tablet.ID: true, me.Devices[0].ID: true}}
	h, status, err := New(ctx, paths, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if h.built != nil {
		t.Fatal("a phone built its own agent")
	}
	for _, mode := range []core.Mode{core.ModeChat, core.ModeCoder} {
		_, err := h.Start(ctx, core.NewSession{Prompt: "touch marker", Origin: core.OriginClient, Mode: mode})
		if err == nil || !strings.Contains(err.Error(), "not installed there") || !strings.Contains(err.Error(), "draft is kept") || remote.Kind(err) != remote.KindUnavailable {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	if st := status(ctx); !strings.Contains(st.Note, "No computer can run Raygent") {
		t.Fatalf("note %q", st.Note)
	}
	if calls.Load() != 0 {
		t.Fatal("the phone called a model")
	}
}

func TestPickRunner(t *testing.T) {
	ready := func(name string, model bool) runner {
		return runner{ID: name, Name: name, Online: true, State: remote.StateReady, Info: remote.Info{ModelConfigured: model}}
	}
	if r, _ := pickRunner([]runner{ready("a", false), {ID: "b", Name: "b", State: remote.StateOffline}}); r == nil || r.ID != "a" {
		t.Fatalf("one reachable runner: %v", r)
	}
	if r, _ := pickRunner([]runner{ready("laptop", false), ready("anchor", true)}); r == nil || r.ID != "anchor" {
		t.Fatalf("the configured anchor is preferred: %v", r)
	}
	r, why := pickRunner([]runner{ready("a", true), ready("b", true)})
	if r != nil || !strings.Contains(why, "choose which one") {
		t.Fatalf("ambiguous: %v %q", r, why)
	}
	if r, why := pickRunner(nil); r != nil || !strings.Contains(why, "paired") {
		t.Fatalf("none: %v %q", r, why)
	}
}

func settingsHost(id, name string) solapp.SettingsChange {
	var c solapp.SettingsChange
	c.Host = &struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}{id, name}
	return c
}

// A chat on the local agent is mirrored into Raygent/Chats of the synced brain folder as it
// happens; the session log stays where it was.
func TestLocalChatsAreMirroredIntoTheLibrary(t *testing.T) {
	paths := phonePaths(t)
	fc := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	h := &hotCore{paths: paths, c: fc}
	old, err := fc.Start(context.Background(), core.NewSession{Prompt: "before the library", Mode: core.ModeChat, Origin: core.OriginClient})
	if err != nil {
		t.Fatal(err)
	}
	h.startLibrary(fc)
	defer h.stopLibrary()
	info, err := h.Start(context.Background(), core.NewSession{Prompt: "after the library", Mode: core.ModeChat, Origin: core.OriginClient})
	if err != nil {
		t.Fatal(err)
	}
	lib, err := chatlibOpen(h)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for _, id := range []core.SessionID{old.ID, info.ID} {
		for {
			m, _ := lib.Messages(string(id))
			if len(m) == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("chat %s has %d messages in the library", id, len(m))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if list, _ := fc.Sessions(context.Background()); len(list) != 2 {
		t.Fatal("originals changed")
	}
}

// Regular Chat defaults to web search and page reading, only where each works, and never to
// anything broader.
func TestChatDefaultsAreWebOnlyAndOnlyWhereTheyWork(t *testing.T) {
	st := func(avail ...string) []tools.GrantInfo {
		var out []tools.GrantInfo
		for _, g := range tools.GrantNames {
			out = append(out, tools.GrantInfo{Name: g, Available: slices.Contains(avail, g)})
		}
		return out
	}
	if got := chatDefaults(st("web_search", "web_read", "tasks", "run")); strings.Join(got, ",") != "web_search,web_read" {
		t.Fatalf("all working: %v", got)
	}
	if got := chatDefaults(st("web_read", "tasks")); strings.Join(got, ",") != "web_read" {
		t.Fatalf("no search provider: %v", got)
	}
	if got := chatDefaults(st()); len(got) != 0 {
		t.Fatalf("nothing works: %v", got)
	}
}
