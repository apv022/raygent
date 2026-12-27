package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// FolderRequest is an explicit owner gesture, never an inference tool or a
// side effect of Bind. An empty request lists existing project parents.
type FolderRequest struct {
	Device   string `json:"device"`
	Parent   string `json:"parent"`
	Identity string `json:"identity"`
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Create   bool   `json:"create,omitempty"`
	// Location is "host" for work on the device itself, which may be in any folder the user can
	// open. Otherwise the folder will be mounted in a container and must hold no credentials.
	Location string `json:"location,omitempty"`
}
type FolderParent struct {
	Path     string `json:"path"`
	Identity string `json:"identity"`
}
type FolderResult struct {
	Parents  []FolderParent `json:"parents,omitempty"`
	Path     string         `json:"path,omitempty"`
	Missing  bool           `json:"missing,omitempty"`
	Identity string         `json:"identity,omitempty"`
	Network  string         `json:"network"`
}

func (p *Projects) Folder(ctx context.Context, q FolderRequest) (FolderResult, error) {
	var out FolderResult
	out.Network = p.NewProjectNetwork()
	if q.Location == "host" && q.Path != "" {
		out.Network = ""
		return hostFolder(q, out)
	}
	if q.Path != "" {
		if q.Parent != "" || q.Name != "" || q.Create != (q.Identity != "") {
			return FolderResult{}, errors.New("invalid project path request")
		}
		return p.typedFolder(ctx, q, out)
	}
	if q.Create {
		return FolderResult{}, errors.New("a project path is required")
	}
	home, _ := os.UserHomeDir()
	var roots []string
	if p.Drive != "" {
		roots = append(roots, filepath.Join(p.Drive, "Projects"), filepath.Join(p.Drive, "Raygent", "Workspace"))
	}
	if home != "" {
		roots = append(roots, filepath.Join(home, "Projects"), filepath.Join(home, "code"))
	}
	if p.Drive != "" {
		roots = append(roots, p.Drive)
	}
	bad := errors.New("choose an existing project parent on this runner and one new folder name")
	for _, parent := range roots {
		id, err := DriveIdentity(parent)
		if err != nil {
			continue
		}
		if parent != p.Drive && parent != filepath.Join(p.Drive, "Raygent", "Workspace") {
			if _, err := p.selectDir(parent); err != nil {
				continue
			}
		}
		out.Parents = append(out.Parents, FolderParent{parent, id})
	}
	if q.Name == "" && q.Parent == "" && q.Identity == "" {
		return out, nil
	}
	if !safeName.MatchString(q.Name) || strings.EqualFold(q.Name, "SolDrive") {
		return FolderResult{}, bad
	}
	for _, n := range []string{"Shared", "Raygent", "Raypass", "SolCrypt", "secrets.toml", "id_rsa", "id_ed25519"} {
		if strings.EqualFold(q.Name, n) {
			return FolderResult{}, bad
		}
	}
	for _, parent := range out.Parents {
		if parent.Path != q.Parent || parent.Identity != q.Identity {
			continue
		}
		path := filepath.Join(parent.Path, q.Name)
		if err := p.validateLocation(path); err != nil {
			return FolderResult{}, bad
		}
		// Pin the displayed directory and recheck its identity before a single
		// exclusive mkdir. No MkdirAll, no links and no reuse of an existing name.
		root, err := os.OpenRoot(parent.Path)
		if err != nil {
			return FolderResult{}, bad
		}
		defer root.Close()
		st, err := root.Stat(".")
		if err != nil {
			return FolderResult{}, bad
		}
		if id, err := fileIdentity(st); err != nil || id != parent.Identity {
			return FolderResult{}, bad
		}
		if err := ctx.Err(); err != nil {
			return FolderResult{}, err
		}
		if err := root.Mkdir(q.Name, 0700); err != nil {
			return FolderResult{}, errors.New("folder already exists or could not be created. Selection unchanged")
		}
		if cur, err := projectIdentity(parent.Path); err != nil || cur != parent.Identity {
			return FolderResult{}, errors.New("parent changed during creation. Check the runner before retrying")
		}
		if _, err := p.selectDir(path); err != nil {
			return FolderResult{}, err
		}
		return FolderResult{Path: path, Network: out.Network}, nil
	}
	return FolderResult{}, bad
}

