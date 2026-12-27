package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/runner"
)

// vaultFolders are top-level SolDrive folders that may hold vault or key material. The Workbox
// never sees them (an empty, read-only folder stands in their place) when they exist.
var vaultFolders = []string{"Raypass", "SolCrypt", ".raypass", ".solcrypt", ".ssh", ".gnupg", ".aws", ".docker", ".kube", ".config", ".netrc", ".git-credentials", ".env", "secrets.toml", "id_rsa", "id_ed25519"}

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
		drive = filepath.Clean(drive)
		root, kind = drive, "soldrive"
	}
	base := filepath.Join(localBase(drive, p.StateDir), "workbox-v2")
	l := &runner.Layout{Local: drive == "", Scratch: filepath.Join(base, "scratch"), Empty: filepath.Join(base, "empty"), EmptyFile: filepath.Join(base, "empty-file")}
	if drive != "" {
		rel := func(path string) (string, bool) {
			r := filepath.Clean(path)
			if !underDir(drive, r) || r == drive {
				return "", false
			}
			s, _ := filepath.Rel(drive, r)
			return filepath.ToSlash(s), true
		}
		// A read-only brain still discloses policy and unreviewed scripts.
		hideBrain := func(root string) {
			for _, entry := range []string{"memory", "rules", "AGENT.md", "config.toml", "skills", "skills-candidates", "skills-pending", "skills-archive", "recipe-approvals"} {
				l.Hidden = append(l.Hidden, root+"/"+entry)
			}
		}
		hideBrain("Raygent")
		agent := filepath.Clean(p.AgentDir)
		if r, ok := rel(agent); ok {
			if r != "Raygent" {
				hideBrain(r)
			}
			l.ReadOnly = append(l.ReadOnly, r)
			l.Ensure = append(l.Ensure, r)
			if ws, ok := rel(filepath.Join(agent, "Workspace")); ok {
				l.Writable = append(l.Writable, ws)
				l.Ensure = append(l.Ensure, ws)
			}
		}
		if agent != filepath.Join(drive, "Raygent") {
			l.ReadOnly = append(l.ReadOnly, "Raygent")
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
				for _, n := range []string{"sessions", "metrics", "artifacts", "coder-projects", "native-coding", "daily-planning", "workbox", "workbox-v2", "workspace"} {
					l.Hidden = append(l.Hidden, r+"/"+n)
				}
			} else {
				l.Hidden = append(l.Hidden, r)
			}
		}
	}
	box := &runner.Podman{Image: cfg.Runner.Image, WorkDir: root, Network: false, Preview: false, Layout: l}
	return box, kind
}

// accessFile is where the device keeps what new work starts with, and the level its older Chats
// share: node-local settings, never in SolDrive and never mounted in a Workbox.
func accessFile(p config.Paths) string {
	drive := config.SolDrive()
	if drive != "" {
		drive = realPath(drive)
	}
	return filepath.Join(localBase(drive, p.ConfigDir, p.StateDir), "chat-access.toml")
}

type accessRecord struct {
	// Mode is the one level all Chats had until v0.3.33: ask, changes, full or off. It is kept as
	// it was, for the Chats that still follow it and for an older Raygent.
	Mode     string `toml:"mode,omitempty"`
	Scope    string `toml:"scope"`
	Revision string `toml:"revision"`
	// Location and Access are what new chats and tasks start with.
	Location string `toml:"location,omitempty"`
	Access   string `toml:"access,omitempty"`
}

// Bind consent to the actual directory, including replacement at the same path.
// A synced link must never select a new root or redirect the settings file.
func accessScope(p config.Paths) (string, error) {
	drive := config.SolDrive()
	if drive == "" {
		if d := os.Getenv("RAYGENT_SOLDRIVE"); d != "" && d != "off" {
			return "", errors.New("configured SolDrive is unavailable")
		}
		return "local:" + p.StateDir, nil
	}
	id, err := runner.DriveIdentity(drive)
	if err != nil {
		return "", err
	}
	for _, path := range []string{p.ConfigDir, p.Secrets, p.StateDir, p.AgentDir} {
		if path == "" {
			continue
		}
		if filepath.Clean(path) == drive || underDir(path, drive) {
			return "", errors.New("SolDrive overlaps trusted runner data")
		}
		if underDir(drive, path) && realPath(path) != filepath.Clean(path) {
			return "", errors.New("linked runner data inside SolDrive")
		}
	}
	return "soldrive:" + drive + ":" + id, nil
}

