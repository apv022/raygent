// Package desktop is Raygent's narrow Linux desktop integration: it asks the desktop's own
// xdg-desktop-portal to capture a window or screen the person picks in the portal's dialog, reads
// the capture into memory for one request, and reads its text locally. It never captures without
// an explicit request from the person, never runs in the background, and never controls input
// (see control.go and docs/DESKTOP-ASSISTANT.md).
//
// D-Bus is reached through gdbus (GLib's CLI, present wherever xdg-desktop-portal is), so Raygent
// keeps its stdlib-only rule: one `gdbus monitor` process watches the portal's Request.Response
// signals and one `gdbus call` makes the request.
package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // portal captures are PNG on KDE and GNOME; JPEG is accepted too
	_ "image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	portalDest = "org.freedesktop.portal.Desktop"
	portalPath = "/org/freedesktop/portal/desktop"
	// MaxImage bounds the capture read into memory.
	MaxImage = 32 << 20
)

// Portal talks to xdg-desktop-portal on the session bus.
type Portal struct {
	// GDBus is the gdbus executable ("gdbus" from PATH when empty).
	GDBus string
	// Env is the environment for gdbus; nil means this process's environment.
	Env []string
	// TempDirs are where a capture file may be deleted after reading. Portals write captures to
	// a temporary location; anything elsewhere (e.g. ~/Pictures) is left where it is.
	TempDirs []string
}

func (p *Portal) gdbus() string {
	if p.GDBus != "" {
		return p.GDBus
	}
	return "gdbus"
}

func (p *Portal) cmd(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, p.gdbus(), args...)
	if p.Env != nil {
		c.Env = p.Env
	}
	return c
}

// Interfaces reports the portal interfaces and versions the desktop offers, e.g.
// {"Screenshot": 2, "ScreenCast": 5, "RemoteDesktop": 2}.
func (p *Portal) Interfaces(ctx context.Context) (map[string]int, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := p.cmd(ctx, "introspect", "--session", "--dest", portalDest, "--object-path", portalPath, "--only-properties").Output()
	if err != nil {
		return nil, fmt.Errorf("no desktop portal on the session bus: %w", err)
	}
	return ParseInterfaces(string(out)), nil
}

var (
	ifaceRe   = regexp.MustCompile(`interface org\.freedesktop\.portal\.([A-Za-z]+) \{`)
	versionRe = regexp.MustCompile(`readonly u version = (\d+);`)
)

// ParseInterfaces reads `gdbus introspect --only-properties` output.
func ParseInterfaces(s string) map[string]int {
	out := map[string]int{}
	cur := ""
	for _, line := range strings.Split(s, "\n") {
		if m := ifaceRe.FindStringSubmatch(line); m != nil {
			cur = m[1]
			out[cur] = 0
			continue
		}
		if m := versionRe.FindStringSubmatch(line); m != nil && cur != "" {
			out[cur], _ = strconv.Atoi(m[1])
		}
	}
	return out
}

// Capture is one picked window or screen, held in memory for a single request.
type Capture struct {
	Image         []byte
	MIME          string
	Width, Height int
	// Removed is true when the portal's temporary file was deleted after reading; otherwise
	// KeptAt names where the portal saved it (Raygent never moves or deletes files elsewhere).
	Removed bool
	KeptAt  string
	At      time.Time
}

// Errors the surface explains to the person.
var (
	ErrCanceled    = errors.New("the capture was canceled in the desktop's dialog")
	ErrDenied      = errors.New("the desktop refused the capture")
	ErrNoPortal    = errors.New("no xdg-desktop-portal Screenshot interface on this desktop session")
	ErrBadResponse = errors.New("the desktop portal returned no usable image")
)

