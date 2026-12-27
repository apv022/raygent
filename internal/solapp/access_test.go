package solapp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	raygent "github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type levelCore struct {
	*fakecore.Core
	mode string
	id   core.SessionID
}

func (c *levelCore) Access(_ context.Context, id core.SessionID) (core.AccessState, error) {
	return core.AccessState{Session: id, Node: "laptop", Mode: core.AccessMode(c.mode)}, nil
}
func (c *levelCore) SetAccess(ctx context.Context, id core.SessionID, set core.AccessChange) (core.AccessState, error) {
	if _, err := core.ParseAccess(string(set.Access)); err != nil {
		return core.AccessState{}, err
	}
	c.mode, c.id = string(set.Access), id
	return c.Access(ctx, id)
}

// Only this device's owner UI can change location or level: not a Sol agent, not a cross-site form,
// not another person or device.
func TestAccessEndpoint(t *testing.T) {
	n := memsol.New()
	p := n.AddPerson("Alice")
	lc := &levelCore{Core: fakecore.New("laptop", fakecore.Options{}), mode: "ask"}
	app := New(p.Devices[0].Client(raygent.AppID), Config{Core: lc})
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()
	e := &env{app: app, p: p, srv: srv}
	owner := map[string]string{"Sol-Self": "1", "Sol-Person": p.ID, "Sol-Device": p.Devices[0].ID,
		"Sec-Fetch-Site": "same-origin", "Content-Type": "application/json", "X-Raygent-Settings": "access"}
	if code, body := e.do(t, "GET", "/api/access", "", owner); code != 200 || !strings.Contains(body, `"mode":"ask"`) {
		t.Fatal(code, body)
	}
	for name, change := range map[string]func(map[string]string){
		"agent":      func(h map[string]string) { h["Sol-Agent"] = "helper" },
		"cross-site": func(h map[string]string) { h["Sec-Fetch-Site"] = "cross-site" },
		"no header":  func(h map[string]string) { delete(h, "X-Raygent-Settings") },
		"other dev":  func(h map[string]string) { h["Sol-Device"] = "phone-2" },
		"form":       func(h map[string]string) { h["Content-Type"] = "text/plain" },
	} {
		h := map[string]string{}
		for k, v := range owner {
			h[k] = v
		}
		change(h)
		if code, _ := e.do(t, "POST", "/api/access?session=task", `{"access":"full","revision":"fixture"}`, h); code != 403 || lc.mode != "ask" {
			t.Fatal(name, code)
		}
		if code, _ := e.do(t, "POST", "/api/access", `{"access":"full"}`, h); code != 403 || lc.mode != "ask" {
			t.Fatalf("%s: %d, mode %s", name, code, lc.mode)
		}
	}
	if code, _ := e.do(t, "POST", "/api/access", `{"mode":"full","revision":"fixture"}`, owner); code != 400 {
		t.Fatal(code)
	}
	if code, _ := e.do(t, "POST", "/api/access?session=chat-1", `{"access":"full"}`, owner); code != 409 || lc.mode != "ask" {
		t.Fatal("changed without the state it was shown", code)
	}
	if code, body := e.do(t, "POST", "/api/access?session=chat-1", `{"access":"full","location":"host","revision":"fixture"}`, owner); code != 200 || lc.id != "chat-1" || lc.mode != "full" || !strings.Contains(body, `"mode":"full"`) {
		t.Fatal(code, body)
	}
}
