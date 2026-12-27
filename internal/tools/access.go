package tools

import (
	"regexp"
	"slices"
	"strings"
)

// Effect is what a prepared call can do, for the Chat access levels (docs/CHAT-ACCESS.md). The
// core compares it with the owner's chosen level at the execution boundary; the model never
// sets it. The zero value is EffectChange, so a tool that says nothing is never treated as a
// read.
type Effect int

const (
	// EffectChange may write, create, move, delete, install or otherwise change state.
	EffectChange Effect = iota
	// EffectRead only reads. A Workbox read also runs in the read-only view of /work, so a
	// misclassified command still cannot write there.
	EffectRead
	// EffectExternal publishes, shares or transmits data to someone or somewhere outside the
	// runner (invitations, shares, pushes, uploads). Every level asks, unless the owner already
	// answered for that kind of call.
	EffectExternal
	// EffectAdmin asks for administrator rights on the device (sudo and the like). Every level
	// asks, as for EffectExternal.
	EffectAdmin
	// EffectNotes changes one line of Raygent's own notes (memory, a suggestion). The owner
	// gets a receipt and can undo it, so no level asks (accessEach in internal/core still does).
	EffectNotes
)

func (e Effect) String() string {
	switch e {
	case EffectRead:
		return "read"
	case EffectExternal:
		return "external"
	case EffectNotes:
		return "notes"
	case EffectAdmin:
		return "admin"
	}
	return "change"
}

// readOnlyCommands are the commands a Workbox shell line may use and still count as a read.
// Every other command, a path to a command, an assignment, a control word or a function is a
// change. The per-command checks refuse the options that write.
var readOnlyCommands = map[string]func(args []string) bool{
	"ls": anyArgs, "cat": anyArgs, "head": anyArgs, "tail": noFollow, "wc": anyArgs, "du": anyArgs,
	"df": anyArgs, "stat": anyArgs, "pwd": anyArgs, "echo": anyArgs, "printf": noVariable, "id": anyArgs,
	"whoami": anyArgs, "uname": anyArgs, "basename": anyArgs, "dirname": anyArgs, "realpath": anyArgs,
	"readlink": anyArgs, "cut": anyArgs, "tr": anyArgs, "nl": anyArgs, "md5sum": anyArgs,
	"sha1sum": anyArgs, "sha256sum": anyArgs, "sha512sum": anyArgs, "cksum": anyArgs, "test": noVariable,
	"[": noVariable, "true": anyArgs, "false": anyArgs, "grep": anyArgs, "egrep": anyArgs, "fgrep": anyArgs,
	"jq": anyArgs, "column": anyArgs, "rev": anyArgs, "comm": anyArgs, "seq": anyArgs,
	"find": findReadOnly, "sort": sortReadOnly, "uniq": uniqReadOnly, "tree": treeReadOnly,
	"file": fileReadOnly, "date": dateReadOnly, "git": gitReadOnly, "which": anyArgs,
	"command": commandReadOnly, "type": anyArgs,
	// A look at the device: its services, processes, ports and Sol.
	"systemctl": systemctlReadOnly, "journalctl": journalReadOnly, "loginctl": loginctlReadOnly, "ss": ssReadOnly, "ps": anyArgs, "pgrep": anyArgs, "free": anyArgs, "uptime": anyArgs,
	"lsblk": anyArgs, "nproc": anyArgs, "hostname": noArgs, "groups": anyArgs, "printenv": anyArgs, "env": noArgs, "getent": anyArgs,
	"curl": curlReadOnly, "sol": solReadOnly, "go": goReadOnly, "diff": anyArgs, "cmp": anyArgs, "strings": anyArgs, "whereis": anyArgs,
}

func anyArgs([]string) bool { return true }

func noArgs(args []string) bool { return len(args) == 0 }

func systemctlReadOnly(args []string) bool {
	rest, ok := known(args, "alqrT", "notp", "--user --system --all --full --no-pager --no-legend --plain --quiet --failed --value --recursive --reverse --after --before --with-dependencies --show-types --help --version", "--lines --output --type --property --state --legend --timestamp")
	return ok && (len(rest) == 0 || slices.Contains(systemctlReads, rest[0]))
}

