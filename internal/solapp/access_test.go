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
}

func (c *levelCore) ChatAccess(context.Context) (core.AccessState, error) {
	return core.AccessState{Node: "laptop", Mode: core.AccessMode(c.mode)}, nil
}
func (c *levelCore) SetChatAccess(ctx context.Context, m string) (core.AccessState, error) {
	c.mode = m
	return c.ChatAccess(ctx)
}

// Only this device's owner UI can change the level: not a Sol agent, not a cross-site form,
// not another person or device.
func TestChatAccessEndpoint(t *testing.T) {
	n := memsol.New()
	p := n.AddPerson("Alice")
	lc := &levelCore{Core: fakecore.New("laptop", fakecore.Options{}), mode: "changes"}
	app := New(p.Devices[0].Client(raygent.AppID), Config{Core: lc})
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()
	e := &env{app: app, p: p, srv: srv}
	owner := map[string]string{"Sol-Self": "1", "Sol-Person": p.ID, "Sol-Device": p.Devices[0].ID,
		"Sec-Fetch-Site": "same-origin", "Content-Type": "application/json", "X-Raygent-Settings": "access"}
	if code, body := e.do(t, "GET", "/api/chat-access", "", owner); code != 200 || !strings.Contains(body, `"mode":"changes"`) {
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
		if code, _ := e.do(t, "POST", "/api/chat-access?project=task", `{"mode":"full","revision":"fixture"}`, h); code != 403 || lc.mode != "changes" {
			t.Fatal(name, code)
		}
		if code, _ := e.do(t, "POST", "/api/chat-access", `{"mode":"full"}`, h); code != 403 || lc.mode != "changes" {
			t.Fatalf("%s: %d, mode %s", name, code, lc.mode)
		}
	}
	if code, _ := e.do(t, "POST", "/api/chat-access", `{"mode":"root"}`, owner); code != 400 {
		t.Fatal(code)
	}
	if code, body := e.do(t, "POST", "/api/chat-access", `{"mode":"full","revision":"fixture"}`, owner); code != 200 || lc.mode != "full" || !strings.Contains(body, `"mode":"full"`) {
		t.Fatal(code, body)
	}
}
