package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AccessMode is how freely a session works, on every surface and in either location
// (location.go). Each session has its own; the owner also chooses what new ones start with. It is
// set only through SetAccess, which the authenticated owner reaches through the UI, the terminal
// or a paired device; no tool offers it, and it is stored on the runner, outside SolDrive.
// decidePolicy gives the levels the same meaning everywhere.
type AccessMode string

const (
	// AccessRead refuses every change. Commands that read run without the right to write.
	AccessRead AccessMode = "read"
	// AccessAsk runs known reads and asks before anything that may change state.
	AccessAsk AccessMode = "ask"
	// AccessFull never asks for ordinary work. Sending something away, publishing, acting on
	// another machine and administrator rights still ask.
	AccessFull AccessMode = "full"
	// AccessOff is the owner's explicit no: no shell and no files at all.
	AccessOff AccessMode = "off"

	// accessEach is what "Ask Every Time" was before v0.3.34: reads ask too. Conversations that
	// had it keep it until the owner chooses again. It shows as Always Ask.
	accessEach AccessMode = "each"
)

// AccessLabels are the names the UI shows.
var AccessLabels = map[AccessMode]string{
	AccessRead: "Read Only",
	AccessAsk:  "Always Ask",
	accessEach: "Always Ask",
	AccessFull: "Full Access",
	AccessOff:  "Files and shell off",
}

// ParseAccess checks a level name the owner chose.
func ParseAccess(s string) (AccessMode, error) {
	switch m := AccessMode(strings.TrimSpace(s)); m {
	case AccessRead, AccessAsk, AccessFull, AccessOff:
		return m, nil
	}
	return "", fmt.Errorf("unknown access level %q (read, ask, full or off)", s)
}

// oldAccess reads a level stored by v0.3.33 or older: ask, changes, full or off. Nothing it
// answers allows more than the old level did.
func oldAccess(s string) AccessMode {
	switch s {
	case "ask":
		return accessEach
	case "changes":
		return AccessAsk
	case "full":
		return AccessFull
	}
	return AccessOff
}

// OldAccess is oldAccess for the store in internal/cli.
func OldAccess(s string) AccessMode { return oldAccess(s) }

// shown is the level as clients see it.
func (m AccessMode) shown() AccessMode {
	if m == accessEach {
		return AccessAsk
	}
	return m
}

// rank orders levels from most restrictive to most permissive.
func (m AccessMode) rank() int {
	switch m {
	case AccessRead:
		return 1
	case accessEach:
		return 2
	case AccessAsk, "changes": // the second in answers saved by older versions
		return 3
	case AccessFull:
		return 4
	}
	return 0
}

// AccessState is what the access control shows for one session, or for new work: the device,
// the location and the level.
type AccessState struct {
	Session  SessionID `json:"session,omitempty"` // empty: what new work starts with
	Project  SessionID `json:"project,omitempty"` // the same for a Coder task, for older clients
	Revision string    `json:"revision"`
	Node     string    `json:"node"`

	Location      Location       `json:"location"`
	LocationLabel string         `json:"location_label"`
	Locations     []LocationInfo `json:"locations"`
	Mode          AccessMode     `json:"mode"`
	Label         string         `json:"label"`

	Default bool `json:"default,omitempty"` // the owner has not chosen yet
	Older   bool `json:"older,omitempty"`   // carried over from before locations existed
	Busy    bool `json:"busy,omitempty"`    // work is running, so the location cannot change now

	Root      string   `json:"root,omitempty"`      // the folder of this device it works in
	RootKind  string   `json:"root_kind,omitempty"` // "home", "project", "soldrive" or "local"
	ReadOnly  []string `json:"read_only,omitempty"`
	Hidden    []string `json:"hidden,omitempty"`
	Container string   `json:"container,omitempty"`
	Network   bool     `json:"network,omitempty"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"`
	// Always lists the kinds of call the owner allowed for good here. Turning access off clears
	// them.
	Always []string `json:"always,omitempty"`
}

