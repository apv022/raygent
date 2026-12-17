package appcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"sync/atomic"

	"strings"
	"testing"

	"github.com/apv022/raygent/internal/cli"

	"github.com/apv022/raygent/internal/remote"

	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type fileRunnerAPI struct {
	sol.API
	reads atomic.Int32
}

func (f *fileRunnerAPI) CallAction(ctx context.Context, c sol.ActionCall) (sol.ActionResult, error) {
	if c.Action != "files.read" {
		return f.API.CallAction(ctx, c)
	}
	f.reads.Add(1)
	b, _ := json.Marshal(map[string]any{"path": "Docs/a.txt", "size": 5, "blob": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("brief")))})
	return sol.ActionResult{Output: b}, nil
}
func (f *fileRunnerAPI) GetBlob(context.Context, string, sol.BlobOptions) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("brief")), nil
}

func TestPairedOwnerSelection(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	ctx := context.Background()
	me := memsol.New().AddPerson("owner")
	host := me.AddDevice("Homelab", true)
	laptop := me.Devices[0]
	other := me.AddDevice("Other", false)
	hp, lp := phonePaths(t), phonePaths(t)
	hp.Node = "homelab"
	files := &fileRunnerAPI{API: host.Client("raygent")}
	runner, _, err := New(ctx, hp, sollink.FromAPI(files, "raygent"))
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

	post := func(agent, device string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"device": device, "folder": "Docs", "op": "read", "name": "a.txt"})
		req := httptest.NewRequest("POST", "/api/drive-selection", bytes.NewReader(b))
		req.Header.Set("Sol-Self", "1")
		req.Header.Set("Sol-Agent", agent)
		req.Header.Set("Sol-Person", me.ID)
		req.Header.Set("Sol-Device", laptop.ID)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("X-Raygent-Drive", "selection")
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec
	}
	if post("automation", host.ID).Code != 403 || strings.Contains(post("", other.ID).Body.String(), "brief") || strings.Contains(post("", "").Body.String(), "brief") || files.reads.Load() != 0 {
		t.Fatal("unexpected file access")
	}
	r := post("", host.ID)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "brief") || r.Header().Get("Cache-Control") != "no-store" || files.reads.Load() != 2 {
		t.Fatal(r.Code, r.Body.String(), files.reads.Load())
	}
}
