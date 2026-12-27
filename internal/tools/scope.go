package tools

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Classify settles what a prepared call can do, for the access levels. It is the one place
// that turns a tool's own answer into the effect the policy uses, so Chat, Coder, the terminal,
// voice, remote and scheduled turns all agree. A tool's own claim is only ever made stricter
// here, except for calls whose name says plainly that they read.
func Classify(name, args string, p *Prepared) Effect {
	switch p.Rule.Tool {
	case "shell":
		// The same command means the same thing in every box, online or not.
		if len(outwardCalls(name, args, p.Env)) > 0 {
			return EffectExternal
		}
		if p.Effect == EffectAdmin {
			return EffectAdmin
		}
		if p.Effect == EffectExternal && ScriptOf(name, args) != "" {
			return EffectChange
		}
	case "sol":
		if p.Effect == EffectRead {
			return EffectRead // the tool knows the action's own description
		}
		if p.Effect == EffectExternal {
			return EffectExternal
		}
		return SolEffect(p.Rule.Cmd)
	case "fetch":
		switch strings.ToUpper(p.Rule.Method) {
		case "", "GET", "HEAD":
			// A lookup. PublicLookup says it is an ordinary public address; anything else is
			// still only a GET, which Always Ask reviews and Full Access does not.
			if p.PublicLookup || p.Effect == EffectRead || name == "fetch" {
				return EffectRead
			}
			return EffectChange
		}
		return EffectExternal
	case "read":
		if p.Effect == EffectChange && p.ConfirmOnce == "" {
			return EffectRead
		}
	case "delegate":
		if name == "delegate" {
			return EffectExternal // another device does the work, outside this chat's folder
		}
	}
	return p.Effect
}

// outwardCalls lists the outward acts of a shell-like call, also in its other language.
func outwardCalls(name, args string, env map[string]string) []string {
	script := ScriptOf(name, args)
	var in struct{ Language string }
	_ = json.Unmarshal([]byte(args), &in)
	if name == "run" && in.Language != "sh" {
		if s := outward(shellCommand{args: []string{"python3"}, code: script}); s != "" {
			return []string{s}
		}
		return nil
	}
	return OutboundScopes(script, env)
}

// Scope is what one approval covers: every part must be approved for a call to pass.
type Scope struct {
	Parts []string // stable keys, compared exactly
	Label string   // the same in words, shown before the owner says yes
	// Rest are the ordinary commands beside one that is sent out or run as administrator. A level
	// that asks for ordinary commands too must have an answer for them as well (All).
	Rest []string
}

// All is the scope with its ordinary commands, for levels that ask about those.
func (s Scope) All() Scope {
	if len(s.Rest) == 0 {
		return s
	}
	names := make([]string, len(s.Rest))
	for i, r := range s.Rest {
		names[i] = strings.TrimPrefix(r, "run ")
	}
	return Scope{Parts: slices.Concat(s.Parts, s.Rest), Label: s.Label + ", and commands: " + strings.Join(names, ", ")}
}

