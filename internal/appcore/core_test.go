package appcore

import (
	"context"
	"errors"
	"strings"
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
