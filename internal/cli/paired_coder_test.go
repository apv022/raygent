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
	"testing"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestPairedCoderLegacySettingsFailClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RAYGENT_DEV_UNSANDBOXED", "")
	t.Setenv("RAYGENT_WORKDIR", "")
	t.Setenv("PATH", home) // Podman is unavailable
	p := config.Paths{AgentDir: filepath.Join(home, "agent"), ConfigDir: filepath.Join(home, "cfg"), StateDir: filepath.Join(home, "state"), Node: "desktop"}
	proof := filepath.Join(home, "unexpected-host-write")
	replies := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Tools    []struct{ Function struct{ Name string } }
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, d := range q.Tools {
			switch d.Function.Name {
			case "list", "sol", "delegate":
				t.Errorf("host tool exposed %s", d.Function.Name)
			}
		}
		last := q.Messages[len(q.Messages)-1]
		// What changes per call (clock, plan, schedule) follows the last message.
		last.Content, _, _ = strings.Cut(last.Content, "\n\n[Raygent runner state")
		if last.Role == "tool" {
			select {
			case replies <- last.Content:
			default:
			}
		}
		if last.Role == "user" && last.Content == "fixture" {
			args, _ := json.Marshal(map[string]string{"command": "echo unexpected > " + proof})
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"shell","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", string(args))
		} else {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{}"},"finish_reason":"stop"}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	if err := SetupRole(p, config.RoleMain, server.URL+"/v1", "fixture", "synthetic"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsFile(p), []byte("shell=true\nauto=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	o := CoreOptions{Paths: p, Log: io.Discard}
	o.ParseFlags(nil)
	b, err := BuildCore(o)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Agent.Close()
	if b.HostShell || b.WorkDir != "/work" {
		t.Fatal("selected host")
	}
	me := memsol.New().AddPerson("owner")
	phone := me.AddDevice("phone", false)
	me.OnDial("raygent", func(c net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, b.Agent, c, caller) })
	client := remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "desktop")
	s, err := client.Start(ctx, core.NewSession{Prompt: "fixture", Mode: core.ModeCoder, Origin: core.OriginClient, Location: core.InPodman, Access: core.AccessFull})
	if err != nil {
		t.Fatal(err)
	}
	result, err := b.Agent.Wait(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(proof); !os.IsNotExist(err) {
		t.Fatal("host shell executed")
	}
	select {
	case msg := <-replies:
		if !strings.Contains(strings.ToLower(msg), "podman") {
			t.Fatal(msg)
		}
	default:
		t.Fatal("missing shell result", result)
	}
}
