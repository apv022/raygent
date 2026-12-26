package appcore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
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
	dial := h.modelDial(ctx, in.Device)
	return dial != nil && remote.SendModel(ctx, dial, in)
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
	return h.AllowModelSetup(ctx, caller, in.Device) && cli.SetupRunnerModelOptions(ctx, h.paths, in.BaseURL, in.Model, in.Key, in.Reuse, cli.ModelOptions{API: in.API, ReasoningEffort: in.ReasoningEffort, Provider: in.Provider}) && h.Rebuild() == nil
}

// Pairing authenticates a peer but grants no model administration rights.
// Check the daemon's own device registry, never a flag from the caller.
func (h *hotCore) manager(ctx context.Context, id string) bool {
	res, err := h.sol.API().CallAction(ctx, sol.ActionCall{Action: "sol.devices.list", Args: json.RawMessage("{}")})
	type device struct {
		ID    string
		Admin bool
	}
	var devices []device
	if err != nil || res.Approval != "" || json.Unmarshal(res.Output, &devices) != nil {
		return false
	}
	return slices.ContainsFunc(devices, func(d device) bool {
		return d.ID == id && d.Admin
	})
}

func (h *hotCore) AllowModelSetup(ctx context.Context, caller sol.Caller, id string) bool {
	return h.AllowModel(ctx, caller, id) && h.manager(ctx, caller.Device)
}

func (h *hotCore) modelDial(ctx context.Context, id string) remote.DialFunc {
	st := cli.LoadSettings(h.paths)
	if h.sol == nil || id == "" || st.Host != id || st.Local {
		return nil
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil || me.Device.ID == id || !slices.Contains(me.App.Scopes, "dial") || !h.manager(ctx, me.Device.ID) {
		return nil
	}
	list, err := h.sol.Devices(ctx)
	if err != nil || !slices.ContainsFunc(list, func(d sol.Device) bool { return d.ID == id && d.Online }) {
		return nil
	}
	return remote.Dialer(h.sol.API(), me.Person.ID, id)
}

func (h *hotCore) RunnerPlan(ctx context.Context, q remote.PlanRequest) (remote.PlanState, bool) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	dial := h.modelDial(ctx, q.Device)
	if dial == nil {
		return remote.PlanState{}, false
	}
	return remote.NewClient(dial, q.Device).RunnerPlan(ctx, q)
}

var planSlug = regexp.MustCompile(`^[A-Za-z0-9][a-zA-Z0-9._:/+-]{0,127}$`)

func (h *hotCore) ManagePlan(ctx context.Context, caller sol.Caller, q remote.PlanRequest) (remote.PlanState, bool) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	var out remote.PlanState
	if !h.AllowModelSetup(ctx, caller, q.Device) || ctx.Err() != nil {
		return out, false
	}
	if q.Op != "status" && q.Op != "use" && q.Op != "restore" {
		return out, false
	}
	if q.Op == "use" && (!planSlug.MatchString(q.Model) || q.Account == "") {
		return out, false
	}
	if q.Op != "use" && (q.Model != "" || q.Account != "") {
		return out, false
	}
	out.Device = q.Device
	describe := func() {
		m, source, restore := cli.RunnerMain(h.paths)
		out.Source, out.Restore = source, restore
		out.Provider = "unconfigured"
		if m.Model != "" {
			out.Provider = "api"
		}
		if m.Provider == config.ProviderChatGPT {
			out.Provider = "chatgpt"
		}
		out.Main = ""
		if planSlug.MatchString(m.Model) && !strings.Contains(m.Model, "sk-") && !strings.Contains(m.Model, "://") {
			out.Main = m.Model
		}
	}
	describe()
	if q.Op == "restore" {
		if !out.Restore || !cli.ChangeRunnerPlan(ctx, h.paths, "", h.Rebuild) {
			return out, false
		}
		describe()
		out.Status = "restored"
		return out, true
	}
	out.Store = cli.PlanStore(h.paths)
	auth, err := cli.RunnerPlanAuth(h.paths)
	if err == nil {
		if active, e := h.gptAuth(); e == nil && active.Path == auth.Path && (active.Issuer == "" || active.Issuer == chatgpt.DefaultIssuer) {
			auth = active
		}
	}
	if err != nil {
		return out, false
	}
	st := auth.Status()
	out.Status = "signed-out"
	if !st.SignedIn {
		return out, q.Op == "status"
	}
	out.Status = "scope"
	if !st.Plan || st.Account == "" {
		return out, q.Op == "status"
	}
	out.Account = fmt.Sprintf("%x", sha256.Sum256([]byte(q.Device+"\x00"+st.Account)))
	if len(st.Email) <= 254 && strings.Contains(st.Email, "@") && !strings.ContainsAny(st.Email, " \r\n") {
		out.Email = st.Email
	}
	if q.Op == "use" && out.Account != q.Account {
		return out, false
	}
	client := chatgpt.Client{Auth: auth, API: cli.RunnerPlanAPI}
	choices, err := client.Catalog(ctx)
	out.Status = "unavailable"
	if err != nil {
		return out, q.Op == "status"
	}
	for _, m := range choices {
		if !planSlug.MatchString(m.Slug) || strings.HasPrefix(m.Slug, "sk-") {
			continue
		}
		if len(m.DisplayName) > 100 || strings.ContainsAny(m.DisplayName, "\r\n") {
			m.DisplayName = m.Slug
		}
		out.Models = append(out.Models, m)
		if len(out.Models) >= 512 {
			break
		}
	}
	out.Status = "ready"
	if len(out.Models) == 0 {
		out.Status = "empty"
	}
	if q.Op == "status" {
		return out, true
	}
	if !slices.ContainsFunc(out.Models, func(m chatgpt.Choice) bool { return m.Slug == q.Model }) || !h.AllowModelSetup(ctx, caller, q.Device) {
		return out, false
	}
	if current, e := cli.RunnerPlanAuth(h.paths); e != nil || current.Path != auth.Path {
		return out, false
	}
	if now := auth.Status(); !now.SignedIn || !now.Plan || now.Account != st.Account {
		return out, false
	}
	if !cli.ChangeRunnerPlan(ctx, h.paths, q.Model, h.Rebuild) {
		return out, false
	}
	describe()
	return out, out.Provider == "chatgpt" && out.Main == q.Model
}
