package sollink

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

const notesManifest = `{"id": "notes", "name": "Notes", "version": "1.0.0", "exec": "notes", "scopes": ["actions"],
 "actions": [
  {"name": "notes.list", "description": "List notes", "input": {"type": "object"}, "effect": "read"},
  {"name": "notes.add", "description": "Add a note", "input": {"type": "object", "required": ["text"], "properties": {"text": {"type": "string"}}}, "effect": "write"}
 ]}`

func setup(t *testing.T) (*Link, *memsol.Person) {
	t.Helper()
	n := memsol.New()
	me := n.AddPerson("me")
	m, err := sol.ParseManifest([]byte(notesManifest))
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	act := sol.NewActions(m)
	act.Handle("notes.list", func(context.Context, sol.Call) (any, error) { return notes, nil })
	act.Handle("notes.add", func(_ context.Context, c sol.Call) (any, error) {
		var in struct{ Text string }
		_ = c.Decode(&in)
		notes = append(notes, in.Text)
		return map[string]int{"count": len(notes)}, nil
	})
	mux := http.NewServeMux()
	mux.Handle("POST /_sol/actions/", act)
	me.Install(m, mux)
	return FromAPI(me.Devices[0].Client("raygent"), "raygent"), me
}

func TestCatalogSearchAndCalls(t *testing.T) {
	l, me := setup(t)
	ctx := context.Background()
	if idx := l.Index(ctx); idx != "notes (2)" {
		t.Fatalf("index %q", idx)
	}
	found, err := l.Search(ctx, "add note", 10)
	if err != nil || len(found) != 1 || found[0].Name != "notes.add" || !strings.Contains(string(found[0].Input), "text") {
		t.Fatalf("search: %+v %v", found, err)
	}
	// A read action runs at once.
	out, err := l.Call(ctx, "notes.list", nil, "", time.Second)
	if err != nil || string(out) == "" {
		t.Fatalf("list: %s %v", out, err)
	}
	// A write action of another app waits for the person's approval in the inbox.
	go func() {
		for i := 0; i < 100; i++ {
			for _, it := range me.Inbox() {
				if it.Kind == "approval" && it.Answer == "" {
					_ = me.Answer(it.ID, true)
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	out, err = l.Call(ctx, "notes.add", json.RawMessage(`{"text":"buy milk"}`), "", 10*time.Second)
	if err != nil || !strings.Contains(string(out), `"count":1`) {
		t.Fatalf("add: %s %v", out, err)
	}
	if err := l.Notify(ctx, "Raygent finished", "all good"); err != nil {
		t.Fatal(err)
	}
}

func TestDeniedApproval(t *testing.T) {
	l, me := setup(t)
	go func() {
		for i := 0; i < 100; i++ {
			for _, it := range me.Inbox() {
				if it.Kind == "approval" && it.Answer == "" {
					_ = me.Answer(it.ID, false)
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if _, err := l.Call(context.Background(), "notes.add", json.RawMessage(`{"text":"x"}`), "", 10*time.Second); err != ErrDenied {
		t.Fatalf("got %v", err)
	}
}

func TestDirectCallsRunAsTheOwner(t *testing.T) {
	l, me := setup(t)
	d := t.TempDir()
	bin := d + "/sol"
	script := "#!/bin/sh\nargs=$(cat)\n[ \"$1\" = do ] && [ \"$2\" = notes.add ] && [ \"$3\" = --json ] || { echo bad >&2; exit 2; }\necho \"{\\\"got\\\": $args}\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", bin)
	l.Direct = true
	out, err := l.Call(context.Background(), "notes.add", json.RawMessage(`{"text":"x"}`), "", time.Second)
	if err != nil || !strings.Contains(string(out), `"text":"x"`) {
		t.Fatalf("%s %v", out, err)
	}
	if len(me.Inbox()) != 0 {
		t.Fatal("a direct call must not file an approval")
	}
}

func TestTaskNotice(t *testing.T) {
	link, me := setup(t)
	d := me.AddDevice("phone", false)
	ctx := context.Background()
	for _, kind := range []string{"confirm", "done", "failed", "scheduled"} {
		for range 2 {
			if err := link.TaskNotice(ctx, d.ID, kind, "test-123", kind); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, err := d.Client("raygent").Inbox(ctx)
	if err != nil || len(rows) != 4 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Body != "" || r.Thread != "test-123" || r.From != "" {
			t.Fatal(r)
		}
	}
	if local, _ := link.API().Inbox(ctx); len(local) != 0 {
		t.Fatal("local fallback")
	}
}

func TestDirectFilesStatMiss(t *testing.T) {
	bin := t.TempDir() + "/sol"
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'sol do: sol: not_found: no such file or folder' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", bin)
	_, err := solDo(context.Background(), "files.stat", nil, "")
	if se, ok := err.(*sol.Error); !ok || se.Code != "not_found" {
		t.Fatal(err)
	}
}

// Auto mode runs only routine edits as the owner. Everything that deletes, shares, pays, holds a
// secret, belongs to Sol or a vault, or has an unknown verb goes to Sol's own approval.
func TestAutoModeOwnerBoundary(t *testing.T) {
	t.Setenv("RAYGENT_SOL_AGENT_KEY", "off")
	ctx := context.Background()
	people := &sol.Schema{Type: "object", Properties: map[string]*sol.Schema{"people": {Type: "array"}}}
	secret := &sol.Schema{Type: "object", Properties: map[string]*sol.Schema{"pass": {Type: "string", Secret: true}}}
	for _, tc := range []struct {
		spec sol.ActionSpec
		want Route
	}{
		{sol.ActionSpec{Name: "tasks.add", Effect: "write"}, RouteOwner},
		{sol.ActionSpec{Name: "calendar.update", Effect: "write", Approval: "never"}, RouteOwner},
		{sol.ActionSpec{Name: "zeta.create_thing", Effect: "write"}, RouteOwner},
		{sol.ActionSpec{Name: "zeta.launch", Effect: "write"}, RouteInbox},
		{sol.ActionSpec{Name: "tasks.delete", Effect: "destructive"}, RouteInbox},
		{sol.ActionSpec{Name: "files.delete", Effect: "destructive", Approval: "agents"}, RouteInbox},
		{sol.ActionSpec{Name: "calendar.share", Effect: "write"}, RouteInbox},
		{sol.ActionSpec{Name: "calendar.add_guests", Effect: "write", Input: people}, RouteInbox},
		{sol.ActionSpec{Name: "coin.send", Effect: "write"}, RouteInbox},
		{sol.ActionSpec{Name: "tasks.add", Effect: "write", Approval: "always"}, RouteInbox},
		{sol.ActionSpec{Name: "tasks.add", Effect: "write", OutputSecret: true}, RouteInbox},
		{sol.ActionSpec{Name: "zeta.add", Effect: "write", Input: secret}, RouteInbox},
		{sol.ActionSpec{Name: "solcrypt.add", Effect: "write"}, RouteInbox},
		{sol.ActionSpec{Name: "sol.theme.set", Effect: "write"}, RouteInbox},
		{sol.ActionSpec{Name: "solcrypt.get", Effect: "read", OutputSecret: true}, RouteInbox},
		{sol.ActionSpec{Name: "tasks.list", Effect: "read"}, RouteRead},
	} {
		for _, confirmed := range []bool{false, true} { // a yes in Raygent never widens Auto mode
			if got := (&Link{Direct: true}).Route(ctx, tc.spec, "", confirmed); got != tc.want {
				t.Errorf("%s: %s, want %s", tc.spec.Name, got, tc.want)
			}
		}
		if got := (&Link{}).Route(ctx, tc.spec, "", false); got == RouteOwner {
			t.Errorf("%s ran as the owner without Auto mode", tc.spec.Name)
		}
		if got := (&Link{Direct: true}).Route(ctx, tc.spec, "bob", true); got != RoutePerson {
			t.Errorf("%s for a contact: %s", tc.spec.Name, got)
		}
	}
}
