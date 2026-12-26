package sollink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func echoWorld(t *testing.T) (*Link, *memsol.Person) {
	t.Helper()
	t.Setenv("RAYGENT_SOL_AGENT_KEY", "off")
	t.Setenv("RAYGENT_SOL", "/nonexistent/sol")
	n := memsol.New()
	me := n.AddPerson("Ada")
	m := &sol.Manifest{ID: "zeta", Version: "1", Exec: "x", Actions: []sol.ActionSpec{
		{Name: "zeta.echo", Effect: sol.EffectWrite}, {Name: "zeta.read", Effect: sol.EffectRead}}}
	acts := sol.NewActions(m)
	acts.Handle("zeta.echo", func(_ context.Context, c sol.Call) (any, error) {
		var in struct{ N int }
		_ = c.Decode(&in)
		if in.N < 0 {
			return nil, sol.Errorf("bad_request", "negative")
		}
		return in, nil
	})
	acts.Handle("zeta.read", func(context.Context, sol.Call) (any, error) { return "ok", nil })
	mux := http.NewServeMux()
	mux.Handle("POST /_sol/actions/", acts)
	me.Install(m, mux)
	return FromAPI(me.Client("raygent"), "raygent"), me
}

// Sol hands each approved result over once. Parallel calls must each get their own, whatever
// order the owner answers in.
func TestParallelApprovalsKeepTheirOwnResults(t *testing.T) {
	l, me := echoWorld(t)
	const n = 12
	stop := make(chan struct{})
	defer close(stop)
	go func() { // answers in reverse, a few at a time
		for {
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Millisecond):
			}
			items := me.Inbox()
			for i := len(items) - 1; i >= 0; i-- {
				if items[i].Kind == "approval" && items[i].Answer == "" {
					_ = me.Answer(items[i].ID, true)
					break
				}
			}
		}
	}()
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			want := i
			if i == 5 {
				want = -5
			}
			out, err := l.Call(context.Background(), "zeta.echo", json.RawMessage(fmt.Sprintf(`{"n":%d}`, want)), "", 20*time.Second)
			if want < 0 {
				if !errors.Is(err, sol.ErrBadRequest) {
					t.Errorf("call %d: %s %v", i, out, err)
				}
				return
			}
			if err != nil || !strings.Contains(string(out), fmt.Sprintf(`:%d}`, i)) {
				t.Errorf("call %d got %s %v", i, out, err)
			}
		})
	}
	wg.Wait()
}

// An approval answered after the wait ended is collected later, not filed again.
func TestLateApprovalIsCollected(t *testing.T) {
	l, me := echoWorld(t)
	ctx := context.Background()
	filed := ""
	_, err := l.CallWith(ctx, "zeta.echo", json.RawMessage(`{"n":7}`), CallOptions{Wait: 300 * time.Millisecond, Filed: func(id string) { filed = id }})
	var p *PendingError
	if !errors.As(err, &p) || p.ID != filed || filed == "" {
		t.Fatalf("%v (filed %q)", err, filed)
	}
	if err := me.Answer(p.ID, true); err != nil {
		t.Fatal(err)
	}
	for range 2 { // twice: the kept result survives the hand-over
		out, err := l.Collect(ctx, p.ID, 5*time.Second)
		if err != nil || !strings.Contains(string(out), `:7}`) {
			t.Fatalf("%s %v", out, err)
		}
	}
	if len(me.Inbox()) != 1 {
		t.Fatal("a second approval was filed")
	}
	if _, err := l.Collect(ctx, "in-gone", 20*time.Second); err == nil || !strings.Contains(err.Error(), "no longer in the Sol Inbox") {
		t.Fatal(err)
	}
}

