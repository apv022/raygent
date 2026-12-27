package appcore

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestSharedTerminalAndAppHistory(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	t.Setenv("RAYGENT_CLIENT_ONLY", "")
	p := phonePaths(t)
	p.Node = "terminal-test"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("terminal did not use the live app's configured model")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"live app provider reply"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	if err := cli.SetupRole(p, config.RoleMain, provider.URL+"/v1", "fixture", "synthetic"); err != nil {
		t.Fatal(err)
	}
	me := memsol.New().AddPerson("owner")
	dev := me.Devices[0]
	api := dev.Client("raygent")
	c, st, err := New(ctx, p, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	app := solapp.New(api, solapp.Config{Core: c, Settings: c, Status: st})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	term := remote.NewClient(func(_ context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go remote.ServeLocalConn(ctx, c, b)
		return a, nil
	}, "terminal-test")
	if _, err := term.Start(ctx, core.NewSession{Mode: core.ModeCoder, Origin: core.OriginClient, Project: "/", Prompt: "refuse root", Location: core.InPodman}); err == nil ||
		!strings.Contains(err.Error(), "choose one existing project") {
		t.Fatal("terminal project validation did not preserve the app's mount policy", err)
	}
	s, err := term.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "terminal live fixture"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := term.Wait(ctx, s.ID)
	if err != nil || reply != "live app provider reply" {
		t.Fatal(reply, err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/_sol/actions/raygent.sessions", strings.NewReader("{}"))
	r.Header.Set("Sol-Self", "1")
	r.Header.Set("Sol-Person", me.ID)
	r.Header.Set("Sol-Device", dev.ID)
	app.Handler().ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), string(s.ID)) {
		t.Fatal("terminal-created chat did not show up in the web app", w.Code, w.Body.String())
	}
}
