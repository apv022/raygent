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

func TestPlannerOwnerBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, person string
		want         bool
	}{
		{"tasks.add", "", true}, {"calendar.update", "", true}, {"tasks.add", "other", false},
		{"tasks.delete", "", false}, {"calendar.share", "", false}, {"calendar.invite", "", false}, {"tasks.future", "", false},
	} {
		a := sol.ActionSpec{Name: tc.name, Effect: sol.EffectWrite}
		l := Link{catalog: []sol.ActionSpec{a}, fetched: time.Now()}
		check := func(want bool) {
			t.Helper()
			if l.useOwner(context.Background(), tc.name, tc.person) != want {
				t.Errorf("%s %q owner expected %v", tc.name, tc.person, want)
			}
		}
		check(false)
		l.Direct = true
		check(tc.want)
		l.catalog[0].OutputSecret = true
		check(false)
		l.catalog[0].OutputSecret = false
		l.catalog[0].Approval = sol.ApprovalAlways
		check(false)
	}
}
