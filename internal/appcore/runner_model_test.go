package appcore

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/chatgpt/chatgptmock"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/secrets"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestRunnerModelFromPairedSettings(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	ctx := context.Background()
	me := memsol.New().AddPerson("owner")
	host := me.AddDevice("Homelab", true)
	laptop := me.Devices[0]
	other := me.AddDevice("Other", false)
	hp, lp := phonePaths(t), phonePaths(t)
	hp.Node = "homelab"
	runner, _, err := New(ctx, hp, sollink.FromAPI(managerAPI{host.Client("raygent"), laptop.ID}, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	me.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) { remote.ServeConn(ctx, runner, conn, c) })
	api := managerAPI{laptop.Client("raygent"), laptop.ID}
	if err := cli.SaveSettings(lp, cli.Settings{Host: host.ID, HostName: "Homelab"}); err != nil {
		t.Fatal(err)
	}
	client, status, err := New(ctx, lp, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	app := solapp.New(api, solapp.Config{Core: client, Settings: client, Status: status})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	var toolCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/responses" {
			var req struct {
				Model     string
				Reasoning struct{ Effort string }
				Tools     []json.RawMessage
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "gpt-6.2-sol" || req.Reasoning.Effort != "medium" || r.Header.Get("Authorization") != "Bearer synthetic-replacement" {
				t.Error("missing model, reasoning or runner credential")
				w.WriteHeader(400)
				return
			}
			// Background learning uses the fallback role without tools.
			if len(req.Tools) > 0 {
				toolCalls.Add(1)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"fixture reply\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n"))
			return
		}
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-replacement" {
			http.Error(w, "wrong credential", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"third"}]}`))
	}))
	t.Cleanup(provider.Close)
	const key = "synthetic-first-credential"
	in := remote.ModelSetup{Device: host.ID, BaseURL: provider.URL + "/v1", Model: "mock-main", Key: key}
	post := func(agent string, want int) {
		t.Helper()
		b, _ := json.Marshal(in)
		req := httptest.NewRequest("POST", "/api/runner-model", bytes.NewReader(b))
		req.Header.Set("Sol-Self", "1")
		req.Header.Set("Sol-Agent", agent)
		req.Header.Set("Sol-Person", me.ID)
		req.Header.Set("Sol-Device", laptop.ID)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("X-Raygent-Settings", "model")
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), key) || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("settings status %d, want %d", rec.Code, want)
		}
	}
	post("agent", http.StatusForbidden)
	in.Device = other.ID
	post("", 409)
	// memsol deliberately routes any valid device ID to the same stream.
	// Even a misdirected dial must fail before sending the credential.
	if remote.SendModel(ctx, remote.Dialer(api, me.ID, other.ID), in) {
		t.Fatal("wrong runner")
	}
	in.Device = host.ID
	for _, caller := range []sol.Caller{
		{Self: false, Device: laptop.ID, Person: "contact"},
		{Self: true, Device: laptop.ID, Person: me.ID, Agent: "tool"},
		{Self: true, Device: "unpaired", Person: me.ID},
		{Self: true, Device: host.ID, Person: me.ID},
	} {
		dial := func(context.Context) (net.Conn, error) {
			a, b := net.Pipe()
			go remote.ServeConn(ctx, runner, b, caller)
			return a, nil
		}
		if remote.SendModel(ctx, dial, in) {
			t.Fatal("unauthorized save")
		}
	}
	if status(ctx).ModelConfigured {
		t.Fatal("unexpected model")
	}
	before, err := os.ReadFile(hp.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	post("", 204)
	if !status(ctx).ModelConfigured {
		t.Fatal("client still sees unconfigured host")
	}
	in.Model = "second"
	in.Key = "synthetic-replacement"
	post("", 204)
	in.Reuse = true
	in.Key = ""
	in.BaseURL = "https://different.invalid/v1"
	post("", 409)
	in.BaseURL = provider.URL + "/v1"
	in.Model = "third"
	post("", 204)
	m, ok := cli.ModelOf(hp, config.RoleMain)
	if !ok || m.Model != "third" || runner.Status(ctx).Model != "third" {
		t.Fatal("runner did not rebuild")
	}
	sec, err := secrets.Load(filepath.Join(hp.ConfigDir, "secrets.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := sec.Key(m.Key); k != "synthetic-replacement" {
		t.Fatal("wrong key")
	}
	if _, models, err := runner.Models(ctx); err != nil || len(models) != 1 || models[0] != "third" {
		t.Fatal("provider did not receive the replacement credential")
	}
	in.API, in.ReasoningEffort, in.Model = "responses", "medium", "gpt-6.2-sol"
	post("", 204)
	in.API, in.ReasoningEffort = "", ""
	post("", 204) // model-only save by an older client
	in.API = "unknown"
	post("", 409)
	in.API = ""
	if got, _ := cli.ModelOf(hp, config.RoleMain); got.API != "responses" || got.ReasoningEffort != "medium" || got.Key != m.Key {
		t.Fatal("protocol or credential lost")
	}
	session, err := client.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "what model is running"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := client.Wait(ctx, session.ID); err != nil || got != "fixture reply" {
		t.Fatal(got, err)
	}
	if toolCalls.Load() != 1 {
		t.Fatalf("got %d tool-enabled turns", toolCalls.Load())
	}
	after, _ := os.ReadFile(hp.ConfigFile())
	if !bytes.Equal(before, after) {
		t.Fatal("shared config changed")
	}
	for _, name := range []string{"secrets.toml", "runner-model.toml"} {
		if _, err := os.Stat(filepath.Join(lp.ConfigDir, name)); !os.IsNotExist(err) {
			t.Fatal("local write")
		}
	}
	settings, _ := client.Settings(ctx)
	result, _ := json.Marshal(settings)
	if bytes.Contains(result, []byte("synthetic-")) {
		t.Fatal("key in settings")
	}
	if err := client.SaveSettings(ctx, settingsHost(other.ID, "Other")); err != nil {
		t.Fatal(err)
	}
	post("", 409)
}

// memsol supplies authenticated pipes but does not implement the daemon registry.
type managerAPI struct {
	sol.API
	admin string
}

func (m managerAPI) CallAction(ctx context.Context, c sol.ActionCall) (sol.ActionResult, error) {
	if c.Action == "sol.devices.list" {
		b, _ := json.Marshal([]map[string]any{{"id": m.admin, "admin": true}})
		return sol.ActionResult{Output: b}, nil
	}
	return m.API.CallAction(ctx, c)
}
func TestRunnerPlanSettings(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("SOL_APP_DATA", t.TempDir())
	ctx := t.Context()
	me := memsol.New().AddPerson("owner")
	host, laptop, other := me.AddDevice("Homelab", true), me.Devices[0], me.AddDevice("Other", false)
	hp, lp := phonePaths(t), phonePaths(t)
	hp.ConfigDir = filepath.Join(os.Getenv("SOL_APP_DATA"), "config")
	hp.AgentDir = hp.StateDir
	hp.Node = "homelab"
	m := chatgptmock.New()
	defer m.Close()
	m.ModernCatalog = true
	before := cli.RunnerPlanAPI
	cli.RunnerPlanAPI = m.URL + "/v1"
	defer func() { cli.RunnerPlanAPI = before }()
	srv, _ := provider(t)
	for role, model := range map[string]string{config.RoleMain: "shared", config.RoleCheap: "cheap"} {
		if err := cli.SetupRole(hp, role, srv.URL+"/v1", model, "synthetic-key"); err != nil {
			t.Fatal(err)
		}
	}
	if !cli.SetupRunnerModel(ctx, hp, srv.URL+"/v1", "old-runner", "synthetic-key", false) {
		t.Fatal("runner API")
	}
	runner, _, err := New(ctx, hp, sollink.FromAPI(managerAPI{host.Client("raygent"), laptop.ID}, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	me.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) { remote.ServeConn(ctx, runner, conn, c) })
	api := managerAPI{laptop.Client("raygent"), laptop.ID}
	if err := cli.SaveSettings(lp, cli.Settings{Host: host.ID, HostName: "Homelab"}); err != nil {
		t.Fatal(err)
	}
	client, status, err := New(ctx, lp, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	app := solapp.New(api, solapp.Config{Core: client, Settings: client, Status: status})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	q := remote.PlanRequest{Device: host.ID, Op: "status"}
	forbidden := []string{"synthetic-key", "access_token", "refresh_token", srv.URL}
	post := func(agent string, want int) remote.PlanState {
		t.Helper()
		b, _ := json.Marshal(q)
		req := httptest.NewRequest("POST", "/api/runner-plan", bytes.NewReader(b))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Agent": agent, "Sol-Person": me.ID, "Sol-Device": laptop.ID, "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin", "X-Raygent-Settings": "model"} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("plan status %d want %d", rec.Code, want)
		}
		for _, f := range forbidden {
			if f != "" && strings.Contains(rec.Body.String(), f) {
				t.Fatal("credential leak")
			}
		}
		var out remote.PlanState
		if want == 200 && json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatal("invalid response")
		}
		return out
	}
	post("agent", 403)
	if st := post("", 200); st.Status != "signed-out" || st.Main != "old-runner" {
		t.Fatalf("%+v", st)
	}
	q.Device = other.ID
	post("", 409)
	if _, ok := remote.NewClient(remote.Dialer(api, me.ID, other.ID), "other").RunnerPlan(ctx, q); ok {
		t.Fatal("wrong runner")
	}
	q.Device = host.ID
	if _, ok := remote.NewClient(remote.Dialer(other.Client("raygent"), me.ID, host.ID), "host").RunnerPlan(ctx, q); ok {
		t.Fatal("paired non-manager")
	}
	a := &chatgpt.Auth{Issuer: m.URL, Path: filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "raygent", "chatgpt.json")}
	flow, err := a.Begin(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(flow.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cr, err := flow.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	forbidden = append(forbidden, cr.AccessToken, cr.RefreshToken, cr.IDToken)
	st := post("", 200)
	if st.Store != "cli" || st.Status != "ready" || len(st.Models) != 1 || st.Models[0].DisplayName != "Plan gpt-test" {
		t.Fatalf("%+v", st)
	}
	q.Op, q.Model, q.Account = "use", "hidden-internal", st.Account
	post("", 409)
	q.Model, q.Account = "gpt-test", "stale"
	post("", 409)
	q.Account = st.Account
	me.SetOnline(false)
	post("", 409)
	me.SetOnline(true)
	if current, _, _ := cli.RunnerMain(hp); current.Model != "old-runner" {
		t.Fatal("offline write")
	}
	if st = post("", 200); st.Main != "gpt-test" || !st.Restore || st.Provider != "chatgpt" {
		t.Fatalf("%+v", st)
	}
	if err := runner.Rebuild(); err != nil {
		t.Fatal(err)
	}
	info, err := client.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "hi", NoDefaultGrants: true})
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := client.Wait(ctx, info.ID); err != nil || !strings.Contains(answer, "Hello from the plan.") {
		t.Fatalf("answer %q %v", answer, err)
	}
	seen := m.Snapshot().Responses
	if len(seen) == 0 || seen[0]["model"] != "gpt-test" || seen[0]["store"] != false || seen[0]["stream"] != true || seen[0]["max_output_tokens"] != nil {
		t.Fatal("wrong plan fields")
	}
	q = remote.PlanRequest{Device: host.ID, Op: "restore"}
	if st = post("", 200); st.Main != "old-runner" || st.Source != "runner" {
		t.Fatalf("%+v", st)
	}
	if cheap, _ := cli.ModelOf(hp, config.RoleCheap); cheap.Model != "cheap" {
		t.Fatal("changed Cheap")
	}
	for _, path := range []string{filepath.Join(hp.ConfigDir, "chatgpt.json"), filepath.Join(lp.ConfigDir, "chatgpt.json"), filepath.Join(lp.ConfigDir, "runner-plan.toml")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("unexpected copy")
		}
	}
}

func TestLocalSetupRepairsToolConflict(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	ctx := t.Context()
	p := phonePaths(t)
	me := memsol.New().AddPerson("owner")
	api := me.Devices[0].Client("raygent")
	h, status, err := New(ctx, p, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	app := solapp.New(api, solapp.Config{Core: h, Settings: h, Setup: h.Setup, Status: status})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	var chat, responses atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("missing saved key")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			var req struct{ Tools []json.RawMessage }
			if json.NewDecoder(r.Body).Decode(&req) == nil && len(req.Tools) > 0 {
				chat.Add(1)
			}
			http.Error(w, "function tools conflict with the default reasoning_effort", 400)
		case "/v1/responses":
			var body struct {
				Reasoning *struct{ Effort string }
				Tools     []json.RawMessage
				Model     string
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "gpt-6.2-sol" || body.Reasoning != nil {
				t.Error("incorrect model or default effort")
			}
			if len(body.Tools) > 0 {
				responses.Add(1)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n"))
		default:
			t.Error("unexpected provider request")
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(provider.Close)
	save := func(protocol, key string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"base_url": provider.URL + "/v1", "model": "gpt-6.2-sol", "key": key, "api": protocol, "reasoning_effort": "default"})
		r := httptest.NewRequestWithContext(ctx, "POST", "/_sol/actions/raygent.setup", bytes.NewReader(body))
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("Sol-Person", me.ID)
		r.Header.Set("Sol-Device", me.Devices[0].ID)
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, r)
		if w.Code != 200 || strings.Contains(w.Body.String(), "fixture-key") {
			t.Fatalf("setup returned %d", w.Code)
		}
	}
	turn := func() (string, error) {
		s, err := h.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "what model is running"})
		if err != nil {
			t.Fatal(err)
		}
		return h.Wait(ctx, s.ID)
	}
	save("chat", "fixture-key")
	if _, err := turn(); err == nil || !strings.Contains(err.Error(), "Responses") || responses.Load() != 0 || chat.Load() != 1 {
		t.Fatalf("missing guidance or silent retry: %v", err)
	}
	save("responses", "")
	if got, err := turn(); err != nil || got != "ok" || responses.Load() != 1 {
		t.Fatalf("fixed turn %q: %v", got, err)
	}
}
