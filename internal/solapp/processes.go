package solapp

import (
	"context"
	"errors"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/sol/sdk/go/sol"
)

// The commands a chat left running: list them, read their output, stop them (docs/SHELL.md).

func (a *App) processes() (core.ProcessKeeper, error) {
	p, ok := a.cfg.Core.(core.ProcessKeeper)
	if !ok {
		return nil, sol.Errorf("unavailable", "this agent can't show running commands")
	}
	return p, nil
}

func processError(err error) error {
	if errors.Is(err, core.ErrNoProcess) {
		return sol.Errorf("not_found", err.Error())
	}
	return apiError(err)
}

type processCall struct {
	Session string `json:"session"`
	core.ProcessQuery
}

func (a *App) processCall(c sol.Call, needID bool) (core.ProcessKeeper, processCall, error) {
	var in processCall
	if err := c.Decode(&in); err != nil {
		return nil, in, sol.Errorf("bad_request", "bad arguments")
	}
	if in.Session == "" || needID && in.ID == "" {
		return nil, in, sol.Errorf("bad_request", "session and id are required")
	}
	p, err := a.processes()
	return p, in, err
}

func (a *App) actProcesses(ctx context.Context, c sol.Call) (any, error) {
	p, in, err := a.processCall(c, false)
	if err != nil {
		return nil, err
	}
	ps, err := p.Processes(ctx, core.SessionID(in.Session))
	if err != nil {
		return nil, processError(err)
	}
	return map[string]any{"processes": ps}, nil
}

func (a *App) actProcessLog(ctx context.Context, c sol.Call) (any, error) {
	p, in, err := a.processCall(c, true)
	if err != nil {
		return nil, err
	}
	l, err := p.ProcessLog(ctx, core.SessionID(in.Session), in.ProcessQuery)
	if err != nil {
		return nil, processError(err)
	}
	return l, nil
}

func (a *App) actProcessStop(ctx context.Context, c sol.Call) (any, error) {
	p, in, err := a.processCall(c, true)
	if err != nil {
		return nil, err
	}
	i, err := p.StopProcess(ctx, core.SessionID(in.Session), in.ID)
	if err != nil {
		return nil, processError(err)
	}
	return i, nil
}
