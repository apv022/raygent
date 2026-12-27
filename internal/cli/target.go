package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
)

// Anchor returns the preferred machine even while it is offline. Availability
// must never decide whether a prompt can run locally.
func Anchor(ctx context.Context, l *sollink.Link) (sol.Device, error) {
	if l == nil {
		return sol.Device{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	me, e := l.API().WhoAmI(ctx)
	if e != nil {
		return sol.Device{}, e
	}
	ds, e := l.Devices(ctx)
	if e != nil {
		return sol.Device{}, e
	}
	var selected sol.Device
	for _, d := range ds {
		if !d.Anchor {
			continue
		}
		if d.ID == me.Device.ID {
			return sol.Device{}, nil
		}
		if selected.ID != "" {
			return sol.Device{}, fmt.Errorf("multiple Anchors: choose a runner explicitly")
		}
		selected = d
	}
	return selected, nil
}

func targetArgs(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", args, nil
	}
	if args[0] == "--runner" {
		if len(args) < 2 || args[1] == "" {
			return "", nil, usageError{"--runner needs local, auto or a paired device ID"}
		}
		return args[1], args[2:], nil
	}
	if v, ok := strings.CutPrefix(args[0], "--runner="); ok {
		if v == "" {
			return "", nil, usageError{"empty runner"}
		}
		return v, args[1:], nil
	}
	return "", args, nil
}

func terminalTarget(ctx context.Context, p config.Paths, l *sollink.Link, choice string) (*remote.Client, remote.Info, error) {
	var info remote.Info
	st := LoadSettings(p)
	if choice == "local" || choice == "" && st.Local {
		return nil, info, nil
	}
	if choice != "" && choice != "auto" {
		st.Host, st.HostName, st.HostAuto = choice, choice, false
	}
	if choice == "auto" || st.Host == "" || st.HostAuto {
		a, err := Anchor(ctx, l)
		if err != nil {
			return nil, info, fmt.Errorf("cannot check Sol Anchor: %w", err)
		}
		if a.ID != "" {
			changed := st.Host != a.ID
			st.Host, st.HostName, st.HostAuto = a.ID, a.Name, true
			if choice == "" && changed {
				if err := SaveSettings(p, st); err != nil {
					return nil, info, err
				}
			}
		} else if choice == "auto" && l != nil && !st.HostAuto {
			st.Host = ""
		}
	}
	if st.Host == "" {
		return nil, info, nil
	}
	if l == nil {
		return nil, info, fmt.Errorf("runner %s needs Sol. Nothing ran locally", st.HostName)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	me, err := l.API().WhoAmI(ctx)
	if err != nil {
		return nil, info, err
	}
	ds, err := l.Devices(ctx)
	if err != nil {
		return nil, info, err
	}
	for _, d := range ds {
		if d.ID != st.Host || d.ID == me.Device.ID {
			continue
		}
		if !d.Online {
			return nil, info, fmt.Errorf("runner %s is offline. Nothing ran locally", d.Name)
		}
		c := remote.NewClient(remote.Dialer(l.API(), me.Person.ID, d.ID), d.Name)
		info, err = c.Hello(ctx)
		if state := remote.State(info, err); state != remote.StateReady || !info.ModelConfigured {
			return nil, info, fmt.Errorf("runner %s unavailable (%s). Check Raygent and its model in Settings", d.Name, state)
		}
		return c, info, nil
	}
	return nil, info, fmt.Errorf("runner %s is not paired. Nothing ran locally", st.HostName)
}

func runOn(ctx context.Context, c core.Core, env Env, prompt string, want core.WorkChoice) error {
	return runOnProject(ctx, c, env, prompt, "", want)
}

// placeFor is where a new session of c will work and how freely: what the command said, else the
// device's choice for new work. It is printed before anything starts.
func placeFor(ctx context.Context, c core.Core, env Env, want core.WorkChoice) (core.WorkChoice, error) {
	if want.Location != "" {
		l, err := core.ParseLocation(string(want.Location))
		if err != nil {
			return want, usageError{"--on: " + err.Error()}
		}
		want.Location = l
	}
	if want.Access != "" {
		if m, err := core.ParseAccess(string(want.Access)); err != nil || m == core.AccessOff {
			if err == nil {
				err = errors.New("choose read, ask or full")
			}
			return want, usageError{"--access: " + err.Error()}
		}
	}
	at := c.Node()
	if ac, ok := c.(core.AccessController); ok {
		st, err := ac.Access(ctx, "")
		switch {
		case err != nil && want == core.WorkChoice{}: // an older runner has no choice to show
		case err != nil:
			return want, err
		default:
			want.Location, want.Access = cmp.Or(want.Location, st.Location), cmp.Or(want.Access, st.Mode)
			at += " · " + core.LocationLabels[want.Location] + " · " + core.AccessLabels[want.Access]
		}
	}
	fmt.Fprintf(env.Stderr, "[%s]\n", at)
	return want, nil
}

func runOnProject(ctx context.Context, c core.Core, env Env, prompt, project string, want core.WorkChoice) error {
	want, err := placeFor(ctx, c, env, want)
	if err != nil {
		return err
	}
	t := newTerm(env)
	var id core.SessionID
	for {
		if prompt == "" {
			var ok bool
			prompt, ok = t.ask("\n> ")
			if !ok {
				return nil
			}
			if prompt == "" {
				continue
			}
		}
		if id == "" {
			mode := core.ModeChat
			if project != "" {
				mode = core.ModeCoder
			}
			i, err := c.Start(ctx, core.NewSession{Mode: mode, Project: project, Prompt: prompt, Origin: core.OriginClient, Location: want.Location, Access: want.Access})
			if err != nil {
				return err
			}
			id = i.ID
		} else if err := c.Prompt(ctx, id, prompt); err != nil {
			return err
		}
		if err := t.follow(ctx, c, id); err != nil {
			return err
		}
		if !t.interactive {
			return nil
		}
		prompt = ""
	}
}

// An explicit local execution override may consult its own Anchor's bounded
// read-only index. This operation never submits a task or transfers credentials.
func readAnchor(ctx context.Context, l *sollink.Link, d sol.Device) (learn.Index, error) {
	if !d.Online {
		return learn.Index{}, fmt.Errorf("Anchor offline")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	me, err := l.API().WhoAmI(ctx)
	if err != nil {
		return learn.Index{}, err
	}
	return remote.NewClient(remote.Dialer(l.API(), me.Person.ID, d.ID), d.Name).Index(ctx)
}
