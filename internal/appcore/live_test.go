package appcore

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type mockLiveHTTP struct {
	t        *testing.T
	requests atomic.Int32
}

func (m *mockLiveHTTP) RoundTrip(r *http.Request) (*http.Response, error) {
	m.requests.Add(1)
	if r.URL.String() != "https://api.openai.com/v1/live/sessions" || r.Header.Get("Authorization") != "Bearer fixture-runner-key" {
		m.t.Error("wrong negotiation endpoint or credential")
	}
	return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"transport":{"sdp":"v=0\r\nanswer"},"ignored":"fixture-runner-key"}`))}, nil
}

func TestLivePairedOwner(t *testing.T) {
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	ctx := t.Context()
	me := memsol.New().AddPerson("owner")
	host, phone, other := me.AddDevice("Lab", true), me.Devices[0], me.AddDevice("Other", false)
	hp, lp := phonePaths(t), phonePaths(t)
	if err := cli.SaveSettings(hp, cli.Settings{Local: true}); err != nil {
		t.Fatal(err)
	}
	if err := cli.SetupRole(hp, "main", "https://api.openai.com/v1", "example", "fixture-runner-key"); err != nil {
		t.Fatal(err)
	}
	if err := cli.SaveSettings(lp, cli.Settings{Host: host.ID, HostName: "Lab"}); err != nil {
		t.Fatal(err)
	}
	mock := &mockLiveHTTP{t: t}
	old := http.DefaultTransport
	http.DefaultTransport = mock
	defer func() { http.DefaultTransport = old }()
	runner := &hotCore{paths: hp, sol: sollink.FromAPI(managerAPI{host.Client("raygent"), phone.ID}, "raygent")}
	me.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) { remote.ServeConn(ctx, runner, conn, c) })
	api := managerAPI{phone.Client("raygent"), phone.ID}
	client, _, err := New(ctx, lp, sollink.FromAPI(api, "raygent"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const offer = "v=0\r\nm=audio 9\r\nm=application 9\r\n"
	if _, err := client.CreateLive(ctx, "", offer); err == nil {
		t.Fatal("local fallback")
	}
	if _, err := client.CreateLive(ctx, other.ID, offer); err == nil {
		t.Fatal("wrong runner")
	}
	if _, ok := remote.ExchangeLive(ctx, remote.Dialer(api, me.ID, other.ID), other.ID, offer); ok {
		t.Fatal("misdirected connection")
	}
	for _, who := range []sol.Caller{
		{Self: true, Device: phone.ID, Person: me.ID, Agent: "tool"},
		{Self: true, Device: phone.ID, Person: "another"},
		{Self: true, Device: other.ID, Person: me.ID},
	} {
		dial := func(context.Context) (net.Conn, error) {
			a, b := net.Pipe()
			go remote.ServeConn(ctx, runner, b, who)
			return a, nil
		}
		if _, ok := remote.ExchangeLive(ctx, dial, host.ID, offer); ok {
			t.Fatal("unauthorized peer")
		}
	}
	if _, ok := remote.ExchangeLive(ctx, remote.Dialer(api, me.ID, host.ID), host.ID, offer+"m=video 9\r\n"); ok || mock.requests.Load() != 0 {
		t.Fatal("charged before valid approval")
	}
	app := solapp.New(api, solapp.Config{Core: client, Settings: client})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"paid": true, "device": host.ID, "sdp": offer})
	r := httptest.NewRequest("POST", "/api/voice/live", strings.NewReader(string(body)))
	for k, v := range map[string]string{"Sol-Self": "1", "Sol-Person": me.ID, "Sol-Device": phone.ID, "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin", "X-Raygent-Settings": "access"} {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "answer") || strings.Contains(w.Body.String(), "key") {
		t.Fatalf("paired setup status %d", w.Code)
	}
	if _, err := client.CreateLive(ctx, host.ID, offer); err == nil || mock.requests.Load() != 1 {
		t.Fatal("runner did not enforce cooldown")
	}
}
