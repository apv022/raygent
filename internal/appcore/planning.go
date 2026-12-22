package appcore

import (
	"context"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/planning"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/sol/sdk/go/sol"
)

func (h *hotCore) Daily(ctx context.Context, q planning.Request) (planning.State, error) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if h.sol == nil || q.Device != cli.LoadSettings(h.paths).Host {
		return planning.State{}, planning.ErrUnavailable
	}
	if q.Device == "" {
		return h.localDaily(ctx, q)
	}
	if !h.paired(ctx, q.Device) {
		return planning.State{}, planning.ErrUnavailable
	}
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || me.Device.ID == q.Device {
		return planning.State{}, planning.ErrUnavailable
	}
	return remote.NewClient(remote.Dialer(h.sol.API(), me.Person.ID, q.Device), q.Device).Daily(ctx, q)
}

func (h *hotCore) ReceiveDaily(ctx context.Context, caller sol.Caller, q planning.Request) (planning.State, error) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if !h.AllowModel(ctx, caller, q.Device) {
		return planning.State{}, planning.ErrUnavailable
	}
	return h.localDaily(ctx, q)
}
func (h *hotCore) localDaily(ctx context.Context, q planning.Request) (planning.State, error) {
	if h.planner == nil || cli.LoadSettings(h.paths).Host != "" {
		return planning.State{}, planning.ErrUnavailable
	}
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || q.Device != "" && q.Device != me.Device.ID {
		return planning.State{}, planning.ErrUnavailable
	}
	if (q.Op == "create" || q.Op == "create-weekly" || q.Op == "retry") && h.planningRunner(ctx, me.Person.ID, me.Device.ID) == nil {
		return planning.State{}, planning.ErrUnavailable
	}
	return h.planner.Change(me.Person.ID, me.Device.ID, q, time.Now())
}

func (h *hotCore) planningRunner(ctx context.Context, owner, device string) *cli.BuiltCore {
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || me.Person.ID != owner || me.Device.ID != device || cli.LoadSettings(h.paths).Host != "" {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.remoteOn != "" || h.err != nil {
		return nil
	}
	return h.built
}
func (h *hotCore) planningCheck(ctx context.Context, owner, device string, day time.Time, weekly bool) (planning.Counts, error) {
	b := h.planningRunner(ctx, owner, device)
	if b == nil {
		return planning.Counts{}, planning.ErrUnavailable
	}
	return planning.Read(ctx, h.sol.API(), day, weekly, func(name string) bool {
		return h.planningRunner(ctx, owner, device) == b && b.Rules.Decide(rules.Call{Tool: "sol", Cmd: []string{"do", name}}, rules.Session{Origin: "schedule", Node: b.Agent.Node()}).Action == rules.Allow
	})
}

func (h *hotCore) planningNotice(ctx context.Context, owner, device, event string) error {
	st := cli.LoadSettings(h.paths)
	if !st.Notify {
		return planning.ErrNotificationsOff
	}
	if h.planningRunner(ctx, owner, device) == nil || ctx.Err() != nil {
		return planning.ErrUnavailable
	}
	post := sol.InboxPost{Kind: "notice", Title: "Raygent planning check finished"}
	if st.NotifyDevice != "" {
		if !h.paired(ctx, st.NotifyDevice) {
			return planning.ErrUnavailable
		}
		post.To, post.Device, post.Event = "self", st.NotifyDevice, event
	}
	r, e := h.sol.API().PostInbox(ctx, post)
	if e != nil || r.ID == "" || post.Device != "" && r.Device != post.Device {
		return planning.ErrUnavailable
	}
	return nil
}
