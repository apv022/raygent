// Package fakesol is a realistic Sol for tests, on the SDK's in-memory network (memsol): the five
// built-in apps with the action declarations a real daemon served (builtin.json, read from Sol
// fc2f4f4 through GET /v1/actions), a few of the owner's other apps, a vault, and "zeta", an app
// no Raygent code names. It answers the way a real daemon was seen to: `sol.*` actions run but
// are not listed, secret reads go to the Inbox, results are handed over once. Only tests import it.
package fakesol

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

//go:embed builtin.json
var builtin []byte

//go:embed apps.json
var others []byte

// World is one owner's Sol, with a contact (Grace) and two more devices.
type World struct {
	Net     *memsol.Network
	Me      *memsol.Person
	Friend  *memsol.Person
	Offline map[string]bool // device names that are offline

	mu    sync.Mutex
	next  int
	rows  map[string][]map[string]any // app -> its records
	calls []Call
	fail  map[string]func(n int) error
}

// Call is one action an app actually ran.
type Call struct {
	Action string
	Args   json.RawMessage
}

// New builds the world: homelab (this device), laptop (online, hosts RayCut) and pixel (offline).
func New() *World {
	w := &World{Net: memsol.New(), Offline: map[string]bool{"pixel": true}, rows: map[string][]map[string]any{}, fail: map[string]func(int) error{}}
	w.Me = w.Net.AddPerson("Ada")
	w.Me.Devices[0].Name = "homelab"
	w.Me.AddDevice("laptop", false)
	w.Me.AddDevice("pixel", false)
	w.Friend = w.Net.AddPerson("Grace")
	w.Net.Pair(w.Me, w.Friend)
	w.rows["files"] = []map[string]any{{"name": "School", "path": "School", "type": "dir"}, {"name": "Physics labs", "path": "School/Physics labs", "type": "dir"},
		{"name": "lab1.md", "path": "School/Physics labs/lab1.md", "type": "file", "size": 12}}
	w.rows["thoth"] = []map[string]any{{"id": "t1", "name": "Enchiridion"}}
	w.rows["solcrypt"] = []map[string]any{{"id": "s1", "name": "mail", "pass": "VAULT-SECRET"}}
	for _, src := range [][]byte{builtin, others} {
		var ms []json.RawMessage
		if err := json.Unmarshal(src, &ms); err != nil {
			panic(err)
		}
		for _, b := range ms {
			w.Install(string(b))
		}
	}
	w.installSol()
	return w
}

// Install adds an app from its manifest, handled by a small generic store.
func (w *World) Install(manifest string) {
	m, err := sol.ParseManifest([]byte(manifest))
	if err != nil {
		panic(err)
	}
	w.install(w.Me, m)
}

func (w *World) install(p *memsol.Person, m *sol.Manifest) {
	act := sol.NewActions(m)
	for _, a := range m.Actions {
		act.Handle(a.Name, func(_ context.Context, c sol.Call) (any, error) { return w.run(a, c) })
	}
	mux := http.NewServeMux()
	mux.Handle("POST /_sol/actions/", act)
	p.Install(m, mux)
}

// Fail makes action's nth call (from 1) return what f says, nil to run it.
func (w *World) Fail(action string, f func(n int) error) {
	w.mu.Lock()
	w.fail[action] = f
	w.mu.Unlock()
}

// Calls are the actions of name that ran, in order ("" for all).
func (w *World) Calls(name string) []Call {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(w.calls), func(c Call) bool { return name != "" && c.Action != name })
}

// Rows are an app's records.
func (w *World) Rows(app string) []map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.rows[app])
}