// StoredAccess is what the runner keeps about access outside the sessions themselves.
type StoredAccess struct {
	// New is what new work starts with; empty until the owner chose.
	New WorkChoice
	// Chats is the one level all Chats shared before v0.3.34, for those that still follow it.
	// ChatsChosen is false when the owner had never chosen one.
	Chats       AccessMode
	ChatsChosen bool
	Revision    string
}

// ChatAccess connects the core to the runner's stored choices and the Chat Workbox.
type ChatAccess struct {
	Load func() (StoredAccess, error)
	// Save stores what new work starts with.
	Save func(WorkChoice) error
	// Drive is set when the Workbox folder is the owner's SolDrive, and DriveDir is that folder.
	// A Chat from before levels were chosen asks before it reads it.
	Drive    bool
	DriveDir string
	// Describe fills in the Workbox facts of the panel (root, protected paths, container).
	Describe func(ctx context.Context, s *AccessState)
}

// AccessChange is the owner's new choice. An empty field stays as it is.
type AccessChange struct {
	Location Location   `json:"location,omitempty"`
	Access   AccessMode `json:"access,omitempty"`
	Revision string     `json:"revision,omitempty"`
}

// AccessController is a Core whose locations and access levels the owner can read and set, for
// one session or, with an empty id, for new work.
type AccessController interface {
	Access(ctx context.Context, id SessionID) (AccessState, error)
	SetAccess(ctx context.Context, id SessionID, c AccessChange) (AccessState, error)
}

var _ AccessController = (*Agent)(nil)

var errNoAccess = errors.New("this runner has no access levels (update Raygent there)")

var errAccessMoved = errors.New("the runner or its access changed meanwhile. Look again, then choose")

// oldChats is the level of Chats that follow the shared one from before v0.3.34.
func (a *Agent) oldChats() (AccessMode, bool) {
	a.accessMu.Lock()
	defer a.accessMu.Unlock()
	st, err := a.access.Load()
	if _, ok := AccessLabels[st.Chats]; err != nil || !ok {
		return AccessOff, true
	}
	return st.Chats, st.ChatsChosen
}

// unchosenDrive reports a Chat on a SolDrive whose owner never chose a level for it.
func (s *session) unchosenDriveLocked() bool {
	if s.a.access == nil || !s.a.access.Drive || s.info.Mode != ModeChat || s.info.Access != "" {
		return false
	}
	_, chosen := s.a.oldChats()
	return !chosen
}

// ownModeLocked is the level of the session itself.
func (s *session) ownModeLocked() AccessMode {
	switch {
	case s.info.Access != "":
		return s.info.Access
	case s.info.Mode == ModeChat && s.a.access != nil:
		m, _ := s.a.oldChats()
		return m
	case s.info.Project != "" && s.info.ProjectAccess != "":
		return oldAccess(string(s.info.ProjectAccess))
	}
	return AccessFull
}

// modeLocked is the access level the session's next call is decided at. A scheduled run has the
// level its schedule was made with, and never more than its chat has now. s.mu must be held.
func (s *session) modeLocked() AccessMode {
	m := s.ownModeLocked()
	if s.task != nil && s.task.job != nil {
		if j := s.task.job.access; j != "" && j.rank() < m.rank() {
			return j
		}
	}
	return m
}

func (a *Agent) Access(ctx context.Context, id SessionID) (AccessState, error) {
	if a.access == nil {
		return AccessState{}, errNoAccess
	}
	if id == "" {
		a.accessMu.Lock()
		stored, err := a.access.Load()
		a.accessMu.Unlock()
		c := a.workDefaults(ModeChat)
		st := AccessState{Node: a.node, Location: c.Location, Mode: c.Access.shown(), Default: stored.New.Access == "", Revision: a.accessID + "/new/" + stored.Revision, Available: true}
		if err != nil {
			st.Default, st.Reason = true, "The stored choice could not be read, so new work starts at Always Ask."
		}
		a.describe(ctx, &st, ModeChat, SessionInfo{})
		return st, nil
	}
	s, err := a.owned(id)
	if err != nil {
		return AccessState{}, err
	}
	s.mu.Lock()
	st, info := s.accessStateLocked(), s.info
	s.mu.Unlock()
	a.describe(ctx, &st, info.Mode, info)
	return st, nil
}