func loginctlReadOnly(args []string) bool {
	rest, ok := known(args, "al", "pno", "--all --full --no-pager --no-legend --value --help --version", "--property --lines --output")
	return ok && (len(rest) == 0 || strings.HasPrefix(rest[0], "list-") || strings.HasPrefix(rest[0], "show-") || strings.HasSuffix(rest[0], "-status"))
}

// known splits off options, all of which must be among the ones given: the value of an unknown
// option could pass for the verb. short and long take no value, shortValue and longValue do.
func known(args []string, short, shortValue, long, longValue string) (rest []string, ok bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, _, has := strings.Cut(a, "=")
		switch {
		case !strings.HasPrefix(a, "-"):
			rest = append(rest, a)
		case strings.HasPrefix(a, "--") && slices.Contains(strings.Fields(long), name):
		case strings.HasPrefix(a, "--") && slices.Contains(strings.Fields(longValue), name):
			if !has {
				i++
			}
		case len(a) > 1 && a[1] != '-' && strings.IndexByte(shortValue, a[1]) >= 0:
			if len(a) == 2 {
				i++
			}
		case len(a) > 1 && a[1] != '-' && strings.Trim(a[1:], short) == "":
		default:
			return nil, false
		}
	}
	return rest, true
}

// journalctl also rotates, trims and sets up its files.
func journalReadOnly(args []string) bool {
	for _, a := range args {
		if shortOption(a, "f") || longOption(a, "--follow", "--fo") || longOption(a, "--rotate", "--ro") || longOption(a, "--flush", "--fl") || strings.HasPrefix(a, "--vacuum") ||
			longOption(a, "--sync", "--sy") || longOption(a, "--relinquish-var", "--re") || longOption(a, "--smart-relinquish-var", "--sm") || longOption(a, "--setup-keys", "--se") || longOption(a, "--update-catalog", "--up") || longOption(a, "--cursor-file", "--cursor-f") {
			return false
		}
	}
	return true
}

func ssReadOnly(args []string) bool {
	for _, a := range args {
		if shortOption(a, "KD") || longOption(a, "--kill", "--k") || longOption(a, "--diag", "--di") {
			return false
		}
	}
	return true
}

// curlReadOnly is a plain question to a service on this device.
func curlReadOnly(args []string) bool {
	hosts, sends := curlRequest(args)
	if sends || !allLoopback(hosts) {
		return false
	}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "-w", "--write-out", "-H", "--header", "-m", "--max-time", "--connect-timeout", "-A", "--user-agent", "--retry", "--retry-delay":
			if i++; i < len(args) && strings.Contains(args[i], "%output{") {
				return false
			}
		case "-o", "--output":
			if i++; i >= len(args) || args[i] != "/dev/null" {
				return false
			}
		case "--silent", "--fail", "--show-error", "--head", "--include", "--verbose", "--get", "--compressed", "--location":
		default:
			if strings.HasPrefix(a, "-") && strings.Trim(a[1:], "sfSiIvkL46") != "" {
				return false
			}
			if scheme, _, ok := strings.Cut(a, "://"); ok && scheme != "http" && scheme != "https" {
				return false // gopher and the like can speak any protocol
			}
		}
	}
	return true
}

func solReadOnly(args []string) bool { return SolEffect(args) == EffectRead && solOwner(args) == "" }

func goReadOnly(args []string) bool {
	return len(args) > 0 && (args[0] == "version" && len(args) == 1 || args[0] == "env" && !slices.Contains(args, "-w") && !slices.Contains(args, "-u") && !slices.Contains(args, "--w"))
}

// noVariable refuses -v of test, [ and printf: bash runs a substitution in the index of the
// variable it names, as in test -v 'a[$(command)]'.
func noVariable(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-v") {
			return false
		}
	}
	return true
}

