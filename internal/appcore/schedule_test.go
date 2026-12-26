//go:build linux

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
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/remote"
	boxes "github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// Start at the ordinary runner entry point, including the streamed model tool
// calls, the same approval UI events, and a new turn after the first Wait.
func TestScheduleTool(t *testing.T) {
	for _, scenario := range []string{"reminder", "timer", "check", "denied", "shellcheck"} {
		t.Run(scenario, func(t *testing.T) {
			project := scenario == "shellcheck"
			if project && os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
				t.Skip("optional offline Podman")
			}
			t.Setenv("RAYGENT_SOLDRIVE", "off")
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			me := memsol.New().AddPerson("owner")
			host := me.AddDevice("runner", true)
			paths := phonePaths(t)
			paths.Node = "runner"
			var turns, wakes atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Instructions string
					Input, Tools json.RawMessage
				}
				if json.NewDecoder(r.Body).Decode(&q) != nil {
					t.Error("decode")
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				call := func(name string, args any) {
					b, _ := json.Marshal(args)
					fmt.Fprintf(w, `data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"step%d","name":%q,"arguments":%q}}`+"\n\n", turns.Load()+wakes.Load(), name, string(b))
				}
				reply := func(s string) { fmt.Fprintf(w, `data: {"type":"response.output_text.delta","delta":%q}`+"\n\n", s) }
				if bytes.Contains(q.Input, []byte("Active owner schedule")) {
					n := wakes.Add(1)
					if bytes.Contains(q.Tools, []byte(`"name":"schedule"`)) {
						t.Error("recursive authority")
					}
					if scenario == "shellcheck" && (n == 1 || n == 3) {
						call("shell", map[string]string{"command": "if test -f ready; then echo condition-met; else echo still-waiting; fi"})
					} else if scenario == "shellcheck" && n == 2 {
						if !bytes.Contains(q.Input, []byte("still-waiting")) {
							t.Error("missing pending result")
						}
						call("schedule_done", map[string]string{"result": "nothing"})
					} else if scenario == "check" && n == 1 {
						call("schedule_done", map[string]string{"result": "nothing"})
					} else {
						if scenario == "shellcheck" && !bytes.Contains(q.Input, []byte("condition-met")) {
							t.Error("missing success result")
						}
						reply("proactive result")
					}
				} else {
					switch turns.Add(1) {
					case 1:
						if !bytes.Contains(q.Tools, []byte(`"name":"schedule"`)) {
							t.Error("missing tool")
						}
						args := map[string]any{"action": "create", "kind": "work", "text": "Report the result here", "in": "1 minute"}
						switch scenario {
						case "reminder":
							args["kind"] = "reminder"
						case "check", "shellcheck":
							delete(args, "in")
							args["when_ask"], args["check_every"], args["runs"] = "the result is ready", "1 minute", 3
						}
						call("schedule", args)
					default:
						reply("first turn")
					}
				}
				fmt.Fprint(w, `data: {"type":"response.completed","response":{}}`+"\n\n")
			}))
			defer provider.Close()
			if e := cli.SetupRoleOptions(paths, "main", provider.URL+"/v1", "fixture", "fixture-token", cli.ModelOptions{API: "responses"}); e != nil {
				t.Fatal(e)
			}
			cfg, e := os.ReadFile(paths.ConfigFile())
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(paths.ConfigFile(), append(bytes.Split(cfg, []byte("\n[runner]"))[0], []byte("\n[runner]\nnetwork=false\n")...), 0600); e != nil {
				t.Fatal(e)
			}
			if e = cli.SaveSettings(paths, cli.Settings{Local: true, Auto: true}); e != nil {
				t.Fatal(e)
			}
			phone := me.Devices[0]
			link := sollink.FromAPI(managerAPI{host.Client("raygent"), phone.ID}, "raygent")
			h, _, e := New(ctx, paths, link)
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				if h != nil {
					h.Close()
				}
			}()
			h.stopJobs() // advance the real scheduler with a controlled clock
			ns := core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "Set up the requested follow-up in this chat"}
			if project {
				ns.Mode, ns.ProjectDevice, ns.Project, ns.ProjectAccess = core.ModeCoder, host.ID, t.TempDir(), core.AccessFull
			}
			var client core.Core = h
			var other *remote.Client
			if scenario == "timer" {
				original := h
				me.OnDial("raygent", func(c net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, original, c, caller) })
				client = remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, host.ID), host.ID)
				device := me.AddDevice("non-admin", false)
				other = remote.NewClient(remote.Dialer(device.Client("raygent"), me.ID, host.ID), host.ID)
			}
			s, e := client.Start(ctx, ns)
			if e != nil {
				t.Fatal(e)
			}
			if project {
				defer func() {
					p := boxes.Projects{State: paths.StateDir, Offline: true}
					p.StopTask(context.Background(), string(s.ID), ns.Project)
					if e := p.Remove(context.Background(), string(s.ID), ns.Project); e != nil {
						t.Error(e)
					}
				}()
			}
			ch, e := client.Events(ctx, s.ID, 0)
			if e != nil {
				t.Fatal(e)
			}
			approvals, want := 0, 1
			if scenario == "reminder" || scenario == "shellcheck" {
				want = 0 // a note, and Full Access
			}
			for ev := range ch {
				if ev.Type == core.EvConfirm {
					approvals++
					if ev.Confirm.Call.Tool != "schedule" {
						t.Fatalf("unexpected approval %s", ev.Confirm.Call.Tool)
					}
					answer := core.AnswerOnce
					if scenario == "denied" {
						answer = core.AnswerDeny
					}
					if other != nil && other.Confirm(ctx, s.ID, ev.Confirm.ID, answer) == nil {
						t.Fatal("non-admin approved schedule")
					}
					if e = client.Confirm(ctx, s.ID, ev.Confirm.ID, answer); e != nil {
						t.Fatal(e)
					}
				}
				if ev.Type == core.EvDone || ev.Type == core.EvError {
					break
				}
			}
			if got, e := client.Wait(ctx, s.ID); e != nil || got != "first turn" || approvals != want {
				t.Fatalf("initial %q %v approvals %d", got, e, approvals)
			}
			view := func() []jobs.Automation {
				out, e := h.Automations(ctx, jobs.Action{Op: "list", Session: string(s.ID)})
				if e != nil {
					t.Fatal(e)
				}
				return out.Automations
			}
			if scenario == "denied" {
				if len(view()) != 0 {
					t.Fatal("denial ignored")
				}
				return
			}
			if len(view()) != 1 || view()[0].State != "active" {
				t.Fatal("not armed", view())
			}
			now := time.Now().Add(time.Minute + time.Second)
			tick := func() { h.jobs.Tick(now, jobHost{h}) }
			tick()
			if scenario == "check" || scenario == "shellcheck" {
				if got, e := h.Wait(ctx, s.ID); e != nil || got != "" {
					t.Fatal(got, e)
				}
				info, _ := h.Session(ctx, s.ID)
				if info.ScheduleNotice != "" {
					t.Fatal("premature notice")
				}
				if scenario == "shellcheck" {
					if e := os.WriteFile(filepath.Join(ns.Project, "ready"), nil, 0600); e != nil {
						t.Fatal(e)
					}
				}
				now = now.Add(time.Minute)
				tick()
			}
			result := "proactive result"
			if scenario == "reminder" {
				result = "Reminder: Report the result here"
			}
			if got, e := h.Wait(ctx, s.ID); e != nil || got != result {
				t.Fatal(got, e)
			}
			now = now.Add(2 * time.Minute)
			tick()
			tick()
			info, _ := h.Session(ctx, s.ID)
			want = 1
			if scenario == "check" || scenario == "shellcheck" {
				want = 2
			}
			calls := want
			if scenario == "reminder" {
				calls = 0
			}
			if scenario == "shellcheck" {
				calls = 4
			}
			if info.ScheduleNotice == "" || int(wakes.Load()) != calls || view()[0].State != "done" || view()[0].Starts != want {
				t.Fatal("missing or repeated follow-up", wakes.Load(), view())
			}
			if scenario != "reminder" {
				return
			}
			// An answer in the Sol inbox sets off a schedule that waits for one.
			if _, e := h.Automations(ctx, jobs.Action{Op: "create", Session: string(s.ID), Spec: &jobs.Spec{Kind: "reminder", Text: "You answered", On: "sol:answer"}}); e != nil {
				t.Fatal(e)
			}
			sub, stop := context.WithCancel(ctx)
			defer stop()
			go h.solEvents(sub, 5*time.Millisecond)
			time.Sleep(100 * time.Millisecond)
			post, e := h.sol.API().PostInbox(ctx, sol.InboxPost{Title: "Share the file?", Kind: "approval", Action: &sol.ActionCall{Action: "raygent.start", Args: json.RawMessage(`{}`)}})
			if e != nil {
				t.Fatal(e)
			}
			if e = me.Answer(post.ID, false); e != nil {
				t.Fatal(e)
			}
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				h.jobs.Tick(time.Now(), jobHost{h})
				if got, _ := h.Wait(ctx, s.ID); got == "Reminder: You answered" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the answer set nothing off", view())
				}
			}
		})
	}
}
