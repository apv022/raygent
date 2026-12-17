package solapp

import (
	"context"
	"encoding/json"
	"github.com/apv022/raygent/internal/fakecore"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type voiceControlSettings struct{ SettingsPanel }

func (voiceControlSettings) Settings(context.Context) (map[string]any, error) {
	return map[string]any{"host": "anchor", "host_auto": false}, nil
}
func TestAndroidVoiceControlHTTP(t *testing.T) {
	core := &voiceCore{Core: fakecore.New("phone", fakecore.Options{})}
	app := New(nil, Config{Core: core, Settings: voiceControlSettings{}})
	app.dev = "phone"
	s := httptest.NewUnstartedServer(nil)
	s.Config.Handler = app.AndroidExternalHandler(s.Listener.Addr().String(), "secret", "native-secret")
	s.Start()
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	send := func(ctx context.Context, method, route, body string, cookie, native bool, origin string) *http.Response {
		t.Helper()
		r, e := http.NewRequestWithContext(ctx, method, s.URL+androidVoicePrefix+route, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		if cookie {
			r.AddCookie(&http.Cookie{Name: UICookie, Value: "secret"})
		}
		if native {
			r.Header.Set("X-Raygent-Native-Voice", "native-secret")
		}
		r.Header.Set("Origin", origin)
		out, e := s.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	check := func(r *http.Response, code int) {
		t.Helper()
		defer r.Body.Close()
		if r.StatusCode != code {
			t.Fatalf("got %d want %d", r.StatusCode, code)
		}
	}
	check(send(ctx, "GET", "status", "", false, false, ""), 403)
	check(send(ctx, "POST", "ticket", "", true, false, s.URL), 403)
	wrong, err := http.NewRequestWithContext(ctx, "POST", s.URL+androidVoicePrefix+"ticket", nil)
	if err != nil {
		t.Fatal(err)
	}
	wrong.AddCookie(&http.Cookie{Name: UICookie, Value: "secret"})
	wrong.Header.Set("Origin", s.URL)
	wrong.Header.Set("X-Raygent-Native-Voice", "secret")
	res, err := s.Client().Do(wrong)
	if err != nil {
		t.Fatal(err)
	}
	check(res, 403)
	check(send(ctx, "POST", "ticket", "", true, true, "http://elsewhere.invalid"), 403)
	ticket := func() string {
		r := send(ctx, "POST", "ticket", "", true, true, s.URL)
		defer r.Body.Close()
		var v map[string]string
		if r.StatusCode != 200 || json.NewDecoder(r.Body).Decode(&v) != nil || v["ticket"] == "" {
			t.Fatal("ticket")
		}
		return v["ticket"]
	}
	check(send(ctx, "POST", "hold", `{"runner":"wrong","ticket":"`+ticket()+`"}`, true, true, s.URL), 409)
	open := func(c context.Context) (*http.Response, string, string) {
		body := `{"runner":"anchor","ticket":"` + ticket() + `"}`
		r := send(c, "POST", "hold", body, true, true, s.URL)
		var v map[string]string
		if r.StatusCode != 200 || json.NewDecoder(r.Body).Decode(&v) != nil || v["id"] == "" {
			r.Body.Close()
			t.Fatal("hold", r.StatusCode)
		}
		return r, v["id"], body
	}
	firstCtx, stopFirst := context.WithCancel(ctx)
	defer stopFirst()
	first, id, replay := open(firstCtx)
	defer first.Body.Close()
	check(send(ctx, "POST", "hold", replay, true, true, s.URL), 409)
	check(send(ctx, "POST", "stop", `{"id":"`+id+`"}`, true, false, s.URL), 403)
	stopFirst()
	first.Body.Close()
	for {
		r := send(ctx, "GET", "status", "", true, false, "")
		var v struct {
			Live bool `json:"control_connected"`
		}
		err := json.NewDecoder(r.Body).Decode(&v)
		r.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !v.Live {
			break
		}
		time.Sleep(time.Millisecond)
	}
	second, newID, _ := open(ctx)
	defer second.Body.Close()
	check(send(ctx, "POST", "stop", `{"id":"`+id+`"}`, true, true, s.URL), 409)
	check(send(ctx, "POST", "stop", `{"id":"`+newID+`"}`, true, true, s.URL), 204)
	if core.seen.Op != "" {
		t.Fatal("control invoked voice provider")
	}
}
