package desktop

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeGDBus emulates the three gdbus subcommands the portal client uses. The monitor waits for the
// call to write the response line, as the real portal emits Response after the call returns.
const fakeGDBus = `#!/bin/sh
d="$FAKE_DIR"
case "$1" in
introspect)
  cat "$d/introspect" 2>/dev/null || exit 1 ;;
monitor)
  echo "Monitoring signals from all objects owned by org.freedesktop.portal.Desktop"
  while [ ! -f "$d/resp" ]; do sleep 0.02; done
  cat "$d/resp"
  exec sleep 30 ;;
call)
  for a in "$@"; do last="$a"; done
  case "$*" in
  *Request.Close*) echo "$*" > "$d/closed"; echo "()"; exit 0 ;;
  esac
  echo "$last" > "$d/opts"
  tok=$(echo "$last" | sed -n "s/.*'handle_token': <'\([a-z0-9]*\)'>.*/\1/p")
  h="/org/freedesktop/portal/desktop/request/1_42/$tok"
  echo "(objectpath '$h',)"
  case "$FAKE_MODE" in
  ok) printf '%s\n%s\n' "/org/freedesktop/portal/desktop/request/1_42/other: org.freedesktop.portal.Request.Response (uint32 0, {'uri': <'file:///etc/passwd'>})" "$h: org.freedesktop.portal.Request.Response (uint32 0, {'uri': <'file://$d/tmp/Screenshot%20one.png'>})" > "$d/resp.tmp" ;;
  kept) echo "$h: org.freedesktop.portal.Request.Response (uint32 0, {'uri': <'file://$d/pictures/shot.png'>})" > "$d/resp.tmp" ;;
  cancel) echo "$h: org.freedesktop.portal.Request.Response (uint32 1, @a{sv} {})" > "$d/resp.tmp" ;;
  deny) echo "$h: org.freedesktop.portal.Request.Response (uint32 2, @a{sv} {})" > "$d/resp.tmp" ;;
  hang) exit 0 ;;
  esac
  mv "$d/resp.tmp" "$d/resp" ;;
esac
`

