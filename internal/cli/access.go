package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/preview"
	"github.com/apv022/raygent/internal/runner"
)

// vaultFolders are top-level SolDrive folders that may hold vault or key material. The Workbox
// never sees them (an empty, read-only folder stands in their place) when they exist.
var vaultFolders = []string{"Raypass", "SolCrypt", ".raypass", ".solcrypt", ".ssh", ".gnupg"}

// underDir reports whether path is dir or inside it (both absolute and clean).
func underDir(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// localBase is a runner-local folder for Raygent's own files that must never sync: the first of
// candidates that is outside SolDrive.
func localBase(drive string, candidates ...string) string {
	for _, c := range candidates {
		if c != "" && !underDir(drive, realPath(c)) {
			return c
		}
	}
	if d, err := os.UserCacheDir(); err == nil && !underDir(drive, realPath(d)) {
		return filepath.Join(d, "raygent")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("raygent-%d", os.Getuid()))
}

// chatWorkbox builds the Chat Workbox v2 of this runner (docs/CHAT-ACCESS.md): the runner's
// SolDrive root at /work (the node-local workbox folder when there is no SolDrive), the brain
// read-only except Raygent/Workspace, Sol's state, vaults and Raygent's node-local folders
// hidden, and home, caches and job scripts on runner-local storage.
func chatWorkbox(p config.Paths, cfg *config.Config) (*runner.Podman, string) {
	drive := config.SolDrive()
	kind := "local"
	root := filepath.Join(p.StateDir, "workbox")
	if drive != "" {
		drive = realPath(drive)
		root, kind = drive, "soldrive"
	}
	base := filepath.Join(localBase(drive, p.StateDir), "workbox-v2")
	l := &runner.Layout{Scratch: filepath.Join(base, "scratch"), Empty: filepath.Join(base, "empty"), EmptyFile: filepath.Join(base, "empty-file")}
	if drive != "" {
		rel := func(path string) (string, bool) {
			r := realPath(path)
			if !underDir(drive, r) || r == drive {
				return "", false
			}
			s, _ := filepath.Rel(drive, r)
			return filepath.ToSlash(s), true
		}
		agent := realPath(p.AgentDir)
		if r, ok := rel(agent); ok {
			l.ReadOnly = append(l.ReadOnly, r)
			l.Ensure = append(l.Ensure, r)
			if ws, ok := rel(filepath.Join(agent, "Workspace")); ok {
				l.Writable = append(l.Writable, ws)
				l.Ensure = append(l.Ensure, ws)
			}
		} else if agent == drive {
			// A brain at the SolDrive root itself: protect its parts one by one.
			for _, n := range []string{"AGENT.md", "memory", "skills", "rules", "config.toml", "schedules"} {
				l.ReadOnly = append(l.ReadOnly, n)
			}
		}
		// Shared folders belong to other people: reading is fine, writing would send changes
		// to them, which Full Access never does silently.
		l.ReadOnly = append(l.ReadOnly, "Shared", ".solignore")
		l.Hidden = append(l.Hidden, ".sol")
		l.Ensure = append(l.Ensure, ".sol")
		l.Hidden = append(l.Hidden, vaultFolders...)
		state := realPath(p.StateDir)
		for _, d := range []string{realPath(p.ConfigDir), realPath(p.Secrets)} {
			if r, ok := rel(d); ok {
				l.Hidden = append(l.Hidden, r)
			}
		}
		if r, ok := rel(state); ok {
			if state == agent {
				for _, n := range []string{"sessions", "metrics", "artifacts", "coder-projects", "native-coding", "workbox", "workbox-v2", "workspace"} {
					l.Hidden = append(l.Hidden, r+"/"+n)
				}
			} else {
				l.Hidden = append(l.Hidden, r)
			}
		}
	}
	box := &runner.Podman{Image: cfg.Runner.Image, WorkDir: root, Network: cfg.Runner.Network, Preview: cfg.Runner.Preview, Layout: l}
	return box, kind
}

// accessFile is where the runner keeps its Chat access level: node-local settings, never in
// SolDrive and never mounted in a Workbox.
func accessFile(p config.Paths) string {
	drive := config.SolDrive()
	if drive != "" {
		drive = realPath(drive)
	}
	return filepath.Join(localBase(drive, p.ConfigDir, p.StateDir), "chat-access.toml")
}

type accessRecord struct {
	Mode string `toml:"mode"`
}

// LoadAccess reads the stored Chat access level. chosen is false when none was stored.
func LoadAccess(p config.Paths) (core.AccessMode, bool, error) {
	b, err := os.ReadFile(accessFile(p))
	if errors.Is(err, os.ErrNotExist) {
		return core.DefaultAccess, false, nil
	}
	if err != nil {
		return "", false, err
	}
	var r accessRecord
	if _, err := toml.Decode(string(b), &r); err != nil {
		return "", false, err
	}
	m, err := core.ParseAccess(r.Mode)
	if err != nil {
		return "", false, err
	}
	return m, true, nil
}

// SaveAccess stores a Chat access level on this runner.
func SaveAccess(p config.Paths, m core.AccessMode) error {
	if _, err := core.ParseAccess(string(m)); err != nil {
		return err
	}
	f := accessFile(p)
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	var b bytes.Buffer
	b.WriteString("# Chat access level on this runner, set by the owner in Chat. Never synced.\n")
	if err := toml.NewEncoder(&b).Encode(accessRecord{Mode: string(m)}); err != nil {
		return err
	}
	tmp := f + ".tmp"
	if err := os.WriteFile(tmp, b.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f)
}

// chatAccess connects the core's access levels to this runner's store and Workbox.
func chatAccess(p config.Paths, box *runner.Podman, kind string, previews *preview.Manager) *core.ChatAccess {
	return &core.ChatAccess{
		Load: func() (core.AccessMode, bool, error) { return LoadAccess(p) },
		Save: func(m core.AccessMode) error { return SaveAccess(p, m) },
		Describe: func(ctx context.Context, s *core.AccessState) {
			s.Root, s.RootKind, s.Network = box.Root(), kind, box.Network
			s.ReadOnly, s.Hidden = box.Protected()
			s.Container = strings.TrimSpace(box.ContainerName())
			if err := box.Status(ctx); err != nil {
				s.Reason = err.Error()
				return
			}
			s.Available = true
		},
		Tighten: func(ctx context.Context) error {
			if previews != nil {
				for _, st := range previews.List() {
					_ = previews.Stop(st.ID)
				}
			}
			return box.Stop(ctx)
		},
	}
}
