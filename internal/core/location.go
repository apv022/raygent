package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/tools"
)

// Location is where a session's commands and files are on the selected device. It is separate
// from the access level (access.go): one says where, the other how freely. Only the owner sets
// either, and nothing here moves a session by itself (docs/EXECUTION.md).
type Location string

const (
	// OnHost is the device itself, as its ordinary user.
	OnHost Location = "host"
	// InPodman is a rootless container apart from the device.
	InPodman Location = "podman"
)

// LocationLabels are the names the UI shows.
var LocationLabels = map[Location]string{OnHost: "Host", InPodman: "Podman"}

// ParseLocation checks a location name.
func ParseLocation(s string) (Location, error) {
	l := Location(strings.ToLower(strings.TrimSpace(s)))
	if LocationLabels[l] == "" {
		return "", fmt.Errorf("unknown location %q (host or podman)", s)
	}
	return l, nil
}

// LocationInfo is one place a session can work, as the control offers it.
type LocationInfo struct {
	Location  Location `json:"location"`
	Label     string   `json:"label"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"` // why not
	Detail    string   `json:"detail"`           // what it is, in one line
}

// boxLocation is where sessions worked before they had a location of their own: in a container,
// except in a terminal or a box where the shell always was the machine's.
func (a *Agent) boxLocation(m Mode) Location {
	if m != ModeChat && a.toolCfg.Sandbox != nil && a.toolCfg.Sandbox.Mount("") == sandbox.HostMount {
		return OnHost
	}
	return InPodman
}

// locationLocked is where the session's next command runs. A scheduled run keeps the location
// its schedule was made with, whatever the chat uses meanwhile. s.mu must be held.
func (s *session) locationLocked() Location {
	if s.task != nil && s.task.job != nil {
		if l := s.task.job.location; l != "" {
			return l
		}
		return s.a.boxLocation(s.info.Mode)
	}
	return s.ownLocationLocked()
}

// location is where the session's next call runs.
func (s *session) location() Location {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.locationLocked()
}

func (s *session) ownLocationLocked() Location {
	if s.info.Location != "" {
		return s.info.Location
	}
	return s.a.boxLocation(s.info.Mode)
}

// noHost is why this device has no Host location, "" when it has one.
func (a *Agent) noHost() string {
	if a.toolCfg.Host == nil {
		if a.toolCfg.NoHost != "" {
			return a.toolCfg.NoHost
		}
		return "this device has no shell for Raygent"
	}
	if st := a.toolCfg.Host.Status(); !st.Available {
		return st.Reason
	}
	return ""
}

// locations lists what the control offers for a mode.
func (a *Agent) locations(m Mode, project string) []LocationInfo {
	host := LocationInfo{Location: OnHost, Label: LocationLabels[OnHost], Reason: a.noHost()}
	if host.Available = host.Reason == ""; host.Available {
		host.Detail = "This device itself, as " + a.toolCfg.Host.Name() + ": your files, tools, services and Sol."
	} else {
		host.Detail = "This device itself, as your normal user."
	}
	box := LocationInfo{Location: InPodman, Label: LocationLabels[InPodman], Available: true}
	switch {
	case m == ModeChat && a.toolCfg.Runner == nil, m != ModeChat && (a.toolCfg.Sandbox == nil || a.boxLocation(m) == OnHost):
		box.Available, box.Reason = false, "no container runner is set up on this device"
	}
	switch {
	case m == ModeChat:
		box.Detail = "A container apart from the device, offline, with SolDrive at /work."
	case project != "":
		box.Detail = "A container of this task alone, with the project at /work and internet access."
	default:
		box.Detail = "A container apart from the device."
	}
	return []LocationInfo{host, box}
}

func (a *Agent) checkLocation(l Location, m Mode, project string) error {
	for _, x := range a.locations(m, project) {
		if x.Location == l {
			if !x.Available {
				return fmt.Errorf("%s is not available on %s: %s", x.Label, a.node, x.Reason)
			}
			return nil
		}
	}
	return fmt.Errorf("unknown location %q", l)
}

// WorkChoice is a location and an access level together.
type WorkChoice struct {
	Location Location   `json:"location,omitempty"`
	Access   AccessMode `json:"access,omitempty"`
}

// newChoice is what a new session starts with: what it asks for, else what the owner chose for
// new work on this device, else Host and Always Ask.
func (a *Agent) newChoice(ns NewSession, mode Mode) (WorkChoice, error) {
	c := WorkChoice{Location: a.boxLocation(mode), Access: AccessFull}
	switch {
	case ns.Dispatch != nil, ns.Origin != OriginClient, ns.Parent != "":
		// A task the owner reviewed for its container, or work of another device: unchanged.
	case ns.ProjectAccess != "" && ns.Location == "":
		// A client from before locations. Its owner saw a project container.
		c = WorkChoice{Location: InPodman, Access: oldAccess(string(ns.ProjectAccess))}
	case a.access != nil:
		c = a.workDefaults(mode)
		if ns.Unplaced {
			c.Location = a.boxLocation(mode) // its owner saw a container there and cannot see another place
		}
	}
	if ns.Location != "" {
		l, err := ParseLocation(string(ns.Location))
		if err != nil {
			return c, err
		}
		c.Location = l
	}
	if ns.Access != "" {
		m, err := ParseAccess(string(ns.Access))
		if err != nil {
			return c, err
		}
		c.Access = m
	}
	if c.Location == InPodman && a.boxLocation(mode) == InPodman || a.access == nil && ns.Location == "" {
		return c, nil // the container says itself what is wrong when it is used
	}
	return c, a.checkLocation(c.Location, mode, ns.Project)
}

