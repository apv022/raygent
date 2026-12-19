package solapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/desktop"
)

// The desktop assistant page (ui/assist.html) asks this computer's own desktop portal for a capture
// of a window the person picks, then reads its text here. The capture lives in this request only:
// it is returned to the page that asked and not stored, logged or sent anywhere else. The person
// then decides whether the text goes into a Chat message. See docs/DESKTOP-ASSISTANT.md.

type desktopShare struct {
	mu      sync.Mutex
	busy    bool
	portal  *desktop.Portal
	reader  desktop.TextReader
	enabled func() bool
}

func newDesktopShare() *desktopShare {
	return &desktopShare{
		portal: &desktop.Portal{TempDirs: desktop.DefaultTempDirs()},
		reader: desktop.Tesseract{},
		// Only a Linux desktop session with a session bus can show the portal's picker.
		enabled: func() bool {
			return runtime.GOOS == "linux" && (os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" || os.Getenv("XDG_RUNTIME_DIR") != "")
		},
	}
}

func (a *App) desktopShareState() *desktopShare {
	a.desktopOnce.Do(func() {
		if a.desktop == nil {
			a.desktop = newDesktopShare()
		}
	})
	return a.desktop
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// GET /api/desktop/status: what this computer's desktop offers. Never captures.
func (a *App) desktopStatus(w http.ResponseWriter, r *http.Request) {
	d := a.desktopShareState()
	out := map[string]any{"node": a.node(), "control": "off", "control_note": "Clicking and typing are not available: designed, not built."}
	if !d.enabled() {
		out["available"] = false
		out["reason"] = "This Raygent is not running in a Linux desktop session."
		writeJSON(w, 200, out)
		return
	}
	ifs, err := d.portal.Interfaces(r.Context())
	if err != nil || ifs["Screenshot"] == 0 {
		out["available"] = false
		out["reason"] = "This desktop has no xdg-desktop-portal Screenshot interface."
		writeJSON(w, 200, out)
		return
	}
	out["available"] = true
	out["portal"] = ifs
	if t, ok := d.reader.(desktop.Tesseract); ok && !t.Available() {
		out["reader"] = ""
		out["reader_note"] = "Text reading needs tesseract-ocr on this computer."
	} else {
		out["reader"] = d.reader.Name()
	}
	writeJSON(w, 200, out)
}

// POST /api/desktop/share: one explicit capture through the portal's own picker.
func (a *App) desktopCapture(w http.ResponseWriter, r *http.Request) {
	d := a.desktopShareState()
	if !d.enabled() {
		writeJSON(w, 409, map[string]string{"error": "This Raygent is not running in a Linux desktop session."})
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1024))
	d.mu.Lock()
	if d.busy {
		d.mu.Unlock()
		writeJSON(w, 409, map[string]string{"error": "A capture is already waiting for the desktop's dialog."})
		return
	}
	d.busy = true
	d.mu.Unlock()
	defer func() { d.mu.Lock(); d.busy = false; d.mu.Unlock() }()

	// The page's Cancel aborts the request; the portal request is then closed too.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	c, err := d.portal.Screenshot(ctx, true)
	if err != nil {
		code, msg := 502, "The desktop portal did not return a capture."
		switch {
		case errors.Is(err, desktop.ErrCanceled):
			code, msg = 409, "Canceled in the desktop's dialog. Nothing was captured."
		case errors.Is(err, desktop.ErrDenied):
			code, msg = 403, "The desktop refused the capture."
		case errors.Is(err, desktop.ErrNoPortal):
			code, msg = 503, "No desktop portal answered on this computer."
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			code, msg = 408, "Stopped waiting for the desktop's dialog. Nothing was captured."
		}
		writeJSON(w, code, map[string]string{"error": msg})
		return
	}
	preview, pw, ph, err := desktop.Preview(c.Image, 1200)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "The capture could not be shown."})
		return
	}
	text, readErr := d.reader.Read(ctx, c.Image)
	c.Image = nil // the full capture is not kept past this point
	out := map[string]any{
		"preview":     "data:image/png;base64," + base64.StdEncoding.EncodeToString(preview),
		"width":       c.Width,
		"height":      c.Height,
		"preview_w":   pw,
		"preview_h":   ph,
		"text":        text,
		"reader":      d.reader.Name(),
		"captured_on": a.node(),
		"removed":     c.Removed,
		"kept_at":     c.KeptAt,
	}
	if readErr != nil {
		out["reader_error"] = readErr.Error()
	}
	writeJSON(w, 200, out)
}

func (a *App) node() string {
	if h, err := os.Hostname(); err == nil {
		return h
	}
	return "this computer"
}
