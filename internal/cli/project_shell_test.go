package cli

import (
	"context"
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
					if props["file"] == nil || props["command"] == nil || params["required"] != nil || params["additionalProperties"] != false {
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
				if n == 2 {
					for _, s := range []string{"/work", "fixture instructions", "fixture overview", "me/note"} {
						if !strings.Contains(string(raw), s) {
							t.Errorf("missing shell output %s", s)
						}
					}
				}
				if api == "responses" {
					if n == 1 {
						fmt.Fprintf(w, `data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"call_1","name":"shell","arguments":%q}}`+"\n\n", projectShellArgs)
					} else {
						fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"done"}`+"\n\n")
					}
					fmt.Fprint(w, `data: {"type":"response.completed","response":{}}`+"\n\n")
				} else {
					if n == 1 {
						fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"shell","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", projectShellArgs)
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
			agent, err := core.New(core.Options{Node: "runner", AgentDir: p.AgentDir, StateDir: p.StateDir, Models: func(string) (core.Model, error) { return core.Model{Client: c, Name: m.Model}, nil }, Decider: fixtureShellRules{}, Sandbox: box, Tools: cfg})
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close()
			me := memsol.New().AddPerson("fixture")
			phone := me.AddDevice("phone", false)
			me.OnDial("raygent", func(conn net.Conn, who sol.Caller, _ string) { remote.ServeConn(t.Context(), agent, conn, who) })
			id := me.Devices[0].ID
			peer := remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, id), "runner")
			s, err := peer.Start(t.Context(), core.NewSession{Mode: core.ModeCoder, Origin: core.OriginClient, Project: dir, ProjectDevice: id, Prompt: "Read AGENTS.md and README.md"})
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
			// Repeat as a scheduled turn. Even this fixture's unconditional allow
			// decider cannot bypass the owner's one-operation review.
			calls.Store(0)
			target, e := agent.ScheduleTarget(string(s.ID), "Review the synthetic pass")
			if e != nil {
				t.Fatal(e)
			}
			run, e := agent.StartSchedule(target, "Review the synthetic pass", `{"new":2}`)
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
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
				if ev.Type != core.EvConfirm {
					continue
				}
				if !ev.Confirm.OnceOnly || ownerMessages != 1 {
					t.Fatal("expected one-time review without a new user prompt")
				}
				if e := peer.Prompt(ctx, s.ID, "do not merge this"); e == nil {
					t.Fatal("overlap")
				}
				if e := peer.Confirm(ctx, s.ID, ev.Confirm.ID, core.AnswerOnce); e != nil {
					t.Fatal(e)
				}
				select {
				case status := <-run.Done:
					if status != "completed" || calls.Load() != 2 {
						t.Fatal(status)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				return
			}
			t.Fatal("no project confirmation")

		})
	}
}
