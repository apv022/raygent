package appcore

import (
	"context"
	"slices"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/drive"
	"github.com/apv022/raygent/internal/remote"
	box "github.com/apv022/raygent/internal/runner"
	"github.com/apv022/sol/sdk/go/sol"
)

var wrongRunner = drive.Result{Problem: "Check the selected runner and its Sol connection."}

func (h *hotCore) BrowseSelection(ctx context.Context, q drive.Selection) drive.Result {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if h.sol == nil || cli.LoadSettings(h.paths).Host != q.Device {
		return wrongRunner
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil || me.Device.ID == "" {
		return wrongRunner
	}
	var out drive.Result
	if q.Device == "" {
		if clientOnly() {
			return wrongRunner
		}
		out = drive.Resolve(ctx, h.sol.API(), q, box.CountPrivate)
	} else {
		if q.Device == me.Device.ID || !slices.Contains(me.App.Scopes, "dial") || !h.paired(ctx, q.Device) {
			return wrongRunner
		}
		out = remote.SendSelection(ctx, remote.Dialer(h.sol.API(), me.Person.ID, q.Device), q)
	}
	if cli.LoadSettings(h.paths).Host != q.Device {
		return wrongRunner
	}
	return out
}

func (h *hotCore) ReadSelection(ctx context.Context, c sol.Caller, q drive.Selection) drive.Result {
	if !h.AllowModel(ctx, c, q.Device) {
		return wrongRunner
	}
	r := drive.Resolve(ctx, h.sol.API(), q, box.CountPrivate)
	if !h.AllowModel(ctx, c, q.Device) {
		return wrongRunner
	}
	return r
}
