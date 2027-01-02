package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/version"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
)

type voiceApp struct {
	core.Core
	mu    sync.Mutex
	saved phonon.Selection
}

func (*voiceApp) Hello(context.Context) remote.Info {
	return remote.Info{Version: version.Version}
}

func (a *voiceApp) Voice(_ context.Context, q voice.Request) (voice.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	const binding = "runner-at-start"
	if q.Op != "status" && q.Binding != binding {
		return voice.Result{}, voice.ErrRunnerChanged
	}
	pack := phonon.Pack{Checkpoint: phonon.Checkpoints[0]}
	for _, v := range phonon.Catalog {
		if v.ID == phonon.Toby || v.Name == "Brooklyn" && v.Language == "en" {
			pack.Voices = append(pack.Voices, v)
		}
	}
	switch q.Op {
	case "select":
		a.saved = q.Selection
	case "speak":
		if q.Selection != a.saved || q.Text != "Hello!" {
			return voice.Result{}, phonon.ErrSelection
		}
		if err := q.PCM([]byte(q.Selection.Voice[:8])); err != nil {
			return voice.Result{}, err
		}
		return voice.Result{}, q.PCM([]byte(q.Selection.Voice[8:]))
	case "status":
	default:
		return voice.Result{}, phonon.ErrSelection
	}
	return voice.Result{Ready: true, Playback: voice.Playback, Binding: binding,
		Packs: []phonon.Pack{pack}, Selection: a.saved}, nil
}

func TestVoiceUsesPrivateAppWithoutChat(t *testing.T) {
	d, err := os.MkdirTemp("/tmp", "rg-voice-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	t.Setenv("HOME", d)
	t.Setenv("XDG_CONFIG_HOME", d)
	t.Setenv("RAYGENT_CONFIG_DIR", "")
	t.Setenv("SOL_DIR", filepath.Join(d, "sol"))
	app := &voiceApp{Core: fakecore.New("app", fakecore.Options{}), saved: phonon.Default()}
	stop, err := localcli.Serve(t.Context(), app, true)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("runner disallows Unix sockets: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, _, err := localcli.Connect(t.Context()); err == nil {
		t.Fatal("chat opened without a model")
	}
	const brooklyn = "D6COLz20Hw7uh3UK"
	for _, tc := range []struct{ args, want string }{
		{"list", "* " + phonon.Toby}, {"sample Hello!", phonon.Toby},
		{"set brooklyn", "Brooklyn"}, {"list", "* " + brooklyn}, {"sample Hello!", brooklyn},
		{"set 40m-fr Brooklyn", ""}, {"list", "* " + brooklyn},
	} {
		code, out, msg := run(t, "", append([]string{"voice"}, strings.Fields(tc.args)...)...)
		if (code == 0) != (tc.want != "") || !strings.Contains(out, tc.want) {
			t.Fatalf("voice %s got %d %q %q", tc.args, code, out, msg)
		}
	}
	if code, _, _ := run(t, "", "--config-dir", d, "voice", "list"); code == 0 {
		t.Fatal("explicit standalone config used the app's pack")
	}
}
