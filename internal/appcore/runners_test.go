package appcore

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/apv022/raygent/internal/chatlib"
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
	if r := h.Status(ctx).Runner; r.ID != laptop.ID || r.Name != laptop.Name || r.Local || r.Choice != "automatic" || r.Changed != "" {
		t.Fatalf("runner %+v", r)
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
	if r := h.Status(ctx).Runner; r.ID != tablet.ID || r.Choice != "owner" || r.State != remote.StateNoApp || !strings.Contains(r.Reason, "tablet") || !strings.Contains(r.Reason, "Nothing runs on this device") {
		t.Fatalf("chosen runner %+v", r)
	}
	// Even an automatic change is said out loud.
	h.noteMove("laptop", "homelab")
	if r := h.Status(ctx).Runner; !strings.Contains(r.Changed, "homelab instead of laptop") {
		t.Fatalf("runner %+v", r)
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
	h.mu.Lock()
	h.startLibraryLocked(fc)
	h.mu.Unlock()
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

func TestChatDefaultsUseAvailableWorkboxAndPlannerTools(t *testing.T) {
	st := func(avail ...string) []tools.GrantInfo {
		var out []tools.GrantInfo
		for _, g := range tools.GrantNames {
			out = append(out, tools.GrantInfo{Name: g, Available: slices.Contains(avail, g)})
		}
		return out
	}
	if got := chatDefaults(st("web_search", "web_read", "tasks", "run")); strings.Join(got, ",") != "web_search,web_read,tasks,run" {
		t.Fatalf("all working: %v", got)
	}
	if got := chatDefaults(st("web_read", "tasks", "calendar", "skills")); strings.Join(got, ",") != "web_read,tasks,calendar,skills" {
		t.Fatalf("no search provider: %v", got)
	}
	if got := chatDefaults(st("web_search", "web_read")); strings.Join(got, ",") != "web_search,web_read" {
		t.Fatalf("no Podman means no shell: %v", got)
	}
	if got := chatDefaults(st()); len(got) != 0 {
		t.Fatalf("nothing works: %v", got)
	}
}

// installFiles puts a fake Files app on the person's Sol: files.list answers the real shape
// ({path, here, entries}) with blob hashes of the bytes it stored through Sol's blob API.
func installFiles(t *testing.T, me *memsol.Person, drive string, down *atomic.Bool) {
	t.Helper()
	m, err := sol.ParseManifest([]byte(`{"id":"files","name":"Files","version":"1","exec":"files","scopes":["actions"],
 "actions":[{"name":"files.list","description":"List","input":{"type":"object"},"effect":"read"},{"name":"files.write","description":"Write","input":{"type":"object","properties":{"path":{"type":"string"},"text":{"type":"string"},"exclusive":{"type":"boolean"}}},"effect":"write"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	act := sol.NewActions(m)
	files := me.Client("files")
	act.Handle("files.list", func(ctx context.Context, c sol.Call) (any, error) {
		if down.Load() {
			return nil, sol.Errorf("unavailable", "Drive offline")
		}
		var in struct{ Path string }
		_ = c.Decode(&in)
		ents, err := os.ReadDir(filepath.Join(drive, filepath.FromSlash(in.Path)))
		if err != nil {
			return nil, sol.Errorf("not_found", "no such folder")
		}
		out := []map[string]any{}
		for _, e := range ents {
			row := map[string]any{"name": e.Name(), "path": in.Path + "/" + e.Name(), "type": "file"}
			if e.IsDir() {
				row["type"] = "dir"
			} else {
				f, _ := os.Open(filepath.Join(drive, in.Path, e.Name()))
				bi, err := files.PutBlob(ctx, f, e.Name())
				f.Close()
				if err != nil {
					return nil, err
				}
				row["blob"], row["size"] = bi.Hash, bi.Size
			}
			out = append(out, row)
		}
		return map[string]any{"path": in.Path, "here": map[string]any{"type": "dir"}, "entries": out}, nil
	})
	act.Handle("files.write", func(_ context.Context, c sol.Call) (any, error) {
		if down.Load() {
			return nil, sol.Errorf("unavailable", "Drive offline")
		}
		var in struct {
			Path      string
			Text      string
			Exclusive bool
		}
		if err := c.Decode(&in); err != nil || !in.Exclusive {
			return nil, sol.Errorf("bad_request", "expected exclusive create")
		}
		f, err := os.OpenFile(filepath.Join(drive, filepath.FromSlash(in.Path)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, fs.ErrExist) {
			return nil, sol.Errorf("conflict", "already present")
		}
		if err != nil {
			return nil, err
		}
		if _, err = f.WriteString(in.Text); err != nil {
			f.Close()
			return nil, err
		}
		return map[string]bool{"ok": true}, f.Close()
	})
	mux := http.NewServeMux()
	mux.Handle("POST /_sol/actions/", act)
	me.Install(m, mux)
}

// A phone (no SolDrive on disk, no agent) lists and opens chats written by two other devices,
// through Files actions and blobs only; offline it still shows what it read; a later turn
// merges in without duplicates.
func TestClientReadsTheLibraryThroughFilesAndKeepsItOffline(t *testing.T) {
	ctx := context.Background()
	drive := t.TempDir()
	root := filepath.Join(drive, "Raygent", "Chats")
	laptop := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	desktop := fakecore.New("desktop", fakecore.Options{Delay: time.Millisecond})
	mk := func(c *fakecore.Core, p string) core.SessionInfo {
		i, err := c.Start(ctx, core.NewSession{Prompt: p, Mode: core.ModeChat, Origin: core.OriginClient})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Wait(ctx, i.ID)
		return i
	}
	a, b := mk(laptop, "plan the trip"), mk(desktop, "compare phones")
	ll, _ := chatlib.Open(root, "laptop")
	ld, _ := chatlib.Open(root, "desktop")
	if _, err := ll.Migrate(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := ld.Migrate(ctx, desktop); err != nil {
		t.Fatal(err)
	}

	me := memsol.New().AddPerson("me")
	var down atomic.Bool
	installFiles(t, me, drive, &down)
	m, _ := sol.ParseManifest([]byte(`{"id":"raygent","version":"1","exec":"external","scopes":["actions","inbox","people"]}`))
	me.Install(m, nil)
	dir := t.TempDir() // a phone: the brain is its own state directory, no SolDrive on disk
	h := &hotCore{paths: config.Paths{AgentDir: dir, StateDir: dir, ConfigDir: dir + "/config", Node: "phone"}, sol: sollink.FromAPI(me.Client("raygent"), "raygent"), c: noRunner("none")}
	lib := h.Library()

	list, err := lib.Chats(ctx)
	if err != nil || list.Stale || len(list.Chats) != 2 {
		t.Fatalf("chats: %+v %v", list, err)
	}
	ch, err := lib.Chat(ctx, string(a.ID))
	if err != nil || len(ch.Messages) != 2 || ch.Chat.Title == "" {
		t.Fatalf("chat: %+v %v", ch, err)
	}

	down.Store(true) // the Drive can't be read: what was read stays, marked stale
	list, err = lib.Chats(ctx)
	if err != nil || !list.Stale || len(list.Chats) != 2 || list.Error == "" {
		t.Fatalf("offline chats: %+v %v", list, err)
	}
	ch, err = lib.Chat(ctx, string(a.ID))
	if err != nil || !ch.Stale || len(ch.Messages) != 2 {
		t.Fatalf("offline chat: %+v %v", ch, err)
	}
	if _, err := lib.Chat(ctx, string(b.ID)); err == nil {
		t.Fatal("a chat never read shouldn't appear from nowhere offline")
	}

	// Back online after the laptop took another turn, twice exported: one new pair, no repeats.
	down.Store(false)
	_ = laptop.Prompt(ctx, a.ID, "and the budget")
	_, _ = laptop.Wait(ctx, a.ID)
	for i := 0; i < 2; i++ {
		_, _ = ll.Migrate(ctx, laptop)
	}
	ch, err = lib.Chat(ctx, string(a.ID))
	if err != nil || ch.Stale || len(ch.Messages) != 4 {
		t.Fatalf("after reconnect: %d msgs stale=%v %v", len(ch.Messages), ch.Stale, err)
	}
	seen := map[string]bool{}
	for _, x := range ch.Messages {
		if seen[x.ID] {
			t.Fatal("duplicate", x.ID)
		}
		seen[x.ID] = true
	}
	if ch, err = lib.Chat(ctx, string(b.ID)); err != nil || len(ch.Messages) != 2 {
		t.Fatalf("second chat: %+v %v", ch, err)
	}
	d := lib.(interface {
		Delete(context.Context, string) error
	})
	down.Store(true)
	if err := d.Delete(ctx, string(a.ID)); err == nil {
		t.Fatal("offline deletion must not succeed")
	}
	if _, ok := ll.Meta(string(a.ID)); !ok {
		t.Fatal("offline attempt removed Library data")
	}
	down.Store(false)
	if err := d.Delete(ctx, "../outside"); !errors.Is(err, chatlib.ErrInvalidChat) {
		t.Fatalf("path traversal: %v", err)
	}
	if err := d.Delete(ctx, "missing"); err == nil {
		t.Fatal("unknown chat removed")
	}
	approvalCtx, stopApproval := context.WithCancel(ctx)
	defer stopApproval()
	go func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-approvalCtx.Done():
				return
			case <-tick.C:
				for _, it := range me.Inbox() {
					if it.Kind == "approval" && it.Answer == "" {
						_ = me.Answer(it.ID, true)
						return
					}
				}
			}
		}
	}()
	if err := d.Delete(ctx, string(a.ID)); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ctx, string(a.ID)); err != nil {
		t.Fatalf("repeat delete: %v", err)
	}
	if _, ok := ll.Meta(string(a.ID)); ok {
		t.Fatal("desktop still lists phone-deleted Library copy")
	}
	if _, err := laptop.Session(ctx, a.ID); err != nil {
		t.Fatal("Library deletion removed live runner session", err)
	}
	if _, err := ll.Migrate(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	down.Store(true)
	list, err = lib.Chats(ctx)
	if err != nil || !list.Stale || len(list.Chats) != 1 || list.Chats[0].Chat != string(b.ID) {
		t.Fatalf("stale export resurrected deleted chat: %+v %v", list, err)
	}
	if _, err := lib.Chat(ctx, string(a.ID)); err == nil {
		t.Fatal("deleted transcript remained directly readable offline")
	}

}

type configuredRunner struct{ *fakecore.Core }

func (configuredRunner) Hello(context.Context) remote.Info {
	return remote.Info{ModelConfigured: true, Model: "fixture", CoderShell: "host-auto"}
}

func TestFreshPhonePrefersSolAnchor(t *testing.T) {
	t.Setenv("RAYGENT_CLIENT_ONLY", "1")
	ctx := context.Background()
	paths := phonePaths(t)
	me := memsol.New().AddPerson("me")
	laptop := me.Devices[0]
	laptop.Anchor = false
	anchor := me.AddDevice("Studio", true)
	phone := me.AddDevice("phone", false)
	host := configuredRunner{fakecore.New("configured", fakecore.Options{Delay: time.Millisecond})}
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, host, conn, caller) })
	h, status, err := New(ctx, paths, sollink.FromAPI(phone.Client("raygent"), "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if st := cli.LoadSettings(paths); st.Host != anchor.ID || !st.HostAuto {
		t.Fatalf("expected Studio, got %q: %s", st.HostName, status(ctx).Note)
	}
	if client, _ := h.PhoneRunner(ctx, anchor.ID); client != nil {
		t.Fatal("automatic host authorized hands-free audio")
	}
	if live := status(ctx); live.Model != "fixture" || live.CoderShell != "host-auto" || !live.Remote {
		t.Fatalf("runner status lost: %+v", live)
	}
	if _, err := h.Start(ctx, core.NewSession{Mode: core.ModeChat, Prompt: "hello", Origin: core.OriginClient}); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveSettings(ctx, settingsHost(laptop.ID, laptop.Name)); err != nil {
		t.Fatal(err)
	}
	if err := h.Rebuild(); err != nil {
		t.Fatal(err)
	}
	if st := cli.LoadSettings(paths); st.Host != laptop.ID || st.HostAuto {
		t.Fatal("overrode explicit runner")
	}
	if client, _ := h.PhoneRunner(ctx, anchor.ID); client != nil {
		t.Fatal("wrong runner accepted")
	}
	client, current := h.PhoneRunner(ctx, laptop.ID)
	if client == nil || !current() {
		t.Fatal("explicit runner unavailable")
	}
	if err := h.SaveSettings(ctx, settingsHost(anchor.ID, anchor.Name)); err != nil {
		t.Fatal(err)
	}
	if current() {
		t.Fatal("voice call survived runner switch")
	}
}

// A reachable app without a provider must not consume a real prompt in its demo.
func TestPhoneWithUnconfiguredAnchor(t *testing.T) {
	ctx := context.Background()
	me := memsol.New().AddPerson("me")
	me.Devices[0].Anchor = true
	phone := me.AddDevice("phone", false)
	host := &hotCore{c: fakecore.New("Studio", fakecore.Options{})}
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, host, conn, caller) })
	t.Setenv("RAYGENT_CLIENT_ONLY", "1")
	h, status, err := New(ctx, phonePaths(t), sollink.FromAPI(phone.Client("raygent"), "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if s := status(ctx); !s.Remote || s.ModelConfigured || !strings.Contains(s.Note, "model setup") {
		t.Fatalf("status: %+v", s)
	}
	if _, err := h.Start(ctx, core.NewSession{Mode: core.ModeChat, Prompt: "keep my draft", Origin: core.OriginClient}); err == nil || !strings.Contains(err.Error(), "set up a model") {
		t.Fatalf("unconfigured host: %v", err)
	}
	if sessions, err := host.Sessions(ctx); err != nil || len(sessions) != 0 {
		t.Fatal("prompt sent to demo")
	}
}

func TestDesktopPicksAnchorAndPreservesLocalChoice(t *testing.T) {
	t.Setenv("RAYGENT_CLIENT_ONLY", "0")
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	p := phonePaths(t)
	me := memsol.New().AddPerson("owner")
	me.Devices[0].Anchor = false
	a := me.AddDevice("Lab", true)
	h, _, err := New(t.Context(), p, sollink.FromAPI(me.Devices[0].Client("raygent"), "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if s := cli.LoadSettings(p); s.Host != a.ID || !s.HostAuto {
		t.Fatal("did not pick Anchor")
	}
	if err := h.SaveSettings(t.Context(), settingsHost("local", "")); err != nil {
		t.Fatal(err)
	}
	_ = h.Rebuild()
	if s := cli.LoadSettings(p); !s.Local || s.Host != "" {
		t.Fatal("lost local choice")
	}
}

// Simulate a worker finishing a disk write after cancellation.
func TestLibraryShutdownJoinsWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		l := &library{ctx: ctx, stop: cancel, follow: make(map[core.SessionID]bool)}
		h := &hotCore{lib: l}
		finish := make(chan struct{})
		l.workers.Go(func() { <-ctx.Done(); <-finish })
		stopped := make(chan struct{})
		go func() { h.stopLibrary(); close(stopped) }()
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("returned before the writer finished")
		default:
		}
		l.watch(ctx, nil, "late")
		if len(l.follow) != 0 {
			t.Fatal("registered a watcher after shutdown")
		}
		close(finish)
		<-stopped
	})
}
