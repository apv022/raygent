package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/apv022/raygent/internal/workspace"
)

var _ Workspaces = (*Agent)(nil)

// baselineTimeout bounds the snapshot a Coder session takes before its task starts.
const baselineTimeout = 5 * time.Second

// workDir is the folder Coder sessions work in on this node.
func (a *Agent) workDir() string {
	if a.toolCfg.WorkDir != "" {
		return a.toolCfg.WorkDir
	}
	return a.toolCfg.ShellDir
}

func (a *Agent) baselinePath(id SessionID) string {
	return filepath.Join(a.state, "sessions", string(id), "workspace.json")
}

// folderOf is the folder of this device that a Coder session changes, "" when its work is in a
// container of its own: git never runs here on code the owner chose to keep apart.
func (a *Agent) folderOf(i SessionInfo) string {
	if i.Mode != ModeChat && i.Location == OnHost && i.Project != "" {
		return i.Project
	}
	if a.toolCfg.WorkboxOnly {
		return ""
	}
	return a.workDir()
}

// recordBaseline notes the working folder as a new Coder session finds it, so its changes can
// later be told apart from ones that were already there. It never fails the session: without
// a baseline the session still works, and its changes just aren't compared.
func (a *Agent) recordBaseline(i SessionInfo) {
	id, dir := i.ID, a.folderOf(i)
	if dir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, baselineTimeout)
	defer cancel()
	b, err := workspace.Snapshot(ctx, dir)
	if err != nil {
		a.log.Warn("workspace baseline", "session", id, "err", err)
		return
	}
	if err := b.Save(a.baselinePath(id)); err != nil {
		a.log.Warn("workspace baseline", "session", id, "err", err)
	}
}

// Workspace returns the working folder of a Coder session, compared with how its first task
// found it; with an empty id, the folder new Coder sessions use.
func (a *Agent) Workspace(ctx context.Context, id SessionID) (workspace.Status, error) {
	st, _, err := a.workspace(ctx, id)
	return st, err
}

func (a *Agent) workspace(ctx context.Context, id SessionID) (workspace.Status, bool, error) {
	dir := a.folderOf(SessionInfo{Mode: ModeCoder})
	if id != "" {
		s, err := a.get(id)
		if err != nil {
			return workspace.Status{}, false, err
		}
		info := s.snapshot()
		if info.Mode == ModeChat {
			return workspace.Status{}, false, ErrNoWorkspace
		}
		dir = a.folderOf(info)
	}
	if dir == "" {
		return workspace.Status{Dir: "/work"}, false, nil
	}
	if id == "" {
		st, err := workspace.Read(ctx, dir)
		return st, false, err
	}
	b, err := workspace.Load(a.baselinePath(id))
	if err != nil {
		// A session from before baselines, or one whose snapshot failed: show the folder as
		// it is, saying the comparison is missing.
		st, rerr := workspace.Read(ctx, dir)
		if rerr == nil && !errors.Is(err, os.ErrNotExist) {
			st.Since = &workspace.Since{Unreadable: true}
		}
		return st, false, rerr
	}
	st, err := workspace.Read(ctx, b.Dir)
	if err != nil {
		return st, false, err
	}
	b.Compare(&st)
	return st, true, nil
}

// WorkspaceDiff returns the diff of one changed file of a session's working folder. Only a file
// the status lists can be read, and the text is redacted like tool output.
func (a *Agent) WorkspaceDiff(ctx context.Context, id SessionID, path string) (workspace.FileDiff, error) {
	st, _, err := a.workspace(ctx, id)
	if err != nil {
		return workspace.FileDiff{}, err
	}
	if st.Dir == "/work" && len(st.Files) == 0 {
		return workspace.FileDiff{}, ErrNoWorkspace
	}
	d, err := workspace.Diff(ctx, st, path)
	if err != nil {
		return d, err
	}
	if a.red != nil {
		d.Text = a.red.String(d.Text)
	}
	return d, nil
}
