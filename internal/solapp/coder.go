package solapp

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/sol/sdk/go/sol"
)

// Reacher is a core that can say whether the device it runs tasks on can be reached now: the
// app's core with "Run tasks on" another device. A core without it runs here.
type Reacher interface {
	Reachable(ctx context.Context) error
}

// CoderPrep is what raygent.coder_prepare answers: where a new Coder task would run and the
// first message it would start with. Nothing has started; raygent.start with mode coder and
// this draft (edited or not) starts it.
type CoderPrep struct {
	Device  string `json:"device"`      // the device's id; "" is this device
	Name    string `json:"device_name"` // what to call it
	Folder  string `json:"folder"`      // the working folder, when known here
	Remote  bool   `json:"remote"`      // the folder is the other device's
	Context *struct {
		Session string `json:"session"`
		Title   string `json:"title"`
		Turns   int    `json:"turns"` // turns in the chat; only the last one carries over
	} `json:"context,omitempty"`
	Draft   string   `json:"draft"`   // the suggested first message
	Changed []string `json:"changed"` // settings this call changed: "host", "workdir"
	Note    string   `json:"note"`
}

const maxCarry = 4000 // bytes of the chat's last reply that carry over

var artifactBlock = regexp.MustCompile("(?s)```artifact [^\n]*\n.*?(```|$)")

// actCoderPrepare readies a separate Coder task: it checks (and, if asked, sets) the device and
// working folder and builds the first message from a chat's last exchange. It never starts a
// session and never runs anything; when the chosen device can't be reached it fails with the
// reason instead of offering this one.
func (a *App) actCoderPrepare(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Device  *string `json:"device"`
		Folder  *string `json:"folder"`
		Session string  `json:"session"`
		Draft   string  `json:"draft"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	out := CoderPrep{Changed: []string{}, Name: "this device"}
	var cur map[string]any
	if a.cfg.Settings != nil {
		var err error
		if cur, err = a.cfg.Settings.Settings(ctx); err != nil {
			return nil, sol.Errorf("internal", err.Error())
		}
	}
	str := func(k string) string { s, _ := cur[k].(string); return s }
	host := str("host")
	var change SettingsChange
	if in.Device != nil && *in.Device != host {
		if a.cfg.Settings == nil {
			return nil, sol.Errorf("not_implemented", "this agent only runs tasks here")
		}
		name, ok := "", *in.Device == ""
		if !ok {
			name, ok = deviceName(cur["devices"], *in.Device)
		}
		if !ok {
			return nil, sol.Errorf("bad_request", "unknown device "+*in.Device+"; pick one of your devices with Raygent")
		}
		change.Host = &struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}{*in.Device, name}
		host = *in.Device
		out.Changed = append(out.Changed, "host")
	}
	if host != "" {
		out.Device, out.Remote = host, true
		out.Name = str("host_name")
		if change.Host != nil {
			out.Name = change.Host.Name
		}
		if in.Folder != nil && strings.TrimSpace(*in.Folder) != "" {
			return nil, sol.Errorf("bad_request", "the working folder of "+out.Name+" is set in Raygent on that device")
		}
	} else if in.Folder != nil && strings.TrimSpace(*in.Folder) != str("workdir") && strings.TrimSpace(*in.Folder) != str("workdir_now") {
		if a.cfg.Settings == nil {
			return nil, sol.Errorf("not_implemented", "the working folder can't be changed here")
		}
		d := strings.TrimSpace(*in.Folder)
		change.WorkDir = &d
		out.Changed = append(out.Changed, "workdir")
	}
	if in.Session != "" {
		ctxt, draft, err := a.carry(ctx, core.SessionID(in.Session))
		if err != nil {
			return nil, err
		}
		out.Context, out.Draft = ctxt, draft
	}
	if d := strings.TrimSpace(in.Draft); d != "" {
		if out.Draft != "" {
			out.Draft += "\n\n"
		}
		out.Draft += d
	}
	if c.DryRun {
		out.Note = "dry run: nothing was changed"
		return out, nil
	}
	if change.Host != nil || change.WorkDir != nil {
		if err := a.cfg.Settings.SaveSettings(ctx, change); err != nil {
			return nil, sol.Errorf("bad_request", err.Error())
		}
	}
	if !out.Remote {
		if cur2, err := a.settingsNow(ctx); err == nil {
			out.Folder, _ = cur2["workdir_now"].(string)
		}
	}
	if r, ok := a.cfg.Core.(Reacher); ok {
		if err := r.Reachable(ctx); err != nil {
			msg := err.Error()
			// A device chosen here that can't be reached is not kept: Run tasks on goes back
			// to what it was, so Chat isn't left pointing at it either.
			if change.Host != nil {
				back := SettingsChange{Host: &struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				}{str("host"), str("host_name")}}
				if a.cfg.Settings.SaveSettings(ctx, back) == nil {
					msg += " Run tasks on is unchanged."
				}
			}
			return nil, sol.Errorf("unavailable", msg)
		}
	}
	out.Note = "Nothing has started. raygent.start with mode coder and a prompt starts the task."
	return out, nil
}

func (a *App) settingsNow(ctx context.Context) (map[string]any, error) {
	if a.cfg.Settings == nil {
		return nil, fmt.Errorf("no settings")
	}
	return a.cfg.Settings.Settings(ctx)
}

// deviceName finds a device in the settings' device list by id.
func deviceName(list any, id string) (string, bool) {
	switch l := list.(type) {
	case []map[string]any:
		for _, d := range l {
			if d["id"] == id {
				n, _ := d["name"].(string)
				return n, true
			}
		}
	case []any:
		for _, x := range l {
			if d, ok := x.(map[string]any); ok && d["id"] == id {
				n, _ := d["name"].(string)
				return n, true
			}
		}
	}
	return "", false
}

// carry is what goes from a chat to a new Coder task: its title and last exchange, as text in
// the first message. Nothing else (no files, no tools, no access) carries over.
func (a *App) carry(ctx context.Context, id core.SessionID) (*struct {
	Session string `json:"session"`
	Title   string `json:"title"`
	Turns   int    `json:"turns"`
}, string, error) {
	info, err := a.cfg.Core.Session(ctx, id)
	if err != nil {
		return nil, "", apiError(err)
	}
	evs, err := a.snapshot(ctx, id, 0)
	if err != nil {
		return nil, "", apiError(err)
	}
	var user, reply strings.Builder
	turns := 0
	for _, e := range evs {
		switch e.Type {
		case core.EvUser:
			turns++
			user.Reset()
			reply.Reset()
			user.WriteString(e.Text)
		case core.EvText:
			reply.WriteString(e.Text)
		}
	}
	title := info.Title
	if title == "" {
		title = "Untitled"
	}
	r := strings.TrimSpace(artifactBlock.ReplaceAllString(reply.String(), "[artifact]"))
	r = cut(r, maxCarry)
	u := cut(strings.TrimSpace(user.String()), maxCarry)
	var b strings.Builder
	fmt.Fprintf(&b, "Continuing from the chat “%s”.", title)
	if u != "" {
		b.WriteString("\n\nI asked: " + u)
	}
	if r != "" {
		b.WriteString("\n\nRaygent answered: " + r)
	}
	return &struct {
		Session string `json:"session"`
		Title   string `json:"title"`
		Turns   int    `json:"turns"`
	}{string(id), title, turns}, b.String(), nil
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}
