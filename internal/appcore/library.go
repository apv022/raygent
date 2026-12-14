package appcore

import (
	"context"
	"log"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/apv022/raygent/internal/chatlib"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/tools"
)

var deviceName = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// library mirrors this device's chats into the shared chat library (Raygent/Chats in the synced
// brain folder, see internal/chatlib). It only writes transcript text; the original session
// logs are never touched or moved, and reading the library never runs anything.
type library struct {
	lib    *chatlib.Lib
	mu     sync.Mutex
	follow map[core.SessionID]bool
	stop   context.CancelFunc
	ctx    context.Context
}

// chatsRoot is where the library lives: inside the synced brain, never in node-local state.
// A node whose brain is its own state directory (no SolDrive) has no shared library.
func (h *hotCore) chatsRoot() string {
	p, err := config.ResolvePaths(h.paths)
	if err != nil || p.AgentDir == "" || p.AgentDir == p.StateDir {
		return ""
	}
	return filepath.Join(p.AgentDir, "Chats")
}

// startLibrary begins mirroring the active (local) agent's sessions: the ones that exist now are
// copied once, and each session is followed so a new reply is written when it finishes.
func (h *hotCore) startLibrary(c core.Core) {
	h.stopLibrary()
	root := h.chatsRoot()
	if root == "" {
		return
	}
	name := strings.Trim(deviceName.ReplaceAllString(c.Node(), "-"), "-.")
	lib, err := chatlib.Open(root, name)
	if err != nil {
		log.Printf("chat library not opened: %v", err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &library{lib: lib, follow: map[core.SessionID]bool{}, stop: cancel, ctx: ctx}
	h.mu.Lock()
	h.lib = l
	h.mu.Unlock()
	go func() {
		list, err := c.Sessions(ctx)
		if err != nil {
			return
		}
		for _, info := range list {
			l.watch(ctx, c, info.ID)
		}
	}()
}

func (h *hotCore) stopLibrary() {
	h.mu.Lock()
	l := h.lib
	h.lib = nil
	h.mu.Unlock()
	if l != nil {
		l.stop()
	}
}

// watch follows one session's events and rewrites its transcript into the library whenever a
// turn element completes (a prompt, a finished reply, an error, an artifact). Event driven.
func (l *library) watch(ctx context.Context, c core.Core, id core.SessionID) {
	l.mu.Lock()
	if l.follow[id] {
		l.mu.Unlock()
		return
	}
	l.follow[id] = true
	l.mu.Unlock()
	go func() {
		ch, err := c.Events(ctx, id, 0)
		if err != nil {
			return
		}
		var evs []core.Event
		for e := range ch {
			evs = append(evs, e)
			switch e.Type {
			case core.EvUser, core.EvDone, core.EvError, core.EvArtifact, core.EvSessionTitle:
				info, err := c.Session(ctx, id)
				if err == nil {
					if err := l.lib.Export(info, evs); err != nil {
						log.Printf("chat library: %v", err)
					}
				}
			}
		}
	}()
}

// mirrored is called after a session starts or gets a prompt on the local agent.
func (h *hotCore) mirrored(id core.SessionID) {
	h.mu.RLock()
	l, c, local := h.lib, h.c, h.remoteOn == ""
	h.mu.RUnlock()
	if l != nil && local {
		l.watch(l.ctx, c, id)
	}
}

// chatlibOpen opens the library read side for this node (used by tests and the reader).
func chatlibOpen(h *hotCore) (*chatlib.Lib, error) {
	return chatlib.Open(h.chatsRoot(), "reader")
}

// defaultChatGrants are the tools a regular Chat has unless the owner chose none: web search and
// page reading, whichever work on this host. They are ordinary grants (the chip shows them, the
// owner can turn them off), not a mode, and web content stays untrusted data. Nothing broader
// (tasks, calendar, skills, run) is ever added without the owner.
func (h *hotCore) defaultChatGrants(ctx context.Context) []string {
	return chatDefaults(h.GrantStatus(ctx))
}

func chatDefaults(status []tools.GrantInfo) []string {
	var out []string
	for _, g := range status {
		if g.Available && (g.Name == tools.GrantWebSearch || g.Name == tools.GrantWebRead) {
			out = append(out, g.Name)
		}
	}
	return out
}
