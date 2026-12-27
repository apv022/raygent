package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// What a command may not do, or only with the owner, beyond the question of sending something
// away (outbound.go). All of it reads the command's words, so it guards against mistakes and
// against a plain request; it is not a wall around a program. docs/EXECUTION.md says what is left.

// elevated names each command of a script that asks for administrator rights. Raygent never
// takes them silently: these ask at every access level.
func elevated(cmds []shellCommand) []string {
	var out []string
	add := func(c shellCommand) {
		s := strings.Join(c.literal, " ")
		if i := slices.IndexFunc(c.literal, func(w string) bool { return !isAssignment(w) }); i > 0 {
			s = strings.Join(c.literal[i:], " ")
		}
		if s = "as administrator: " + s; !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, c := range cmds {
		if root(c) {
			add(c)
		}
	}
	return out
}

func root(c shellCommand) bool {
	for i, w := range c.literal {
		switch base(w) {
		case "sudo", "doas", "pkexec", "su", "run0", "sudoedit":
			// The word starts a command only at the front or behind wrappers.
			rest := unwrapTo(c.literal, i)
			if !rest {
				continue
			}
			args := c.literal[i+1:]
			if len(args) == 1 && (args[0] == "--version" || args[0] == "-V" || args[0] == "--help" || args[0] == "-h" || args[0] == "-k" || args[0] == "-K") {
				return false
			}
			return true
		}
	}
	if len(c.args) == 0 {
		return false
	}
	name, args := base(c.args[0]), c.args[1:]
	flags, rest := operands(args, "-n", "--lines", "-o", "--output", "-H", "--host", "-M", "--machine", "-t", "--type", "-p", "--property", "-s", "--signal")
	switch name {
	case "systemctl":
		// The device's own services belong to root; --user are the owner's.
		return !hasFlag(flags, "--user", "--help", "--version") && !slices.Contains(systemctlReads, first(rest)) && len(rest) > 0
	case "reboot", "shutdown", "poweroff", "halt":
		return true
	case "setcap", "visudo", "useradd", "usermod", "userdel", "groupadd", "passwd", "chpasswd", "chown", "mount", "umount", "insmod", "modprobe", "sysctl":
		if name == "chown" || name == "mount" || name == "sysctl" { // these work for a normal user in harmless ways
			return false
		}
		return len(args) > 0
	}
	return false
}

// unwrapTo reports whether word i of a command is where a command starts: at the front, or
// after words that only start another one.
func unwrapTo(words []string, i int) bool {
	if i == 0 {
		return true
	}
	probe := append(slices.Clone(words[:i]), "raygent-probe")
	got := unwrap(probe)
	return len(got) == 1 && got[0] == "raygent-probe"
}

var systemctlReads = []string{"", "status", "show", "cat", "list-units", "list-unit-files", "list-timers", "list-sockets", "list-jobs", "list-dependencies", "is-active", "is-enabled", "is-failed", "is-system-running", "get-default", "help"}

// solOwner are sol commands only the owner runs: through them Raygent could answer its own
// requests, make itself keys or replace this device's identity.
func solOwner(args []string) string {
	_, rest := operands(args, "--dir", "--person", "--device", "--to", "--with", "--port", "--name")
	if len(rest) == 0 || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		return ""
	}
	sub := ""
	if len(rest) > 1 {
		sub = rest[1]
	}
	switch rest[0] {
	case "do":
		return "Run app actions with sol_do: it knows which ones an app wants the owner to approve."
	case "inbox":
		if sub != "" && sub != "list" {
			return "Only the owner answers the Sol Inbox."
		}
	case "agent":
		if sub != "" && sub != "list" {
			return "Only the owner makes, renews or revokes agent keys."
		}
	case "init", "restore", "reset", "recover-history", "backup":
		return "Setting up, restoring and resetting Sol are the owner's to do. Tell them the command."
	case "open":
		return "That makes a signed-in link for the owner's browser. Ask them to open the app in Sol."
	}
	return ""
}

// refusal is why a script cannot run in this place whatever the owner answers, "" when it can
// be tried.
func (p *place) refusal(cmds []shellCommand) string {
	for _, c := range cmds {
		if len(c.literal) == 0 || base(c.literal[0]) == "command" || base(c.literal[0]) == "which" {
			continue
		}
		name, args := base(c.args[0]), c.args[1:]
		if !p.host() {
			if why := deviceOnly(name); why != "" {
				return "This chat works in Podman, a container apart from the device, and " + why + " Approving it again would change nothing. Tell the owner that this step needs Host, which they choose with the location control of this chat. Do the parts that work in the container first."
			}
			continue
		}
		switch name {
		case "sol":
			if why := solOwner(args); why != "" {
				return why
			}
		case "raygent":
			if !strings.Contains(c.args[0], "/") {
				_, rest := operands(args)
				switch first(rest) {
				case "run", "tui", "web", "ask", "jobs", "schedules", "chatgpt":
					return "Raygent does not start or steer itself from its own shell. Use the schedule tool for schedules."
				}
			}
		}
	}
	if p.host() {
		if f := p.privateIn(cmds); f != "" {
			return f + " is private to Raygent: its keys, rules, access choices and the logs of other chats. The owner changes those in Settings."
		}
	}
	return ""
}

// deviceOnly says what of the device a command needs that no container has.
func deviceOnly(name string) string {
	switch name {
	case "systemctl", "journalctl", "loginctl", "systemd-run", "hostnamectl", "timedatectl", "busctl":
		return "it has no systemd: " + name + " talks to the device's own services, which a container cannot reach."
	case "sol":
		return "the Sol daemon runs on the device, where a container cannot reach it. The sol_find and sol_do tools work from here for apps."
	}
	return ""
}

// privateIn finds a word of the script that names a file no tool may touch here.
func (p *place) privateIn(cmds []shellCommand) string {
	home, _ := os.UserHomeDir()
	for _, c := range cmds {
		for _, w := range c.args {
			if _, v, ok := strings.Cut(w, "="); ok && !strings.HasPrefix(w, "/") {
				w = v
			}
			w = strings.TrimPrefix(w, "@")
			for _, h := range []string{"~/", "$HOME/", "${HOME}/", "$home/"} {
				if rest, ok := strings.CutPrefix(w, h); ok {
					w = filepath.Join(home, rest)
				}
			}
			if !filepath.IsAbs(w) || len(w) > 4096 {
				continue
			}
			r, err := ResolvePath("/", w)
			if err != nil {
				continue
			}
			if p.cfg.checkHost(r, false) != nil {
				return w
			}
		}
	}
	return ""
}
