package solapp

import (
	"context"
	"errors"
	"github.com/apv022/raygent/internal/coding"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/sol/sdk/go/sol"
)

// maxPrompt bounds one prompt, so an action cannot push megabytes into the model's context.
const maxPrompt = 200_000

// Snapshot limits for raygent.session: the core's Events follows forever, so a snapshot reads
// the replay and stops once the stream goes quiet.
const (
	snapshotIdle  = 150 * time.Millisecond
	snapshotMax   = 3 * time.Second
	snapshotLimit = 20_000
)

func (a *App) registerActions(act *sol.Actions) {
	act.Handle("raygent.coding", a.actCoding)
	act.Handle("raygent.ask", a.actAsk)
	act.Handle("raygent.chat_control", a.actChatControl)
	act.Handle("raygent.schedules", a.actSchedules)
	act.Handle("raygent.schedule", a.actSchedule)
	act.Handle("raygent.start", a.actStart)
	act.Handle("raygent.prompt", a.actPrompt)
	act.Handle("raygent.sessions", a.actSessions)
	act.Handle("raygent.library", a.actLibrary)
	act.Handle("raygent.library_chat", a.actLibraryChat)
	act.Handle("raygent.library_delete", a.actLibraryDelete)
	act.Handle("raygent.session", a.actSession)
	act.Handle("raygent.cancel", a.actCancel)
	act.Handle("raygent.confirm", a.actConfirm)
	act.Handle("raygent.status", a.actStatus)
	act.Handle("raygent.setup", a.actSetup)
	act.Handle("raygent.models", a.actModels)
	act.Handle("raygent.set_model", a.actSetModel)
	act.Handle("raygent.rename", a.actRename)
	act.Handle("raygent.archive", a.actArchive)
	act.Handle("raygent.delete", a.actDelete)
	act.Handle("raygent.settings", a.actSettings)
	act.Handle("raygent.save_settings", a.actSaveSettings)
	act.Handle("raygent.explain", a.actExplain)
	act.Handle("raygent.learned", a.actLearned)
	act.Handle("raygent.skill", a.actSkill)
	act.Handle("raygent.forget", a.actForget)
	act.Handle("raygent.skill_edit", a.actSkillEdit)
	act.Handle("raygent.skill_import", a.actSkillImport)
	act.Handle("raygent.fact", a.actFact)
	act.Handle("raygent.offer", a.actOffer)
	act.Handle("raygent.draft_skill", a.actDraftSkill)
	act.Handle("raygent.artifacts", a.actArtifacts)
	act.Handle("raygent.artifact", a.actArtifact)
	act.Handle("raygent.artifact_save", a.actArtifactSave)
	act.Handle("raygent.artifact_restore", a.actArtifactRestore)
	act.Handle("raygent.artifact_duplicate", a.actArtifactDuplicate)
	act.Handle("raygent.artifact_to_drive", a.actArtifactToDrive)
	act.Handle("raygent.workspace", a.actWorkspace)
	act.Handle("raygent.workspace_diff", a.actWorkspaceDiff)
	act.Handle("raygent.processes", a.actProcesses)
	act.Handle("raygent.process_log", a.actProcessLog)
	act.Handle("raygent.process_stop", a.actProcessStop)
	act.Handle("raygent.coder_prepare", a.actCoderPrepare)
	act.Handle("raygent.grants", a.actGrants)
	act.Handle("raygent.grant", a.actGrant)
	act.Handle("raygent.sol", a.actSol)
	act.Handle("raygent.chatgpt", a.actChatGPT)
	act.Handle("raygent.chatgpt_login", a.actChatGPTLogin)
	act.Handle("raygent.chatgpt_wait", a.actChatGPTWait)
	act.Handle("raygent.chatgpt_logout", a.actChatGPTLogout)
	act.Handle("raygent.chatgpt_use", a.actChatGPTUse)
}

func (a *App) learning() (Learning, error) {
	if a.cfg.Learning == nil {
		return nil, sol.Errorf("not_implemented", "memory and skills start once a model is set up")
	}
	return a.cfg.Learning, nil
}