// workDefaults is the owner's choice for new work on this device. Where there is no Host, new
// work starts in Podman, and the control says so before anything runs.
func (a *Agent) workDefaults(mode Mode) WorkChoice {
	a.accessMu.Lock()
	st, err := a.access.Load()
	a.accessMu.Unlock()
	c := st.New
	if err != nil || c.Access == "" {
		c = WorkChoice{Access: AccessAsk}
	}
	if c.Location == "" {
		c.Location = OnHost
	}
	if c.Location == OnHost && st.New.Location == "" && a.noHost() != "" {
		c.Location = InPodman
	}
	if a.boxLocation(mode) == OnHost {
		c.Location = OnHost
	}
	return c
}

// projectReady checks that a Coder session can still work on its project where it is.
func (a *Agent) checkProject(info SessionInfo, at Location) error {
	if info.Mode == ModeChat || info.Project == "" {
		return nil
	}
	if at == OnHost {
		if st, err := os.Stat(info.Project); err != nil || !st.IsDir() {
			return errors.New("the project folder " + info.Project + " is not available on this device")
		}
		return nil
	}
	p, ok := a.toolCfg.Sandbox.(projectSandbox)
	if !ok {
		return errors.New("reopen the project on its original Coder runner")
	}
	return p.Check(string(info.ID), info.Project)
}

// hostProject is a folder the owner chose for work on Host: any folder their user can open.
func hostProject(dir string) (string, error) {
	if home, _ := os.UserHomeDir(); home != "" && (dir == "~" || strings.HasPrefix(dir, "~/")) {
		dir = home + dir[1:]
	}
	r, err := tools.ResolvePath("/", dir)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(r); err != nil {
		return "", fmt.Errorf("project folder: %w", err)
	} else if !st.IsDir() {
		return "", errors.New("the project is not a folder: " + dir)
	}
	return r, nil
}

// placeText tells the model where its commands run now and how freely. s.mu must be held.
func (a *Agent) placeText(s *session) string {
	if s.tool("shell") == nil {
		return ""
	}
	var b strings.Builder
	m := s.modeLocked()
	drive := ""
	if a.access != nil {
		drive = a.access.DriveDir
	}
	switch at := s.locationLocked(); {
	case m == AccessOff:
		b.WriteString("Files and shell: the owner turned them off here.\n")
		return b.String()
	case at == OnHost:
		who := ""
		if a.toolCfg.Host != nil {
			who = " as the user " + a.toolCfg.Host.Name()
		}
		fmt.Fprintf(&b, "Commands and files: HOST. They run on %s itself%s, with that user's files, installed tools, systemctl --user services, the sol command and services on 127.0.0.1. Manage them with their own commands, for example sol service list, sol service remove NAME, systemctl --user restart NAME, journalctl --user -u NAME; sol help lists what Sol does. A request about another of the owner's devices needs a chat on that device: say so in one line.", oneLine(a.node, 60), who)
		switch {
		case s.info.Project != "":
			fmt.Fprintf(&b, " The project is %s and you start there.", oneLine(s.info.Project, 200))
		case drive != "":
			fmt.Fprintf(&b, " The owner's SolDrive is %s.", oneLine(drive, 200))
		}
	default:
		b.WriteString("Commands and files: PODMAN, a container apart from the device. It cannot reach the device's systemd, its Sol daemon or services on its 127.0.0.1: work that needs those needs Host, which only the owner chooses with the location control.")
		switch {
		case s.info.Project != "":
			b.WriteString(" The project is at /work, and nothing else of the device is there.")
			if s.info.ProjectNetwork == "none" {
				b.WriteString(" It is offline.")
			}
		case s.info.Mode == ModeChat && drive != "":
			b.WriteString(" /work is the owner's SolDrive, /scratch is private to this device. It is offline.")
		case s.info.Mode == ModeChat:
			b.WriteString(" /work is a folder on this device. It is offline.")
		}
	}
	b.WriteString("\nAccess: " + AccessLabels[m] + ". " + accessMeaning[m] + "\n")
	return b.String()
}

var accessMeaning = map[AccessMode]string{
	AccessRead: "Looking runs, every change is refused. Say what you would change; do not look for a way around it.",
	accessEach: "Every call waits for the owner.",
	AccessAsk:  "Known reads run, each change waits for the owner's yes.",
	AccessFull: "Do the work without asking first: commands, files, tools installed for the user, user services and Sol app setup. Only sending something private away, publishing, acting on other machines and administrator rights wait for the owner.",
	AccessOff:  "Files and shell are off.",
}

// bindPodman prepares a Coder project's own container for a session that moves into Podman.
func (a *Agent) bindPodman(ctx context.Context, info SessionInfo) (string, error) {
	p, ok := a.toolCfg.Sandbox.(projectSandbox)
	if !ok || info.Mode == ModeChat {
		return "", nil
	}
	if info.Project == "" {
		return "", errors.New("this task has no project folder to open in a container")
	}
	if p.Check(string(info.ID), info.Project) == nil {
		return info.ProjectNetwork, nil
	}
	ctx, stop := context.WithTimeout(ctx, 15*time.Minute) // the first one builds the image
	defer stop()
	if _, err := p.Bind(ctx, string(info.ID), info.Project); err != nil {
		return "", err
	}
	if n, ok := p.(interface{ NewProjectNetwork() string }); ok {
		return n.NewProjectNetwork(), nil
	}
	return "", nil
}