func (s *session) accessStateLocked() AccessState {
	m := s.ownModeLocked()
	st := AccessState{Session: s.info.ID, Node: s.a.node, Location: s.ownLocationLocked(), Mode: m.shown(), Label: AccessLabels[m],
		Older: s.info.Location == "" && s.info.Origin == OriginClient, Busy: s.task != nil, Available: true, Always: s.a.approvals.list(s.placeLocked()),
		Revision: s.a.accessID + "/" + string(s.info.ID) + "/" + s.accessRev}
	if s.info.Project != "" {
		st.Project = s.info.ID
	}
	return st
}

// describe adds what the panel says about the location. It may ask Podman, so no lock is held.
func (a *Agent) describe(ctx context.Context, st *AccessState, m Mode, info SessionInfo) {
	st.Label, st.LocationLabel = AccessLabels[st.Mode], LocationLabels[st.Location]
	st.Locations = a.locations(m, info.Project)
	switch {
	case st.Location == OnHost:
		st.Root, st.RootKind, st.Network = info.Project, "project", true
		if info.Project == "" {
			st.Root, st.RootKind = a.toolCfg.HostStart(), "home"
		}
		if why := a.noHost(); why != "" && a.boxLocation(m) != OnHost {
			st.Available, st.Reason = false, why
		}
	case m == ModeChat && a.access.Describe != nil:
		a.access.Describe(ctx, st)
	case info.Project != "":
		st.Root, st.RootKind, st.Network = info.Project, "project", info.ProjectNetwork == "pasta"
	}
	if err := a.checkProject(info, st.Location); info.Project != "" && err != nil && st.Reason == "" {
		st.Available, st.Reason = false, err.Error()
	}
}

func (a *Agent) SetAccess(ctx context.Context, id SessionID, c AccessChange) (AccessState, error) {
	if a.access == nil {
		return AccessState{}, errNoAccess
	}
	if c.Access != "" {
		m, err := ParseAccess(string(c.Access))
		if err != nil {
			return AccessState{}, err
		}
		c.Access = m
	}
	if c.Location != "" {
		l, err := ParseLocation(string(c.Location))
		if err != nil {
			return AccessState{}, err
		}
		c.Location = l
	}
	if id == "" {
		a.accessChange.Lock()
		defer a.accessChange.Unlock()
		return a.setNewWork(ctx, c)
	}
	s, err := a.owned(id)
	if err != nil {
		return AccessState{}, err
	}
	s.mu.Lock()
	before, info := s.accessStateLocked(), s.info
	s.mu.Unlock()
	if c.Revision != "" && c.Revision != before.Revision {
		return AccessState{}, errAccessMoved
	}
	moved := c.Location != "" && c.Location != before.Location
	network := info.ProjectNetwork
	if moved {
		if info.ChatParent != "" {
			return AccessState{}, errors.New("a Coder task that a chat handed over stays in its own container")
		}
		if err := a.checkLocation(c.Location, info.Mode, info.Project); err != nil {
			return AccessState{}, err
		}
		if c.Location == InPodman {
			if network, err = a.bindPodman(ctx, info); err != nil {
				return AccessState{}, fmt.Errorf("the container for this task is not ready, so it stays on %s: %w", LocationLabels[before.Location], err)
			}
		}
	}

	a.accessChange.Lock() // not while a container is being made: that can take minutes
	defer a.accessChange.Unlock()
	s.mu.Lock()
	if s.deleting || s.info.Archived || s.accessStateLocked().Revision != before.Revision {
		s.mu.Unlock()
		return AccessState{}, errAccessMoved
	}
	if moved && s.task != nil {
		s.mu.Unlock()
		return AccessState{}, errors.New("work is running. Stop it or let it finish, then change where it runs")
	}
	was := s.ownModeLocked()
	next := WorkChoice{Location: s.ownLocationLocked(), Access: was}
	if c.Location != "" {
		next.Location = c.Location
	}
	if c.Access != "" {
		next.Access = c.Access
	}
	rev := randomHex(12)
	if err := a.writeEntry(s, entry{Type: entAccess, Text: string(next.Location) + " " + string(next.Access), Reason: network, RequestID: rev}); err != nil {
		s.mu.Unlock()
		return AccessState{}, err
	}
	if next.Access == AccessOff {
		if err := a.approvals.drop(s.placeLocked()); err != nil {
			a.log.Error("standing approvals not cleared", "err", err)
		}
	}
	s.info.Location, s.info.Access, s.info.ProjectNetwork, s.accessRev = next.Location, next.Access, network, rev
	narrowed := next.Access.rank() < was.rank()
	// Widening applies from the next call and answers an open prompt. Narrowing ends what may
	// have been started under the wider level. A move forgets answers given for the other place.
	s.accessChangedLocked(narrowed || moved)
	s.emitLocked(Event{Type: EvAccess, Text: placeLabel(next)})
	contained := narrowed && s.info.Project != "" && next.Location == InPodman
	if contained && s.task != nil {
		s.task.cancel(ErrCanceled)
	}
	s.mu.Unlock()
	a.log.Info("access changed", "session", id, "location", next.Location, "access", next.Access)
	if narrowed {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := a.stopProcesses(stop, id, "stopped because access was narrowed"); err != nil {
			a.log.Warn("commands after narrowing access", "session", id, "err", err)
		}
		if p, ok := a.toolCfg.Sandbox.(approvedProjects); ok && contained && p.StopTask(stop, string(id), info.Project) != nil {
			return AccessState{}, errors.New("the level is saved, but stopping this task's container is unconfirmed. Choose the level again to retry")
		}
	}
	return a.Access(ctx, id)
}