// longOption reports whether arg is the long option name, which may be shortened to its first
// letters. least is how much of it no other option of the command shares.
func longOption(arg, name, least string) bool {
	arg, _, _ = strings.Cut(arg, "=")
	return strings.HasPrefix(name, arg) && strings.HasPrefix(arg, least)
}

// shortOption reports whether arg has one of letters in a group of short options.
func shortOption(arg, letters string) bool {
	return strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsAny(arg, letters)
}

// tail -f never ends on its own; keep it out of the no-prompt path.
func noFollow(args []string) bool {
	for _, a := range args {
		if shortOption(a, "fF") || longOption(a, "--follow", "--f") {
			return false
		}
	}
	return true
}

func findReadOnly(args []string) bool {
	for _, a := range args {
		switch a {
		case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "-fprint0", "-fprintf", "-fls":
			return false
		}
	}
	return true
}

// sort writes with -o and starts the program of --compress-program.
func sortReadOnly(args []string) bool {
	for _, a := range args {
		if shortOption(a, "o") || longOption(a, "--output", "--o") || longOption(a, "--compress-program", "--co") {
			return false
		}
	}
	return true
}

// uniq INPUT OUTPUT writes OUTPUT.
func uniqReadOnly(args []string) bool {
	n := 0
	for _, a := range args {
		if a == "-" || !strings.HasPrefix(a, "-") {
			n++
		}
	}
	return n <= 1
}

func treeReadOnly(args []string) bool {
	for _, a := range args {
		if shortOption(a, "oR") {
			return false
		}
	}
	return true
}

func fileReadOnly(args []string) bool {
	for _, a := range args {
		if shortOption(a, "C") || longOption(a, "--compile", "--c") {
			return false
		}
	}
	return true
}

func dateReadOnly(args []string) bool {
	for _, a := range args {
		if a == "-s" || a == "-us" || longOption(a, "--set", "--s") {
			return false
		}
	}
	return true
}

func commandReadOnly(args []string) bool {
	return len(args) > 0 && (args[0] == "-v" || args[0] == "-V")
}

// gitReadOnly allows the plain inspection subcommands. Options before the subcommand (such as
// -c, which can name a program to run) are not allowed.
func gitReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "status", "log", "diff", "show", "ls-files", "rev-parse", "blame", "describe", "shortlog":
		for _, a := range args[1:] {
			if longOption(a, "--output", "--ou") || longOption(a, "--ext-diff", "--ex") || longOption(a, "--textconv", "--textc") {
				return false
			}
		}
		return true
	case "branch":
		for _, a := range args[1:] {
			switch a {
			case "-a", "-r", "-v", "-vv", "--list", "--all", "--remotes", "--show-current":
			default:
				return false
			}
		}
		return true
	case "remote":
		return len(args) == 1 || len(args) == 2 && args[1] == "-v"
	}
	return false
}

// shellWord is one word of a shell line, with whether any part of it was quoted.
type shellWord struct {
	text   string
	quoted bool
}

// ClassifyShell says whether a Workbox shell script only reads. It is conservative on purpose:
// it accepts simple commands from readOnlyCommands joined by pipes, ;, && , || and newlines,
// with no redirection except to /dev/null, no substitution, no subshell, no here-document, no
// background job and no assignment. Anything it cannot prove read-only is a change, so it asks
// under Always Ask. A read also runs in the read-only view of /work, so a mistake here
// cannot write there.
func ClassifyShell(script string) Effect {
	segments, ok := splitShell(script)
	if !ok || len(segments) == 0 {
		return EffectChange
	}
	commands := 0
	for _, words := range segments {
		if len(words) == 0 {
			continue
		}
		name := words[0]
		if name.quoted || strings.ContainsAny(name.text, "/=$*?[") && name.text != "[" {
			return EffectChange
		}
		check, ok := readOnlyCommands[name.text]
		if !ok {
			return EffectChange
		}
		args := make([]string, 0, len(words)-1)
		for _, w := range words[1:] {
			args = append(args, w.text)
		}
		if !check(args) {
			return EffectChange
		}
		commands++
	}
	if commands == 0 {
		return EffectChange
	}
	return EffectRead
}