// Screenshot asks the portal for a capture. interactive=true makes the portal show its own picker
// (window, region or screen); Raygent cannot choose a window or capture silently.
func (p *Portal) Screenshot(ctx context.Context, interactive bool) (*Capture, error) {
	token := "raygent" + randHex(8)
	mctx, stopMonitor := context.WithCancel(ctx)
	defer stopMonitor()
	mon := p.cmd(mctx, "monitor", "--session", "--dest", portalDest)
	stdout, err := mon.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := mon.Start(); err != nil {
		return nil, ErrNoPortal
	}
	defer func() { stopMonitor(); _ = mon.Wait() }()
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-mctx.Done():
				return
			}
		}
	}()
	// gdbus prints a line once it is subscribed; calling before that could miss the response.
	select {
	case _, ok := <-lines:
		if !ok {
			return nil, ErrNoPortal
		}
	case <-time.After(5 * time.Second):
		return nil, ErrNoPortal
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	opts := fmt.Sprintf("{'handle_token': <'%s'>, 'interactive': <%t>}", token, interactive)
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	out, err := p.cmd(cctx, "call", "--session", "--dest", portalDest, "--object-path", portalPath,
		"--method", "org.freedesktop.portal.Screenshot.Screenshot", "", opts).Output()
	cancel()
	if err != nil {
		return nil, ErrNoPortal
	}
	handle, ok := ParseHandle(string(out))
	if !ok || !strings.HasSuffix(handle, "/"+token) {
		return nil, ErrBadResponse
	}
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return nil, ErrBadResponse
			}
			code, uri, mine := ParseResponse(line, handle)
			if !mine {
				continue
			}
			switch code {
			case 0:
				return p.read(uri)
			case 1:
				return nil, ErrCanceled
			default:
				return nil, ErrDenied
			}
		case <-ctx.Done():
			// Close the portal request so its dialog goes away too.
			cl, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = p.cmd(cl, "call", "--session", "--dest", portalDest, "--object-path", handle,
				"--method", "org.freedesktop.portal.Request.Close").Run()
			cancel()
			return nil, ctx.Err()
		}
	}
}

var handleRe = regexp.MustCompile(`^\(objectpath '(/org/freedesktop/portal/desktop/request/[A-Za-z0-9_]+/[A-Za-z0-9_]+)',\)\s*$`)

// ParseHandle reads the request object path from `gdbus call` output.
func ParseHandle(s string) (string, bool) {
	m := handleRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return "", false
	}
	return m[1], true
}

var (
	responseRe = regexp.MustCompile(`^(/org/freedesktop/portal/desktop/request/[A-Za-z0-9_/]+): org\.freedesktop\.portal\.Request\.Response \(uint32 (\d+), (.*)\)\s*$`)
	uriRe      = regexp.MustCompile(`'uri': <'((?:[^'\\]|\\.)*)'>`)
)

// ParseResponse reads one `gdbus monitor` line. mine is false for signals about other requests.
func ParseResponse(line, handle string) (code int, uri string, mine bool) {
	m := responseRe.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil || m[1] != handle {
		return 0, "", false
	}
	code, _ = strconv.Atoi(m[2])
	if u := uriRe.FindStringSubmatch(m[3]); u != nil {
		uri = strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace(u[1])
	}
	return code, uri, true
}

// read loads a file:// capture into memory and deletes it only if it is in a temporary directory.
func (p *Portal) read(uri string) (*Capture, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Host != "" && u.Host != "localhost" || !filepath.IsAbs(u.Path) {
		return nil, ErrBadResponse
	}
	path := filepath.Clean(u.Path)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > MaxImage {
		return nil, ErrBadResponse
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrBadResponse
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxImage+1))
	f.Close()
	if err != nil || len(b) > MaxImage {
		return nil, ErrBadResponse
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, ErrBadResponse
	}
	c := &Capture{Image: b, MIME: "image/" + format, Width: cfg.Width, Height: cfg.Height, At: time.Now()}
	if p.temporary(path) && os.Remove(path) == nil {
		c.Removed = true
	} else {
		c.KeptAt = path
	}
	return c, nil
}

func (p *Portal) temporary(path string) bool {
	for _, d := range p.TempDirs {
		if d == "" {
			continue
		}
		d = filepath.Clean(d)
		if rel, err := filepath.Rel(d, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !strings.Contains(rel, string(filepath.Separator)+"..") {
			return true
		}
	}
	return false
}

// DefaultTempDirs are the places portals write temporary captures.
func DefaultTempDirs() []string {
	dirs := []string{os.TempDir(), os.Getenv("XDG_RUNTIME_DIR")}
	if c, err := os.UserCacheDir(); err == nil {
		dirs = append(dirs, c)
	}
	return dirs
}

var randMu sync.Mutex

func randHex(n int) string {
	randMu.Lock()
	defer randMu.Unlock()
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