// ApprovalScope says what "for this task" and "always" cover for this call: commands of the
// same kind, edits, an action, a host. A call too particular to generalise covers only itself.
func ApprovalScope(name, args string, p *Prepared, effect Effect) Scope {
	exact := func(label string) Scope {
		return Scope{Parts: []string{fmt.Sprintf("%s exactly %x", name, sha256.Sum256([]byte(args)))}, Label: label}
	}
	one := func(s string) Scope { return Scope{Parts: []string{s}, Label: s} }
	var raw map[string]json.RawMessage
	_ = json.Unmarshal([]byte(args), &raw)
	field := func(k string) string {
		var v string
		_ = json.Unmarshal(raw[k], &v)
		return v
	}
	switch p.Rule.Tool {
	case "shell":
		script := ScriptOf(name, args)
		if script == "" {
			return one(name)
		}
		if effect == EffectRead {
			return one("read-only commands")
		}
		if lang := field("language"); name == "run" && lang != "sh" && effect != EffectExternal {
			return exact("this exact script")
		}
		cmds := scanShell(script, p.Env)
		plain := slices.DeleteFunc(slices.Clone(cmds), func(c shellCommand) bool { return outward(c) != "" || root(c) })
		run := func(parts []string) []string {
			keys := make([]string, len(parts))
			for i, s := range parts {
				keys[i] = "run " + s
			}
			return keys
		}
		if effect == EffectExternal || effect == EffectAdmin {
			// Everything the call sends out or does as administrator, so that a yes to the one
			// never carries the other.
			out, admin := outwardCalls(name, args, p.Env), elevated(cmds)
			if len(out)+len(admin) == 0 {
				return exact("this exact command")
			}
			s := Scope{Parts: run(admin), Label: strings.Join(slices.Concat(out, admin), ", ")}
			for _, o := range out {
				s.Parts = append(s.Parts, "send "+o)
			}
			if name == "run" && field("language") != "sh" {
				s.Rest = exact("this exact script").Parts
			} else if quiet(plain) {
				// cd, reads and the like need no answer
			} else if rest, ok := commandScopes(script, plain); ok {
				s.Rest = run(rest)
			} else {
				s.Rest = exact("this exact command").Parts
			}
			return s
		}
		parts, ok := commandScopes(script, plain)
		if !ok || len(parts) == 0 {
			return exact("this exact command")
		}
		return Scope{Parts: run(parts), Label: "commands: " + strings.Join(parts, ", ")}
	case "write", "edit":
		if name == "memory" {
			return one("memory changes")
		}
		return Scope{Parts: []string{"edit files"}, Label: "file edits"}
	case "read":
		return one(name)
	case "sol":
		cmd := p.Rule.Cmd
		if len(cmd) >= 2 && cmd[0] == "do" {
			s := cmd[1]
			if effect != EffectExternal {
				return one(s)
			}
			who, found := recipients(raw["args"])
			if person := field("person"); person != "" {
				who, found = append(who, person), true
			}
			if !found {
				return exact(s + " with exactly these details")
			}
			sort.Strings(who)
			return one(s + " to " + strings.Join(who, ", "))
		}
		if effect == EffectExternal || len(cmd) == 0 {
			return exact("this exact Sol command")
		}
		return one("sol " + strings.Join(cmd[:min(2, len(cmd))], " "))
	case "fetch":
		if effect == EffectExternal {
			return one(p.Rule.Method + " to " + p.Rule.Host)
		}
		return one("read " + p.Rule.Host)
	case "delegate":
		return one(name + " to " + p.Rule.Node)
	}
	return one(name + " " + effect.String())
}

// ScriptOf is ShellText for a call of the tool name: only the field that this tool runs counts, so
// a stray one beside it cannot speak for the call. Tools that run no script have none.
func ScriptOf(name, args string) string {
	var in struct{ Command, Script, Input, Stdin any } // read like the tools read theirs
	if json.Unmarshal([]byte(args), &in) != nil {
		return ""
	}
	only := map[string]any{"stdin": in.Stdin}
	switch name {
	case "shell":
		only["command"] = in.Command
	case "run":
		only["script"] = in.Script
	case "process":
		only["input"] = in.Input
	}
	b, _ := json.Marshal(only)
	return ShellText(string(b))
}

// ShellText is the script a shell-like call would run, "" when it has none. What a call types
// into a command counts: `bash` with a script as its input runs that script.
func ShellText(args string) string {
	var in struct{ Command, Script, Cmd, Input, Stdin any }
	if json.Unmarshal([]byte(args), &in) != nil {
		return ""
	}
	stdin, _ := in.Stdin.(string)
	for _, v := range []any{in.Command, in.Script, in.Cmd, in.Input} {
		switch v := v.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				if stdin != "" {
					v += " <<'RAYGENT_STDIN'\n" + stdin + "\nRAYGENT_STDIN\n"
				}
				return v
			}
		case []any:
			var words []string
			for _, w := range v {
				words = append(words, "'"+strings.ReplaceAll(fmt.Sprint(w), "'", `'\''`)+"'")
			}
			return strings.Join(words, " ")
		}
	}
	return ""
}

func recipients(args json.RawMessage) (who []string, found bool) {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return nil, false
	}
	for _, k := range []string{"person", "people", "to", "recipient", "recipients", "with", "chat", "conversation", "group", "channel", "contact", "email", "emails", "attendees", "room"} {
		if v, ok := m[k]; ok && v != nil && v != "" {
			b, _ := json.Marshal(v)
			who, found = append(who, strings.Trim(string(b), `"`)), true
		}
	}
	return who, found
}

