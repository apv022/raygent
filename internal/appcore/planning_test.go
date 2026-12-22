//go:build linux || darwin

package appcore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/planning"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestPairedDaily(t *testing.T)       { testPairedPlanning(t, false) }
func TestPairedWeeklyRetry(t *testing.T) { testPairedPlanning(t, true) }
func testPairedPlanning(t *testing.T, weekly bool) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	t.Setenv("RAYGENT_CLIENT_ONLY", "")
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	network := memsol.New()
	me := network.AddPerson("owner")
	phone := me.Devices[0]
	phone.Anchor = false
	host := me.AddDevice("Lab", true)
	hp, lp := phonePaths(t), phonePaths(t)
	hp.Node = "lab"
	hp.StateDir = hp.AgentDir
	seen := make(chan string, 4)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Messages []struct{ Content string } }
		if e := json.NewDecoder(r.Body).Decode(&q); e != nil || len(q.Messages) == 0 {
			http.Error(w, "fixture", 400)
			return
		}
		seen <- q.Messages[0].Content
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	if err := cli.SetupRole(hp, config.RoleMain, provider.URL+"/v1", "fixture", "synthetic"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// Use a civil day away from midnight for a deterministic startup catch-up.
	zone := "UTC"
	if now.Hour() < 2 {
		zone = "Asia/Tokyo"
	}
	loc, _ := time.LoadLocation(zone)
	due := now.In(loc).Add(-time.Minute)
	install := func(app, action string, result any) {
		m, e := sol.ParseManifest([]byte(fmt.Sprintf(`{"id":%q,"name":%q,"version":"1.0.0","exec":%q,"scopes":["actions"],"actions":[{"name":%q,"effect":"read","input":{"type":"object"}}]}`, app, app, app, app+"."+action)))
		if e != nil {
			t.Fatal(e)
		}
		a := sol.NewActions(m)
		a.Handle(app+"."+action, func(context.Context, sol.Call) (any, error) { return result, nil })
		me.Install(m, a)
	}
	install("tasks", "list", map[string]any{"tasks": []any{map[string]string{"due": due.Format(time.DateOnly), "title": "private-fixture"}}})
	agenda := map[string]any{"occurrences": []any{}}
	if weekly {
		delete(agenda, "occurrences")
	}
	install("calendar", "agenda", agenda)
	dir := filepath.Join(hp.StateDir, "daily-planning")
	seed, e := planning.Open(dir, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	s, e := seed.Change(me.ID, host.ID, planning.Request{Op: "status"}, now)
	if e != nil {
		t.Fatal(e)
	}
	create := planning.Request{Op: "create", At: due.Format("15:04"), Zone: zone, Revision: s.Revision, Notify: true}
	if weekly {
		create.Op, create.Weekday = "create-weekly", due.Weekday().String()
	}
	_, e = seed.Change(me.ID, host.ID, create, due.Add(-2*time.Minute))
	if e != nil {
		t.Fatal(e)
	}
	seed.Close()
	runner, _, e := New(ctx, hp, sollink.FromAPI(host.Client("raygent"), "raygent"))
	if e != nil {
		t.Fatal(e)
	}
	defer runner.Close()
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, runner, conn, caller) })
	api := phone.Client("raygent")
	client, status, e := New(ctx, lp, sollink.FromAPI(api, "raygent"))
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	app := solapp.New(api, solapp.Config{Core: client, Settings: client, Status: status})
	if e = app.Start(ctx); e != nil {
		t.Fatal(e)
	}
	post := func(q planning.Request, agent string, want int) planning.State {
		t.Helper()
		b, _ := json.Marshal(q)
		req := httptest.NewRequest("POST", "/api/daily-planning", bytes.NewReader(b))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Person": me.ID, "Sol-Device": phone.ID, "Sol-Agent": agent, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json", "X-Raygent-Settings": "access"} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("status %d %s", rec.Code, rec.Body.String())
		}
		var result planning.State
		if want == 200 && json.Unmarshal(rec.Body.Bytes(), &result) != nil {
			t.Fatal(rec.Body.String())
		}
		return result
	}
	q := planning.Request{Device: host.ID, Op: "status"}
	post(q, "agent", 403)
	post(planning.Request{Op: "status"}, "", 409)
	for deadline := time.Now().Add(3 * time.Second); ; {
		s = post(q, "", 200)
		if s.CanRetry || s.Notice == "acknowledged" || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if weekly {
		if !s.CanRetry || s.Status != "failed" || len(me.Inbox()) != 0 || len(seen) != 0 {
			t.Fatal(s)
		}
		retry := planning.Request{Device: host.ID, Op: "retry", Revision: s.Revision, Occurrence: s.Last}
		post(retry, "agent", 403)
		if os.Getenv("RAYGENT_TEST_PLANNING_BROWSER") != "1" {
			queued := post(retry, "", 200)
			post(retry, "", 409)
			if queued.Status != "queued" || !queued.Retried || !queued.Next.Equal(s.Next) {
				t.Fatal(queued)
			}
			post(planning.Request{Device: host.ID, Op: "cancel", Revision: queued.Revision}, "", 200)
		}
	} else {
		if s.Status != "completed" || s.Counts.Due != 1 || s.Notice != "acknowledged" || len(seen) != 0 {
			t.Fatal(s, len(seen))
		}
		if inbox := me.Inbox(); len(inbox) != 1 || inbox[0].Title != "Raygent planning check finished" || inbox[0].Body != "" {
			t.Fatal("expected one generic notice")
		}
		if _, e = client.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "planning"}); e != nil {
			t.Fatal(e)
		}
		select {
		case msg := <-seen:
			if !strings.Contains(msg, "Planning snapshot") || strings.Contains(msg, "private-fixture") {
				t.Fatal("unsafe or missing brief")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing Chat request")
		}
		q.Op, q.Revision = "cancel", s.Revision
		post(q, "helper", 403)
		post(q, "", 200)
		post(q, "", 409)
	}
	if os.Getenv("RAYGENT_TEST_PLANNING_BROWSER") == "1" {
		manifest, e := sol.ParseManifest(raygent.ManifestJSON)
		if e != nil {
			t.Fatal(e)
		}
		me.Install(manifest, app.Handler())
		bridge := http.StripPrefix("/_sol", memsol.NewServer(network))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/_sol/v1/") {
				r.Header.Set("Authorization", "Bearer "+api.Token())
				bridge.ServeHTTP(w, r)
				return
			}
			r.Header.Set("Sol-Person", me.ID)
			r.Header.Set("Sol-Device", phone.ID)
			r.Header.Set("Sol-Self", "1")
			app.Handler().ServeHTTP(w, r)
		}))
		defer server.Close()
		cmd := exec.CommandContext(ctx, "python3", "../../scripts/planning-browser.py", server.URL)
		if weekly {
			cmd.Args = append(cmd.Args, "retry")
		}
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("browser %v %s", e, b)
		} else {
			t.Log(string(b))
			if got := post(planning.Request{Op: "status", Device: host.ID}, "", 200); got.Enabled || got.Status != "cancelled" {
				t.Fatal(got)
			}
		}
	}
}
