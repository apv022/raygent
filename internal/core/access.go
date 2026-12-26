package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/tools"
)

// AccessMode is the owner's Chat access level on this runner (docs/CHAT-ACCESS.md). It is set
// only through SetChatAccess, which the authenticated owner reaches through the UI or a paired
// device's Settings; no tool offers it, and it is stored on the runner, outside SolDrive and
// outside anything the Workbox mounts. The core enforces it for Chat sessions at the tool
// boundary, on top of the rules (whichever is stricter wins).
type AccessMode string

const (
	// AccessAsk asks before every tool call.
	AccessAsk AccessMode = "ask"
	// AccessChanges runs reads without asking and asks before anything that may change state.
	// It is the default when nothing was chosen.
	AccessChanges AccessMode = "changes"
	// AccessFull runs reads and changes without asking; publication, sharing and other
	// transmission to someone else still ask.
	AccessFull AccessMode = "full"
	// AccessOff revokes the Workbox: no shell, no files, no previews in Chat on this runner.
	// Other Chat tools follow Ask Before Changes.
	AccessOff AccessMode = "off"
)

// DefaultAccess applies to local scratch. Broad drive access requires an explicit choice.
const DefaultAccess = AccessChanges

// AccessLabels are the names the UI shows.
var AccessLabels = map[AccessMode]string{
	AccessAsk:     "Ask Every Time",
	AccessChanges: "Ask Before Changes",
	AccessFull:    "Full Access",
	AccessOff:     "File access revoked",
}

// ParseAccess checks a level name.
func ParseAccess(s string) (AccessMode, error) {
	m := AccessMode(strings.TrimSpace(s))
	if _, ok := AccessLabels[m]; !ok {
		return "", fmt.Errorf("unknown Chat access level %q (ask, changes, full or off)", s)
	}
	return m, nil
}

// rank orders levels from most restrictive to most permissive.
func (m AccessMode) rank() int {
	switch m {
	case AccessOff:
		return 0
	case AccessAsk:
		return 1
	case AccessChanges:
		return 2
	case AccessFull:
		return 3
	}
	return 0
}

// AccessState is what the Chat access panel shows: the runner, what is mounted, the level.
type AccessState struct {
	Project   SessionID  `json:"project,omitempty"`
	Revision  string     `json:"revision"`
	Node      string     `json:"node"`
	Mode      AccessMode `json:"mode"`
	Label     string     `json:"label"`
	Default   bool       `json:"default,omitempty"`
	Root      string     `json:"root,omitempty"`
	RootKind  string     `json:"root_kind,omitempty"` // "soldrive" or "local"
	ReadOnly  []string   `json:"read_only,omitempty"`
	Hidden    []string   `json:"hidden,omitempty"`
	Container string     `json:"container,omitempty"`
	Network   bool       `json:"network,omitempty"`
	Available bool       `json:"available"`
	Reason    string     `json:"reason,omitempty"`
}

// ChatAccess connects the core to the runner's stored level and Workbox.
type ChatAccess struct {
	// Load reads the stored level; chosen is false when the owner never chose one.
	Load func() (m AccessMode, chosen bool, revision string, err error)
	// Save stores a level on the runner.
	Save func(AccessMode) error
	// Describe fills in the runner facts of the panel (root, protected paths, container).
	Describe func(ctx context.Context, s *AccessState)
	// Tighten stops what is running in the Workbox when access is narrowed or revoked.
	Tighten func(ctx context.Context) error
}

// AccessController is a Core whose Chat access level can be read and set by the owner.
type AccessController interface {
	ChatAccess(ctx context.Context) (AccessState, error)
	SetChatAccess(ctx context.Context, mode string) (AccessState, error)
}

var _ AccessController = (*Agent)(nil)

var errNoAccess = errors.New("this runner has no Chat access levels (update Raygent there)")

// A settings change must apply to the exact runner, mount and stored choice shown.
type expectedAccessKey struct{}

func WithAccessRevision(ctx context.Context, rev string) context.Context {
	return context.WithValue(ctx, expectedAccessKey{}, rev)
}
func AccessRevision(ctx context.Context) string {
	v, _ := ctx.Value(expectedAccessKey{}).(string)
	return v
}

func (a *Agent) accessMode() (AccessMode, string) {
	a.accessMu.Lock()
	defer a.accessMu.Unlock()
	st := a.accessLocked()
	return st.Mode, st.Revision
}

func (a *Agent) accessLocked() AccessState {
	m, chosen, rev, err := a.access.Load()
	st := AccessState{Node: a.node, Mode: m, Default: !chosen && err == nil, Revision: fmt.Sprintf("%s/%s/%d", a.accessID, rev, a.accessGen)}
	if _, valid := AccessLabels[m]; err != nil || !valid {
		st.Mode, st.Reason = AccessOff, "Chat file access is blocked because the stored choice or mount could not be verified."
	}
	st.Label = AccessLabels[st.Mode]
	return st
}