func (w *World) run(a sol.ActionSpec, c sol.Call) (any, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, Call{a.Name, slices.Clone(c.Args)})
	if f := w.fail[a.Name]; f != nil {
		n := 0
		for _, x := range w.calls {
			if x.Action == a.Name {
				n++
			}
		}
		if err := f(n); err != nil {
			return nil, err
		}
	}
	app, verb, _ := strings.Cut(a.Name, ".")
	in := map[string]any{}
	_ = json.Unmarshal(c.Args, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	add := func(extra map[string]any) map[string]any {
		w.next++
		row := map[string]any{"id": fmt.Sprintf("%s%d", app[:1], w.next)}
		for _, m := range []map[string]any{extra, in} {
			for k, v := range m {
				row[k] = v
			}
		}
		w.rows[app] = append(w.rows[app], row)
		return row
	}
	switch a.Name { // the real shapes of the built-in apps
	case "tasks.add":
		return map[string]any{"task": add(map[string]any{"list_name": "Tasks", "done": false, "due": "", "time": ""})}, nil
	case "tasks.list", "tasks.today":
		return map[string]any{"tasks": nonNil(w.rows[app])}, nil
	case "calendar.add":
		row := add(map[string]any{"calendar_name": "Calendar", "tz": str("zone")})
		start, loc := str("start"), time.UTC
		if z, err := time.LoadLocation(str("zone")); err == nil {
			loc = z
		}
		if t, err := time.ParseInLocation("2006-01-02T15:04", start, loc); err == nil {
			row["start"], row["end"] = t.UTC().Format(time.RFC3339), t.Add(time.Hour).UTC().Format(time.RFC3339)
		}
		return map[string]any{"event": row}, nil
	case "calendar.agenda":
		return map[string]any{"from": str("from"), "to": str("to"), "occurrences": nonNil(w.rows[app])}, nil
	case "files.list":
		return map[string]any{"path": str("path"), "entries": nonNil(w.rows[app])}, nil
	case "files.search":
		var hit []map[string]any
		for _, r := range w.rows[app] {
			if strings.Contains(strings.ToLower(r["name"].(string)), strings.ToLower(str("query"))) {
				hit = append(hit, r)
			}
		}
		return map[string]any{"query": str("query"), "results": nonNil(hit)}, nil
	case "files.status":
		return map[string]any{"folder": "/home/ada/SolDrive", "state": "synced", "files": 3}, nil
	case "solcrypt.get":
		return w.rows[app][0], nil
	case "solcrypt.list":
		return []map[string]any{{"id": "s1", "name": "mail"}}, nil
	case "coin.balance":
		return map[string]any{"balance": 21}, nil
	case "coin.seed":
		return map[string]any{"words": "SEED-WORDS-SECRET"}, nil
	}
	switch {
	case a.Effect == sol.EffectRead:
		return map[string]any{verb: nonNil(w.rows[app])}, nil
	case a.Effect == sol.EffectDestructive:
		var ids []string
		b, _ := json.Marshal(in["ids"])
		_ = json.Unmarshal(b, &ids)
		w.rows[app] = slices.DeleteFunc(w.rows[app], func(r map[string]any) bool { id, _ := r["id"].(string); return slices.Contains(ids, id) })
		return map[string]any{"deleted": len(ids)}, nil
	}
	return add(nil), nil
}

func nonNil(r []map[string]any) []map[string]any {
	if r == nil {
		return []map[string]any{}
	}
	return slices.Clone(r)
}

