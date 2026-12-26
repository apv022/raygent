//go:build linux

package appcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/localcli"
	boxes "github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// Requires a generated synthetic fixture containing a trusted fixture.sh
// and delivery.json. Never point this at a real project.
func TestScheduledProjectFixture(t *testing.T) {
	fixture := os.Getenv("RAYGENT_SYNTHETIC_PROJECT")
	if fixture == "" {
		t.Skip("optional offline project fixture")
	}
	read := func(name string) []byte {
		b, e := os.ReadFile(filepath.Join(fixture, name))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	dir, e := os.MkdirTemp("", "draft-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	me := memsol.New().AddPerson("owner")
	host := me.AddDevice("runner", true)
	paths := phonePaths(t)
	paths.Node = "runner"
	dataBytes := read("delivery.json")
	var wakes atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		msg := "Ready"
		var q struct {
			Instructions string
			Input        json.RawMessage
		}
		json.Unmarshal(raw, &q)
		if bytes.Contains(q.Input, []byte("Active owner schedule")) {
			switch wakes.Add(1) {
			case 1:
				var fields struct {
					Key string `json:"event_sha256"`
				}
				text := strings.NewReplacer(`\n`, "\n", `\"`, `"`).Replace(string(q.Input))
				text = text[:strings.LastIndex(text, "\n[end of runner state]")]
				data := text[strings.LastIndex(text, "\n")+1:]
				var d struct{ Event jobs.Event }
				if json.Unmarshal(dataBytes, &d) != nil || json.Unmarshal([]byte(data), &fields) != nil || fields.Key != fmt.Sprintf("%x", sha256.Sum256([]byte(d.Event.ID))) || !strings.Contains(data, `"failures":1`) {
					t.Error("missing digest or partial failure")
					w.WriteHeader(400)
					return
				}
				args, _ := json.Marshal(map[string]any{"command": "sh fixture.sh " + fields.Key, "timeout": 100})
				fmt.Fprintf(w, `data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"fixture","name":"shell","arguments":%q}}`+"\n\n", string(args))
				msg = ""
			case 2:
				if !bytes.Contains(raw, []byte("verified-fixture")) {
					t.Errorf("failed output %.950s", q.Input[max(0, len(q.Input)-950):])
					w.WriteHeader(400)
					return
				}
				msg = "One verified packet pending review. One source failed."
			default:
				t.Error("unexpected model retry")
			}
		}
		if msg != "" {
			fmt.Fprintf(w, `data: {"type":"response.output_text.delta","delta":%q}`+"\n\n", msg)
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
	cfg = append(bytes.Split(cfg, []byte("\n[runner]"))[0], []byte("\n[runner]\nnetwork=false\n")...)
	if e = os.WriteFile(paths.ConfigFile(), cfg, 0600); e != nil {
		t.Fatal(e)
	}
	if e := cli.SaveSettings(paths, cli.Settings{Local: true, Auto: true, Notify: true}); e != nil {
		t.Fatal(e)
	}
	h, _, e := New(ctx, paths, sollink.FromAPI(host.Client("raygent"), "raygent"))
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	stop, e := localcli.Serve(ctx, h, true)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	project := t.TempDir()
	if e = os.CopyFS(project, os.DirFS(fixture)); e != nil {
		t.Fatal(e)
	}
	s, e := h.Start(ctx, core.NewSession{Mode: core.ModeCoder, ProjectDevice: host.ID, Project: project, Origin: core.OriginClient, Prompt: "Start synthetic test"})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		p := boxes.Projects{State: paths.StateDir, Offline: true}
		if e := p.StopTask(context.Background(), string(s.ID), project); e != nil {
			t.Error(e)
		}
		if e := p.Remove(context.Background(), string(s.ID), project); e != nil {
			t.Error(e)
		}
	}()
	if _, e = h.Wait(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	var delivery struct{ Event jobs.Event }
	raw := read("delivery.json")
	if json.Unmarshal(raw, &delivery) != nil {
		t.Fatal("fixture")
	}
	change := func(q jobs.Request) jobs.Job {
		t.Helper()
		v, e := h.Jobs(ctx, q)
		if e != nil || len(v.Jobs) != 1 {
			t.Fatal(q.Op, e)
		}
		return v.Jobs[0]
	}
	job := change(jobs.Request{Op: "create", Session: string(s.ID), Prompt: "Run the fixture with the event digest, report verified outputs and failures. Leave drafts for review.", Zone: "UTC", Kind: delivery.Event.Kind, Limit: 1})
	invoke := func(body []byte, want string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		code := cli.Run(ctx, append([]string{"jobs"}, args...), cli.Env{Stdin: bytes.NewReader(body), Stdout: &out, Stderr: &out})
		if code != 0 || !strings.Contains(out.String(), want) {
			t.Fatalf("%s %d %s", args[0], code, out.String())
		}
	}
	ac := core.WithProjectAccess(ctx, s.ID)
	st, e := h.ChatAccess(ac)
	if e != nil || st.Root != project {
		t.Fatal(st, e)
	}
	if _, e = h.SetChatAccess(core.WithAccessRevision(ac, st.Revision), "full"); e != nil {
		t.Fatal(e)
	}
	change(jobs.Request{Op: "enable", SessionTools: true, ID: job.ID, Revision: job.Revision})
	invoke(raw, "accepted", "emit", job.ID)
	invoke(raw, "duplicate", "emit", job.ID)
	h.jobs.Tick(time.Now().Add(time.Minute), jobHost{h})
	got, e := h.Wait(ctx, s.ID)
	if e != nil || !strings.Contains(got, "One verified packet") || wakes.Load() != 2 {
		t.Fatal(got, e, wakes.Load())
	}
	h.jobs.Tick(time.Now().Add(2*time.Minute), jobHost{h})
	invoke(raw, "duplicate", "emit", job.ID)
	info, e := h.Session(ctx, s.ID)
	if e != nil || info.ScheduleNotice == "" || change(jobs.Request{Op: "list"}).Used != 1 {
		t.Fatal("missing proactive notice or repeated pass")
	}
	t.Log(got)
}
