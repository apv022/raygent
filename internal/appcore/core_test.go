package appcore

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// brokenSol is a phone whose Sol connection is down.
type brokenSol struct{ sol.API }

func (brokenSol) WhoAmI(context.Context) (sol.WhoAmI, error) {
	return sol.WhoAmI{}, errors.New("sol is not running")
}

// The phone chose its desktop under "Run tasks on". When the desktop can't be set up, tasks
// fail with the reason; they never run on the phone.
func TestChosenDesktopUnavailableNeverRunsHere(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{AgentDir: dir + "/agent", ConfigDir: dir + "/config", StateDir: dir + "/state", Node: "phone"}
	if err := cli.SaveSettings(paths, cli.Settings{Host: "dev-desktop", HostName: "desktop"}); err != nil {
		t.Fatal(err)
	}
	me := memsol.New().AddPerson("me")
	link := sollink.FromAPI(brokenSol{me.Client("raygent")}, "raygent")
	h, status, err := New(context.Background(), paths, link)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, ok := h.c.(remote.Unavailable); !ok || h.built != nil {
		t.Fatalf("core is %T, built %v: the phone would run tasks itself", h.c, h.built != nil)
	}
	ctx := context.Background()
	if _, err := h.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient}); err == nil || !strings.Contains(err.Error(), "desktop") {
		t.Fatalf("start: %v", err)
	}
	if st := status(ctx); !strings.Contains(st.Note, "Nothing runs on this device") {
		t.Fatalf("status note: %q", st.Note)
	}
	// Artifacts are the desktop's too: the phone's own store is never used in its place.
	if h.arts == nil {
		t.Fatal("the phone's store didn't open")
	}
	if _, err := h.arts.Create(artifact.New{Session: "phone-1", Title: "local", Kind: artifact.Markdown, Content: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if list, err := h.ArtifactList(ctx, ""); err == nil || len(list) != 0 || !strings.Contains(err.Error(), "desktop") {
		t.Fatalf("artifacts with the desktop unavailable: %v %v", list, err)
	}
}

// A saved "Run tasks on" device with no Sol at all (not installed, not running, or not yet
// connected at startup) must not fall back to the local agent, even with a working local
// model: Chat and Coder both fail with the reason and the local provider is never called.
func TestSavedHostWithoutSolNeverRunsHere(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "no", http.StatusTeapot)
	}))
	defer provider.Close()
	dir := t.TempDir()
	paths := config.Paths{AgentDir: dir + "/agent", ConfigDir: dir + "/config", StateDir: dir + "/state", Node: "phone"}
	if err := cli.SetupRole(paths, config.RoleMain, provider.URL, "synthetic-model", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	if err := cli.SaveSettings(paths, cli.Settings{Host: "dev-desktop", HostName: "desktop"}); err != nil {
		t.Fatal(err)
	}
	h, status, err := New(context.Background(), paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, ok := h.c.(remote.Unavailable); !ok || h.built != nil {
		t.Fatalf("core is %T, built %v: tasks would run here", h.c, h.built != nil)
	}
	ctx := context.Background()
	for _, mode := range []core.Mode{core.ModeChat, core.ModeCoder} {
		_, err := h.Start(ctx, core.NewSession{Prompt: "touch marker", Origin: core.OriginClient, Mode: mode})
		if err == nil || !strings.Contains(err.Error(), "Sol is not connected") || !strings.Contains(err.Error(), "desktop") {
			t.Fatalf("%s start: %v", mode, err)
		}
	}
	if st := status(ctx); !strings.Contains(st.Note, "Nothing runs on this device") || !strings.Contains(st.Note, "desktop") {
		t.Fatalf("status note: %q", st.Note)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("the local provider got %d calls", n)
	}
}

// A registration without the dial scope (Raygent from before beta 8) can't reach the chosen
// laptop: that shows as a permission problem before any call, and nothing runs here.
func TestNoDialScopeIsDeniedNeverRunsHere(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{AgentDir: dir + "/agent", ConfigDir: dir + "/config", StateDir: dir + "/state", Node: "phone"}
	if err := cli.SaveSettings(paths, cli.Settings{Host: "dev-laptop", HostName: "laptop"}); err != nil {
		t.Fatal(err)
	}
	me := memsol.New().AddPerson("me")
	m, err := sol.ParseManifest([]byte(`{"id":"raygent","version":"1","exec":"external","scopes":["actions","inbox","people"]}`))
	if err != nil {
		t.Fatal(err)
	}
	me.Install(m, nil)
	h, _, _ := New(context.Background(), paths, sollink.FromAPI(me.Client("raygent"), "raygent"))
	defer h.Close()
	if _, ok := h.c.(remote.Unavailable); !ok || h.built != nil {
		t.Fatalf("core is %T: tasks would run here", h.c)
	}
	_, err = h.Sessions(context.Background())
	if remote.Kind(err) != remote.KindDenied || !strings.Contains(err.Error(), "dial") {
		t.Fatalf("sessions: kind %q, %v", remote.Kind(err), err)
	}
}
