package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type fixtureShellRules struct{}

func (fixtureShellRules) Decide(c rules.Call, _ rules.Session) rules.Decision {
	if c.Tool == "shell" {
		return rules.Decision{Action: rules.Allow}
	}
	return rules.Decision{Action: rules.Deny}
}

const projectShellArgs = `{"command":"pwd; git status --short; ls -la; find me -maxdepth 3 -type f | sort; cat AGENTS.md README.md","file":{"action":"read","count":0,"new":"","old":"","path":"","region":[0,0,0,0],"revision":"","start":0},"timeout":10}`

func TestProjectShellProtocols(t *testing.T) {
	for _, api := range []string{"responses", "chat"} {
		t.Run(api, func(t *testing.T) {
			var calls atomic.Int32
			var args atomic.Value
			args.Store(projectShellArgs)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var q struct{ Tools []map[string]any }
				if json.Unmarshal(raw, &q) != nil {
					t.Error("bad model request")
					w.WriteHeader(400)
					return
				}
				found := false
				for _, def := range q.Tools {
					if api == "chat" {
						def, _ = def["function"].(map[string]any)
					}
					if def["name"] != "shell" {
						continue
					}
					found = true
					params, _ := def["parameters"].(map[string]any)
					props, _ := params["properties"].(map[string]any)
					if props["pty"] == nil || props["command"] == nil || params["required"] == nil || params["additionalProperties"] != false {
						t.Error("wrong project shell schema")
					}
					if (api == "responses" && def["strict"] != false) || (api == "chat" && def["strict"] != nil) {
						t.Error("wrong strict mode")
					}
				}
				if !found {
					t.Error("project shell missing")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				n := calls.Add(1)
				if n > 2 {
					t.Error("replayed shell request")
					w.WriteHeader(400)
					return
				}
				if n == 2 && args.Load() == projectShellArgs {
					for _, s := range []string{"/work", "fixture instructions", "fixture overview", "me/note"} {
						if !strings.Contains(string(raw), s) {
							t.Errorf("missing shell output %s", s)
						}
					}
				}
				if api == "responses" {
					if n == 1 {
						fmt.Fprintf(w, `data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"call_1","name":"shell","arguments":%q}}`+"\n\n", args.Load().(string))
					} else {
						fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"done"}`+"\n\n")
					}
					fmt.Fprint(w, `data: {"type":"response.completed","response":{}}`+"\n\n")
				} else {
					if n == 1 {
						fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"shell","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", args.Load().(string))
					} else {
						fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\n")
					}
					fmt.Fprint(w, "data: [DONE]\n\n")
				}
			}))
			defer srv.Close()
			p := testPaths(t)
			if err := SetupRoleOptions(p, "main", srv.URL+"/v1", "gpt-6.2-sol", "synthetic", ModelOptions{API: api}); err != nil {
				t.Fatal(err)
			}
			l, err := load(globals{paths: p}, Env{Stderr: io.Discard})
			if err != nil {
				t.Fatal(err)
			}
			c, m, err := l.model("main")
			if err != nil {
				t.Fatal(err)
			}
			box := &runner.Projects{State: t.TempDir(), Offline: true}
			cfg := tools.Config{Sandbox: box, WorkboxOnly: true, ShellDir: "/work"}
			if os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
				resp, err := c.Stream(t.Context(), llm.Request{Model: m.Model, Tools: tools.Defs(tools.NewSet(cfg).Available())}, nil)
				if err != nil || len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Arguments != projectShellArgs {
					t.Fatalf("tool response: %v %v", resp, err)
				}
				return
			}
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "me"), 0700); err != nil {
				t.Fatal(err)
			}
			for name, text := range map[string]string{"AGENTS.md": "fixture instructions\n", "README.md": "fixture overview\n", "me/note": "note"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			options := core.Options{Node: "runner", AgentDir: p.AgentDir, StateDir: p.StateDir, Models: func(string) (core.Model, error) { return core.Model{Client: c, Name: m.Model}, nil }, Decider: fixtureShellRules{}, Sandbox: box,
				Access: &core.ChatAccess{Load: func() (core.StoredAccess, error) { return core.StoredAccess{Chats: core.AccessAsk}, nil }}, Tools: cfg}
			agent, err := core.New(options)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close()
			me := memsol.New().AddPerson("fixture")
			phone := me.AddDevice("phone", false)
			me.OnDial("raygent", func(conn net.Conn, who sol.Caller, _ string) { remote.ServeConn(t.Context(), agent, conn, who) })
			id := me.Devices[0].ID
			peer := remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, id), "runner")
			s, err := peer.Start(t.Context(), core.NewSession{Mode: core.ModeCoder, Origin: core.OriginClient, Project: dir, ProjectDevice: id, ProjectAccess: core.AccessFull, Prompt: "Read AGENTS.md and README.md"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := box.StopTask(context.Background(), string(s.ID), dir); err != nil {
					t.Error(err)
				}
				if err := box.Remove(context.Background(), string(s.ID), dir); err != nil {
					t.Error(err)
				}
			}()
			if got, err := peer.Wait(t.Context(), s.ID); err != nil || got != "done" || calls.Load() != 2 || s.ProjectNetwork != "none" {
				t.Fatalf("result %q, calls %d, network %q, err %v", got, calls.Load(), s.ProjectNetwork, err)
			}
			// Same project shell, same owner grants and no synthetic approval.
			calls.Store(0)
			target, e := agent.ScheduleTarget(string(s.ID), "Review the synthetic pass")
			if e != nil {
				t.Fatal(e)
			}
			run, e := agent.StartSchedule(target, jobs.Start{RunID: rand.Text(), Prompt: "Review the synthetic pass", Data: `{"new":2}`})
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
			defer cancel()
			stream, e := peer.Events(ctx, s.ID, 0)
			if e != nil {
				t.Fatal(e)
			}
			ownerMessages := 0
			for ev := range stream {
				if ev.Type == core.EvUser {
					ownerMessages++
				}
				if ev.Type == core.EvConfirm {
					t.Fatal("unexpected approval")
				}
				if ev.Type == "schedule_notice" {
					select {
					case status := <-run.Done:
						if status.Status != jobs.Completed || calls.Load() != 2 || ownerMessages != 1 {
							t.Fatal(status, calls.Load(), ownerMessages)
						}
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					if api == "responses" {
						checkProjectLevels(t, ctx, agent, peer, s, ev.Seq, &calls, &args)
						if err := agent.Close(); err != nil {
							t.Fatal(err)
						}
						fresh, err := core.New(options)
						if err != nil {
							t.Fatal(err)
						}
						defer fresh.Close()
						if st, err := fresh.Access(ctx, s.ID); err != nil || st.Mode != core.AccessOff {
							t.Fatal("lost revocation", st, err)
						}
					}
					return
				}
			}
			t.Fatal("no scheduled completion")

		})
	}
}

func checkProjectLevels(t *testing.T, ctx context.Context, a *core.Agent, peer *remote.Client, s core.SessionInfo, after int64, calls *atomic.Int32, args *atomic.Value) {
	t.Helper()
	initial, e := peer.Access(ctx, s.ID)
	if e != nil || initial.Project != s.ID || initial.Mode != core.AccessFull || initial.Root != s.Project || initial.Network {
		t.Fatal(initial, e)
	}
	st := initial
	set := func(level string) {
		t.Helper()
		st, e = peer.SetAccess(ctx, s.ID, core.AccessChange{Access: core.AccessMode(level), Revision: st.Revision})
		if e != nil || string(st.Mode) != level {
			t.Fatal(level, e)
		}
		if _, e = peer.SetAccess(ctx, s.ID, core.AccessChange{Access: core.AccessFull, Revision: initial.Revision}); e == nil {
			t.Fatal("stale revision")
		}
	}
	for _, c := range []struct {
		level, cmd string
		ask, deny  bool
	}{
		{"read", "pwd; cat README.md", false, false},
		{"read", "touch forbidden", false, true},
		{"ask", "pwd; cat README.md", false, false},
		{"ask", "touch changed", true, false},
		{"full", "echo written >> result", false, false},
		{"full", "git push origin main", true, false},
		{"off", "touch forbidden", false, true},
	} {
		if string(st.Mode) != c.level {
			set(c.level)
		}
		for _, scheduled := range []bool{false, true} {
			calls.Store(0)
			b, _ := json.Marshal(map[string]string{"command": c.cmd})
			args.Store(string(b))
			if scheduled {
				target, e := a.ScheduleTarget(string(s.ID), "test")
				if e != nil {
					t.Fatal(e)
				}
				if _, e = a.StartSchedule(target, jobs.Start{RunID: rand.Text(), Prompt: "test"}); e != nil {
					t.Fatal(e)
				}
			} else if e := peer.Prompt(ctx, s.ID, "test"); e != nil {
				t.Fatal(e)
			}
			events, e := peer.Events(ctx, s.ID, after)
			if e != nil {
				t.Fatal(e)
			}
			var ask, denied, ran, finished bool
			for ev := range events {
				after = ev.Seq
				switch ev.Type {
				case core.EvConfirm:
					ask = true
					if !c.ask || ev.Confirm.Later != scheduled {
						t.Fatal("unexpected approval", c, scheduled)
					}
					if scheduled {
						break // skipped: the approval waits in the chat, and the run goes on
					}
					if e := peer.Confirm(ctx, s.ID, ev.Confirm.ID, core.AnswerDeny); e != nil {
						t.Fatal(e)
					}
				case core.EvToolDenied:
					denied = true
				case core.EvToolStart:
					ran = true
				case core.EvDone:
					finished = true
				}
				if finished {
					break
				}
			}
			if !finished || ask != c.ask || denied != (c.ask || c.deny) || ran != (!c.ask && !c.deny) {
				t.Fatal(c, scheduled, finished, ask, denied, ran)
			}
		}
	}
	// Changing access while an approval is on screen must cancel the turn and invalidate the
	// old owner answer.
	set("ask")
	calls.Store(0)
	args.Store(`{"command":"touch forbidden"}`)
	if e := peer.Prompt(ctx, s.ID, "test"); e != nil {
		t.Fatal(e)
	}
	events, e := peer.Events(ctx, s.ID, after)
	if e != nil {
		t.Fatal(e)
	}
	for ev := range events {
		if ev.Type != core.EvConfirm {
			continue
		}
		set("off")
		if e = peer.Confirm(ctx, s.ID, ev.Confirm.ID, core.AnswerOnce); e == nil {
			t.Fatal("accepted revoked approval")
		}
		break
	}
	if out, err := peer.Wait(ctx, s.ID); err == nil {
		t.Fatal("the turn went on", out)
	}
	if _, err := os.Stat(filepath.Join(s.Project, "forbidden")); !os.IsNotExist(err) {
		t.Fatal("revoked command ran")
	}
	if b, e := os.ReadFile(filepath.Join(s.Project, "result")); e != nil || string(b) != "written\nwritten\n" {
		t.Fatal("expected both writes", e)
	}
}