// installSol adds Sol's own actions, which a real daemon runs but does not list to apps.
func (w *World) installSol() {
	m := &sol.Manifest{ID: "sol", Version: "1", Exec: "sol"}
	dev := &sol.Schema{Type: "object", Required: []string{"device"}}
	for _, n := range []string{"sol.devices.list", "sol.solnet.status", "sol.apps.available"} {
		m.Actions = append(m.Actions, sol.ActionSpec{Name: n, Effect: sol.EffectRead})
	}
	for _, n := range []string{"sol.apps.hosted", "sol.solnet.services"} {
		m.Actions = append(m.Actions, sol.ActionSpec{Name: n, Effect: sol.EffectRead, Input: dev})
	}
	act := sol.NewActions(m)
	id := func(name string) string {
		for _, d := range w.Me.Devices {
			if d.Name == name {
				return d.ID
			}
		}
		return ""
	}
	act.Handle("sol.devices.list", func(context.Context, sol.Call) (any, error) {
		var out []map[string]any
		for i, d := range w.Me.Devices {
			out = append(out, map[string]any{"id": d.ID, "name": d.Name, "online": !w.Offline[d.Name], "this": i == 0})
		}
		return out, nil
	})
	act.Handle("sol.apps.available", func(context.Context, sol.Call) (any, error) { return []any{}, nil })
	act.Handle("sol.apps.hosted", func(_ context.Context, c sol.Call) (any, error) {
		var in struct{ Device string }
		_ = c.Decode(&in)
		if in.Device == id("laptop") {
			return []map[string]any{{"id": "raycut-studio", "name": "RayCut Studio", "version": "1", "running": true}}, nil
		}
		return []any{}, nil
	})
	act.Handle("sol.solnet.status", func(context.Context, sol.Call) (any, error) {
		return map[string]any{"enabled": true, "routing": "user", "services": []map[string]any{{"name": "notes-api", "port": 9090, "http": true}},
			"devices": []map[string]any{{"id": id("homelab"), "name": "homelab", "alias": "homelab.sol", "this": true, "online": true, "reachable": true},
				{"id": id("laptop"), "name": "laptop", "alias": "laptop.sol", "online": true, "reachable": true}}}, nil
	})
	act.Handle("sol.solnet.services", func(context.Context, sol.Call) (any, error) {
		return map[string]any{"state": "ready", "services": []map[string]any{{"name": "web", "port": 8080, "http": true}}}, nil
	})
	mux := http.NewServeMux()
	mux.Handle("POST /_sol/actions/", act)
	w.Me.Install(m, mux)
}

// API is the world as the app named app on this device sees it.
func (w *World) API(app string) sol.API { return &api{Client: w.Me.Client(app), w: w} }

type api struct {
	*memsol.Client
	w *World
}

func (a *api) Actions(ctx context.Context, app string) ([]sol.ActionSpec, error) {
	list, err := a.Client.Actions(ctx, app)
	list = slices.DeleteFunc(list, func(s sol.ActionSpec) bool { return strings.HasPrefix(s.Name, "sol.") })
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, err
}

func (a *api) Devices(ctx context.Context) ([]sol.Device, error) {
	list, err := a.Client.Devices(ctx)
	for i := range list {
		list[i].Online = !a.w.Offline[list[i].Name]
	}
	return list, err
}

// CallAction adds the daemon's guard on secret reads, which memsol leaves out.
func (a *api) CallAction(ctx context.Context, c sol.ActionCall) (sol.ActionResult, error) {
	specs, _ := a.Client.Actions(ctx, "")
	for _, s := range specs {
		if s.Name == c.Action && c.Person == "" && s.Effect == sol.EffectRead && (s.OutputSecret || s.Approval == sol.ApprovalAlways) {
			r, err := a.PostInbox(ctx, sol.InboxPost{Kind: "approval", Title: "Approve " + c.Action + "?", Action: &c})
			return sol.ActionResult{Approval: r.ID}, err
		}
	}
	return a.Client.CallAction(ctx, c)
}

// Approve answers every approval as it comes in, until stop is called.
func (w *World) Approve(yes bool) (stop func()) {
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(5 * time.Millisecond):
			}
			for _, it := range w.Me.Inbox() {
				if it.Kind == "approval" && it.Answer == "" {
					_ = w.Me.Answer(it.ID, yes)
				}
			}
		}
	}()
	return sync.OnceFunc(func() { close(done) })
}

// Approvals counts what was asked in the Inbox.
func (w *World) Approvals() int {
	n := 0
	for _, it := range w.Me.Inbox() {
		if it.Kind == "approval" {
			n++
		}
	}
	return n
}
