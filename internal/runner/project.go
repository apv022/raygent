package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/sandbox"
)

// Projects is used by UI Coder only. There is no host runner in this path.
type Projects struct {
	State, Drive string
	Private      []string
	Offline      bool // Explicit owner restriction. New projects otherwise have outbound internet.
}

type binding struct {
	ContainerID string `json:",omitempty"`
	Dir         string
	Identity    string
	Network     string `json:",omitempty"` // Missing for pre-policy tasks. Never infer from the new default.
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

// selectDir checks a folder chosen for a new task.
func (p *Projects) selectDir(dir string) (binding, error) {
	b, err := p.locate(dir)
	if err != nil {
		return b, err
	}
	for _, n := range []string{".docker", ".env"} {
		if _, err := os.Lstat(filepath.Join(b.Dir, n)); !os.IsNotExist(err) {
			return binding{}, errors.New("project contains private configuration: " + n)
		}
	}
	return b, nil
}

// locate checks that a folder may be a project and holds no credentials at its top.
func (p *Projects) locate(dir string) (binding, error) {
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(dir, "~/") && home != "" {
		dir = home + dir[1:]
	}
	if err := p.validateLocation(dir); err != nil {
		return binding{}, err
	}
	for _, n := range []string{".ssh", ".gnupg", ".aws", ".kube", ".netrc", ".git-credentials", "secrets.toml", "id_rsa", "id_ed25519"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			return binding{}, errors.New("project contains private configuration: " + n)
		}
	}
	identity, err := projectIdentity(dir)
	if err != nil {
		return binding{}, err
	}
	return binding{Dir: dir, Identity: identity}, nil
}

func projectIdentity(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("project unavailable or linked on the runner: %w", err)
	}
	if real != dir {
		return "", errors.New("project unavailable or linked on the runner")
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("project directory unavailable: %w", err)
	}
	if !fi.IsDir() {
		return "", errors.New("project directory unavailable")
	}
	return fileIdentity(fi)
}

func (p *Projects) box(id string, b binding) *Podman {
	return &Podman{Name: projectKey(id), WorkDir: b.Dir, Network: b.Network == "pasta", project: b.Identity, containerID: b.ContainerID}
}

func (p *Projects) NewProjectNetwork() string {
	if p.Offline {
		return "none"
	}
	return "pasta"
}

func (p *Projects) Bind(ctx context.Context, id, dir string) (string, error) {
	return p.BindApproved(ctx, id, dir, "", "")
}

