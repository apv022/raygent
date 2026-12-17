package appcore

import (
	"context"
	"slices"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/sol/sdk/go/sol"
)

func (h *hotCore) paired(ctx context.Context, id string) bool {
	list, err := h.sol.Devices(ctx)
	return err == nil && slices.ContainsFunc(list, func(d sol.Device) bool { return d.ID == id })
}

// ConfigureRunner is called only by the authenticated settings UI. Dial the
// saved device ID explicitly, never through a fallback or the local agent.
func (h *hotCore) ConfigureRunner(ctx context.Context, in remote.ModelSetup) bool {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if h.sol == nil || in.Device == "" || cli.LoadSettings(h.paths).Host != in.Device {
		return false
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil || me.Device.ID == in.Device || !slices.Contains(me.App.Scopes, "dial") || !h.paired(ctx, in.Device) {
		return false
	}
	return remote.SendModel(ctx, remote.Dialer(h.sol.API(), me.Person.ID, in.Device), in)
}

func (h *hotCore) AllowModel(ctx context.Context, caller sol.Caller, id string) bool {
	if clientOnly() || h.sol == nil || !caller.Self || caller.IsAgent() || caller.Device == "" || caller.Device == id || cli.LoadSettings(h.paths).Host != "" {
		return false
	}
	me, err := h.sol.API().WhoAmI(ctx)
	return err == nil && me.Device.ID == id && caller.Person == me.Person.ID && h.paired(ctx, caller.Device)
}

func (h *hotCore) StoreModel(ctx context.Context, caller sol.Caller, in remote.ModelSetup) bool {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	return h.AllowModel(ctx, caller, in.Device) && cli.SetupRunnerModel(ctx, h.paths, in.BaseURL, in.Model, in.Key, in.Reuse) && h.Rebuild() == nil
}
