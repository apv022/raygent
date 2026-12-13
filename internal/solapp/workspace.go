package solapp

import (
	"context"
	"errors"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/workspace"
	"github.com/apv022/sol/sdk/go/sol"
)

// The Coder workspace: read-only views of the folder a Coder session works in, on whichever
// device runs it. Nothing here commits, discards, stages or pushes.

func (a *App) workspaces() (core.Workspaces, error) {
	w, ok := a.cfg.Core.(core.Workspaces)
	if !ok {
		return nil, sol.Errorf("unavailable", "this agent can't show its working folder")
	}
	return w, nil
}

func workspaceError(err error) error {
	switch {
	case errors.Is(err, core.ErrNoWorkspace):
		return sol.Errorf("bad_request", err.Error())
	case errors.Is(err, workspace.ErrNotChanged):
		return sol.Errorf("not_found", err.Error())
	}
	return apiError(err)
}

func (a *App) actWorkspace(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Session string `json:"session"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	w, err := a.workspaces()
	if err != nil {
		return nil, err
	}
	st, err := w.Workspace(ctx, core.SessionID(in.Session))
	if err != nil {
		return nil, workspaceError(err)
	}
	return st, nil
}

func (a *App) actWorkspaceDiff(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Session string `json:"session"`
		Path    string `json:"path"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if in.Path == "" {
		return nil, sol.Errorf("bad_request", "path is required")
	}
	w, err := a.workspaces()
	if err != nil {
		return nil, err
	}
	d, err := w.WorkspaceDiff(ctx, core.SessionID(in.Session), in.Path)
	if err != nil {
		return nil, workspaceError(err)
	}
	return d, nil
}
