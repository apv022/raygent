package solapp

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/desktop"
	"github.com/apv022/raygent/internal/fakecore"
)

// A gdbus stand-in for the HTTP tests (internal/desktop tests the protocol in detail).
const desktopFakeGDBus = `#!/bin/sh
d="$FAKE_DIR"
case "$1" in
introspect) printf 'interface org.freedesktop.portal.Screenshot {\n readonly u version = 2;\n};\n' ;;
monitor) echo "Monitoring"; while [ ! -f "$d/resp" ]; do sleep 0.02; done; cat "$d/resp"; exec sleep 30 ;;
call)
  for a in "$@"; do last="$a"; done
  tok=$(echo "$last" | sed -n "s/.*'handle_token': <'\([a-z0-9]*\)'>.*/\1/p")
  h="/org/freedesktop/portal/desktop/request/1_9/$tok"
  echo "(objectpath '$h',)"
  if [ "$FAKE_MODE" = cancel ]; then echo "$h: org.freedesktop.portal.Request.Response (uint32 1, @a{sv} {})" > "$d/resp.tmp"
  else echo "$h: org.freedesktop.portal.Request.Response (uint32 0, {'uri': <'file://$d/tmp/shot.png'>})" > "$d/resp.tmp"; fi
  mv "$d/resp.tmp" "$d/resp" ;;
esac
`

type fixedReader struct{ text string }

func (f fixedReader) Name() string                                 { return "fixture reader" }
func (f fixedReader) Read(context.Context, []byte) (string, error) { return f.text, nil }

func desktopApp(t *testing.T, mode string, enabled bool) (*App, string) {
	d := t.TempDir()
	bin := filepath.Join(d, "gdbus")
	if err := os.WriteFile(bin, []byte(desktopFakeGDBus), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(d, "tmp"), 0o700)
	img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	img.Set(1, 1, color.NRGBA{255, 0, 0, 255})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	_ = os.WriteFile(filepath.Join(d, "tmp", "shot.png"), b.Bytes(), 0o600)
	a := New(nil, Config{Core: fakecore.New("laptop", fakecore.Options{})})
	a.desktop = &desktopShare{
		portal:  &desktop.Portal{GDBus: bin, Env: append(os.Environ(), "FAKE_DIR="+d, "FAKE_MODE="+mode), TempDirs: []string{filepath.Join(d, "tmp")}},
		reader:  fixedReader{"Hello from the fixture window"},
		enabled: func() bool { return enabled },
	}
	return a, d
}

func desktopDo(a *App, method, path string, self bool) (int, map[string]any) {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	if self {
		r.Header.Set("Sol-Self", "1")
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestDesktopShare(t *testing.T) {
	a, d := desktopApp(t, "ok", true)
	if code, _ := desktopDo(a, "POST", "/api/desktop/share", false); code == http.StatusOK {
		t.Fatal("a peer without Sol-Self could capture")
	}
	code, st := desktopDo(a, "GET", "/api/desktop/status", true)
	if code != 200 || st["available"] != true || st["control"] != "off" {
		t.Fatalf("status %d %v", code, st)
	}
	code, out := desktopDo(a, "POST", "/api/desktop/share", true)
	if code != 200 || out["text"] != "Hello from the fixture window" || out["reader"] != "fixture reader" || out["removed"] != true {
		t.Fatalf("share %d %v", code, out)
	}
	if !strings.HasPrefix(out["preview"].(string), "data:image/png;base64,") || out["width"].(float64) != 40 {
		t.Fatalf("preview %v", out)
	}
	if _, err := os.Stat(filepath.Join(d, "tmp", "shot.png")); !os.IsNotExist(err) {
		t.Fatal("portal temp file kept")
	}
}

func TestDesktopShareCanceledAndUnavailable(t *testing.T) {
	a, _ := desktopApp(t, "cancel", true)
	if code, out := desktopDo(a, "POST", "/api/desktop/share", true); code != 409 || !strings.Contains(out["error"].(string), "Nothing was captured") {
		t.Fatalf("cancel %d %v", code, out)
	}
	off, _ := desktopApp(t, "ok", false)
	if code, st := desktopDo(off, "GET", "/api/desktop/status", true); code != 200 || st["available"] != false {
		t.Fatalf("status off %v", st)
	}
	if code, _ := desktopDo(off, "POST", "/api/desktop/share", true); code != 409 {
		t.Fatalf("share off %d", code)
	}
	busy, _ := desktopApp(t, "ok", true)
	busy.desktop.busy = true
	if code, out := desktopDo(busy, "POST", "/api/desktop/share", true); code != 409 || !strings.Contains(out["error"].(string), "already") {
		t.Fatalf("busy %d %v", code, out)
	}
}
