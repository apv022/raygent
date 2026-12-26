package appcore

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestOvernight(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	short, e := os.MkdirTemp("", "jobs-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(short)
	t.Setenv("XDG_CONFIG_HOME", short)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	me := memsol.New().AddPerson("owner")
	host, phone := me.AddDevice("runner", true), me.Devices[0]
	hp, lp := phonePaths(t), phonePaths(t)
	hp.Node = "runner"
	var wakes atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Instructions string
			Input        json.RawMessage
			Tools        []any
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			t.Error("decode")
		}
		input := string(q.Input) // the schedule comes at the end, after what the provider can cache
		if strings.Contains(input, "Active owner schedule") {
			n := wakes.Add(1)
			if n == 2 && (!strings.Contains(input, "Morning rundown") || !bytes.Contains(q.Input, []byte("Ready for review")) || strings.Contains(input, "failures")) {
				t.Error("missing prior turn or stale trigger data")
			}
			if len(q.Tools) == 0 || n == 1 && !strings.Contains(input, `\"failures\":1`) || strings.Contains(input, "raw-private") {
				t.Error("data leak or tools")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"Ready for review\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n"))
	}))
	defer provider.Close()
	if e := cli.SetupRoleOptions(hp, "main", provider.URL+"/v1", "fixture", "fixture-token", cli.ModelOptions{API: "responses"}); e != nil {
		t.Fatal(e)
	}
	if e := cli.SaveSettings(hp, cli.Settings{Local: true, Auto: true, Notify: true, NotifyDevice: phone.ID}); e != nil {
		t.Fatal(e)
	}
	runner, _, err := New(ctx, hp, sollink.FromAPI(managerAPI{host.Client("raygent"), phone.ID}, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	me.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) { remote.ServeConn(ctx, runner, conn, c) })
	stop, e := localcli.Serve(ctx, runner, true)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	api := managerAPI{phone.Client("raygent"), phone.ID}
	if e := cli.SaveSettings(lp, cli.Settings{Host: host.ID, HostName: "runner"}); e != nil {
		t.Fatal(e)
	}
	client, status, e := New(ctx, lp, sollink.FromAPI(api, "raygent"))
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	app := solapp.New(api, solapp.Config{Core: client, Settings: client, Status: status})
	if e := app.Start(ctx); e != nil {
		t.Fatal(e)
	}
	s, e := client.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "start here"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = client.Wait(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	post := func(q jobs.Request, agent string, want int) jobs.View {
		t.Helper()
		b, _ := json.Marshal(q)
		req := httptest.NewRequest("POST", "/api/schedules", bytes.NewReader(b))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Agent": agent, "Sol-Device": phone.ID, "Sol-Person": me.ID, "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin", "X-Raygent-Settings": "access"} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: %d %s", q.Op, rec.Code, rec.Body.String())
		}
		var v jobs.View
		if want == 200 && json.Unmarshal(rec.Body.Bytes(), &v) != nil {
			t.Fatal("bad view")
		}
		return v
	}
	q := jobs.Request{Op: "create", Device: host.ID, Kind: "scrape_complete", Zone: "UTC", Session: string(s.ID), Prompt: "Summarize suitable items for review", Limit: 1}
	post(q, "agent", 403)
	wrong := q
	wrong.Device = "other"
	post(wrong, "", 409)
	if _, err := runner.ReceiveJobs(ctx, sol.Caller{Self: true, Person: me.ID, Device: "unpaired"}, q); err == nil {
		t.Fatal("unpaired")
	}
	j := post(q, "", 200).Jobs[0]
	if j.Enabled {
		t.Fatal("enabled by default")
	}
	post(jobs.Request{Op: "enable", SessionTools: true, Device: host.ID, ID: j.ID, Revision: j.Revision}, "", 200)
	post(jobs.Request{Op: "emit", Device: host.ID, ID: j.ID}, "", 409)
	invoke := func(op, want string) {
		t.Helper()
		var out bytes.Buffer
		body := `{"event":{"id":"scrape_complete:demo","kind":"scrape_complete","data":{"failures":"1","new":"2"},"ignore":"raw-private"},"prompt":"raw-private"}`
		code := cli.Run(ctx, []string{"jobs", op, j.ID}, cli.Env{Stdin: strings.NewReader(body), Stdout: &out, Stderr: &out})
		if code != 0 || !strings.Contains(out.String(), want) {
			t.Fatalf("cli %s: %s", op, out.String())
		}
	}
	invoke("dry", "no run")
	invoke("emit", "accepted")
	invoke("emit", "duplicate")
	runner.jobs.Tick(time.Now().Add(time.Minute), jobHost{runner})
	if got, err := client.Wait(ctx, s.ID); err != nil || got != "Ready for review" || wakes.Load() != 1 {
		t.Fatalf("wake %q %v %d", got, err, wakes.Load())
	}
	info, err := client.Session(ctx, s.ID)
	if err != nil || info.ScheduleNotice == "" {
		t.Fatalf("missing unread %v", err)
	}
	q.Kind, q.When, q.Prompt = "", "6h", "Morning rundown"
	created := post(q, "", 200)
	morning := created.Jobs[len(created.Jobs)-1]
	post(jobs.Request{Op: "enable", SessionTools: true, Device: host.ID, ID: morning.ID, Revision: morning.Revision}, "", 200)
	runner.jobs.Tick(time.Now().Add(6*time.Hour+time.Minute), jobHost{runner})
	if _, e := client.Wait(ctx, s.ID); e != nil || wakes.Load() != 2 {
		t.Fatalf("morning turn %v", e)
	}
	second, e := client.Session(ctx, s.ID)
	if e != nil || second.ScheduleNotice == info.ScheduleNotice {
		t.Fatal("morning notice missing")
	}
	// The newer owner API, from the phone's interface, a paired device, the terminal and Sol.
	auto := func(agent string, want int, act jobs.Action) jobs.Automations {
		t.Helper()
		b, _ := json.Marshal(act)
		req := httptest.NewRequest("POST", "/api/automations", bytes.NewReader(b))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Agent": agent, "Sol-Device": phone.ID, "Sol-Person": me.ID, "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin", "X-Raygent-Settings": "access", "X-Raygent-Zone": "Asia/Tokyo"} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: %d %s", act.Op, rec.Code, rec.Body.String())
		}
		var out jobs.Automations
		if want == 200 && json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatal("bad answer")
		}
		return out
	}
	auto("agent", 403, jobs.Action{Op: "list"})
	auto("", 409, jobs.Action{Op: "pause", ID: "nothing"})
	made := auto("", 200, jobs.Action{Op: "create", Session: string(s.ID), Spec: &jobs.Spec{Kind: "reminder", Text: "Water the plants", Every: "day at 7:00"}})
	if len(made.Automations) != 1 || made.Automations[0].Trigger.Zone != "Asia/Tokyo" || made.Automations[0].Next.UTC().Hour() != 22 {
		t.Fatalf("%+v", made)
	}
	if all := auto("", 200, jobs.Action{Op: "list"}); len(all.Automations) != 3 || all.Automations[0].SessionTitle == "" {
		t.Fatalf("%+v", all)
	}
	if _, err := runner.ReceiveAutomations(ctx, sol.Caller{Self: true, Person: me.ID, Device: "unpaired"}, jobs.Action{Op: "list", Device: host.ID}); err == nil {
		t.Fatal("unpaired")
	}
	terminal := func(want string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		if code := cli.Run(ctx, append([]string{"schedules"}, args...), cli.Env{Stdout: &out, Stderr: &out}); code != 0 || !strings.Contains(out.String(), want) {
			t.Fatalf("schedules %v: %d %s", args, code, out.String())
		}
	}
	terminal("every day at 07:00")
	terminal("Paused.", "pause", made.ID)
	terminal(`"state":"paused"`, "history", made.ID, "--json")
	solCall := func(want int, action, args string) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/_sol/actions/"+action, strings.NewReader(args))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Agent": "helper", "Sol-Device": phone.ID, "Sol-Person": me.ID, "Content-Type": "application/json"} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: %d %s", action, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if got := solCall(200, "raygent.schedules", `{}`); strings.Count(got, `"trigger"`) != 3 {
		t.Fatal(got)
	}
	solCall(400, "raygent.schedules", `{"op":"delete","id":"`+made.ID+`"}`)
	if got := solCall(200, "raygent.schedule", `{"op":"delete","id":"`+made.ID+`"}`); !strings.Contains(got, "Deleted.") {
		t.Fatal(got)
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		rows, e := api.Inbox(ctx)
		count := 0
		for _, row := range rows {
			if row.Thread == string(s.ID) && row.Body == "" && row.Title == "Raygent scheduled update ready" {
				count++
			}
		}
		if e == nil && count == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d scheduled Inbox notices: %v", count, e)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
