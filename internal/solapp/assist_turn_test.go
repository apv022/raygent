package solapp

import (
	"context"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// TestAssistTurnWithJava runs the Android assistant panel's production turn code (AssistTurn,
// AssistLink and the voice lane's PhoneLink, compiled by android/test.sh) against the real
// authenticated handler: settings read through the bridge, ticket, hold, one WAV turn on the
// paired runner and the local speech fixture, playback, status and stop. Audio is synthetic.
func TestAssistTurnWithJava(t *testing.T) {
	classes := os.Getenv("RAYGENT_PHONE_CLASSES")
	if classes == "" {
		t.Skip("run android/test.sh to compile the native Java client")
	}
	p := &fixturePhone{t: t, spoken: []string{}, reply: strings.Repeat("One sentence in our example. ", 55), Core: fakecore.New("phone", fakecore.Options{})}
	owner := memsol.New().AddPerson("owner")
	phone := owner.AddDevice("phone", false)
	owner.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { remote.ServeConn(t.Context(), p, conn, caller) })
	p.paired = remote.NewClient(remote.Dialer(phone.Client("raygent"), owner.ID, owner.Devices[0].ID), "anchor")
	a := New(nil, Config{Core: p, Settings: voiceControlSettings{}})
	a.dev = "phone"
	s := httptest.NewUnstartedServer(nil)
	s.Config.Handler = a.AndroidExternalHandler(s.Listener.Addr().String(), "fixture", "native-fixture")
	s.Start()
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("RAYGENT_TEST_JAVA"), "-Dsun.net.http.allowRestrictedHeaders=true", "-cp", classes, "app.raygent.AssistTurnTest", s.URL)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "AssistTurnTest live ok") {
		t.Fatalf("%v %s", err, out)
	}
	t.Log(string(out))
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.keys) != 1 || len(p.spoken) < 2 || strings.Count(strings.Join(p.spoken, " "), "One sentence") != 55 {
		t.Fatalf("prompts %d playback %d", len(p.keys), len(p.spoken))
	}
}
