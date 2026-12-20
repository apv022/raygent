package appcore

import (
	"context"
	"errors"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/remote"
	boxes "github.com/apv022/raygent/internal/runner"
	"github.com/apv022/sol/sdk/go/sol"
)

var errFolder = errors.New("selected runner is unavailable or does not allow project creation")

func (h *hotCore) ProjectFolder(ctx context.Context, q boxes.FolderRequest) (boxes.FolderResult, error) {
	if q.Device == "" {
		return h.localFolder(ctx, q)
	}
	if h.sol == nil || !h.paired(ctx, q.Device) {
		return boxes.FolderResult{}, errFolder
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil || me.Device.ID == q.Device {
		return boxes.FolderResult{}, errFolder
	}
	return remote.NewClient(remote.Dialer(h.sol.API(), me.Person.ID, q.Device), q.Device).ProjectFolder(ctx, q)
}

func (h *hotCore) ReceiveFolder(ctx context.Context, caller sol.Caller, q boxes.FolderRequest) (boxes.FolderResult, error) {
	if !h.AllowModel(ctx, caller, q.Device) {
		return boxes.FolderResult{}, errFolder
	}
	return h.localFolder(ctx, q)
}

func (h *hotCore) localFolder(ctx context.Context, q boxes.FolderRequest) (boxes.FolderResult, error) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if clientOnly() {
		return boxes.FolderResult{}, errFolder
	}
	p, err := config.ResolvePaths(h.paths)
	if err != nil {
		return boxes.FolderResult{}, err
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil {
		return boxes.FolderResult{}, errFolder
	}
	projects := boxes.Projects{State: p.StateDir, Drive: config.SolDrive(), Private: []string{p.ConfigDir, p.Secrets, p.AgentDir}, Offline: cfg.Runner.NetworkSet && !cfg.Runner.Network}
	return projects.Folder(ctx, q)
}
