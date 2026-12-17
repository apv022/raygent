package appcore

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestPairedMemoryOverrideAndCorrection(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	ctx := context.Background()
	me := memsol.New().AddPerson("owner")
	laptop := me.Devices[0]
	laptop.Anchor = false
	host := me.AddDevice("Lab", true)
	phone := me.AddDevice("Phone", false)
	hp := phonePaths(t)
	hp.Node = "host"
	setup := func(p config.Paths) {
		if err := cli.SetupRole(p, config.RoleMain, "http://127.0.0.1:1/v1", "fixture", "test-private-key"); err != nil {
			t.Fatal(err)
		}
	}
	setup(hp)
	owner, _, err := New(ctx, hp, sollink.FromAPI(host.Client("raygent"), "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	me.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) { remote.ServeConn(ctx, owner, conn, c) })
	file := filepath.Join(hp.AgentDir, "memory", "lab.md")
	before := "# lab\n\nTest uses port 7443.\n"
	after := "# lab\n\nTest uses port 8443.\n"
	if err := os.WriteFile(file, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	lp := phonePaths(t)
	lp.Node = "local"
	setup(lp)
	if err := cli.SaveSettings(lp, cli.Settings{Local: true}); err != nil {
		t.Fatal(err)
	}
	api := laptop.Client("raygent")
	client, status, err := New(ctx, lp, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if status(ctx).Remote {
		t.Fatal("lost local execution override")
	}
	app := solapp.New(api, solapp.Config{Core: client, Learning: client, Status: status})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	post := func(c learn.Correction, agent string, want int) {
		t.Helper()
		data, _ := json.Marshal(c)
		r := httptest.NewRequest("POST", "/api/memory-correction", bytes.NewReader(data))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Person": me.ID, "Sol-Device": laptop.ID, "Sol-Agent": agent, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json", "X-Raygent-Settings": "memory"} {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, r)
		if rec.Code != want || strings.Contains(rec.Body.String(), "7443") {
			t.Fatalf("status %d want %d", rec.Code, want)
		}
	}
	edit := learn.Correction{Device: host.ID, Name: "lab", Before: before, After: after}
	post(edit, "agent", 403)
	wrong := edit
	wrong.Device = laptop.ID
	post(wrong, "", 409)
	sensitive := edit
	sensitive.After = after + "password=hidden"
	post(sensitive, "", 409)
	view, err := client.MemoryView(ctx)
	if err != nil || view["memory_device"] != host.ID {
		t.Fatal("missing shared index", err)
	}
	post(edit, "", 204)
	post(edit, "", 409)
	reader := remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, host.ID), "Lab")
	result, err := reader.Index(ctx)
	if err != nil || len(result.Memories) != 1 || result.Memories[0].Text != after {
		t.Fatal("second client did not receive correction", err)
	}
	if _, err := os.Stat(filepath.Join(lp.AgentDir, "memory", "lab.md")); !os.IsNotExist(err) {
		t.Fatal("local shadow memory")
	}
}