// fakeSol is a sol command that knows one agent key.
func fakeSol(t *testing.T, scopes, expires string, revoked bool) string {
	t.Helper()
	d := t.TempDir()
	key := filepath.Join(d, "raygent.key")
	if err := os.WriteFile(key, []byte(`{"name":"raygent","alg":"ml-dsa-87","key":"SEED-SECRET","cert":"Q0VSVA=="}`), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo "$@ key=$SOL_AGENT_KEY" >> "` + d + `/log"
case "$1" in
agent) echo '[{"name":"raygent","scopes":[` + scopes + `],"expires":"` + expires + `","revoked":` + fmt.Sprint(revoked) + `,"cert":"Q0VSVA=="}]';;
do) if [ -e "` + d + `/refuse" ]; then echo 'sol do: sol: unauthorized: the agent key is revoked' >&2; exit 1; fi; args=$(cat); echo "{\"via\":\"$SOL_AGENT_KEY\",\"args\":$args}";;
apps) echo '[]';;
esac
`
	if err := os.WriteFile(filepath.Join(d, "sol"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", filepath.Join(d, "sol"))
	t.Setenv("RAYGENT_SOL_AGENT_KEY", key)
	return d
}

func TestAgentKeyRunsScopedChangesOnly(t *testing.T) {
	l, me := echoWorld(t)
	d := fakeSol(t, `"zeta.*"`, "2099-01-01T00:00:00Z", false)
	ctx := context.Background()
	out, err := l.Call(ctx, "zeta.echo", json.RawMessage(`{"n":1}`), "", time.Second)
	if err != nil || !strings.Contains(string(out), "raygent.key") {
		t.Fatalf("%s %v", out, err)
	}
	if len(me.Inbox()) != 0 {
		t.Fatal("a scoped change filed an approval")
	}
	share := sol.ActionSpec{Name: "zeta.share", Effect: sol.EffectWrite}
	if l.Route(ctx, share, "", false) != RouteInbox || l.Route(ctx, share, "", true) != RouteKey {
		t.Fatal("sharing by key needs the owner's yes in Raygent")
	}
	if l.Route(ctx, sol.ActionSpec{Name: "other.add", Effect: sol.EffectWrite}, "", true) != RouteInbox {
		t.Fatal("outside the scopes")
	}
	if l.Route(ctx, sol.ActionSpec{Name: "zeta.del", Effect: sol.EffectDestructive, Approval: "agents"}, "", true) != RouteInbox {
		t.Fatal("an action's own approval is never skipped")
	}
	// Revoked a moment later: nothing ran, so the call asks the owner instead.
	if err := os.WriteFile(filepath.Join(d, "refuse"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var p *PendingError
	if _, err := l.Call(ctx, "zeta.echo", json.RawMessage(`{"n":2}`), "", 50*time.Millisecond); !errors.As(err, &p) {
		t.Fatalf("%v", err)
	}
	env, ok := l.Env(ctx)
	b, _ := json.Marshal(env)
	if !ok || env.Key.State != "ready" || strings.Contains(string(b), "SEED") || strings.Contains(string(b), "raygent.key") {
		t.Fatalf("%s", b)
	}
}

func TestUnusableKeysFallBack(t *testing.T) {
	for state, f := range map[string]func(){
		"revoked": func() { fakeSol(t, `"*"`, "2099-01-01T00:00:00Z", true) },
		"expired": func() { fakeSol(t, `"*"`, "2020-01-01T00:00:00Z", false) },
		"unusable": func() {
			d := fakeSol(t, `"*"`, "2099-01-01T00:00:00Z", false)
			_ = os.Chmod(filepath.Join(d, "raygent.key"), 0o644)
		},
		"none": func() { t.Setenv("RAYGENT_SOL_AGENT_KEY", "/nonexistent") },
	} {
		l, _ := echoWorld(t)
		f()
		if k := l.agentKey(context.Background()); k.State != state || k.Reason == "" {
			t.Errorf("%s: %+v", state, k)
		}
		if l.Route(context.Background(), sol.ActionSpec{Name: "zeta.echo", Effect: "write"}, "", true) != RouteInbox {
			t.Errorf("%s key was used", state)
		}
	}
	k := KeyInfo{State: "ready", Scopes: []string{"files.*", "person:me1"}}
	if !k.Allows("files.write", "", "me1") || k.Allows("files.write", "bob", "me1") || k.Allows("tasks.add", "", "me1") || k.Allows("files.write", "", "") {
		t.Fatal("scopes")
	}
	if c := AgentKeyCommand([]string{"files", "solcrypt", "sol", "tasks"}); c != "sol agent new raygent --scope 'files.*' --scope 'tasks.*' --person self --days 90" {
		t.Fatal(c)
	}
}

func TestRankFindsWithEverydayWords(t *testing.T) {
	cat := []sol.ActionSpec{
		{Name: "notes.list", Description: "List notes, pinned first", Effect: "read"},
		{Name: "notes.create", Description: "Create a note", Effect: "write"},
		{Name: "tasks.add", Description: "Add a task", Effect: "write"},
		{Name: "tasks.list", Description: "Tasks of a list", Effect: "read"},
		{Name: "files.list", Description: "List a folder", Effect: "read"},
		{Name: "calendar.agenda", Description: "The occurrences between from and to", Effect: "read"},
	}
	for q, want := range map[string]string{
		"list my notes": "notes.list", "new todo": "tasks.add", "show me what meetings are on the calendar": "calendar.agenda",
		"make a note": "notes.create", "tasks.add": "tasks.add",
	} {
		if h := Rank(cat, nil, q); len(h) == 0 || h[0].Spec.Name != want {
			t.Errorf("%q: %+v", q, h)
		}
	}
	if h := Rank(cat, nil, "xylophone"); len(h) != 0 {
		t.Error(h)
	}
}

// A Sol that never answers costs a turn only the time it was given.
func TestEnvNeverHoldsATurn(t *testing.T) {
	l := FromAPI(slowAPI{}, "raygent")
	t.Setenv("RAYGENT_SOL_AGENT_KEY", "off")
	t.Setenv("RAYGENT_SOL", "/nonexistent/sol")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, ok := l.Env(ctx); ok || time.Since(start) > time.Second {
		t.Fatalf("ok=%v after %s", ok, time.Since(start))
	}
}

type slowAPI struct{ sol.API }

func (slowAPI) WhoAmI(ctx context.Context) (sol.WhoAmI, error) {
	<-ctx.Done()
	return sol.WhoAmI{}, ctx.Err()
}
