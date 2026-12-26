package sollink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// Env is what Raygent can see of the owner's Sol from this device, read live. A part that
// could not be read is named in Missing with the reason, never shown as empty.
type Env struct {
	At       time.Time    `json:"at"`
	Me       string       `json:"me,omitempty"` // the owner's name
	MeID     string       `json:"-"`
	AppID    string       `json:"app,omitempty"`
	Scopes   []string     `json:"scopes,omitempty"`
	Device   EnvDevice    `json:"device"`
	Devices  []EnvDevice  `json:"devices,omitempty"` // the owner's other devices
	People   []EnvPerson  `json:"people,omitempty"`
	Apps     []EnvApp     `json:"apps,omitempty"`
	Services []EnvService `json:"services,omitempty"`
	// Drive is SolDrive's folder on this device, as the Files app reports it ("" when Files does
	// not keep one here), and DriveState its sync state.
	Drive      string  `json:"drive,omitempty"`
	DriveState string  `json:"drive_state,omitempty"`
	Key        KeyInfo `json:"agent_key"`
	// Direct: Auto mode runs routine edits as the owner.
	Direct  bool      `json:"direct,omitempty"`
	Command bool      `json:"sol_command"`
	Missing []Missing `json:"missing,omitempty"`
}

// Missing is a part of Sol that Raygent cannot see, and why.
type Missing struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

// EnvDevice is one of the owner's devices.
type EnvDevice struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
	Anchor bool   `json:"anchor,omitempty"`
	// Apps are apps with their own window that this device hosts (Sol lists only those for
	// another device). AppsKnown is false when that could not be read.
	Apps      []string `json:"apps,omitempty"`
	AppsKnown bool     `json:"apps_known,omitempty"`
}

// EnvPerson is a contact.
type EnvPerson struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// EnvApp is an app on this device.
type EnvApp struct {
	ID          string   `json:"id"`
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Version     string   `json:"version,omitempty"`
	Reads       int      `json:"reads"`
	Changes     int      `json:"changes"`
	Verbs       []string `json:"-"`
	// State is "running", "stopped" or "" when this device cannot say.
	State string `json:"state,omitempty"`
}

// EnvService is a service shared over the owner's private network.
type EnvService struct {
	Device  string `json:"device"`
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
	HTTP    bool   `json:"http,omitempty"`
}

const (
	envTTL   = 5 * time.Minute
	envLimit = 10 * time.Second // the longest one refresh may take
)

type envCache struct {
	mu   sync.Mutex
	val  *Env
	busy chan struct{} // closed when the refresh in progress ends
	old  bool
	id   string
	key  *KeyInfo
	keyA time.Time
}

func (c *envCache) drop() {
	c.mu.Lock()
	c.old, c.key = true, nil
	c.mu.Unlock()
}

// me is the owner's id.
func (l *Link) me(ctx context.Context) string {
	l.env.mu.Lock()
	id := l.env.id
	l.env.mu.Unlock()
	if id != "" || l.api == nil {
		return id
	}
	if who, err := l.api.WhoAmI(ctx); err == nil {
		id = who.Person.ID
		l.env.mu.Lock()
		l.env.id = id
		l.env.mu.Unlock()
	}
	return id
}

// Env returns the current picture. A recent one comes from memory at once. An older one also
// comes at once, while a fresh one is read in the background. Only the very first look waits,
// and no longer than ctx allows: a slow Sol gives ok false, not a slow turn.
func (l *Link) Env(ctx context.Context) (Env, bool) {
	c := &l.env
	c.mu.Lock()
	if c.val != nil && !c.old && time.Since(c.val.At) < envTTL {
		defer c.mu.Unlock()
		return *c.val, true
	}
	if c.busy == nil {
		c.busy = make(chan struct{})
		go l.refreshEnv(c.busy)
	}
	busy, have, old := c.busy, c.val, c.old
	c.mu.Unlock()
	if have != nil && !old {
		return *have, true
	}
	select {
	case <-busy:
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.val == nil {
		return Env{}, false
	}
	return *c.val, true
}

func (l *Link) refreshEnv(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), envLimit)
	defer cancel()
	l.env.mu.Lock()
	l.env.old = false // a drop during the read asks for another one
	l.env.mu.Unlock()
	e := l.readEnv(ctx)
	l.env.mu.Lock()
	l.env.val, l.env.busy = &e, nil
	if e.MeID != "" {
		l.env.id = e.MeID
	}
	l.env.mu.Unlock()
	close(done)
}

