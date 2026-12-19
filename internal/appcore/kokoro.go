package appcore

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/sol/sdk/go/sol"
)

// RunnerKokoro is only exposed by authenticated Settings. Recheck the saved
// target on each poll and never redirect a stale request to this machine.
func (h *hotCore) RunnerKokoro(ctx context.Context, q remote.KokoroRequest) remote.KokoroState {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	fail := func(msg string) remote.KokoroState {
		return remote.KokoroState{Device: q.Device, Phase: "blocked", Message: msg}
	}
	if h.sol == nil || q.Device == "" {
		return fail("Connect to Sol to manage speech.")
	}
	st := cli.LoadSettings(h.paths)
	if (st.Host == "" && q.Device != "local") || (st.Host != "" && (st.Local || q.Device != st.Host)) {
		return fail("Runner changed. Reopen Settings.")
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil || !h.manager(ctx, me.Device.ID) {
		return fail("Use a Sol manager device to install Kokoro.")
	}
	if st.Host == "" {
		if clientOnly() {
			return fail("Select a computer to run speech.")
		}
		return h.speechPack.request(ctx, q)
	}
	dial := h.modelDial(ctx, q.Device)
	if dial == nil {
		return fail("Runner unavailable. Check pairing, connection and Sol permissions.")
	}
	s, err := remote.NewClient(dial, q.Device).Kokoro(ctx, q)
	if err != nil || s.Device != q.Device {
		return fail("Cannot confirm this runner. Check its connection and update Raygent on both devices.")
	}
	return s
}

func (h *hotCore) ManageKokoro(ctx context.Context, caller sol.Caller, q remote.KokoroRequest) remote.KokoroState {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if !h.AllowModelSetup(ctx, caller, q.Device) {
		return remote.KokoroState{Device: q.Device, Phase: "blocked", Message: "Runner could not verify the target and Sol manager permission."}
	}
	return h.speechPack.request(ctx, q)
}

// One bounded download survives closing Settings. A poll never starts or
// retries an install. The existing installer verifies before atomic publication.
type kokoroJob struct {
	mu             sync.Mutex
	phase, message string
	cancel         context.CancelFunc
	closed         bool
}

func (j *kokoroJob) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closed = true
	if j.cancel != nil {
		j.cancel()
	}
}

func (j *kokoroJob) request(ctx context.Context, q remote.KokoroRequest) remote.KokoroState {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := remote.KokoroState{Device: q.Device, Phase: "blocked"}
	if j.closed || ctx.Err() != nil || q.Op != "install" && q.Op != "status" {
		s.Message = "Runner unavailable."
		return s
	}
	st, err := voice.Local(ctx, voice.Request{Op: "status"})
	switch {
	case err != nil || !st.Ready:
		s.Message = "Install the voice-enabled Raygent release on this runner."
	case st.Kokoro:
		s.Phase = "installed"
	case !st.KokoroInstall:
		s.Message = "This runner needs a Linux x64 Raygent release with the Kokoro helper."
	case j.phase == "running":
		s.Phase, s.Message = j.phase, j.message
	case q.Op == "install":
		job, cancel := context.WithTimeout(context.Background(), 35*time.Minute)
		j.cancel = cancel
		j.phase, j.message = "running", "Starting verified download…"
		s.Phase, s.Message = j.phase, j.message
		go func() {
			defer cancel()
			err := voice.InstallKokoro(job, j, true)
			j.mu.Lock()
			defer j.mu.Unlock()
			j.phase, j.message, j.cancel = "", "", nil
			if err != nil {
				j.phase, j.message = "failed", installFailure(err)
			}
		}()
	case j.phase == "failed":
		s.Phase, s.Message = j.phase, j.message
	default:
		s.Phase = "available"
	}
	return s
}

func (j *kokoroJob) Write(p []byte) (int, error) {
	// The installer writes fixed stage names and byte counts, never errors.
	line := strings.TrimSpace(string(p))
	if !strings.HasPrefix(line, "Kokoro English") && !strings.HasPrefix(line, "Installed.") {
		j.mu.Lock()
		j.message = line
		j.mu.Unlock()
	}
	return len(p), nil
}

func installFailure(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return "Raygent cannot write to the runner’s private configuration directory."
	case errors.Is(err, context.DeadlineExceeded):
		return "Installation timed out."
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "Download interrupted."
	}
	// Do not return filesystem errors or signed download URLs to the client.
	for _, msg := range []string{"checksum mismatch", "download failed", "download returned HTTP", "unexpected download size", "need 800 MiB free", "existing or inaccessible kokoro-v1 directory", "incompatible helper", "speech test failed", "keep Kokoro outside SolDrive", "use a local config directory without links or colons"} {
		if strings.Contains(err.Error(), msg) {
			if msg == "download returned HTTP" {
				return "Upstream download unavailable."
			}
			return "Installation failed (" + msg + ")."
		}
	}
	return "Could not install the pack. Check runner storage and connectivity."
}
