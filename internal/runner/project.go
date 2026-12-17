package runner

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/apv022/raygent/internal/sandbox"
)

// Projects is used by UI Coder only. There is no host runner in this path.
type Projects struct {
	State, Drive string
	Private      []string
	Network      bool
}

type binding struct {
	Dir      string
	Identity string
}

func projectKey(id string) string { return fmt.Sprintf("raygent-coder-%x", sha256.Sum256([]byte(id))) }
func (p *Projects) file(id string) string {
	return filepath.Join(p.State, "coder-projects", projectKey(id)+".json")
}

func within(dir, root string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(root, dir)
	return err == nil && filepath.IsLocal(rel)
}

func (p *Projects) selectDir(dir string) (binding, error) {
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(dir, "~/") && home != "" {
		dir = home + dir[1:]
	}
	bad := errors.New("choose one existing project on this runner, not a home, drive, private folder, system path or link")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.ContainsAny(dir, ":,\n\r\t") || len(dir) > 4096 {
		return binding{}, bad
	}
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	if len(parts) < 2 {
		return binding{}, bad
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".") || filepath.Base(dir) == "SolDrive" {
			return binding{}, bad
		}
	}
	switch parts[0] {
	case "home", "Users", "mnt", "media":
		if len(parts) < 3 {
			return binding{}, bad
		}
	case "tmp", "srv", "opt":
	default:
		if !within(dir, home) {
			return binding{}, bad
		}
	}
	if dir == home || within(home, dir) || dir == p.Drive || within(p.Drive, dir) || dir == filepath.Join(home, "SolDrive") {
		return binding{}, bad
	}
	for _, root := range append([]string{p.State}, p.Private...) {
		if root == "" {
			continue
		}
		if within(root, dir) || within(dir, root) && !(root == filepath.Join(p.Drive, "Raygent") && within(dir, filepath.Join(root, "Workspace")) && dir != filepath.Join(root, "Workspace")) {
			return binding{}, bad
		}
	}
	if p.Drive != "" && dir == filepath.Join(p.Drive, "Raygent", "Workspace") {
		return binding{}, bad
	}
	for _, n := range []string{".ssh", ".gnupg", ".aws", ".docker", ".kube", ".netrc", ".git-credentials", "secrets.toml", "id_rsa", "id_ed25519", ".env"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			return binding{}, bad
		}
	}
	identity, err := projectIdentity(dir)
	if err != nil {
		return binding{}, err
	}
	return binding{dir, identity}, nil
}

func projectIdentity(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return "", errors.New("project unavailable or linked on the runner")
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return "", errors.New("project directory unavailable")
	}
	return fileIdentity(fi)
}

func (p *Projects) box(id string, b binding) *Podman {
	return &Podman{Name: projectKey(id), WorkDir: b.Dir, Network: p.Network, project: b.Identity}
}

func (p *Projects) Bind(ctx context.Context, id, dir string) (string, error) {
	b, err := p.selectDir(dir)
	if err != nil {
		return "", err
	}
	// Inspect metadata only. A socket in a nested folder can grant host authority.
	if err = filepath.WalkDir(b.Dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return errors.New("cannot verify the entire project tree")
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if entry.Type()&(os.ModeSocket|os.ModeDevice|os.ModeNamedPipe) != 0 {
			return errors.New("project contains a socket, device or pipe")
		}
		switch entry.Name() {
		case ".ssh", ".gnupg", ".aws", ".docker", ".kube", ".netrc", ".git-credentials", "secrets.toml", "id_rsa", "id_ed25519", ".env":
			return errors.New("project contains private configuration. Choose a clean project directory")
		}
		return nil
	}); err != nil {
		return "", err
	}
	file := p.file(id)
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(b)
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = p.box(id, b).ensureLocked(ctx)
	}
	if err != nil {
		os.Remove(file)
		return "", err
	}
	return b.Dir, nil
}

func (p *Projects) lookup(id string) (*Podman, error) {
	var b binding
	data, err := os.ReadFile(p.file(id))
	if err != nil || json.Unmarshal(data, &b) != nil {
		return nil, errors.New("start a new Coder task and select a project on this runner")
	}
	current, err := p.selectDir(b.Dir)
	if err != nil || current != b {
		return nil, errors.New("selected project was moved, replaced or is unavailable")
	}
	box := p.box(id, b)
	box.requireExisting = true
	return box, nil
}

func (p *Projects) Check(id, dir string) error {
	box, err := p.lookup(id)
	if err != nil {
		return err
	}
	if box.WorkDir != dir {
		return errors.New("Coder project does not match this task")
	}
	return nil
}

func (p *Projects) Status() sandbox.Status {
	return sandbox.Status{Available: true, Reason: "Dedicated rootless project container at /work"}
}
func (p *Projects) Run(ctx context.Context, r sandbox.Request) (sandbox.Result, error) {
	box, err := p.lookup(r.Session)
	if err != nil {
		return sandbox.Result{}, err
	}
	return (CoderShell{Box: box}).Run(ctx, r)
}

// Remove only this task's verified disposable container. The bind source
// belongs to the user and is never removed, even when deleting a session.
func (p *Projects) Remove(ctx context.Context, id string) error {
	data, err := os.ReadFile(p.file(id))
	if os.IsNotExist(err) {
		return nil
	}
	var b binding
	if err != nil || json.Unmarshal(data, &b) != nil {
		return errors.New("cannot verify project binding")
	}
	box := p.box(id, b)
	if err := box.Status(ctx); err != nil {
		return err
	}
	if _, err := box.podman(ctx, "container", "exists", box.Name); err == nil {
		if err := box.checkBox(ctx); err != nil {
			return err
		}
		if _, err := box.podman(ctx, "rm", "-f", box.Name); err != nil {
			return err
		}
	} else if !missing(err) {
		return err
	}
	return os.Remove(p.file(id))
}