// agentKey is the owner's agent key as last checked.
func (l *Link) agentKey(ctx context.Context) KeyInfo {
	c := &l.env
	c.mu.Lock()
	if c.key != nil && time.Since(c.keyA) < envTTL && (c.key.Expires.IsZero() || time.Now().Before(c.key.Expires)) {
		defer c.mu.Unlock()
		return *c.key
	}
	c.mu.Unlock()
	kctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	k := findAgentKey(kctx)
	c.mu.Lock()
	c.key, c.keyA = &k, time.Now()
	c.mu.Unlock()
	return k
}

func why(err error) string {
	switch {
	case errors.Is(err, sol.ErrForbidden):
		return "Sol has not given Raygent this permission (reinstall or reconnect Raygent and allow it)"
	case errors.Is(err, sol.ErrUnauthorized):
		return "Sol no longer accepts Raygent's registration"
	case errors.Is(err, context.DeadlineExceeded):
		return "Sol did not answer in time"
	}
	return oneLine(err.Error(), 160)
}

func (l *Link) readEnv(ctx context.Context) Env {
	e := Env{At: time.Now(), Direct: l.Direct, Command: HasSolCommand()}
	var mu sync.Mutex
	miss := func(what string, err error) {
		mu.Lock()
		e.Missing = append(e.Missing, Missing{What: what, Why: why(err)})
		mu.Unlock()
	}
	me, err := l.api.WhoAmI(ctx)
	if err != nil {
		miss("everything in Sol", err)
		e.Key = l.agentKey(ctx)
		return e
	}
	e.Me, e.MeID, e.AppID, e.Scopes = me.Person.DisplayName(), me.Person.ID, me.App.ID, me.App.Scopes
	e.Device = EnvDevice{ID: me.Device.ID, Name: me.Device.Name, Online: true, Anchor: me.Device.Anchor}
	var wg sync.WaitGroup
	wg.Go(func() { e.Key = l.agentKey(ctx) })
	wg.Go(func() {
		people, err := l.api.People(ctx)
		if err != nil {
			miss("people", err)
			return
		}
		for _, p := range people {
			e.People = append(e.People, EnvPerson{ID: p.ID, Name: oneLine(p.DisplayName(), 60), Online: p.Online})
		}
	})
	wg.Go(func() { e.Apps = l.readApps(ctx, miss) })
	wg.Go(func() { e.Services = l.readServices(ctx, miss) })
	wg.Go(func() {
		if _, ok, _ := l.Spec(ctx, "files.status"); !ok {
			return // no Files app here; readApps reports a catalog that cannot be read
		}
		var st struct{ Folder, State string }
		if err := l.solRead(ctx, "files.status", struct{}{}, &st); err != nil {
			miss("SolDrive's state", err)
			return
		}
		e.Drive, e.DriveState = oneLine(st.Folder, 200), oneLine(st.State, 40)
	})
	wg.Go(func() {
		list, err := l.api.Devices(ctx)
		if err != nil {
			miss("your other devices", err)
			return
		}
		var out []EnvDevice
		for _, d := range list {
			if d.ID == me.Device.ID {
				e.Device.Anchor = d.Anchor
				continue
			}
			out = append(out, EnvDevice{ID: d.ID, Name: oneLine(d.Name, 60), Online: d.Online, Anchor: d.Anchor})
		}
		var dw sync.WaitGroup
		for i := range out {
			if !out[i].Online {
				continue
			}
			dw.Go(func() {
				var rows []struct{ ID string }
				if l.solRead(ctx, "sol.apps.hosted", map[string]string{"device": out[i].ID}, &rows) == nil {
					out[i].AppsKnown = true
					for _, r := range rows {
						out[i].Apps = append(out[i].Apps, oneLine(r.ID, 40))
					}
				}
			})
		}
		dw.Wait()
		e.Devices = out
	})
	wg.Wait()
	sort.Slice(e.Missing, func(i, j int) bool { return e.Missing[i].What < e.Missing[j].What })
	return e
}

func (l *Link) solRead(ctx context.Context, action string, args, out any) error {
	res, err := l.api.CallAction(ctx, sol.ActionCall{Action: action, Args: mustJSON(args)})
	if err != nil {
		return err
	}
	if res.Approval != "" {
		return errors.New("Sol asked for approval of a read")
	}
	return json.Unmarshal(res.Output, out)
}