var errAccessDamaged = errors.New("the stored access choice is damaged. Choose again what new work starts with")

func readAccess(p config.Paths) (r accessRecord, rev string, err error) {
	f := accessFile(p)
	if realPath(f) != f || underDir(config.SolDrive(), f) {
		return r, "", errors.New("unsafe Chat access path")
	}
	b, err := os.ReadFile(f)
	rev = fmt.Sprintf("%x", sha256.Sum256(b))
	if errors.Is(err, os.ErrNotExist) {
		return r, rev, nil
	}
	if err != nil {
		return r, rev, err
	}
	if _, e := toml.Decode(string(b), &r); e != nil || r.Revision == "" {
		return r, rev, errAccessDamaged
	}
	return r, rev, nil
}

// LoadAccess reads what the owner chose on this device. The older Chats' level holds only for
// the drive it was given for. An unreadable choice opens nothing.
func LoadAccess(p config.Paths) (core.StoredAccess, error) {
	out := core.StoredAccess{Chats: core.AccessOff, ChatsChosen: true}
	r, rev, err := readAccess(p)
	out.Revision = rev
	if err != nil {
		return out, err
	}
	if r.Access != "" || r.Location != "" {
		l, e1 := core.ParseLocation(r.Location)
		m, e2 := core.ParseAccess(r.Access)
		if e1 != nil || e2 != nil {
			return out, errAccessDamaged
		}
		out.New = core.WorkChoice{Location: l, Access: m}
	}
	scope, err := accessScope(p)
	switch {
	case err != nil: // the drive changed or is gone: older Chats stay shut, new work is separate
	case r.Mode == "":
		out.Chats, out.ChatsChosen = core.AccessAsk, false
	case r.Scope == scope:
		out.Chats = core.OldAccess(r.Mode)
	}
	return out, nil
}

// SaveAccess stores what new work starts with and leaves the older Chats' level alone.
func SaveAccess(p config.Paths, c core.WorkChoice) error {
	r, _, err := readAccess(p)
	if errors.Is(err, errAccessDamaged) {
		r = accessRecord{Mode: string(core.AccessOff)} // a fresh one; what the older Chats had is lost, so they stay shut
	} else if err != nil {
		return err
	}
	r.Location, r.Access, r.Revision = string(c.Location), string(c.Access), rand.Text()
	if r.Scope == "" {
		r.Scope, _ = accessScope(p)
	}
	f := accessFile(p)
	dir := filepath.Dir(f)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if realPath(dir) != dir || underDir(config.SolDrive(), dir) {
		return errors.New("unsafe Chat access directory")
	}
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(r); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".access-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b.Bytes())
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f)
}

// chatAccess connects the core to this device's store and Chat Workbox.
func chatAccess(p config.Paths, box *runner.Podman, kind string) *core.ChatAccess {
	initial, initErr := accessScope(p)
	ac := &core.ChatAccess{
		Drive: kind == "soldrive",
		Load: func() (core.StoredAccess, error) {
			st, err := LoadAccess(p)
			if cur, e := accessScope(p); initErr != nil || e != nil || initial != cur {
				st.Chats, st.ChatsChosen = core.AccessOff, true // another drive than the one agreed to
			}
			return st, err
		},
		Save: func(c core.WorkChoice) error { return SaveAccess(p, c) },
		Describe: func(ctx context.Context, s *core.AccessState) {
			s.Root, s.RootKind, s.Network = box.Root(), kind, box.Network
			s.ReadOnly, s.Hidden = box.Protected()
			s.Container = strings.TrimSpace(box.ContainerName())
			if err := box.Status(ctx); err != nil {
				s.Available, s.Reason = false, err.Error()
			}
		},
	}
	if ac.Drive {
		ac.DriveDir = box.Root()
	}
	return ac
}