func (p *Projects) BindApproved(ctx context.Context, id, dir, identity, network string) (string, error) {
	b, err := p.selectDir(dir)
	if err != nil {
		return "", err
	}
	if identity != "" && (identity != b.Identity || network != p.NewProjectNetwork()) {
		return "", errors.New("project or network policy changed; review the task again")
	}
	if err = checkProjectTree(ctx, b.Dir, true); err != nil {
		return "", err
	}
	b.Network = p.NewProjectNetwork()
	file := p.file(id)
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	box := p.box(id, b)
	if err = box.ensureLocked(ctx); err == nil {
		b.ContainerID = box.containerID
		err = json.NewEncoder(f).Encode(b)
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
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
	current, err := p.locate(b.Dir)
	if err != nil || current.Dir != b.Dir || current.Identity != b.Identity {
		return nil, errors.New("selected project was moved, replaced or is unavailable")
	}
	if b.Network == "" {
		// An old task has no recorded choice. Read from its actual container.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		box := p.box(id, b)
		if err := box.Status(ctx); err != nil {
			return nil, err
		}
		raw, err := box.podman(ctx, "container", "inspect", "--format", "{{.HostConfig.NetworkMode}}", box.Name)
		if err != nil {
			return nil, errors.New("cannot verify existing task network. Start a new Coder task with the same project")
		}
		b.Network = strings.TrimSpace(string(raw))
	}
	if b.Network != "none" && b.Network != "pasta" {
		return nil, errors.New("cannot verify Coder network")
	}
	if b.Network == "pasta" && p.Offline {
		return nil, errors.New("runner now requires offline Coder. Start a new task on this project. The original container was preserved")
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

// Box is the task's own container.
func (p *Projects) Box(ctx context.Context, session string) (proc.Box, error) {
	box, err := p.lookup(session)
	if err != nil {
		return nil, err
	}
	return box.Box(ctx, session)
}

// Again is the box of a command that ran before Raygent restarted.
func (p *Projects) Again(session, key string) proc.Box {
	if box, err := p.lookup(session); err == nil {
		return box.Again(session, key)
	}
	return nil
}

// Mount is the task's project folder.
func (p *Projects) Mount(session string) string {
	var b binding
	if data, err := os.ReadFile(p.file(session)); err != nil || json.Unmarshal(data, &b) != nil {
		return ""
	}
	return b.Dir
}
func validID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 64 && err == nil && id == strings.ToLower(id)
}

// Remove is optional, explicit disposal of the stopped container. The ID
// recorded at creation is the authority, never a name or current launch policy.
func (p *Projects) Remove(ctx context.Context, id, project string) error {
	data, err := os.ReadFile(p.file(id))
	var b binding
	if err != nil || json.Unmarshal(data, &b) != nil || !validID(b.ContainerID) {
		return errors.New("no verified container ID for this task. Leave cleanup unchecked to delete only history")
	}
	if current, e := projectIdentity(b.Dir); e != nil || current != b.Identity || project != b.Dir {
		return errors.New("project identity changed. Container preserved")
	}
	box := p.box(id, b)
	if err := box.Status(ctx); err != nil {
		return err
	}
	raw, err := box.podman(ctx, "container", "inspect", b.ContainerID)
	var boxes []struct {
		ID, Name   string
		Config     struct{ Labels map[string]string }
		HostConfig struct{ Privileged bool }
		State      struct {
			Status  string
			Running bool
		}
		Mounts []struct {
			Type, Source, Destination string
			RW                        bool
		}
	}
	mismatch := errors.New("could not verify this task’s container. Leave cleanup unchecked to delete only history")
	if err != nil || json.Unmarshal(raw, &boxes) != nil || len(boxes) != 1 {
		return mismatch
	}
	c := boxes[0]
	if c.ID != b.ContainerID || c.Name != box.Name || c.Config.Labels["app"] != "raygent-workbox" ||
		c.Config.Labels["raygent.project"] != box.Name || c.HostConfig.Privileged || len(c.Mounts) != 1 {
		return mismatch
	}
	mount := c.Mounts[0]
	if mount.Type != "bind" || !mount.RW || mount.Source != b.Dir || mount.Destination != "/work" {
		return mismatch
	}
	if c.State.Running || (c.State.Status != "exited" && c.State.Status != "stopped") {
		return errors.New("container is not stopped. Stop it on the runner or leave cleanup unchecked to delete only history")
	}
	if _, err := box.podman(ctx, "rm", b.ContainerID); err != nil {
		return errors.New("container cleanup failed. Task history was kept")
	}
	return os.Remove(p.file(id))
}

func (p *Projects) validateLocation(dir string) error {
	home, _ := os.UserHomeDir()
	bad := errors.New("choose one existing project on this runner, not a home, drive, private folder, system path or link")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.ContainsAny(dir, ":,\n\r\t") || len(dir) > 4096 {
		return bad
	}
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	if len(parts) < 2 {
		return bad
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".") || filepath.Base(dir) == "SolDrive" {
			return bad
		}
	}
	switch parts[0] {
	case "home", "Users", "mnt", "media":
		if len(parts) < 3 {
			return bad
		}
	case "tmp", "srv", "opt":
	default:
		if !within(dir, home) {
			return bad
		}
	}
	if dir == home || within(home, dir) || dir == p.Drive || within(p.Drive, dir) || dir == filepath.Join(home, "SolDrive") {
		return bad
	}
	for _, root := range append([]string{p.State}, p.Private...) {
		if root == "" {
			continue
		}
		if within(root, dir) || within(dir, root) && !(root == filepath.Join(p.Drive, "Raygent") && within(dir, filepath.Join(root, "Workspace")) && dir != filepath.Join(root, "Workspace")) {
			return bad
		}
	}
	for _, name := range []string{"Raypass", "SolCrypt", "Shared"} {
		if p.Drive != "" && within(dir, filepath.Join(p.Drive, name)) {
			return bad
		}
	}
	if p.Drive != "" && dir == filepath.Join(p.Drive, "Raygent", "Workspace") {
		return bad
	}
	return nil
}

// checkProjectTree looks at names and kinds only. Before a project is first mounted (fresh) it
// must hold no private configuration, and no socket or device, which can grant authority over the
// host. Later a task makes its own .env files and sockets, so then only credentials that no
// project makes for itself are refused.
func checkProjectTree(ctx context.Context, dir string, fresh bool) error {
	return filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if err != nil {
			if !fresh && errors.Is(err, os.ErrNotExist) {
				return nil // work goes on in there
			}
			return errors.New("cannot verify the entire project tree")
		}
		rel, _ := filepath.Rel(dir, path)
		if fresh && entry.Type()&(os.ModeSocket|os.ModeDevice|os.ModeNamedPipe) != 0 {
			return fmt.Errorf("project contains a socket, device or pipe: %s", rel)
		}
		if name := entry.Name(); rel != "." && (credentialEntry(name) || fresh && privateEntry(name)) {
			return fmt.Errorf("project contains private configuration: %s. Move it out of the project, or choose a clean project directory", rel)
		}
		return nil
	})
}

// StopTask ends any background processes left by a dispatched turn. Keep
// the filesystem for follow-ups. Never stop by name or touch a shared box.
func (p *Projects) StopTask(ctx context.Context, id, dir string) error {
	box, err := p.lookup(id)
	if err != nil || box.WorkDir != dir || !validID(box.containerID) {
		return errors.New("cannot verify the original project container")
	}
	if err = box.Status(ctx); err != nil {
		return err
	}
	if _, err = box.inspectBox(ctx); err != nil {
		return err
	}
	_, err = box.podman(ctx, "stop", "--time", "1", box.containerID)
	return err
}
