// Package devserver is Raygent's UI against an in-memory Sol and a scripted fake core: what
// `make dev` (cmd/raygent-dev) serves, and what the browser suites in `make browser-test` drive.
// No model, no daemon, no network: everything is synthetic and lives in a temporary folder that
// Close removes.
package devserver

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/chatlib"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// Options tune the scripted core.
type Options struct {
	// Delay is the pause between streamed pieces of a task.
	Delay time.Duration
	// Note is the banner text ("" for none, as in screenshots).
	Note string
	// Showcase adds a chat for every state the UI can show, schedules and a second paired runner.
	Showcase bool
	// Logf receives diagnostics; nil discards them.
	Logf func(format string, args ...any)
}

// Server is a running dev UI.
type Server struct {
	http.Handler
	// Providers are the synthetic model endpoints (loopback).
	Providers Providers
	dir       string
	stop      func()
}

// Close stops the synthetic providers and removes the server's temporary data.
func (s *Server) Close() error { s.stop(); return os.RemoveAll(s.dir) }

// New starts the scripted app. Serve its Handler on loopback only.
func New(ctx context.Context, o Options) (*Server, error) {
	n := memsol.New()
	me := n.AddPerson("Alice")
	m, err := sol.ParseManifest(raygent.ManifestJSON)
	if err != nil {
		return nil, err
	}
	c := me.Devices[0].Client(raygent.AppID)
	dir, err := os.MkdirTemp("", "raygent-dev-")
	if err != nil {
		return nil, err
	}
	arts, err := artifact.Open(filepath.Join(dir, "artifacts"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	provs, stopProvs, err := startProviders()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	set, err := newSettings(dir, provs, o.Showcase)
	if err != nil {
		stopProvs()
		os.RemoveAll(dir)
		return nil, err
	}
	brain, err := newLearning(filepath.Join(dir, "brain"), o.Showcase)
	if err != nil {
		stopProvs()
		os.RemoveAll(dir)
		return nil, err
	}
	fc := devCore{fakecore.New("laptop", fakecore.Options{Delay: o.Delay, Seed: true, Showcase: o.Showcase, Artifacts: arts, Dir: filepath.Join(dir, "jobs")}), set}
	app := solapp.New(c, solapp.Config{Core: fc, Artifacts: artifact.Local{Store: arts}, Logf: o.Logf, Library: devLibrary{}, Settings: set, Setup: set.Setup, Learning: brain,
		Status: func(context.Context) solapp.Status {
			note := o.Note
			if name, on := set.unreachable(); on {
				note = "Tasks run on " + name + ", which can't be reached from here. Nothing runs on this device; choose This device under Run tasks on to work here."
			}
			return solapp.Status{ModelConfigured: true, Model: "demo-model", Sandbox: sandbox.Status{Available: true, Landlock: 4, NetNS: true, RootFS: "alpine-3.21"},
				Note: note}
		}})
	me.Install(m, app.Handler())
	if err := app.Start(ctx); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	bridge := http.StripPrefix("/_sol", memsol.NewServer(n))
	tok := c.Token()
	hooks := set.gpt.devHooks()
	front := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_dev/chatgpt/") {
			hooks.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/_sol/v1/") {
			r.Header.Set("Authorization", "Bearer "+tok)
			bridge.ServeHTTP(w, r)
			return
		}
		r.Header.Set("Sol-Person", me.ID)
		r.Header.Set("Sol-Device", me.Devices[0].ID)
		r.Header.Set("Sol-Self", "1")
		app.Handler().ServeHTTP(w, r)
	})
	return &Server{Handler: front, dir: dir, stop: func() { set.gpt.close(); stopProvs() }, Providers: provs}, nil
}

// devLibrary is a fixed shared chat library with one chat no runner has (synthetic text), so the
// UI's library path is testable without Sol.
type devLibrary struct{}

var devLibChat = chatlib.Meta{Chat: "lib-ski", Title: "Ski trip ideas (library)", Mode: "chat", Device: "tablet",
	Created: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Updated: time.Date(2026, 12, 1, 9, 5, 0, 0, time.UTC)}

func (devLibrary) Chats(context.Context) (solapp.LibraryList, error) {
	return solapp.LibraryList{Chats: []chatlib.Meta{devLibChat}}, nil
}

func (devLibrary) Chat(_ context.Context, id string) (solapp.LibraryChat, error) {
	if id != devLibChat.Chat {
		return solapp.LibraryChat{}, os.ErrNotExist
	}
	t := devLibChat.Created
	return solapp.LibraryChat{Chat: devLibChat, Messages: []chatlib.Message{
		{ID: "000000000000000000000001", Chat: id, Kind: "user", Text: "Where should we ski in March?", Time: t, Device: "tablet", Seq: 1},
		{ID: "000000000000000000000002", Chat: id, Kind: "assistant", Text: "Try Revelstoke for powder.", Time: t.Add(time.Minute), Device: "tablet", Seq: 2},
	}}, nil
}
