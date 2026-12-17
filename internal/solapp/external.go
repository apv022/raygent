package solapp

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/sol/sdk/go/sol"
)

// External mode: Raygent as an app Sol does not run, the same arrangement as Raychat's
// (design/DESIGN.md "Android" there). On Android Sol cannot start Raygent's binary or serve its
// UI, so the APK starts the binary itself, connected to Sol's loopback app API with the token
// from Sol's CONNECT handshake, and shows the UI in its own WebView. There is then no daemon
// bridge at /_sol/, so ExternalHandler serves the two parts of it the UI uses, for this app only:
//
//	POST /_sol/v1/actions/call   raygent.* actions, run in process as my own device
//	GET  /_sol/v1/events         the app's events stream from Sol, passed through
//
// The UI's own streams (/api/...) are served as in normal mode. Any app on the phone can reach
// loopback, so every request must carry the UI cookie, whose value (the secret) only the APK
// knows and puts in its own WebView's cookie jar, and must be addressed to the listening
// address (no DNS rebinding); a POST must come from the same origin.

// UICookie is the cookie that admits the WebView in external mode.
const UICookie = "raygent_ui"

// ExternalHandler serves the UI and the minimal bridge on addr ("127.0.0.1:port"), admitting
// only requests that carry secret in the UI cookie. Call it after Start.
func (a *App) ExternalHandler(addr, secret string) http.Handler {
	return a.externalHandler(addr, secret, nil)
}

// AndroidExternalHandler adds the opt-in native voice control handshake on a
// proven loopback listener. It does not start recording or a model request.
func (a *App) AndroidExternalHandler(addr, secret, controlSecret string) http.Handler {
	if !loopbackAddress(addr) {
		panic("Android UI must listen on loopback")
	}
	return a.externalHandler(addr, secret, newAndroidVoiceControl(a, controlSecret))
}

func (a *App) externalHandler(addr, secret string, control *androidVoiceControl) http.Handler {
	mux := http.NewServeMux()
	if control != nil {
		mux.Handle("/api/android/voice-control/", control)
	}
	mux.HandleFunc("POST /_sol/v1/actions/call", a.bridgeCall)
	mux.HandleFunc("GET /_sol/v1/events", a.bridgeEvents)
	mux.HandleFunc("/_sol/", func(w http.ResponseWriter, r *http.Request) {
		sol.WriteError(w, sol.Errorf("not_found", "not available in Raygent for Android"))
	})
	mux.Handle("/", a.handler) // the UI and its streams; /_sol/actions/ is shadowed above, so actions are reachable only through the bridge
	origin := "http://" + addr
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(UICookie)
		if r.Host != addr || err != nil || secret == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(secret)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") != origin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		for k := range r.Header {
			if strings.HasPrefix(strings.ToLower(k), "sol-") {
				r.Header.Del(k)
			}
		}
		// The cookie is the sign-in: whoever holds it is my own WebView, so it is me.
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("Sol-Person", a.me)
		r.Header.Set("Sol-Device", a.dev)
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; img-src 'self' data:; object-src 'none'; media-src 'self' blob:; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

// bridgeCall runs one of this app's actions in process, as the person's own device, exactly as
// the daemon would call it.
func (a *App) bridgeCall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string          `json:"action"`
		Args   json.RawMessage `json:"args"`
		Person string          `json:"person"`
		DryRun bool            `json:"dry_run"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		sol.WriteError(w, sol.Errorf("bad_request", "bad request body"))
		return
	}
	if !strings.HasPrefix(in.Action, raygent.AppID+".") || (in.Person != "" && in.Person != a.me) {
		sol.WriteError(w, sol.Errorf("not_implemented", "Raygent for Android runs only its own actions"))
		return
	}
	if len(in.Args) == 0 {
		in.Args = json.RawMessage("{}")
	}
	req := httptest.NewRequestWithContext(r.Context(), http.MethodPost, "/_sol/actions/"+in.Action, bytes.NewReader(in.Args))
	req.Header.Set("Sol-Person", a.me)
	req.Header.Set("Sol-Device", a.dev)
	req.Header.Set("Sol-Self", "1")
	if in.DryRun {
		req.Header.Set("Sol-Dry-Run", "1")
	}
	a.handler.ServeHTTP(w, req)
}

// bridgeEvents passes the app's events stream through (themes, mostly), with a heartbeat so the
// WebView notices a dead connection. EventSource resends Last-Event-ID on reconnect.
func (a *App) bridgeEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		sol.WriteError(w, sol.Errorf("internal", "no streaming"))
		return
	}
	var ev <-chan sol.Event
	if a.api != nil {
		var err error
		if ev, err = a.api.Events(r.Context(), sol.EventOptions{ThemeOnly: r.URL.Query().Get("theme") == "1", People: r.URL.Query().Get("theme") != "1", LastEventID: r.Header.Get("Last-Event-ID")}); err != nil {
			sol.WriteError(w, err)
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": raygent\n\n")
	fl.Flush()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case e, open := <-ev: // a nil channel (no API) blocks forever: heartbeat only
			if !open || e.Type == sol.EventError {
				return
			}
			if sol.EncodeEvent(w, e) != nil {
				return
			}
		case <-tick.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
		fl.Flush()
	}
}
