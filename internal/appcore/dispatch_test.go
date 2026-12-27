//go:build linux

package appcore

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	boxes "github.com/apv022/raygent/internal/runner"
)

// Simulate only container setup and inspection. Never run model commands on
// the host. The real paired Sol client, agent, provider and log remain in use.
func simulatedPodman(t *testing.T, project string) {
	t.Helper()
	bin := t.TempDir() + "/podman"
	t.Setenv("RAYGENT_PODMAN", bin)
	t.Setenv("FIXTURE_PROJECT", project)
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
case "$1 $2" in
 "info --format") echo true;;
 "image exists") exit 0;;
 "container exists") exit 1;;
 "create --name")
   case " $* " in *" -v $FIXTURE_PROJECT:/work:rw "*) echo "$id";; *) exit 2;; esac;;
 "container inspect")
   printf '[{"ID":"%s","ImageName":"localhost/raygent-coder:v1","Config":{"Labels":{"app":"raygent-workbox","raygent.project":"%s"}},"HostConfig":{"NetworkMode":"pasta"},"Mounts":[{"Source":"%s","Destination":"/work"}]}]' "$id" "$3" "$FIXTURE_PROJECT";;
 "start $id") exit 0;;
 "stop --time") test "$4" = "$id";;
 "exec $id")
   case "$3" in stat) stat -c '%d:%i' "$FIXTURE_PROJECT";; sh) test "$4" = "-ec";; *) exit 2;; esac;;
 *) exit 2;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
}

func testChatDispatch(t *testing.T, ctx context.Context, client, host *hotCore, project, device string, post func(string, any, string, int) []byte, started <-chan struct{}) {
	t.Helper()
	chat, e := client.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "proposal"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = host.Wait(ctx, chat.ID); e != nil {
		t.Fatal(e)
	}
	var folder boxes.FolderResult
	if e = json.Unmarshal(post("/api/project-folder", boxes.FolderRequest{Device: device, Path: project}, "", 200), &folder); e != nil || folder.Identity == "" {
		t.Fatal(e, folder)
	}
	const url = "/api/chat-coder"
	task := map[string]any{"name": "Patch fixture", "brief": "Run checks", "chat": chat.ID, "device": device, "project": project, "network": folder.Network, "identity": folder.Identity, "request_id": strings.Repeat("b", 32)}
	post(url, task, "", 400)
	task["approved"] = true
	post(url, task, "helper", 403)
	task["device"] = "wrong"
	post(url, task, "", 409)
	task["device"] = device
	task["identity"] = "replaced"
	post(url, task, "", 409)
	task["identity"] = folder.Identity
	task["network"] = "none"
	post(url, task, "", 409)
	task["network"] = folder.Network
	post(url, task, "", 409) // missing Podman
	simulatedPodman(t, project)
	var child struct {
		Session core.SessionID
		Status  string
	}
	if err := json.Unmarshal(post(url, task, "", 200), &child); err != nil || child.Status != "running" {
		t.Fatal(child, err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not start")
	}
	if err := client.Prompt(ctx, chat.ID, "progress"); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Wait(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	if err := client.Delete(ctx, chat.ID); err == nil {
		t.Fatal("orphaned child")
	}
	task["brief"] = "changed"
	post(url, task, "", 409)
	task["brief"] = "Run checks"
	task["request_id"] = strings.Repeat("c", 32)
	post(url, task, "", 409)
	task["chat"] = child.Session
	post(url, task, "", 409)
	task["chat"] = chat.ID
	task["request_id"] = strings.Repeat("b", 32)
	events, err := client.Events(ctx, chat.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Full Access cancels without asking. There is no Podman to stop in this fixture, so the
	// level is saved and the stop is reported as unconfirmed.
	_, _ = client.SetAccess(ctx, chat.ID, core.AccessChange{Access: core.AccessAsk})
	if st, err := client.Access(ctx, chat.ID); err != nil || st.Mode != core.AccessAsk {
		t.Fatal(st, err)
	}
	sawStatus := false
	for _, answer := range []core.Answer{core.AnswerDeny, core.AnswerOnce} {
		if err := client.Prompt(ctx, chat.ID, "cancel child"); err != nil {
			t.Fatal(err)
		}
	wait:
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatal("missing parent stream")
				}
				if ev.Type == core.EvToolResult && ev.Call.Tool == "coder_task" && strings.Contains(ev.Result.Output, string(child.Session)) && strings.Contains(ev.Result.Output, "running") {
					sawStatus = true
				}
				if ev.Type != core.EvConfirm {
					continue
				}
				if !sawStatus || ev.Confirm.Call.Tool != "coder_task" {
					t.Fatal(ev.Confirm)
				}
				if err := client.Confirm(ctx, chat.ID, ev.Confirm.ID, answer); err != nil {
					t.Fatal(err)
				}
				break wait
			case <-time.After(5 * time.Second):
				t.Fatal("missing cancel confirmation")
			}
		}
		if _, err := host.Wait(ctx, chat.ID); err != nil {
			t.Fatal(err)
		}
		if answer == core.AnswerDeny {
			info, err := client.Session(ctx, child.Session)
			if err != nil || info.CoderStatus != "running" {
				t.Fatal("cancelled without permission")
			}
		}
	}
	if _, err := host.Wait(ctx, child.Session); err == nil {
		t.Fatal("cancel did not interrupt")
	}
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("missing completion stream")
			}
			if ev.Type != core.EvCoder {
				continue
			}
			if ev.Text != "Coder · cancelled" || ev.Result != nil || ev.Call != nil {
				t.Fatalf("unexpected receipt: %+v", ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("missing completion receipt")
		}
		break
	}
	if err := host.Rebuild(); err != nil {
		t.Fatal(err)
	}
	var retry struct {
		Session core.SessionID
		Status  string
	}
	if err := json.Unmarshal(post(url, task, "", 200), &retry); err != nil || retry.Session != child.Session || retry.Status != "cancelled" {
		t.Fatal(retry, err)
	}
}
