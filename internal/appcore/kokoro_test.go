package appcore

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestKokoroSettingsBoundary(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx := t.Context()
	me := memsol.New().AddPerson("owner")
	host, laptop, other := me.AddDevice("Homelab", true), me.Devices[0], me.AddDevice("other", false)
	api := managerAPI{laptop.Client("raygent"), laptop.ID}
	runner := &hotCore{paths: phonePaths(t), sol: sollink.FromAPI(managerAPI{host.Client("raygent"), laptop.ID}, "raygent")}
	defer runner.Close()
	me.OnDial("raygent", func(c net.Conn, caller sol.Caller, _ string) { remote.ServeConn(ctx, runner, c, caller) })
	client := &hotCore{paths: phonePaths(t), sol: sollink.FromAPI(api, "raygent")}
	if err := cli.SaveSettings(client.paths, cli.Settings{Host: host.ID, HostName: "Homelab"}); err != nil {
		t.Fatal(err)
	}
	app := solapp.New(api, solapp.Config{Core: client})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	post := func(device, op, agent, site string, want int) remote.KokoroState {
		t.Helper()
		body, _ := json.Marshal(remote.KokoroRequest{Device: device, Op: op})
		req := httptest.NewRequest("POST", "/api/runner-kokoro", bytes.NewReader(body))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Agent": agent, "Sol-Person": me.ID, "Sol-Device": laptop.ID, "Content-Type": "application/json", "Sec-Fetch-Site": site, "X-Raygent-Settings": "model"} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("response %d want %d", rec.Code, want)
		}
		var state remote.KokoroState
		if want == 200 && (json.Unmarshal(rec.Body.Bytes(), &state) != nil || state.Device != device) {
			t.Fatal("invalid state")
		}
		return state
	}
	post(host.ID, "install", "agent", "same-origin", 403)
	post(host.ID, "install", "", "cross-site", 403)
	post(host.ID, "run", "", "same-origin", 400)
	for _, device := range []string{"local", other.ID} {
		if post(device, "install", "", "same-origin", 200).Phase != "blocked" {
			t.Fatal("wrong device")
		}
	}
	me.SetOnline(false)
	if post(host.ID, "install", "", "same-origin", 200).Phase != "blocked" {
		t.Fatal("offline")
	}
	me.SetOnline(true)
	for _, peer := range []struct {
		api    sol.API
		target string
	}{{other.Client("raygent"), host.ID}, {api, other.ID}} {
		s, err := remote.NewClient(remote.Dialer(peer.api, me.ID, peer.target), "runner").Kokoro(ctx, remote.KokoroRequest{Device: peer.target, Op: "install"})
		if err != nil || s.Phase != "blocked" || !strings.Contains(s.Message, "manager") {
			t.Fatalf("unexpected reply %+v %v", s, err)
		}
	}
	if s := post(host.ID, "status", "", "same-origin", 200); s.Phase == "running" || strings.Contains(s.Message, "manager") {
		t.Fatal("bad status")
	}
	if runner.speechPack.phase != "" || client.speechPack.phase != "" {
		t.Fatal("unapproved download")
	}
}