func (a *Agent) ChatAccess(ctx context.Context) (AccessState, error) {
	if AccessProject(ctx) != "" {
		return a.projectAccess(ctx, "")
	}
	if a.access == nil {
		return AccessState{}, errNoAccess
	}
	a.accessMu.Lock()
	st := a.accessLocked()
	a.accessMu.Unlock()
	if a.access.Describe != nil {
		a.access.Describe(ctx, &st)
	}
	return st, nil
}

func (a *Agent) SetChatAccess(ctx context.Context, mode string) (AccessState, error) {
	if AccessProject(ctx) != "" {
		m, e := ParseAccess(mode)
		if e != nil {
			return AccessState{}, e
		}
		return a.projectAccess(ctx, m)
	}
	if a.access == nil || a.access.Save == nil {
		return AccessState{}, errNoAccess
	}
	m, err := ParseAccess(mode)
	if err != nil {
		return AccessState{}, err
	}
	a.accessChange.Lock()
	defer a.accessChange.Unlock()
	a.accessMu.Lock()
	before := a.accessLocked()
	if rev := AccessRevision(ctx); rev != "" && before.Revision != rev {
		a.accessMu.Unlock()
		return AccessState{}, errors.New("runner or access changed. Reopen Chat access and check the runner")
	}
	if err := a.access.Save(m); err != nil {
		a.accessMu.Unlock()
		return AccessState{}, err
	}
	a.accessGen++
	a.accessMu.Unlock()
	a.dropTaskApprovals()
	if (m == AccessOff || m.rank() < before.Mode.rank()) && a.access.Tighten != nil {
		if err := a.access.Tighten(context.WithoutCancel(ctx)); err != nil {
			return AccessState{}, fmt.Errorf("level saved, but stopping running jobs is unconfirmed. Retry revocation: %w", err)
		}
	}
	a.log.Info("Chat access changed", "from", before.Mode, "to", m)
	return a.ChatAccess(ctx)
}

func (a *Agent) dropTaskApprovals() {
	a.mu.Lock()
	ss := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		ss = append(ss, s)
	}
	a.mu.Unlock()
	for _, s := range ss {
		s.mu.Lock()
		if s.task != nil && s.info.Mode == ModeChat {
			s.task.approvals = map[string]bool{}
			for id, ch := range s.task.pending {
				delete(s.task.pending, id)
				ch <- AnswerDeny
			}
		}
		s.mu.Unlock()
	}
}

// workboxTool reports whether a Chat tool uses the Workbox (the grant AccessOff revokes).
func workboxTool(name string) bool {
	return name == "run" || name == "preview_start" || name == "preview_stop"
}

// accessDecision is the level's answer for one call: allow, confirm or deny, with the reason
// the owner and the model see.
func accessDecision(m AccessMode, tool string, e tools.Effect) rules.Decision {
	label := "Chat access " + AccessLabels[m]
	if tool == "shell" {
		label = "Project access " + AccessLabels[m]
	}
	what := map[tools.Effect]string{
		tools.EffectRead:     "it reads",
		tools.EffectChange:   "it may change files or state",
		tools.EffectExternal: "it may publish, share or send data to someone else",
		tools.EffectNotes:    "it changes one line of Raygent's own notes",
	}[e]
	allow := rules.Decision{Action: rules.Allow, Reason: label + ": " + what}
	ask := rules.Decision{Action: rules.Confirm, Reason: label + ": " + what + ", so it waits for the owner"}
	if tool == "shell" && m == AccessOff {
		return rules.Decision{Action: rules.Deny, Reason: "project shell access revoked"}
	}
	if workboxTool(tool) && m == AccessOff {
		return rules.Decision{Action: rules.Deny, Reason: "the owner revoked Chat file access on this runner: nothing was run. Say that file access is revoked and that the owner can choose an access level in Chat"}
	}
	switch m {
	case AccessFull:
		if e == tools.EffectExternal {
			return ask
		}
		return allow
	case AccessChanges, AccessOff:
		if e == tools.EffectRead || e == tools.EffectNotes {
			return allow
		}
		return ask
	}
	return ask
}

// stricter combines the rules' decision with the access level's: deny over confirm over allow.
func stricter(d, acc rules.Decision) (rules.Decision, bool) {
	order := map[rules.Action]int{rules.Allow: 0, rules.Confirm: 1, rules.Deny: 2}
	if order[acc.Action] > order[d.Action] || acc.Action == rules.Confirm && d.Action == rules.Confirm {
		acc.Rules = d.Rules
		acc.Taints = d.Taints
		return acc, true
	}
	return d, false
}