// readApps counts each app's actions and adds names, purposes and state where the sol command
// can say (Sol's app door lists only actions).
func (l *Link) readApps(ctx context.Context, miss func(string, error)) []EnvApp {
	cat, err := l.Catalog(ctx)
	if err != nil {
		miss("apps", err)
		return nil
	}
	byID := map[string]*EnvApp{}
	for _, a := range cat {
		id := AppOf(a.Name)
		if id == "sol" {
			continue // counted for itself in sol_find, not an app to talk about
		}
		app := byID[id]
		if app == nil {
			app = &EnvApp{ID: id}
			byID[id] = app
		}
		_, verb, _ := strings.Cut(a.Name, ".")
		app.Verbs = append(app.Verbs, verb)
		if a.Effect == sol.EffectRead {
			app.Reads++
		} else {
			app.Changes++
		}
	}
	if HasSolCommand() {
		out, err := exec.CommandContext(ctx, solBin(), "apps", "--json").Output()
		var rows []struct {
			ID, Name, Description, Version string
			Running, External              bool
		}
		if err != nil || json.Unmarshal(out, &rows) != nil {
			miss("app names and state", errors.New("the sol command did not list apps"))
		}
		for _, r := range rows {
			if r.ID == l.Self || r.ID == "raygent" || r.ID == "raygent-terminal" {
				continue
			}
			app := byID[r.ID]
			if app == nil {
				app = &EnvApp{ID: r.ID} // installed, offers no actions
				byID[r.ID] = app
			}
			app.Name, app.Description, app.Version = oneLine(r.Name, 40), oneLine(r.Description, 160), oneLine(r.Version, 40)
			app.State = "stopped"
			if r.Running || r.External {
				app.State = "running"
			}
		}
	}
	out := make([]EnvApp, 0, len(byID))
	for _, a := range byID {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (l *Link) readServices(ctx context.Context, miss func(string, error)) []EnvService {
	type svc struct {
		Name string
		Port int
		HTTP bool
	}
	var st struct {
		Enabled  bool
		Services []svc
		Devices  []struct {
			ID, Name, Host, Alias string
			This, Reachable       bool
		}
	}
	if err := l.solRead(ctx, "sol.solnet.status", struct{}{}, &st); err != nil {
		miss("shared services", err)
		return nil
	}
	if !st.Enabled {
		miss("shared services", errors.New("Solnet, your devices' private network, is off here (the owner can turn it on in Sol)"))
		return nil
	}
	var out []EnvService
	add := func(device, host string, list []svc) {
		for _, s := range list {
			addr := ""
			if host != "" {
				addr = fmt.Sprintf("%s:%d", host, s.Port)
			}
			out = append(out, EnvService{Device: oneLine(device, 60), Name: oneLine(s.Name, 60), Address: addr, HTTP: s.HTTP})
		}
	}
	for _, d := range st.Devices {
		host := d.Alias
		if host == "" {
			host = d.Host
		}
		if d.This {
			add(d.Name, host, st.Services)
			continue
		}
		if !d.Reachable {
			continue
		}
		var got struct {
			State    string
			Services []svc
		}
		if err := l.solRead(ctx, "sol.solnet.services", map[string]string{"device": d.ID}, &got); err != nil || got.State == "unavailable" {
			if err == nil {
				err = errors.New("that device did not answer")
			}
			miss("shared services on "+oneLine(d.Name, 60), err)
			continue
		}
		add(d.Name, host, got.Services)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Device+"\x00"+out[i].Name < out[j].Device+"\x00"+out[j].Name })
	return out
}

// oneLine makes text supplied by an app or a device safe to put in a prompt: one line, no
// markup, bounded.
func oneLine(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '`' || r == '<' || r == '>' || r == '#' || r == '\u2028' || r == '\u2029':
			return -1
		case r < ' ' || r == 0x7f:
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// solReads are Sol's own approval-free reads. They work through the app door, which does not
// list them (checked against Sol fc2f4f4).
func solReads() []sol.ActionSpec {
	dev := &sol.Schema{Type: "object", Required: []string{"device"}, Properties: map[string]*sol.Schema{"device": {Type: "string"}}}
	none := &sol.Schema{Type: "object"}
	r := func(name, desc string, in *sol.Schema) sol.ActionSpec {
		return sol.ActionSpec{Name: name, Description: desc, Input: in, Effect: sol.EffectRead, Approval: sol.ApprovalNever}
	}
	return []sol.ActionSpec{
		r("sol.devices.list", "The owner's devices: name, id, online, admin, anchor, last seen", none),
		r("sol.apps.available", "Apps the owner can install from the channels they follow, with the version installed here", none),
		r("sol.apps.updates", "Installed apps that have a newer release", none),
		r("sol.apps.channels", "The app channels the owner follows", none),
		r("sol.apps.hosted", "Apps with a window that can be opened on another device of the owner (device id)", dev),
		r("sol.solnet.status", "The owner's private network: shared services, device addresses, what is reachable", none),
		r("sol.solnet.services", "Services one of the owner's devices shares (device id)", dev),
		r("sol.transports.list", "How this device connects: each transport and its state", none),
		r("sol.onions.list", "Local ports published as public onion services", none),
		r("sol.profile.show", "The owner's profile name and picture", none),
	}
}
