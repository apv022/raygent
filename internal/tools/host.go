package tools

import (
	"crypto/sha256"
	"fmt"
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
		if strings.TrimSpace(c.code) != "" {
			s += fmt.Sprintf(" with the text %x", sha256.Sum256([]byte(c.code)))[:23] // what it is given matters as much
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
	if len(args) == 1 && (args[0] == "--help" || args[0] == "--version") {
		return false
	}
	flags, rest := operands(args, "-n", "--lines", "-o", "--output", "-H", "--host", "-M", "--machine", "-t", "--type", "-p", "--property", "-s", "--signal")
	switch name {
	case "systemctl":
		// The device's own services belong to root; --user are the owner's.
		if m := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-M") || strings.HasPrefix(a, "--machine") }); m >= 0 && strings.Contains(strings.Join(args[m:], " "), "root@") {
			return true
		}
		return !hasFlag(flags, "--user", "--help", "--version") && !slices.Contains(systemctlReads, first(rest)) && len(rest) > 0
	case "reboot", "shutdown", "poweroff", "halt":
		return true
	case "systemd-run":
		return !hasFlag(flags, "--user")
	case "service":
		return len(rest) > 1 && rest[1] != "status"
	case "machinectl":
		return len(rest) > 0 && !slices.Contains([]string{"list", "status", "show", "list-images", "image-status", "show-image"}, rest[0])
	case "hostnamectl", "timedatectl", "localectl":
		return strings.HasPrefix(first(rest), "set-") || name == "hostnamectl" && slices.Contains([]string{"hostname", "icon-name", "chassis", "deployment", "location"}, first(rest)) && len(rest) > 1
	case "docker":
		// Its daemon is root: these hand the whole device to the container.
		for i, a := range args {
			v := ""
			if (a == "-v" || a == "--volume" || a == "--mount") && i+1 < len(args) {
				v = args[i+1]
			} else if _, x, ok := strings.Cut(a, "="); ok && (strings.HasPrefix(a, "--volume=") || strings.HasPrefix(a, "--mount=")) {
				v = x
			} else if x, ok := strings.CutPrefix(a, "-v"); ok {
				v = strings.TrimPrefix(x, "=")
			}
			if a == "--privileged" || strings.HasPrefix(v, "/:") || strings.HasPrefix(v, "/etc:") || strings.Contains(v, "source=/,") || strings.Contains(v, "src=/,") {
				return true
			}
		}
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
func (p *place) refusal(s *Session, cmds []shellCommand) string {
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
			// One built in the folder it works in is a program under test.
			if n := c.args[0]; !strings.Contains(n, "/") || filepath.IsAbs(n) && !within(p.dir(s), n) {
				_, rest := operands(args)
				switch first(rest) {
				case "run", "tui", "web", "ask", "jobs", "schedules", "chatgpt":
					return "Raygent does not start or steer itself from its own shell. Use the schedule tool for schedules."
				}
			}
		}
	}
	if p.host() {
		if f := p.privateIn(p.dir(s), cmds); f != "" {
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

// fileWriters change the files they are given.
var fileWriters = map[string]bool{"tee": true, "mv": true, "rm": true, "rmdir": true, "ln": true, "touch": true, "truncate": true, "dd": true, "mkdir": true, "chmod": true, "chown": true, "shred": true, "patch": true, "unlink": true}

// privateIn finds a file in the script's words that no tool may touch here. A command that only
// reads is held to what the read tool may open, any other to what the write tool may change. dir
// is where the script starts.
func (p *place) privateIn(dir string, cmds []shellCommand) string {
	home, _ := os.UserHomeDir()
	private := func(w string, write bool) bool {
		w = strings.TrimPrefix(w, "@")
		if w == "" || strings.HasPrefix(w, "-") || len(w) > 4096 {
			return false
		}
		for _, h := range []string{"~", "$HOME", "${HOME}"} {
			if rest, ok := strings.CutPrefix(w, h); ok && (rest == "" || rest[0] == '/') {
				w = home + rest
			}
		}
		r, err := ResolvePath(dir, w)
		return err == nil && p.cfg.checkHost(r, write) != nil
	}
	for _, c := range cmds {
		for _, f := range c.from {
			if private(f, false) {
				return f
			}
		}
		for _, f := range c.to {
			if private(f, true) {
				return f
			}
		}
		name, args := base(c.args[0]), c.args[1:]
		write := fileWriters[name] || (name == "sed" || name == "perl") && slices.ContainsFunc(args, func(a string) bool {
			return a == "--in-place" || shortOption(a, "i")
		})
		if name == "cd" {
			if len(args) > 0 && !strings.Contains(args[0], "$") {
				d := args[0]
				if rest, ok := strings.CutPrefix(d, "~"); ok {
					d = home + rest
				}
				if !filepath.IsAbs(d) {
					d = filepath.Join(dir, d)
				}
				dir = d
			}
			continue
		}
		into := -1 // where cp and the like write
		if name == "cp" || name == "rsync" || name == "install" {
			for i, a := range args {
				if t, ok := strings.CutPrefix(a, "--target-directory="); ok && private(t, true) {
					return t
				}
				if (a == "-t" || a == "--target-directory") && i+1 < len(args) {
					into = i + 1
					break
				}
				if !strings.HasPrefix(a, "-") {
					into = i
				}
			}
		}
		for i, w := range args {
			if _, v, ok := strings.Cut(w, "="); ok && !strings.HasPrefix(w, "/") {
				w = v
			}
			if private(w, write || i == into) {
				return w
			}
		}
	}
	return ""
}