// setNewWork stores what new chats and tasks start with. Running and existing ones keep theirs.
func (a *Agent) setNewWork(ctx context.Context, c AccessChange) (AccessState, error) {
	if a.access.Save == nil {
		return AccessState{}, errNoAccess
	}
	now := a.workDefaults(ModeChat)
	if c.Location != "" {
		now.Location = c.Location
	}
	if c.Access != "" {
		now.Access = c.Access
	}
	if now.Access == AccessOff {
		return AccessState{}, errors.New("choose Read Only, Always Ask or Full Access for new work")
	}
	if now.Location == OnHost {
		if why := a.noHost(); why != "" {
			return AccessState{}, errors.New("Host is not available here: " + why)
		}
	}
	a.accessMu.Lock()
	st, err := a.access.Load()
	if err != nil {
		a.log.Warn("stored access choice", "err", err) // choosing again repairs a damaged one
		err = nil
	}
	if c.Revision != "" && c.Revision != a.accessID+"/new/"+st.Revision {
		err = errAccessMoved
	}
	if err == nil {
		err = a.access.Save(now)
	}
	a.accessMu.Unlock()
	if err != nil {
		return AccessState{}, err
	}
	a.log.Info("access for new work changed", "location", now.Location, "access", now.Access)
	return a.Access(ctx, "")
}

// placeLabel is a choice as the UI writes it: "Host · Full Access".
func placeLabel(c WorkChoice) string {
	return LocationLabels[c.Location] + " · " + AccessLabels[c.Access]
}

const entAccess = "access"

// replayAccess applies a choice from the log. One it cannot read turns access off.
func (s *session) replayAccess(e entry) {
	l, m, _ := strings.Cut(e.Text, " ")
	s.info.Location, s.info.Access, s.accessRev = Location(l), AccessMode(m), e.RequestID
	if LocationLabels[s.info.Location] == "" {
		s.info.Location, s.info.Access = InPodman, AccessOff
	}
	if AccessLabels[s.info.Access] == "" {
		s.info.Access = AccessOff
	}
	if e.Reason != "" {
		s.info.ProjectNetwork = e.Reason
	}
}