func pngBytes(t *testing.T, w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func fake(t *testing.T, mode string) (*Portal, string) {
	d := t.TempDir()
	bin := filepath.Join(d, "gdbus")
	if err := os.WriteFile(bin, []byte(fakeGDBus), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"tmp", "pictures"} {
		if err := os.MkdirAll(filepath.Join(d, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return &Portal{GDBus: bin, Env: append(os.Environ(), "FAKE_DIR="+d, "FAKE_MODE="+mode), TempDirs: []string{filepath.Join(d, "tmp")}}, d
}

func TestScreenshotPicksOnlyItsOwnResponseAndDeletesTempFile(t *testing.T) {
	p, d := fake(t, "ok")
	shot := filepath.Join(d, "tmp", "Screenshot one.png")
	if err := os.WriteFile(shot, pngBytes(t, 64, 40), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := p.Screenshot(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if c.Width != 64 || c.Height != 40 || c.MIME != "image/png" || !c.Removed || c.KeptAt != "" {
		t.Fatalf("capture %+v", c)
	}
	if _, err := os.Stat(shot); !os.IsNotExist(err) {
		t.Fatal("temporary capture left on disk")
	}
	opts, _ := os.ReadFile(filepath.Join(d, "opts"))
	if !strings.Contains(string(opts), "'interactive': <true>") || !strings.Contains(string(opts), "'handle_token': <'raygent") {
		t.Fatalf("request options %s", opts)
	}
}

func TestScreenshotLeavesFilesOutsideTempDirs(t *testing.T) {
	p, d := fake(t, "kept")
	shot := filepath.Join(d, "pictures", "shot.png")
	if err := os.WriteFile(shot, pngBytes(t, 8, 8), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := p.Screenshot(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if c.Removed || c.KeptAt != shot {
		t.Fatalf("capture %+v", c)
	}
	if _, err := os.Stat(shot); err != nil {
		t.Fatal("a file outside temp dirs was touched")
	}
}

func TestScreenshotCancelDenyAndAbort(t *testing.T) {
	for mode, want := range map[string]error{"cancel": ErrCanceled, "deny": ErrDenied} {
		p, _ := fake(t, mode)
		if _, err := p.Screenshot(t.Context(), true); !errors.Is(err, want) {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	p, d := fake(t, "hang")
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := p.Screenshot(ctx, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("abort: %v", err)
	}
	closed, err := os.ReadFile(filepath.Join(d, "closed"))
	if err != nil || !strings.Contains(string(closed), "/org/freedesktop/portal/desktop/request/1_42/raygent") {
		t.Fatalf("portal request not closed on abort: %q %v", closed, err)
	}
	none := &Portal{GDBus: filepath.Join(t.TempDir(), "missing")}
	if _, err := none.Screenshot(t.Context(), true); !errors.Is(err, ErrNoPortal) {
		t.Fatalf("missing gdbus: %v", err)
	}
}

func TestParsers(t *testing.T) {
	h, ok := ParseHandle("(objectpath '/org/freedesktop/portal/desktop/request/1_7/raygentab12',)\n")
	if !ok || h != "/org/freedesktop/portal/desktop/request/1_7/raygentab12" {
		t.Fatal(h)
	}
	for _, bad := range []string{"", "(objectpath '/tmp/x',)", "(objectpath '/org/freedesktop/portal/desktop/request/1_7/a b',)"} {
		if _, ok := ParseHandle(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	line := h + `: org.freedesktop.portal.Request.Response (uint32 0, {'uri': <'file:///tmp/it\'s%20a.png'>})`
	code, uri, mine := ParseResponse(line, h)
	if !mine || code != 0 || uri != "file:///tmp/it's%20a.png" {
		t.Fatal(code, uri, mine)
	}
	if _, _, mine := ParseResponse(line, h+"x"); mine {
		t.Fatal("matched another request")
	}
	if _, _, mine := ParseResponse("/org/freedesktop/portal/desktop: org.freedesktop.portal.Settings.SettingChanged ('a', 'b', <1>)", h); mine {
		t.Fatal("matched another signal")
	}
	ifs := ParseInterfaces(`node /org/freedesktop/portal/desktop {
  interface org.freedesktop.portal.Screenshot {
    properties:
      readonly u version = 2;
  };
  interface org.freedesktop.portal.RemoteDesktop {
    properties:
      readonly u AvailableDeviceTypes = 7;
      readonly u version = 2;
  };
};`)
	if ifs["Screenshot"] != 2 || ifs["RemoteDesktop"] != 2 || len(ifs) != 2 {
		t.Fatal(ifs)
	}
}

func TestReadRejectsNonFileAndLinks(t *testing.T) {
	d := t.TempDir()
	p := &Portal{TempDirs: []string{d}}
	for _, u := range []string{"https://x/y.png", "file://host/tmp/a.png", "file:relative.png", "file://" + d + "/missing.png"} {
		if _, err := p.read(u); !errors.Is(err, ErrBadResponse) {
			t.Fatalf("%s: %v", u, err)
		}
	}
	target := filepath.Join(d, "real.png")
	_ = os.WriteFile(target, pngBytes(t, 4, 4), 0o600)
	link := filepath.Join(d, "link.png")
	_ = os.Symlink(target, link)
	if _, err := p.read("file://" + link); !errors.Is(err, ErrBadResponse) {
		t.Fatal("followed a symlink")
	}
	notImage := filepath.Join(d, "text.png")
	_ = os.WriteFile(notImage, []byte("hello"), 0o600)
	if _, err := p.read("file://" + notImage); !errors.Is(err, ErrBadResponse) {
		t.Fatal("accepted a non-image")
	}
	if p.temporary(filepath.Join(d, "..", "escape.png")) || !p.temporary(filepath.Join(d, "a", "b.png")) {
		t.Fatal("temp dir containment")
	}
}

func TestCleanTextAndPreview(t *testing.T) {
	got := CleanText("  Hello\tworld \x07\n\n\n\nSecond   line\r\n")
	if got != "Hello world\n\nSecond line" {
		t.Fatalf("%q", got)
	}
	if n := len(CleanText(strings.Repeat("é", MaxText))); n > MaxText {
		t.Fatal(n)
	}
	img, w, h, err := Preview(pngBytes(t, 3000, 1000), 1200)
	if err != nil || w != 1200 || h != 400 {
		t.Fatal(w, h, err)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(img)); err != nil || cfg.Width != 1200 {
		t.Fatal(err)
	}
}

func TestControlGate(t *testing.T) {
	now := time.Now()
	tgt := Target{App: "Fixture", Window: "Hello", Stream: 41, Width: 800, Height: 600, Fingerprint: 9}
	plan := Plan{Target: tgt, Action: Action{Kind: "click", X: 10, Y: 20}, Expires: now.Add(time.Minute)}
	if plan.Describe() != `Click at (10, 20) in "Hello" (Fixture)` {
		t.Fatal(plan.Describe())
	}
	var g Gate
	if err := g.Check(plan, true, now, tgt); !errors.Is(err, ErrControlOff) {
		t.Fatal("off by default", err)
	}
	g.Enabled = true
	if err := g.Check(plan, true, now, tgt); !errors.Is(err, ErrNoGrant) {
		t.Fatal(err)
	}
	g.Granted = &tgt
	cases := []struct {
		name      string
		p         Plan
		confirmed bool
		at        time.Time
		cur       Target
		want      error
	}{
		{"unconfirmed", plan, false, now, tgt, ErrNotConfirmed},
		{"expired", plan, true, now.Add(2 * time.Minute), tgt, ErrExpired},
		{"resized", plan, true, now, Target{Stream: 41, Width: 801, Height: 600, Fingerprint: 9}, ErrTargetChanged},
		{"content changed", plan, true, now, Target{Stream: 41, Width: 800, Height: 600, Fingerprint: 10}, ErrTargetChanged},
		{"other window", plan, true, now, Target{Stream: 42, Width: 800, Height: 600, Fingerprint: 9}, ErrTargetChanged},
		{"outside", Plan{Target: tgt, Action: Action{Kind: "click", X: 800, Y: 1}, Expires: plan.Expires}, true, now, tgt, ErrBadAction},
		{"empty type", Plan{Target: tgt, Action: Action{Kind: "type"}, Expires: plan.Expires}, true, now, tgt, ErrBadAction},
		{"ok", plan, true, now, tgt, nil},
	}
	for _, c := range cases {
		if err := g.Check(c.p, c.confirmed, c.at, c.cur); !errors.Is(err, c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	if err := g.Act(plan, true, now, tgt); !errors.Is(err, ErrNotImplemented) {
		t.Fatal("control must not be shipped", err)
	}
	g.Cancel()
	if err := g.Check(plan, true, now, tgt); !errors.Is(err, ErrNoGrant) {
		t.Fatal("cancel revokes the grant", err)
	}
}

// TestLivePortalScreenshot runs against a real desktop session (docs/DESKTOP-ASSISTANT.md has the
// disposable headless KDE recipe). Non-interactive so it can run unattended in that disposable
// session only; the product always asks for the interactive portal picker.
func TestLivePortalScreenshot(t *testing.T) {
	want := os.Getenv("RAYGENT_DESKTOP_LIVE")
	if want == "" {
		t.Skip("set RAYGENT_DESKTOP_LIVE=<text shown by the synthetic window> inside a disposable desktop session")
	}
	p := &Portal{TempDirs: DefaultTempDirs()}
	ifs, err := p.Interfaces(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("portal interfaces: %v", ifs)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	c, err := p.Screenshot(ctx, os.Getenv("RAYGENT_DESKTOP_INTERACTIVE") == "1")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %dx%d %s removed=%v kept=%q", c.Width, c.Height, c.MIME, c.Removed, c.KeptAt)
	if out := os.Getenv("RAYGENT_DESKTOP_SAVE"); out != "" {
		_ = os.WriteFile(out, c.Image, 0o600)
	}
	text, err := (Tesseract{}).Read(ctx, c.Image)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("text: %q", text)
	if !strings.Contains(text, want) {
		t.Fatalf("synthetic window text %q not read", want)
	}
}
