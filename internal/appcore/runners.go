package appcore

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/version"
	"github.com/apv022/sol/sdk/go/sol"
)

// clientOnly is a device that never runs an agent: the Android app. It uses another device's
// agent over Sol, and without one it does nothing (no model call and no shell on the phone).
// RAYGENT_CLIENT_ONLY=1 makes a desktop behave the same for tests.
func clientOnly() bool {
	return runtime.GOOS == "android" || os.Getenv("ANDROID_ROOT") != "" || os.Getenv("RAYGENT_CLIENT_ONLY") == "1"
}

// runner is one of the person's other devices, as a place to run tasks.
type runner struct {
	ID, Name       string
	Anchor, Online bool
	State          string // remote.State*
	Info           remote.Info
}

// Hello describes this agent to a client that is choosing where to run (remote.Helloer).
func (h *hotCore) Hello(ctx context.Context) remote.Info {
	// Never advertise a client as a runner or recursively probe its own host.
	h.mu.RLock()
	proxy := h.remoteOn != ""
	h.mu.RUnlock()
	if proxy {
		return remote.Info{Version: version.Version, Caps: []string{"client"}}
	}
	st := h.Status(ctx)
	caps := []string{"chat", "coder", "events", "workspaces", "artifacts"}
	if h.sol != nil {
		caps = append(caps, "sol", remote.ModelCapability, remote.PlanCapability)
	}
	return remote.Info{Version: version.Version, ModelConfigured: st.ModelConfigured, Model: st.Model,
		Sandbox: st.Sandbox.Available, Caps: caps, CoderShell: st.CoderShell}
}

// LocalHello describes the same active runner as the web app to the local terminal.
// It is never used by peers, who must not discover a client-only node as a runner.
func (h *hotCore) LocalHello(ctx context.Context) remote.Info {
	st := h.Status(ctx)
	return remote.Info{Node: h.Node(), Version: version.Version, Proto: remote.ProtoVersion,
		ModelConfigured: st.ModelConfigured, Model: st.Model, Sandbox: st.Sandbox.Available,
		CoderShell: st.CoderShell, Caps: []string{"chat", "coder", "events"}}
}

var _ remote.Helloer = (*hotCore)(nil)

// runners asks each other online device whether Raygent runs there and what it can do.
func (h *hotCore) runners(ctx context.Context) []runner {
	if h.sol == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil {
		return nil
	}
	list, err := h.sol.Devices(ctx)
	if err != nil {
		return nil
	}
	var out []runner
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, d := range list {
		if d.ID == me.Device.ID {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := runner{ID: d.ID, Name: d.Name, Anchor: d.Anchor, Online: d.Online, State: remote.StateOffline}
			if d.Online {
				c := remote.NewClient(remote.Dialer(h.sol.API(), me.Person.ID, d.ID), d.Name)
				var herr error
				r.Info, herr = c.Hello(ctx)
				r.State = remote.State(r.Info, herr)
			}
			mu.Lock()
			out = append(out, r)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// pickRunner chooses where a client with no choice yet should run: the one reachable runner,
// preferring a configured Sol Anchor among configured hosts. Several equally good ones are
// the person's call, so it returns nil and says why.
func pickRunner(rs []runner) (*runner, string) {
	var ready, configured, anchors []*runner
	for i := range rs {
		if rs[i].State != remote.StateReady {
			continue
		}
		ready = append(ready, &rs[i])
		if rs[i].Info.ModelConfigured {
			configured = append(configured, &rs[i])
			if rs[i].Anchor {
				anchors = append(anchors, &rs[i])
			}
		}
	}
	switch {
	case len(anchors) == 1:
		return anchors[0], ""
	case len(ready) == 1:
		return ready[0], ""
	case len(configured) == 1:
		return configured[0], ""
	case len(ready) > 1:
		names := make([]string, len(ready))
		for i, r := range ready {
			names[i] = r.Name
		}
		return nil, "Raygent runs on several of your devices (" + strings.Join(names, ", ") + "); choose which one to use under Run tasks on."
	}
	return nil, noRunnerWhy(rs)
}

// noRunnerWhy says, per device, why none can be used, and what to do.
func noRunnerWhy(rs []runner) string {
	if len(rs) == 0 {
		return "No other device of yours is paired with Sol. Pair your computer with this phone in Sol, install the Raygent app there, and open it."
	}
	var parts []string
	for _, r := range rs {
		switch r.State {
		case remote.StateNoApp:
			parts = append(parts, r.Name+": Raygent is not installed there")
		case remote.StateNotRunning:
			parts = append(parts, r.Name+": Raygent is installed but not running")
		case remote.StateDenied:
			parts = append(parts, r.Name+": Sol refused the connection")
		case remote.StateOld:
			parts = append(parts, r.Name+": its Raygent is too old for a phone, update it")
		default:
			parts = append(parts, r.Name+": offline")
		}
	}
	return "No computer can run Raygent for this phone right now (" + strings.Join(parts, "; ") + "). Start Raygent on one, then try again."
}

// discoverHost picks a runner for a client that has none, or says why not. It never picks this
// device.
func (h *hotCore) discoverHost(ctx context.Context) (*runner, string) {
	if h.sol == nil {
		return nil, "Sol is not connected. Connect Raygent to Sol, then choose a computer to run on."
	}
	return pickRunner(h.runners(ctx))
}

// noRunner is the agent of a client with nothing to run on: every call fails with why.
func noRunner(why string) remote.Unavailable {
	return remote.Unavailable{Name: "your computer", Cause: sol.Errorf("unavailable", why), ClientOnly: true, Say: why}
}