// typedFolder preflights one explicit path. Creation pins the exact existing
// parent, creates only the final component, and never replaces an existing file.
func (p *Projects) typedFolder(ctx context.Context, q FolderRequest, out FolderResult) (FolderResult, error) {
	dir := q.Path
	if home, _ := os.UserHomeDir(); strings.HasPrefix(dir, "~/") && home != "" {
		dir = home + dir[1:]
	}
	if err := p.validateLocation(dir); err != nil {
		return FolderResult{}, err
	}
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	parentID, err := projectIdentity(parent)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			return FolderResult{}, errors.New("parent directory does not exist. Choose a directory with an existing parent")
		case errors.Is(err, os.ErrPermission):
			return FolderResult{}, errors.New("cannot access the parent directory on this runner")
		default:
			return FolderResult{}, errors.New("parent directory is not a verified directory on this runner")
		}
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return FolderResult{}, errors.New("cannot open the parent directory on this runner")
	}
	defer root.Close()
	if fi, err := root.Stat("."); err != nil {
		return FolderResult{}, errors.New("cannot verify the parent directory")
	} else if id, err := fileIdentity(fi); err != nil || id != parentID {
		return FolderResult{}, errors.New("parent directory changed; check the path again")
	}
	st, err := root.Lstat(name)
	if err == nil {
		if q.Create {
			return FolderResult{}, errors.New("path already exists; nothing was created")
		}
		if !st.IsDir() {
			return FolderResult{}, errors.New("path exists but is not a directory or is a link")
		}
		b, err := p.selectDir(dir)
		if err != nil {
			return FolderResult{}, err
		}
		id, err := fileIdentity(st)
		if err != nil || id != b.Identity {
			return FolderResult{}, errors.New("directory changed; check the path again")
		}
		out.Path, out.Identity = b.Dir, b.Identity
		return out, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return FolderResult{}, errors.New("cannot inspect that path on this runner")
	}
	if !safeName.MatchString(name) || privateEntry(name) {
		return FolderResult{}, errors.New("directory does not exist and that name is not permitted for a new project")
	}
	out.Path = dir
	if !q.Create {
		out.Missing, out.Identity = true, parentID
		return out, nil
	}
	if q.Identity != parentID {
		return FolderResult{}, errors.New("parent directory changed; check the path again")
	}
	if err := ctx.Err(); err != nil {
		return FolderResult{}, err
	}
	if cur, err := projectIdentity(parent); err != nil || cur != parentID {
		return FolderResult{}, errors.New("parent directory changed; check the path again")
	}
	if err := root.Mkdir(name, 0700); err != nil {
		return FolderResult{}, errors.New("folder already exists or could not be created. Selection unchanged")
	}
	if cur, err := projectIdentity(parent); err != nil || cur != parentID {
		return FolderResult{}, errors.New("parent changed during creation. Check the runner before retrying")
	}
	if _, err := p.selectDir(dir); err != nil {
		return FolderResult{}, err
	}
	return out, nil
}

// hostFolder checks a folder for work on the device itself. A missing one is created only when
// the owner asks, one level deep, in the parent they were shown.
func hostFolder(q FolderRequest, out FolderResult) (FolderResult, error) {
	dir := q.Path
	if home, _ := os.UserHomeDir(); home != "" && (dir == "~" || strings.HasPrefix(dir, "~/")) {
		dir = home + dir[1:]
	}
	if !filepath.IsAbs(dir) {
		return FolderResult{}, errors.New("give the folder's full path, or one that starts with ~/")
	}
	dir = filepath.Clean(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		if q.Create {
			return FolderResult{}, errors.New("path already exists; nothing was created")
		}
		f, err := os.Open(real)
		if err != nil {
			return FolderResult{}, errors.New("cannot open that folder on this runner")
		}
		defer f.Close()
		if st, err := f.Stat(); err != nil || !st.IsDir() {
			return FolderResult{}, errors.New("path exists but is not a directory")
		}
		out.Path = real
		out.Identity, err = projectIdentity(real)
		return out, err
	} else if !errors.Is(err, os.ErrNotExist) {
		return FolderResult{}, errors.New("cannot inspect that path on this runner")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		return FolderResult{}, errors.New("parent directory does not exist. Choose a directory with an existing parent")
	}
	id, err := projectIdentity(parent)
	if err != nil {
		return FolderResult{}, errors.New("cannot access the parent directory on this runner")
	}
	out.Path = filepath.Join(parent, filepath.Base(dir))
	if !q.Create {
		out.Missing, out.Identity = true, id
		return out, nil
	}
	if q.Identity != id {
		return FolderResult{}, errors.New("parent directory changed; check the path again")
	}
	if err := os.Mkdir(out.Path, 0o755); err != nil {
		return FolderResult{}, errors.New("folder already exists or could not be created. Selection unchanged")
	}
	return out, nil
}