// Commands whose first word says too little: the subcommand is part of the kind.
var subcommandTools = map[string]bool{"git": true, "npm": true, "pnpm": true, "yarn": true, "bun": true, "cargo": true, "go": true, "docker": true, "podman": true,
	"pip": true, "pip3": true, "uv": true, "poetry": true, "apt": true, "apt-get": true, "dnf": true, "apk": true, "pacman": true, "brew": true, "make": true, "just": true,
	"npx": true, "bunx": true, "rustup": true, "systemctl": true, "gem": true, "bundle": true, "gradle": true, "gradlew": true, "mvn": true, "cmake": true, "ninja": true, "gh": true,
	"kubectl": true, "helm": true, "terraform": true, "flutter": true, "dotnet": true, "deno": true, "sol": true, "composer": true, "sqlite3": true}

// Commands that can do almost anything or destroy a lot: only the exact call is approved.
var exactCommands = map[string]bool{"rm": true, "rmdir": true, "dd": true, "mkfs": true, "shred": true, "truncate": true, "chown": true, "chmod": true, "kill": true, "pkill": true, "killall": true,
	"eval": true, "source": true, ".": true, "su": true, "crontab": true, "mount": true, "umount": true, "reboot": true, "shutdown": true}

var interpreters = map[string]bool{"python": true, "python3": true, "node": true, "ruby": true, "perl": true, "php": true, "lua": true, "Rscript": true, "sh": true, "bash": true, "zsh": true, "dash": true}

// quiet reports commands that change nothing by themselves.
func quiet(cmds []shellCommand) bool {
	return !slices.ContainsFunc(cmds, func(c shellCommand) bool {
		check := readOnlyCommands[base(c.args[0])]
		return !steps[base(c.args[0])] && (check == nil || !check(c.args[1:])) || slices.ContainsFunc(c.to, func(f string) bool { return f != "/dev/null" })
	})
}

// steps are words of a script that do nothing outside it.
var steps = map[string]bool{"cd": true, "export": true, "set": true, "fi": true, "done": true, "esac": true, "}": true, "for": true, "case": true, "wait": true, "exit": true, "sleep": true}

// commandScopes lists the kinds of command among cmds of a script that change something. ok is
// false when a part has no name to approve by.
func commandScopes(script string, cmds []shellCommand) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, c := range cmds {
		name, args := base(c.args[0]), c.args[1:]
		if strings.ContainsAny(c.args[0], "$*?`") || name == "" {
			return nil, false
		}
		if name == ":" && len(c.to) > 0 {
			return nil, false // it only empties a file
		}
		if steps[name] {
			continue
		}
		if check, ok := readOnlyCommands[name]; ok && check(args) && !strings.Contains(script, ">") {
			continue
		}
		if len(c.literal) > 0 && (base(c.literal[0]) == "sudo" || base(c.literal[0]) == "doas") {
			add("exactly: " + strings.Join(c.literal, " "))
			continue
		}
		switch {
		case exactCommands[name]:
			add("exactly: " + strings.Join(c.args, " "))
		case interpreters[name]:
			if strings.TrimSpace(c.code) != "" {
				if name == "sh" || name == "bash" || name == "zsh" || name == "dash" {
					continue // its own commands are listed
				}
				return nil, false
			}
			if len(args) > 1 && args[0] == "-m" {
				add(name + " -m " + args[1])
			} else if _, rest := operands(args); len(rest) > 0 && !strings.Contains(rest[0], "$") {
				add(name + " " + rest[0])
			} else {
				return nil, false
			}
		case subcommandTools[name]:
			_, rest := operands(args, "-C", "-c", "--prefix", "-f", "--manifest-path")
			if name == "git" && len(rest) == 0 {
				continue
			}
			sub := first(rest)
			if (sub == "run" || sub == "exec" || sub == "x" || sub == "tool") && len(rest) > 1 {
				sub += " " + rest[1]
			}
			add(strings.TrimSpace(name + " " + sub))
		default:
			add(name)
		}
	}
	if len(out) == 0 && strings.TrimSpace(script) != "" {
		return nil, false
	}
	sort.Strings(out)
	return out, true
}