func (a *App) actLearned(ctx context.Context, _ sol.Call) (any, error) {
	l, err := a.learning()
	if err != nil {
		return map[string]any{"skills": []learn.Skill{}, "memories": []learn.Memory{}}, nil
	}
	if v, ok := l.(interface {
		MemoryView(context.Context) (map[string]any, error)
	}); ok && a.dev != "" {
		data, err := v.MemoryView(ctx)
		if err != nil {
			return nil, sol.Errorf("unavailable", "Shared memory is unavailable. Check the Anchor and its Raygent version.")
		}
		return data, nil
	}
	sk, mem := l.List()
	if sk == nil {
		sk = []learn.Skill{}
	}
	if mem == nil {
		mem = []learn.Memory{}
	}
	return map[string]any{"skills": sk, "memories": mem}, nil
}

func (a *App) actSkill(ctx context.Context, c sol.Call) (any, error) {
	l, err := a.learning()
	if err != nil {
		return nil, err
	}
	var in struct{ Name, Action, Revision string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if (in.Action == "approve" || in.Action == "restore" || in.Action == "enable" || in.Action == "remove") && (!c.Caller.Self || c.Caller.IsAgent()) {
		return nil, sol.ErrForbidden
	}
	if c.DryRun {
		return map[string]string{"name": in.Name, "action": in.Action}, nil
	}
	if err := l.Act(in.Name, in.Action, in.Revision); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return a.actLearned(ctx, c)
}

func (a *App) actForget(ctx context.Context, c sol.Call) (any, error) {
	l, err := a.learning()
	if err != nil {
		return nil, err
	}
	var in struct{ Name string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if err := l.Forget(in.Name); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return a.actLearned(ctx, c)
}

func (a *App) actDraftSkill(ctx context.Context, c sol.Call) (any, error) {
	if !c.Caller.Self || c.Caller.IsAgent() {
		return nil, sol.ErrForbidden
	}
	if c.DryRun {
		return map[string]bool{"review_required": true}, nil
	}
	l, err := a.learning()
	if err != nil {
		return nil, err
	}
	var in struct{ Session string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	name, err := l.Draft(ctx, id)
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return map[string]any{"skill": name}, nil
}

// Setup is a new main model: an OpenAI-compatible endpoint, a model name and, when not empty,
// its key (written to the node-local secrets file, never shown again).
type Setup struct {
	API string `json:"api,omitempty"`
	// Provider is openai (any OpenAI-compatible endpoint), anthropic or google; empty goes by
	// the endpoint.
	Provider        string `json:"provider,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Role is main (default) or cheap; an empty model for cheap removes it.
	Role    string `json:"role"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Key     string `json:"key"`
	// Raypass keeps the key in Raypass (encrypted, synced) instead of on this device.
	Raypass  bool `json:"raypass"`
	SolCrypt bool `json:"solcrypt"`
}

func (a *App) actSetup(ctx context.Context, c sol.Call) (any, error) {
	if a.cfg.Setup == nil {
		return nil, sol.Errorf("not_implemented", "set the model in config.toml on this node")
	}
	var in Setup
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if err := a.cfg.Setup(ctx, in); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return a.actStatus(ctx, c)
}

func promptArg(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", sol.Errorf("bad_request", "the prompt is empty")
	}
	if len(s) > maxPrompt {
		return "", sol.Errorf("bad_request", "the prompt is too long")
	}
	return s, nil
}

func sessionArg(s string) (core.SessionID, error) {
	if s == "" {
		return "", sol.Errorf("bad_request", "session is required")
	}
	return core.SessionID(s), nil
}

func (a *App) actAsk(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Prompt string `json:"prompt"`
		Mode   string `json:"mode"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	p, err := promptArg(in.Prompt)
	if err != nil {
		return nil, err
	}
	mode, err := core.ParseMode(in.Mode)
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "start a session and wait for its answer"}, nil
	}
	ns := core.NewSession{Prompt: p, Origin: core.OriginClient, Mode: mode}
	contain(c, &ns)
	info, err := a.cfg.Core.Start(ctx, ns)
	if err != nil {
		return nil, apiError(err)
	}
	answer, err := a.cfg.Core.Wait(ctx, info.ID)
	if err != nil {
		if ctx.Err() != nil {
			return nil, sol.Errorf("unavailable", "gave up waiting; the session "+string(info.ID)+" keeps running")
		}
		return nil, apiError(err)
	}
	return map[string]any{"session": info.ID, "answer": answer}, nil
}

// contain keeps work that another program asked for off the device itself: only the owner's own
// interfaces start work on Host.
func contain(c sol.Call, ns *core.NewSession) {
	if !c.Caller.Self || c.Caller.IsAgent() {
		ns.Location = core.InPodman
	}
}

func (a *App) actStart(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Zone          string          `json:"zone"`
		RequestID     string          `json:"request_id"`
		Prompt        string          `json:"prompt"`
		Mode          string          `json:"mode"`
		Project       string          `json:"project"`
		ProjectDevice string          `json:"project_device"`
		ProjectAccess core.AccessMode `json:"project_access"`
		Location      core.Location   `json:"location"` // host or podman; empty: the owner's choice for new work
		Access        core.AccessMode `json:"access"`   // read, ask or full; likewise
		Grants        *[]string       `json:"grants"`   // omitted or null: the app's defaults; [] means none on purpose
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if c.Caller.Self && !c.Caller.IsAgent() {
		ctx = core.WithZone(ctx, in.Zone)
	}
	var asked []string
	if in.Grants != nil {
		asked = *in.Grants
	}
	p, err := promptArg(in.Prompt)
	if err != nil {
		return nil, err
	}
	mode, err := core.ParseMode(in.Mode)
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	grants, err := tools.ParseGrants(asked)
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "start a session"}, nil
	}
	if in.Project != "" && (!c.Caller.Self || c.Caller.IsAgent() || mode != core.ModeCoder) {
		return nil, sol.ErrForbidden
	}
	if (in.Location != "" || in.Access != "") && (!c.Caller.Self || c.Caller.IsAgent()) {
		return nil, sol.ErrForbidden
	}
	ns := core.NewSession{RequestID: in.RequestID, Prompt: p, Project: in.Project, ProjectDevice: in.ProjectDevice, ProjectAccess: in.ProjectAccess, Origin: core.OriginClient, Mode: mode, Grants: grants,
		Location: in.Location, Access: in.Access, NoDefaultGrants: in.Grants != nil && len(grants) == 0}
	contain(c, &ns)
	info, err := a.cfg.Core.Start(ctx, ns)
	if err != nil {
		return nil, apiError(err)
	}
	return map[string]any{"session": info.ID, "info": info}, nil
}

func (a *App) actPrompt(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Zone      string `json:"zone"`
		RequestID string `json:"request_id"`
		Session   string `json:"session"`
		Text      string `json:"text"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if c.Caller.Self && !c.Caller.IsAgent() {
		ctx = core.WithZone(ctx, in.Zone)
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	p, err := promptArg(in.Text)
	if err != nil {
		return nil, err
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "send a prompt to " + in.Session}, nil
	}
	if !c.Caller.Self || c.Caller.IsAgent() {
		// Work that other apps and agents ask for stays in a container (contain).
		if info, err := a.cfg.Core.Session(ctx, id); err != nil {
			return nil, apiError(err)
		} else if info.Location == core.OnHost {
			return nil, sol.Errorf("forbidden", "that chat works on Host, where only the owner gives work. Start a chat of your own with raygent.start")
		}
	}
	if in.RequestID != "" {
		ctx = core.WithRequestID(ctx, in.RequestID)
	}
	if err := a.cfg.Core.Prompt(ctx, id, p); err != nil {
		return nil, apiError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) actSessions(ctx context.Context, _ sol.Call) (any, error) {
	list, err := a.cfg.Core.Sessions(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	if list == nil {
		list = []core.SessionInfo{}
	}
	return map[string]any{"sessions": list}, nil
}

func (a *App) actSession(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Session string `json:"session"`
		After   int64  `json:"after"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	if in.After < 0 {
		return nil, sol.Errorf("bad_request", "after must not be negative")
	}
	info, err := a.cfg.Core.Session(ctx, id)
	if err != nil {
		return nil, apiError(err)
	}
	evs, err := a.snapshot(ctx, id, in.After)
	if err != nil {
		return nil, apiError(err)
	}
	last := in.After
	if n := len(evs); n > 0 {
		last = evs[n-1].Seq
	}
	return map[string]any{"session": info, "events": evs, "last_seq": last}, nil
}

// snapshot reads the events after seq that exist now: the core replays them at once, then
// follows, so it stops when nothing arrives for a moment.
func (a *App) snapshot(ctx context.Context, id core.SessionID, after int64) ([]core.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, snapshotMax)
	defer cancel()
	ch, err := a.cfg.Core.Events(ctx, id, after)
	if err != nil {
		return nil, err
	}
	out := []core.Event{}
	idle := time.NewTimer(snapshotIdle)
	defer idle.Stop()
	for len(out) < snapshotLimit {
		select {
		case e, ok := <-ch:
			if !ok {
				return out, nil
			}
			out = append(out, e)
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(snapshotIdle)
		case <-idle.C:
			return out, nil
		case <-ctx.Done():
			return out, nil
		}
	}
	return out, nil
}

func (a *App) actCancel(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Session string `json:"session"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "cancel the running task of " + in.Session}, nil
	}
	if err := a.cfg.Core.Cancel(ctx, id); err != nil {
		return nil, apiError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) actConfirm(ctx context.Context, c sol.Call) (any, error) {
	if !c.Caller.Self || c.Caller.IsAgent() {
		return nil, sol.Errorf("forbidden", "only the owner can answer an approval")
	}
	var in struct {
		Session string `json:"session"`
		ID      string `json:"id"`
		Answer  string `json:"answer"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	if in.ID == "" {
		return nil, sol.Errorf("bad_request", "id is required")
	}
	ans := core.Answer(in.Answer)
	switch ans {
	case core.AnswerOnce, core.AnswerTask, core.AnswerDeny, core.AnswerAlways:
	default:
		return nil, sol.Errorf("bad_request", "answer must be once, task, deny or always")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "answer " + in.Answer + " to " + in.ID}, nil
	}
	if err := a.cfg.Core.Confirm(ctx, id, in.ID, ans); err != nil {
		return nil, apiError(err)
	}
	return map[string]any{"ok": true}, nil
}

// sandboxInfo is the sandbox status as raygent.status shows it.
type sandboxInfo struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Landlock  int    `json:"landlock"`
	NetNS     bool   `json:"netns"`
	RootFS    string `json:"rootfs,omitempty"`
}

func (a *App) actStatus(ctx context.Context, _ sol.Call) (any, error) {
	var st Status
	if a.cfg.Status != nil {
		st = a.cfg.Status(ctx)
	}
	sb := st.Sandbox
	return map[string]any{
		"node":             a.cfg.Core.Node(),
		"version":          versionString(),
		"model_configured": st.ModelConfigured,
		"coder_shell":      st.CoderShell,
		"remote":           st.Remote,
		"model":            st.Model,
		"sandbox":          sandboxInfo{Available: sb.Available, Reason: sb.Reason, Landlock: sb.Landlock, NetNS: sb.NetNS, RootFS: sb.RootFS},
		"note":             st.Note,
		"runner":           st.Runner,
	}, nil
}

// actSol is what the selected runner can see of the owner's Sol, for Settings.
func (a *App) actSol(ctx context.Context, _ sol.Call) (any, error) {
	v, ok := a.cfg.Core.(remote.SolViewer)
	if !ok {
		return nil, sol.Errorf("not_implemented", "this Raygent cannot describe Sol")
	}
	env, err := v.SolView(ctx)
	if err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	return map[string]any{"sol": env, "report": env.Report(), "changes": env.Changes(), "agent_key_command": env.KeyCommand(), "agent_key_help": sollink.KeyHelp}, nil
}

func (a *App) settings() (SettingsPanel, error) {
	if a.cfg.Settings == nil {
		return nil, sol.Errorf("not_implemented", "settings are not available here")
	}
	return a.cfg.Settings, nil
}

func (a *App) actSettings(ctx context.Context, _ sol.Call) (any, error) {
	s, err := a.settings()
	if err != nil {
		return nil, err
	}
	out, err := s.Settings(ctx)
	if err != nil {
		return nil, sol.Errorf("internal", err.Error())
	}
	return out, nil
}

func (a *App) actSaveSettings(ctx context.Context, c sol.Call) (any, error) {
	s, err := a.settings()
	if err != nil {
		return nil, err
	}
	var in SettingsChange
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if err := s.SaveSettings(ctx, in); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return a.actSettings(ctx, c)
}

func (a *App) actExplain(ctx context.Context, c sol.Call) (any, error) {
	s, err := a.settings()
	if err != nil {
		return nil, err
	}
	var in struct{ Call string }
	if err := c.Decode(&in); err != nil || strings.TrimSpace(in.Call) == "" {
		return nil, sol.Errorf("bad_request", "give a call, such as: write ~/.ssh/config")
	}
	text, err := s.Explain(ctx, in.Call)
	if text == "" && err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return map[string]any{"text": text}, nil
}

func (a *App) actRename(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ Session, Title string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	if err := a.cfg.Core.Rename(ctx, id, in.Title); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return map[string]any{"ok": true}, nil
}

// GrantLister reports which grants can work on the node, for the UI.
type GrantLister interface {
	GrantStatus(ctx context.Context) []tools.GrantInfo
}

func (a *App) actGrants(ctx context.Context, _ sol.Call) (any, error) {
	gl, ok := a.cfg.Core.(GrantLister)
	if !ok {
		return map[string]any{"grants": []tools.GrantInfo{}, "note": "tools for conversations start once a model is set up"}, nil
	}
	return map[string]any{"grants": gl.GrantStatus(ctx)}, nil
}

func (a *App) actGrant(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		Session string   `json:"session"`
		Grants  []string `json:"grants"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	gs, err := tools.ParseGrants(in.Grants)
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	g, ok := a.cfg.Core.(core.Granter)
	if !ok {
		return nil, sol.Errorf("not_implemented", "changing a conversation's tools isn't available here")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "set the conversation's tools to " + strings.Join(gs, ", ")}, nil
	}
	info, err := g.SetGrants(ctx, id, gs)
	if err != nil {
		return nil, apiError(err)
	}
	return map[string]any{"ok": true, "info": info}, nil
}

func (a *App) actArchive(ctx context.Context, c sol.Call) (any, error) {
	if !c.Caller.Self || c.Caller.IsAgent() {
		return nil, sol.Errorf("forbidden", "only the owner may change session history")
	}
	var in struct {
		Session  string `json:"session"`
		Archived bool   `json:"archived"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	ar, ok := a.cfg.Core.(core.Archiver)
	if !ok {
		return nil, sol.Errorf("not_implemented", "archiving isn't available here")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "archive or restore a session"}, nil
	}
	if err := ar.Archive(ctx, id, in.Archived); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) actDelete(ctx context.Context, c sol.Call) (any, error) {
	if !c.Caller.Self || c.Caller.IsAgent() {
		return nil, sol.Errorf("forbidden", "only the owner may change session history")
	}
	var in struct {
		Session string
		core.DeleteOptions
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "cleanup": in.Cleanup}, nil
	}
	if err := a.cfg.Core.Delete(core.WithDeleteOptions(ctx, in.DeleteOptions), id); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	// A plain store is cleaned here; the app's core cleans its own when it deletes the session,
	// on whichever device holds it.
	if st, ok := a.cfg.Artifacts.(interface{ DeleteSession(string) error }); ok {
		if err := st.DeleteSession(string(id)); err != nil {
			a.logf("artifacts of a deleted session not removed: %v", err)
		}
	}
	return map[string]any{"ok": true}, nil
}

// ModelLister lists the models of an endpoint that isn't saved yet, for the settings panel's
// model picker. It must send only a key meant for that endpoint (key, typed for it, or a saved
// key whose saved endpoint is baseURL), save nothing, and make no inference call. Errors wrap
// llm.ErrListUnsupported or llm.ErrListAuth where they apply.
type ModelLister interface {
	ListModels(ctx context.Context, role, baseURL, key string) ([]string, error)
}

func (a *App) actModels(ctx context.Context, c sol.Call) (any, error) {
	s, err := a.settings()
	if err != nil {
		return nil, err
	}
	var in struct {
		Role    string `json:"role"`
		BaseURL string `json:"base_url"`
		Key     string `json:"key"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if in.BaseURL != "" {
		ml, ok := s.(ModelLister)
		if !ok {
			return map[string]any{"base_url": in.BaseURL, "role": in.Role, "models": []string{}, "unsupported": true,
				"error": "this agent can't list an endpoint's models; enter the model by hand"}, nil
		}
		list, err := ml.ListModels(ctx, in.Role, in.BaseURL, in.Key)
		out := map[string]any{"base_url": in.BaseURL, "role": in.Role, "models": list}
		if list == nil {
			out["models"] = []string{}
		}
		if err != nil {
			out["error"] = err.Error()
			out["unsupported"] = errors.Is(err, llm.ErrListUnsupported)
			out["auth"] = errors.Is(err, llm.ErrListAuth)
		}
		return out, nil
	}
	cur, list, err := s.Models(ctx)
	out := map[string]any{"current": cur, "models": list}
	if list == nil {
		out["models"] = []string{}
	}
	if err != nil {
		out["error"] = err.Error()
	}
	return out, nil
}

func (a *App) actSetModel(ctx context.Context, c sol.Call) (any, error) {
	s, err := a.settings()
	if err != nil {
		return nil, err
	}
	var in struct{ Model string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if err := s.SetModel(ctx, in.Model); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return a.actStatus(ctx, c)
}

// chatgpt is the Settings panel's "Sign in with ChatGPT" part, when it has one.
func (a *App) chatgpt() (ChatGPTPanel, error) {
	g, ok := a.cfg.Settings.(ChatGPTPanel)
	if !ok || a.cfg.Settings == nil {
		return nil, sol.Errorf("not_implemented", "Sign in with ChatGPT is not available here")
	}
	return g, nil
}

func (a *App) actChatGPT(ctx context.Context, _ sol.Call) (any, error) {
	g, err := a.chatgpt()
	if err != nil {
		return nil, err
	}
	st, err := g.ChatGPTStatus(ctx)
	if err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	return st, nil
}

func (a *App) actChatGPTLogin(ctx context.Context, _ sol.Call) (any, error) {
	g, err := a.chatgpt()
	if err != nil {
		return nil, err
	}
	u, err := g.ChatGPTLogin(ctx)
	if err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	return map[string]string{"url": u}, nil
}

// chatgptWaitMax bounds one raygent.chatgpt_wait call; the UI calls again while pending.
const chatgptWaitMax = 2 * time.Minute

func (a *App) actChatGPTWait(ctx context.Context, _ sol.Call) (any, error) {
	g, err := a.chatgpt()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, chatgptWaitMax)
	defer cancel()
	st, err := g.ChatGPTWait(ctx)
	if err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	return st, nil
}

func (a *App) actChatGPTLogout(ctx context.Context, c sol.Call) (any, error) {
	g, err := a.chatgpt()
	if err != nil {
		return nil, err
	}
	if err := g.ChatGPTLogout(ctx); err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	return a.actChatGPT(ctx, c)
}

func (a *App) actChatGPTUse(ctx context.Context, c sol.Call) (any, error) {
	g, err := a.chatgpt()
	if err != nil {
		return nil, err
	}
	var in struct{ Role, Model string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if err := g.ChatGPTUse(ctx, in.Role, in.Model); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return a.actChatGPT(ctx, c)
}

func (a *App) actCoding(ctx context.Context, c sol.Call) (any, error) {
	if !c.Caller.Self || c.Caller.IsAgent() {
		return nil, sol.ErrForbidden
	}
	var q coding.Request
	if c.Decode(&q) != nil || q.Host == "" || q.Op == "watch" {
		return nil, sol.ErrBadRequest
	}
	if c.DryRun {
		return map[string]string{"host": q.Host, "operation": q.Op}, nil
	}
	s, ok := a.cfg.Core.(coding.Service)
	if !ok {
		return nil, sol.Errorf("not_implemented", "native sessions unavailable")
	}
	v, err := s.Coding(ctx, q)
	if err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	return v, nil
}

func (a *App) actChatControl(ctx context.Context, c sol.Call) (any, error) {
	if !c.Caller.Self || c.Caller.IsAgent() {
		return nil, sol.ErrForbidden
	}
	var in struct{ Session, Op, Model string }
	if c.Decode(&in) != nil || (in.Op != "model" && in.Op != "effort" && in.Op != "compress") {
		return nil, sol.Errorf("bad_request", "invalid chat command")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	ctrl, ok := a.cfg.Core.(core.ChatController)
	if !ok {
		return nil, sol.Errorf("unavailable", "Chat controls unavailable. Check the selected runner.")
	}
	if c.DryRun {
		return core.ChatResult{}, nil
	}
	out, err := ctrl.ChatControl(ctx, id, in.Op, in.Model)
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return out, nil
}
