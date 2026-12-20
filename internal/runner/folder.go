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
}
type FolderParent struct {
	Path     string `json:"path"`
	Identity string `json:"identity"`
}
type FolderResult struct {
	Parents []FolderParent `json:"parents,omitempty"`
	Path    string         `json:"path,omitempty"`
	Network string         `json:"network"`
}

func (p *Projects) Folder(ctx context.Context, q FolderRequest) (FolderResult, error) {
	var out FolderResult
	out.Network = p.NewProjectNetwork()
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
