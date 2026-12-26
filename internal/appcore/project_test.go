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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/remote"
	boxes "github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// Exercise the browser action on a paired client, including the runner's
// real settings, registration, synthetic provider and command output.
func TestProjectStartAction(t *testing.T) {
	t.Run("fresh", func(t *testing.T) { projectStart(t, false) })
	if os.Getenv("RAYGENT_TEST_CODER_PODMAN") == "1" {
		t.Run("old-offline", func(t *testing.T) { projectStart(t, true) })
	}
}
func projectStart(t *testing.T, legacy bool) {
	realBox := os.Getenv("RAYGENT_TEST_CODER_PODMAN") == "1"
	if !realBox {
		t.Setenv("RAYGENT_PODMAN", filepath.Join(t.TempDir(), "missing"))
	}
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	t.Setenv("RAYGENT_DEV_UNSANDBOXED", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := home + "/Projects/demo"
	if err := os.Mkdir(home+"/Projects", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home+"/sibling", []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	dispatchStarted := make(chan struct{}, 1)
	dispatchCancelled := make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		last := q.Messages[len(q.Messages)-1]
		if last.Content == "cancel child" || last.Content == "progress" {
			action := "cancel"
			if last.Content == "progress" {
				action = "status"
			}
			args, _ := json.Marshal(map[string]string{"action": action})
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"%s","type":"function","function":{"name":"coder_task","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", action, string(args))
			return
		}
		if last.Content == "proposal" {
			args, _ := json.Marshal(map[string]string{"action": "propose", "name": "Patch fixture", "brief": "Run checks"})
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"propose","type":"function","function":{"name":"coder_task","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", string(args))
			return
		}
		if last.Role == "tool" && !strings.Contains(last.Content, "/work") {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Review the proposed task.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		if last.Content == "Patch fixture\nRun checks" {
			if len(q.Tools) != 1 || q.Tools[0].Function.Name != "shell" {
				t.Errorf("dispatch tools %v", q.Tools)
			}
			select {
			case dispatchStarted <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
				select {
				case dispatchCancelled <- struct{}{}:
				default:
				}
			case <-time.After(45 * time.Second):
			}
			return
		}
		for _, d := range q.Tools {
			switch d.Function.Name {
			case "read", "write", "edit", "list", "run", "sol":
				t.Errorf("unexpected capability: %s", d.Function.Name)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if last.Role == "user" && (last.Content == "first" || last.Content == "follow") {
			cmd := "set -e; test \"$(id -u):$(id -g)\" = 0:0; test ! -e ../sibling; test ! -e /var/run/docker.sock; test -z \"$SSH_AUTH_SOCK\"; pwd; "
			if last.Content == "first" {
				cmd += "echo task > /usr/local/marker; echo first > output"
			} else {
				cmd += "grep task /usr/local/marker; echo follow >> output"
			}
			args, _ := json.Marshal(map[string]string{"command": cmd})
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_%s","type":"function","function":{"name":"shell","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", last.Content, string(args))
		} else {
			if last.Role == "tool" && !strings.Contains(last.Content, "/work") {
				t.Errorf("unexpected shell result %q", last.Content)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{}"},"finish_reason":"stop"}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer provider.Close()
	networkFixture := memsol.New()
	me := networkFixture.AddPerson("owner")
	phone := me.Devices[0]
	phone.Anchor = false
	host := me.AddDevice("Lab", true)
	hp, lp := phonePaths(t), phonePaths(t)
	hp.Node = "lab"
	hp.StateDir = hp.AgentDir // node-local fixture, no asynchronous Drive mirroring
	if err := cli.SetupRole(hp, config.RoleMain, provider.URL+"/v1", "fixture", "synthetic"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp.ConfigDir+"/settings.toml", []byte("shell=true\ncoder_host_shell=true\nauto=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	network := func(on bool) {
		t.Helper()
		cfg, err := os.ReadFile(hp.ConfigFile())
		if err != nil {
			t.Fatal(err)
		}
		cfg = bytes.Split(cfg, []byte("\n[runner]"))[0]
		cfg = append(cfg, []byte(fmt.Sprintf("\n[runner]\nnetwork=%t\n", on))...)
		if err := os.WriteFile(hp.ConfigFile(), cfg, 0600); err != nil {
			t.Fatal(err)
		}
	}
	wantNetwork := "pasta"
	if legacy {
		network(false)
		wantNetwork = "none"
	}
	runner, _, err := New(ctx, hp, sollink.FromAPI(host.Client("raygent"), "raygent"), "--dev-unsandboxed")
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	me.OnDial("raygent", func(c net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, runner, c, caller) })
	api := phone.Client("raygent")
	client, status, err := New(ctx, lp, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if st := status(ctx); !st.Remote || st.CoderShell != "project" {
		t.Fatalf("runner: %+v", st)
	}
	app := solapp.New(api, solapp.Config{Core: client, Settings: client, Status: status})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	// Exercise the local owner-only UI endpoint and the paired runner RPC.
	settings := func(url string, q any, agent string, want int) []byte {
		t.Helper()
		body, _ := json.Marshal(q)
		req := httptest.NewRequest("POST", url, bytes.NewReader(body))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Person": me.ID, "Sol-Device": phone.ID, "Sol-Agent": agent, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json", "X-Raygent-Settings": "access"} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %d %s", url, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	const folders = "/api/project-folder"

	typed := boxes.FolderRequest{Device: host.ID, Path: project + "-typed"}
	var checked boxes.FolderResult
	settings(folders, typed, "helper", 403)
	if err := json.Unmarshal(settings(folders, typed, "", 200), &checked); err != nil || !checked.Missing || checked.Identity == "" {
		t.Fatal(checked, err)
	}
	if _, err := os.Stat(typed.Path); !os.IsNotExist(err) {
		t.Fatal("typed project preflight created a folder")
	}
	typed.Create, typed.Identity = true, checked.Identity
	settings(folders, typed, "helper", 403)
	settings(folders, typed, "", 200)
	settings(folders, typed, "", 409)
	q := boxes.FolderRequest{Device: host.ID}
	var options boxes.FolderResult
	if err := json.Unmarshal(settings(folders, q, "", 200), &options); err != nil || len(options.Parents) != 1 || options.Network != wantNetwork {
		t.Fatalf("parents: %+v %v", options, err)
	}
	q.Name, q.Parent, q.Identity = "demo", options.Parents[0].Path, options.Parents[0].Identity
	settings(folders, q, "helper", 403)
	bad := q
	bad.Device = "wrong"
	settings(folders, bad, "", 409)
	bad = q
	bad.Name = "../other"
	settings(folders, bad, "", 409)
	if _, err := os.Stat(project); !os.IsNotExist(err) {
		t.Fatal("created without owner")
	}
	var created boxes.FolderResult
	if err := json.Unmarshal(settings(folders, q, "", 200), &created); err != nil || created.Path != project {
		t.Fatal(created, err)
	}
	settings(folders, q, "", 409)
	before, err := client.ChatAccess(ctx)
	if err != nil || before.Revision == "" {
		t.Fatal(before, err)
	}
	change := map[string]string{"mode": "full", "revision": before.Revision}
	settings("/api/chat-access", change, "", 200)
	change["mode"] = "ask"
	settings("/api/chat-access", change, "", 503)
	if now, err := runner.ChatAccess(ctx); err != nil || now.Mode != core.AccessFull {
		t.Fatalf("stale grant accepted %+v %v", now, err)
	}
	call := func(name string, args any, ok bool) string {
		t.Helper()
		body, _ := json.Marshal(args)
		req := httptest.NewRequest("POST", "/_sol/actions/raygent."+name, bytes.NewReader(body))
		req.Header.Set("Sol-Self", "1")
		req.Header.Set("Sol-Person", me.ID)
		req.Header.Set("Sol-Device", phone.ID)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if (rec.Code == 200) != ok {
			t.Fatalf("%s %d: %s", name, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	args := map[string]string{"mode": "coder", "prompt": "first", "project_device": host.ID}
	args["request_id"] = strings.Repeat("a", 32)
	call("start", args, false)
	args["project"] = project
	args["project_device"] = "wrong"
	call("start", args, false)
	args["project_device"] = host.ID
	result := call("start", args, realBox)
	if !realBox {
		if !strings.Contains(strings.ToLower(result), "podman") {
			t.Fatal(result)
		}
		if _, e := os.Stat(project + "/output"); !os.IsNotExist(e) {
			t.Fatal("ran without Podman")
		}
		live := os.Getenv("RAYGENT_TEST_LIVE_BROWSER") == "1"
		if live || os.Getenv("RAYGENT_TEST_DISPATCH_BROWSER") == "1" {
			simulatedPodman(t, project)
			manifest, err := sol.ParseManifest(raygent.ManifestJSON)
			if err != nil {
				t.Fatal(err)
			}
			me.Install(manifest, app.Handler())
			bridge := http.StripPrefix("/_sol", memsol.NewServer(networkFixture))
			result := make(chan string, 1)
			browser := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if live && r.URL.Path == "/live-fixture" {
					http.ServeFile(w, r, "../../scripts/live-dispatch.html")
					return
				}
				if live && r.URL.Path == "/live-running" {
					if len(dispatchStarted) != 1 || len(dispatchCancelled) != 0 {
						http.Error(w, "unexpected job state", 409)
					}
					return
				}
				if live && r.URL.Path == "/live-result" {
					select {
					case result <- r.URL.Query().Get("result"):
					default:
					}
					return
				}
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
			defer browser.Close()
			if live {
				runVoiceBrowser(t, browser.URL+"/live-fixture?project="+url.QueryEscape(project), result)
				select {
				case <-dispatchStarted:
					select {
					case <-dispatchCancelled:
					case <-time.After(3 * time.Second):
						t.Fatal("cancellation did not reach the runner provider")
					}
				default:
					t.Fatal("no Coder request reached the backend")
				}
				return
			}
			cmd := exec.CommandContext(ctx, "python3", "../../scripts/dispatch-browser.py", browser.URL, project)
			if b, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("browser: %v %s", e, b)
			} else {
				t.Log(string(b))
			}
			return
		}
		testChatDispatch(t, ctx, client, runner, project, host.ID, settings, dispatchStarted)
		return
	}
	var out struct {
		Session core.SessionID
		Info    core.SessionInfo
	}
	if json.Unmarshal([]byte(result), &out) != nil || out.Info.ProjectNetwork != wantNetwork || out.Info.Project != project || out.Session == "" {
		t.Fatalf("bad project receipt %s", result)
	}
	bindings, _ := filepath.Glob(hp.StateDir + "/coder-projects/*.json")
	if len(bindings) != 1 {
		t.Fatalf("bindings %v", bindings)
	}
	raw, _ := os.ReadFile(bindings[0])
	var b struct{ ContainerID, Dir string }
	if json.Unmarshal(raw, &b) != nil || len(b.ContainerID) != 64 || b.Dir != project {
		t.Fatal("missing verified task ID")
	}
	defer func() {
		if err := exec.Command("podman", "rm", "-f", "-t", "1", b.ContainerID).Run(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := runner.Wait(ctx, out.Session); err != nil {
		t.Fatal(err)
	}
	var again struct{ Session core.SessionID }
	if e := json.Unmarshal([]byte(call("start", args, true)), &again); e != nil || again.Session != out.Session {
		t.Fatalf("duplicate task on retry: %v %v", again, e)
	}
	args["prompt"] = "changed"
	call("start", args, false)
	call("prompt", map[string]string{"session": string(out.Session), "text": "follow"}, true)
	if _, err := runner.Wait(ctx, out.Session); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(project + "/output")
	if err != nil {
		t.Fatal(err)
	}
	owner := fi.Sys().(*syscall.Stat_t)
	if int(owner.Uid) != os.Getuid() || int(owner.Gid) != os.Getgid() {
		t.Fatalf("Coder output owned by %d:%d", owner.Uid, owner.Gid)
	}
	if b, e := os.ReadFile(project + "/output"); e != nil || string(b) != "first\nfollow\n" {
		t.Fatalf("missing project output %q, %v", b, e)
	}

	deletion := map[string]any{"session": out.Session, "project_epoch": out.Info.StreamEpoch}
	if legacy {
		network(true)
		if err := runner.Rebuild(); err != nil {
			t.Fatal(err)
		}
		call("delete", deletion, false)
	}
	curr, err := client.Session(ctx, out.Session)
	if err != nil {
		t.Fatal(err)
	}
	deletion["project_epoch"] = curr.StreamEpoch
	deletion["cleanup"] = true
	if got := call("delete", deletion, false); !strings.Contains(got, "not stopped") {
		t.Fatal(got)
	}
	if err := os.WriteFile(project+"/AGENTS.md", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	inspect := func() string {
		data, e := exec.Command("podman", "inspect", "--format", "{{.State.StartedAt}}", b.ContainerID).Output()
		if e != nil {
			t.Fatal(e)
		}
		return string(data)
	}
	started := inspect()
	t.Setenv("RAYGENT_PODMAN", home+"/unavailable")
	call("archive", map[string]any{"session": out.Session, "archived": true}, true)
	deletion["cleanup"] = false
	call("delete", deletion, true)
	call("delete", deletion, false)
	if _, err := runner.Session(ctx, out.Session); err == nil {
		t.Fatal("history still present")
	}
	if started != inspect() {
		t.Fatal("deletion restarted the box")
	}
	if data, e := os.ReadFile(project + "/AGENTS.md"); e != nil || string(data) != "keep" {
		t.Fatal("project altered")
	}
}
