package sollink

import (
	"cmp"
	"fmt"
	"strings"
	"time"
)

func (s EnvService) String() string {
	out := s.Name + " on " + s.Device
	if s.Address != "" {
		out += " at " + s.Address
	}
	if s.HTTP {
		out += " (web)"
	}
	return out
}

// Describe names a device with its state.
func (d EnvDevice) Describe(here bool) string {
	var p []string
	switch {
	case here:
		p = append(p, "this device")
	case d.Online:
		p = append(p, "reachable")
	default:
		p = append(p, "offline")
	}
	if d.Anchor {
		p = append(p, "Anchor")
	}
	if len(d.Apps) > 0 {
		p = append(p, "hosts "+strings.Join(d.Apps, ", "))
	}
	return d.Name + " (" + strings.Join(p, ", ") + ")"
}

// label is an app in one short phrase: what it is for, or its first actions when it never said.
func (a EnvApp) label(n int) string {
	about := a.Description
	if about == "" && len(a.Verbs) > 0 {
		about = "actions such as " + strings.Join(a.Verbs[:min(4, len(a.Verbs))], ", ")
	}
	out := a.ID
	if about != "" {
		out += ": " + oneLine(about, n)
	}
	switch {
	case a.Reads+a.Changes == 0:
		out += " (no actions)"
	default:
		out += fmt.Sprintf(" (%d reads, %d changes", a.Reads, a.Changes)
		if a.State == "stopped" {
			out += ", not running"
		}
		out += ")"
	}
	return out
}

// Overview is the owner's Sol in a few lines, for the prompt and for sol_find with no query.
// It holds no ids, addresses with credentials, tokens or keys.
func (e Env) Overview() string {
	var b strings.Builder
	if e.Device.Name != "" {
		fmt.Fprintf(&b, "This device: %s", e.Device.Name)
		if e.Device.Anchor {
			b.WriteString(" (Anchor)")
		}
		if e.Me != "" {
			b.WriteString(". Owner: " + oneLine(e.Me, 60))
		}
		b.WriteString(".\n")
	}
	if len(e.Devices) > 0 {
		var p []string
		for _, d := range e.Devices[:min(12, len(e.Devices))] {
			p = append(p, d.Describe(false))
		}
		if n := len(e.Devices) - len(p); n > 0 {
			p = append(p, fmt.Sprintf("and %d more", n))
		}
		b.WriteString("Other devices: " + strings.Join(p, "; ") + ".\n")
	}
	if len(e.Apps) > 0 {
		b.WriteString("Apps here:\n")
		for i, a := range e.Apps {
			if i == 30 {
				fmt.Fprintf(&b, "- and %d more (sol_find)\n", len(e.Apps)-i)
				break
			}
			b.WriteString("- " + a.label(90) + "\n")
		}
	}
	if len(e.Services) > 0 {
		var p []string
		for _, s := range e.Services[:min(10, len(e.Services))] {
			p = append(p, s.String())
		}
		if n := len(e.Services) - len(p); n > 0 {
			p = append(p, fmt.Sprintf("and %d more", n))
		}
		b.WriteString("Shared services: " + strings.Join(p, "; ") + ".\n")
	}
	if n := len(e.People); n > 0 {
		on := 0
		for _, p := range e.People {
			if p.Online {
				on++
			}
		}
		fmt.Fprintf(&b, "Contacts: %d, %d online (sol_find finds them by name).\n", n, on)
	}
	if len(e.Missing) > 0 {
		var p []string
		for _, m := range e.Missing {
			p = append(p, m.What+": "+m.Why)
		}
		b.WriteString("Not visible now: " + strings.Join(p, "; ") + ".\n")
	}
	if len(e.Apps) > 0 {
		b.WriteString("Changes in apps: " + e.Changes() + ".\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// Changes says who is asked before an app is changed.
func (e Env) Changes() string {
	switch {
	case e.Key.Ready():
		return "routine ones run directly for " + strings.Join(appScopes(e.Key.Scopes), ", ") + "; Sol asks the owner about others and about deleting"
	case e.Direct:
		return "routine edits run directly; Sol asks the owner in its Inbox about deleting, sharing and anything unusual"
	}
	return "Sol asks the owner in its Inbox about every one, so prefer few calls"
}

func appScopes(s []string) []string {
	var out []string
	for _, x := range s {
		if x == "*" {
			x = "every app"
		}
		if !strings.HasPrefix(x, "person:") {
			out = append(out, strings.TrimSuffix(x, ".*"))
		}
	}
	return out
}

// Report is the full diagnosis: what Raygent sees in Sol, what it does not, why, and what the
// owner can do about it.
func (e Env) Report() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Sol as Raygent sees it (checked %s)\n", e.At.Format("15:04:05"))
	b.WriteString(e.Overview() + "\n")
	if e.AppID != "" {
		fmt.Fprintf(&b, "Registered as: %s, allowed: %s.\n", e.AppID, cmp.Or(strings.Join(e.Scopes, ", "), "nothing"))
	}
	switch {
	case e.Drive != "":
		fmt.Fprintf(&b, "SolDrive: %s (%s).\n", e.Drive, cmp.Or(e.DriveState, "state unknown"))
	case e.AppID != "":
		b.WriteString("SolDrive: the Files app did not say where it is.\n")
	}
	if !e.Command {
		b.WriteString("The sol command is not available to Raygent here, so app names and state are unknown and an agent key cannot be used.\n")
	}
	switch k := e.Key; {
	case k.Ready():
		fmt.Fprintf(&b, "Agent key: ready for %s", strings.Join(appScopes(k.Scopes), ", "))
		if !k.Expires.IsZero() {
			fmt.Fprintf(&b, " until %s", k.Expires.Format(time.DateOnly))
		}
		b.WriteString(".\n")
	default:
		fmt.Fprintf(&b, "Agent key: %s. %s.\n", k.State, k.Reason)
		if c := e.KeyCommand(); c != "" && k.State != "expired" && e.Command {
			b.WriteString("To let routine changes run without a Sol approval each, the owner can run this on this device (leave out any app): " + c + "\n")
		}
	}
	for _, a := range e.Apps {
		if a.State == "stopped" && a.Reads+a.Changes > 0 {
			fmt.Fprintf(&b, "%s is installed but not running: open it in Sol to use its actions.\n", a.ID)
		}
	}
	for _, d := range e.Devices {
		if !d.Online {
			fmt.Fprintf(&b, "%s is offline: nothing there can be used until it is back.\n", d.Name)
		} else if len(d.Apps) > 0 {
			fmt.Fprintf(&b, "%s's own apps (%s) run only from a chat whose runner is %s.\n", d.Name, strings.Join(d.Apps, ", "), d.Name)
		}
	}
	if len(e.Missing) == 0 {
		b.WriteString("Nothing Raygent looks for was refused or timed out.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// KeyCommand is the command that would give Raygent a key for the apps here.
func (e Env) KeyCommand() string {
	var ids []string
	for _, a := range e.Apps {
		if a.Changes > 0 {
			ids = append(ids, a.ID)
		}
	}
	return AgentKeyCommand(ids)
}