var variable = regexp.MustCompile(`^\$\{#?[A-Za-z_][A-Za-z0-9_]*(:-[A-Za-z0-9_./ -]*)?\}`)

// plainVariable reports whether the $ that r starts with is a variable or a character. The other
// forms, as in ${x@P} and $[x], can run a command.
func plainVariable(r []rune) bool {
	if len(r) < 2 {
		return true
	}
	switch r[1] {
	case '{':
		return variable.MatchString(string(r[:min(len(r), 300)]))
	case '(', '[', '\'', '"':
		return false
	}
	return true
}

// splitShell tokenizes script into simple commands. ok is false for any construct the
// classifier does not accept.
func splitShell(script string) ([][]shellWord, bool) {
	var (
		segs  [][]shellWord
		cur   []shellWord
		word  strings.Builder
		in    bool // a word is being built
		quote bool // the word has a quoted part
	)
	endWord := func() {
		if in {
			cur = append(cur, shellWord{word.String(), quote})
		}
		word.Reset()
		in, quote = false, false
	}
	endSeg := func() {
		endWord()
		segs = append(segs, cur)
		cur = nil
	}
	r := []rune(script)
	for i := 0; i < len(r); i++ {
		c := r[i]
		next := rune(0)
		if i+1 < len(r) {
			next = r[i+1]
		}
		switch {
		case c == '\\':
			if next == '\n' {
				i++
				continue
			}
			if next == 0 {
				return nil, false
			}
			word.WriteRune(next)
			in, quote = true, true
			i++
		case c == '\'':
			j := i + 1
			for j < len(r) && r[j] != '\'' {
				j++
			}
			if j >= len(r) {
				return nil, false
			}
			word.WriteString(string(r[i+1 : j]))
			in, quote = true, true
			i = j
		case c == '"':
			j := i + 1
			for ; j < len(r) && r[j] != '"'; j++ {
				switch {
				case r[j] == '`' || r[j] == '$' && j+1 < len(r) && r[j+1] != '"' && r[j+1] != '\'' && !plainVariable(r[j:]):
					return nil, false
				case r[j] == '\\' && j+1 < len(r):
					j++
				}
			}
			if j >= len(r) {
				return nil, false
			}
			word.WriteString(string(r[i+1 : j]))
			in, quote = true, true
			i = j
		case c == '`', c == '(', c == ')', c == '{' && !in, c == '}' && !in:
			return nil, false
		case c == '$' && !plainVariable(r[i:]): // $'...' has escapes of its own
			return nil, false
		case c == '#' && !in:
			for i < len(r) && r[i] != '\n' {
				i++
			}
			i--
		case c == ' ' || c == '\t':
			endWord()
		case c == '\n' || c == ';':
			endSeg()
		case c == '|':
			if next == '|' {
				i++
			}
			endSeg()
		case c == '&':
			if next != '&' {
				return nil, false // a background job, or &> redirection
			}
			i++
			endSeg()
		case c == '>' || c == '<':
			// Only output to /dev/null and 2>&1 are reads.
			rest := string(r[i:])
			prefix := ""
			if in {
				prefix = word.String()
				if quote || (prefix != "1" && prefix != "2") {
					return nil, false
				}
			}
			var n int
			switch {
			case c == '>' && strings.HasPrefix(rest, ">&1") && prefix == "2":
				n = 3
			case c == '>' && strings.HasPrefix(rest, ">/dev/null"):
				n = len(">/dev/null")
			case c == '>' && strings.HasPrefix(rest, "> /dev/null"):
				n = len("> /dev/null")
			default:
				return nil, false
			}
			if i+n < len(r) && !strings.ContainsRune(" \t\n;|&", r[i+n]) {
				return nil, false
			}
			word.Reset()
			in, quote = false, false
			i += n - 1
		default:
			word.WriteRune(c)
			in = true
		}
	}
	endSeg()
	return segs, true
}
