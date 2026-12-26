package solapp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/fakecore"
)

type liveCore struct {
	*fakecore.Core
	calls int
}

func (c *liveCore) CreateLive(context.Context, string, string) (string, error) {
	c.calls++
	return "answer", nil
}
func TestLiveOwner(t *testing.T) {
	c := &liveCore{Core: fakecore.New("fixture", fakecore.Options{})}
	app := New(nil, Config{Core: c})
	app.me, app.dev = "owner", "desktop"
	const offer = `{"paid":true,"sdp":"v=0\r\nm=audio 9\r\nm=application 9\r\n"}`
	request := func(body, name, value string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/voice/live", strings.NewReader(body))
		for k, v := range map[string]string{"Sol-Self": "1", "Sol-Person": "owner", "Sol-Device": "desktop", "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin", "X-Raygent-Settings": "access"} {
			r.Header.Set(k, v)
		}
		if name != "" {
			r.Header.Set(name, value)
		}
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for k, v := range map[string]string{"Sol-Self": "0", "Sol-Agent": "helper", "Sol-Device": "other", "Sol-Person": "other", "Sec-Fetch-Site": "cross-site", "X-Raygent-Settings": ""} {
		request(offer, k, v, 403)
	}
	request(strings.Replace(offer, "true", "false", 1), "", "", 400)
	request(strings.Replace(offer, "m=audio", "m=video 9\\r\\nm=audio", 1), "", "", 400)
	request(strings.Replace(offer, "{", `{"model":"other",`, 1), "", "", 400)
	request(offer, "", "", 200)
	request(offer, "", "", 429)
	if c.calls != 1 {
		t.Fatal(c.calls)
	}
}
