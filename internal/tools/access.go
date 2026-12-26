package tools

import "strings"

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
	// EffectNotes changes one line of Raygent's own notes (memory, a suggestion). The owner
	// gets a receipt and can undo it, so only Ask Every Time stops for it.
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
	}
	return "change"
}

// readOnlyCommands are the commands a Workbox shell line may use and still count as a read.
// Every other command, a path to a command, an assignment, a control word or a function is a
// change. The per-command checks refuse the options that write.
var readOnlyCommands = map[string]func(args []string) bool{
	"ls": anyArgs, "cat": anyArgs, "head": anyArgs, "tail": noFollow, "wc": anyArgs, "du": anyArgs,
	"df": anyArgs, "stat": anyArgs, "pwd": anyArgs, "echo": anyArgs, "printf": anyArgs, "id": anyArgs,
	"whoami": anyArgs, "uname": anyArgs, "basename": anyArgs, "dirname": anyArgs, "realpath": anyArgs,
	"readlink": anyArgs, "cut": anyArgs, "tr": anyArgs, "nl": anyArgs, "md5sum": anyArgs,
	"sha1sum": anyArgs, "sha256sum": anyArgs, "sha512sum": anyArgs, "cksum": anyArgs, "test": anyArgs,
	"[": anyArgs, "true": anyArgs, "false": anyArgs, "grep": anyArgs, "egrep": anyArgs, "fgrep": anyArgs,
	"jq": anyArgs, "column": anyArgs, "rev": anyArgs, "comm": anyArgs, "seq": anyArgs,
	"find": findReadOnly, "sort": sortReadOnly, "uniq": uniqReadOnly, "tree": treeReadOnly,
	"file": fileReadOnly, "date": dateReadOnly, "git": gitReadOnly, "which": anyArgs,
	"command": commandReadOnly, "type": anyArgs,
}

func anyArgs([]string) bool { return true }

// tail -f never ends on its own; keep it out of the no-prompt path.
func noFollow(args []string) bool {
	for _, a := range args {
		if a == "-f" || a == "-F" || strings.HasPrefix(a, "--follow") {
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

func sortReadOnly(args []string) bool {
	for _, a := range args {
		if a == "-o" || strings.HasPrefix(a, "--output") || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "o")) {
			return false
		}
	}
	return true
}

// uniq INPUT OUTPUT writes OUTPUT.
func uniqReadOnly(args []string) bool {
	n := 0
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			n++
		}
	}
	return n <= 1
}

func treeReadOnly(args []string) bool {
	for _, a := range args {
		if a == "-o" || strings.HasPrefix(a, "-o") && !strings.HasPrefix(a, "--") {
			return false
		}
	}
	return true
}

func fileReadOnly(args []string) bool {
	for _, a := range args {
		if a == "-C" || a == "--compile" {
			return false
		}
	}
	return true
}

func dateReadOnly(args []string) bool {
	for _, a := range args {
		if a == "-s" || strings.HasPrefix(a, "--set") {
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
			if a == "--output" || strings.HasPrefix(a, "--output=") || a == "--ext-diff" || a == "--textconv" {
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
// under Ask Before Changes. A read also runs in the read-only view of /work, so a mistake here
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
				case r[j] == '`' || r[j] == '$' && j+1 < len(r) && r[j+1] == '(':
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
		case c == '$' && next == '(':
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
