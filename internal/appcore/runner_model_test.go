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
	"testing"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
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
	runner, _, err := New(ctx, hp, sollink.FromAPI(host.Client("raygent"), "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	me.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) { remote.ServeConn(ctx, runner, conn, c) })
	api := laptop.Client("raygent")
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
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-replacement" {
			http.Error(w, "wrong credential", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"third"}]}`))
	}))
	defer provider.Close()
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
