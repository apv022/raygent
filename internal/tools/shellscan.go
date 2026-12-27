package tools

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A small lenient shell reader. ClassifyShell proves that a script only reads and gives up on
// anything unusual. This one never gives up: it finds the commands a script starts, through
// pipes, lists, control words, substitutions, here-documents and wrappers such as sudo or
// `sh -c`, so that "does this send something away" looks at commands and their arguments and
// never at words inside a message or a path. It does not run or expand anything.

// shellCommand is one simple command of a script.
type shellCommand struct {
	args    []string // the command and its arguments, unquoted, wrappers removed
	reads   bool     // an argument is built from a command that reads files or the environment
	code    string   // inline program text for an interpreter: -c text or a here-document
	literal []string // args before wrappers were removed
	from    []string // files it reads through <
	to      []string // files it writes through >
}

type scanWord struct {
	text   string
	quoted bool
	subs   []string // scripts inside $( ) and backticks
}

const maxScanDepth = 6

// scanShell lists the commands of script, including those nested in substitutions and shells.
// env holds what the shell exports already. Variables the script sets itself are followed too, as
// far as its text gives their values.
func scanShell(script string, env ...map[string]string) []shellCommand {
	vars := map[string]string{}
	for _, m := range env {
		maps.Copy(vars, m)
	}
	return scanDepth(script, 0, vars)
}

// ranHere stands in a word for the output of a command.
const ranHere = "$()"

// ranReader is the same for a variable set from a command that reads files.
const ranReader = "$(<)"

// versionLookup is a substitution that finds out a version, as download addresses use.
var versionLookup = regexp.MustCompile(`(?i)version|tag_name|\.nvmrc|package\.json|go\.mod|cargo\.toml|pyproject\.toml`)

var varName = regexp.MustCompile(`\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))`)

func fillIn(s string, vars map[string]string) string {
	if len(vars) == 0 || !strings.Contains(s, "$") {
		return s
	}
	return varName.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := vars[strings.Trim(m, "${}")]; ok && len(v) < 1<<16 { // a=$a$a doubles each time
			return v
		}
		return m
	})
}

func scanDepth(script string, depth int, vars map[string]string) []shellCommand {
	if depth > maxScanDepth {
		return nil
	}
	var out []shellCommand
	for _, seg := range scanSegments(script) {
		var c shellCommand
		var set []string
		if len(seg.words) > 1 && (seg.words[0].text == "for" || seg.words[0].text == "read" || seg.words[0].text == "unset" || seg.words[0].text == "select") {
			for _, w := range seg.words[1:] {
				delete(vars, w.text) // its values come and go
			}
			if len(seg.words) > 3 && seg.words[0].text == "for" && !slices.ContainsFunc(seg.words[3:], func(w scanWord) bool { return !loopback(urlHost(fillIn(w.text, vars))) }) {
				vars[seg.words[1].text] = fillIn(seg.words[3].text, vars) // every one of them is this device
			}
		}
		sets := len(seg.words) > 0 && slices.Contains([]string{"export", "local", "declare", "readonly", "typeset"}, seg.words[0].text)
		for i := range seg.words {
			w := &seg.words[i]
			w.text = fillIn(w.text, vars)
			if k, v, ok := strings.Cut(w.text, "="); ok && isAssignment(w.text) && (sets || i == 0 || isAssignment(seg.words[i-1].text)) {
				vars[k] = v
				set = append(set, k)
			}
		}
		nested := func(subs []string) {
			for _, sub := range subs {
				inner := scanDepth(sub, depth+1, maps.Clone(vars))
				out = append(out, inner...)
				for _, ic := range inner {
					if len(ic.args) > 0 && fileReaders[base(ic.args[0])] && !versionLookup.MatchString(sub) {
						c.reads = true
					}
				}
			}
		}
		for _, w := range seg.words {
			c.args = append(c.args, w.text)
			nested(w.subs)
		}
		nested(seg.subs)
		if c.reads {
			for _, k := range set {
				vars[k] = strings.ReplaceAll(vars[k], ranHere, ranReader)
			}
		}
		c.reads = c.reads || slices.ContainsFunc(c.args, func(a string) bool { return strings.Contains(a, ranReader) })
		c.literal = c.args
		c.args = unwrap(c.args)
		c.code = strings.Join(seg.docs, "\n")
		for _, f := range seg.from {
			c.from = append(c.from, fillIn(f, vars))
		}
		for _, f := range seg.to {
			c.to = append(c.to, fillIn(f, vars))
		}
		if len(c.args) == 0 {
			if len(c.from)+len(c.to) == 0 {
				continue
			}
			c.args = []string{":"} // a redirection alone makes or empties a file
		}
		switch base(c.args[0]) {
		case "sh", "bash", "dash", "zsh", "ash", "ksh":
			body := c.code
			for i := 1; i < len(c.args); i++ {
				if a := c.args[i]; strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c") && i+1 < len(c.args) {
					body = c.args[i+1]
					break
				}
			}
			if body != "" {
				out = append(out, scanDepth(body, depth+1, maps.Clone(vars))...)
			}
		case "eval":
			out = append(out, scanDepth(strings.Join(c.args[1:], " "), depth+1, vars)...)
			continue
		case "find":
			for i, a := range c.args {
				if (a == "-exec" || a == "-execdir" || a == "-ok" || a == "-okdir") && i+1 < len(c.args) {
					if rest := unwrap(c.args[i+1:]); len(rest) > 0 {
						out = append(out, shellCommand{args: rest, literal: c.args[i+1:], reads: true})
					}
				}
			}
		default:
			for i := 1; i+1 < len(c.args); i++ {
				if c.args[i] == "-c" || c.args[i] == "-e" || c.args[i] == "--eval" || c.args[i] == "--print" {
					c.code += "\n" + c.args[i+1]
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// fileReaders produce file or environment content when used inside $( ).
var fileReaders = map[string]bool{"cat": true, "base64": true, "env": true, "printenv": true, "tar": true, "xxd": true, "od": true,
	"head": true, "tail": true, "gzip": true, "zip": true, "sed": true, "awk": true, "grep": true, "jq": true, "openssl": true, "gpg": true, "pass": true, "find": true}

func base(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func isAssignment(s string) bool {
	i := strings.IndexByte(s, '=')
	if i <= 0 {
		return false
	}
	for j, r := range s[:i] {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (j == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// unwrap drops assignments, control words and commands that only start another command.
func unwrap(a []string) []string {
	skipFlags := func(rest []string, withValue string, long ...string) []string {
		for len(rest) > 0 && strings.HasPrefix(rest[0], "-") && rest[0] != "-" {
			f := rest[0]
			rest = rest[1:]
			if f == "--" {
				break
			}
			if (len(f) == 2 && strings.Contains(withValue, f[1:]) || slices.Contains(long, f)) && len(rest) > 0 {
				rest = rest[1:]
			}
		}
		return rest
	}
	for len(a) > 0 {
		if isAssignment(a[0]) {
			a = a[1:]
			continue
		}
		name := base(a[0])
		if strings.HasPrefix(name, "python3.") {
			name = "python3"
		}
		switch name {
		case "if", "then", "elif", "else", "while", "until", "do", "!", "{", "time", "exec", "nohup", "command", "builtin", "coproc", "setsid", "stdbuf", "chronic", "unbuffer":
			a = skipFlags(a[1:], "oea")
		case "sudo", "doas":
			a = skipFlags(a[1:], "ugCpTRDhr", "--user", "--group", "--chdir", "--prompt", "--host")
		case "nice", "ionice":
			a = skipFlags(a[1:], "ncp", "--adjustment", "--class", "--classdata")
		case "env":
			a = skipFlags(a[1:], "uCS", "--unset", "--chdir")
		case "xargs":
			a = skipFlags(a[1:], "nPILsdaE", "--max-args", "--max-procs", "--max-lines", "--delimiter", "--arg-file")
		case "sshpass":
			a = skipFlags(a[1:], "pfdP")
		case "watch":
			a = skipFlags(a[1:], "nq", "--interval")
		case "flock":
			if a = skipFlags(a[1:], "wE", "--timeout", "--wait", "--conflict-exit-code"); len(a) > 0 {
				a = a[1:] // the lock file
			}
		case "systemd-run":
			if !slices.Contains(a, "--user") {
				return a // root's
			}
			a = skipFlags(a[1:], "upEtGHM", "--unit", "--property", "--setenv", "--description", "--slice", "--working-directory", "--on-active", "--on-calendar", "--on-boot", "--on-unit-active", "--service-type", "--nice")
		case "npx", "bunx", "uvx", "pipx", "uv", "poetry", "pdm", "pnpm", "yarn", "npm", "bun", "corepack", "python", "python3":
			// Runners of a named tool: npx wrangler deploy, uv run twine upload. What else they run
			// says nothing more than the runner's own name.
			rest := runnerTool(a)
			if len(rest) == 0 {
				return a
			}
			a = rest
		case "timeout":
			a = skipFlags(a[1:], "ks", "--signal", "--kill-after")
			if len(a) > 0 {
				a = a[1:] // the duration
			}
		default:
			return a
		}
	}
	return nil
}

// runnerTool is the publishing tool that a package runner starts, with its arguments, nil when it
// starts something else.
func runnerTool(a []string) []string {
	name, rest := base(a[0]), a[1:]
	if strings.HasPrefix(name, "python") {
		name = "python"
	}
	switch name {
	case "npx", "bunx", "uvx", "corepack":
	case "python":
		if first(rest) != "-m" {
			return nil
		}
	default:
		// The verb that runs a tool, after options such as --filter web. pnpm and yarn also take
		// the tool itself.
		i := slices.IndexFunc(rest, func(w string) bool { return slices.Contains([]string{"run", "exec", "dlx", "x", "tool"}, w) })
		if i < 0 {
			if name != "pnpm" && name != "yarn" || len(rest) == 0 || rest[0] == "npm" || slices.Contains(publishVerbs[name], rest[0]) {
				return nil
			}
		} else if name == "npm" && rest[i] == "run" {
			return nil // a script of the project
		} else if rest = rest[i+1:]; first(rest) == "run" {
			rest = rest[1:] // uv tool run
		}
	}
	for i := 0; i < len(rest); i++ {
		w := rest[i]
		if strings.HasPrefix(w, "-") {
			if !strings.Contains(w, "=") && slices.Contains([]string{"-p", "--package", "--from", "--with", "--python", "--spec", "--extra", "--group", "--filter"}, w) {
				i++
			}
			continue
		}
		if at := strings.LastIndexByte(w, '@'); at > 0 {
			w = w[:at] // wrangler@latest
		}
		tool := append([]string{w}, rest[i+1:]...)
		if publishes(tool) {
			return tool
		}
		if strings.HasPrefix(base(w), "python") {
			return runnerTool(append([]string{"python"}, rest[i+1:]...))
		}
		return nil
	}
	return nil
}

// ansiQuote reads a $'...' string whose text starts at i. Unlike in '...', a backslash escapes
// the closing quote. It returns the text and the index of that quote.
func ansiQuote(r []rune, i int) (string, int) {
	var b strings.Builder
	for ; i < len(r) && r[i] != '\''; i++ {
		if r[i] != '\\' || i+1 >= len(r) {
			b.WriteRune(r[i])
			continue
		}
		i++
		digits, base, most, set := i, 8, 3, "01234567"
		if r[i] == 'x' {
			digits, base, most, set = i+1, 16, 2, "0123456789abcdefABCDEF"
		}
		end := digits
		for end < len(r) && end-digits < most && strings.ContainsRune(set, r[end]) {
			end++
		}
		if n, err := strconv.ParseUint(string(r[digits:end]), base, 32); err == nil {
			b.WriteRune(rune(n))
			i = end - 1
			continue
		}
		switch r[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		default:
			b.WriteRune(r[i])
		}
	}
	return b.String(), i
}

// closeParen finds the end of a $( ) body that starts at i: the index of its closing bracket, or
// len(r). Quotes, nested substitutions and comments are stepped over.
func closeParen(r []rune, i int) int {
	depth := 1
	for ; i < len(r); i++ {
		switch r[i] {
		case '\\':
			i++
		case '\'':
			if i > 0 && r[i-1] == '$' {
				_, i = ansiQuote(r, i+1)
				continue
			}
			for i++; i < len(r) && r[i] != '\''; i++ {
			}
		case '"':
			for i++; i < len(r) && r[i] != '"'; i++ {
				if r[i] == '\\' {
					i++
				} else if r[i] == '$' && i+1 < len(r) && r[i+1] == '(' {
					i = closeParen(r, i+2)
				}
			}
		case '#':
			if i == 0 || strings.ContainsRune(" \t\n;(", r[i-1]) {
				for i+1 < len(r) && r[i+1] != '\n' {
					i++
				}
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(r)
}

// docSubs lists the substitutions the shell runs in the body of a here-document.
func docSubs(body string) []string {
	r := []rune(body)
	var subs []string
	for i := 0; i < len(r); i++ {
		switch {
		case r[i] == '\\':
			i++
		case r[i] == '`':
			start := i + 1
			for i++; i < len(r) && r[i] != '`'; i++ {
				if r[i] == '\\' {
					i++
				}
			}
			subs = append(subs, string(r[start:min(i, len(r))]))
		case r[i] == '$' && i+1 < len(r) && r[i+1] == '(':
			if i+2 < len(r) && r[i+2] == '(' {
				i += 2 // arithmetic; what it holds is looked at next
				continue
			}
			end := closeParen(r, i+2)
			subs = append(subs, string(r[i+2:min(end, len(r))]))
			i = end
		}
	}
	return subs
}

type scanSegment struct {
	words []scanWord
	docs  []string // here-document bodies and here-strings
	subs  []string // substitutions the shell runs inside them
	from  []string // redirection targets
	to    []string
}

func (s *scanSegment) any() bool {
	return len(s.words)+len(s.docs)+len(s.from)+len(s.to) > 0
}

func scanSegments(script string) []scanSegment {
	r := []rune(script)
	var segs []scanSegment
	var cur scanSegment
	var word strings.Builder
	var subs []string
	in, quoted := false, false
	type doc struct {
		end    string
		strip  bool
		quoted bool // the body is taken as it stands
		seg    int
	}
	var pending []doc
	skipNext := false // the next word is a redirection target
	writes := false   // and is written to
	toFD := false     // or is another descriptor
	hereString := false
	endWord := func() {
		if in {
			switch {
			case hereString:
				cur.docs = append(cur.docs, word.String())
				cur.subs = append(cur.subs, subs...)
			case skipNext && len(subs) == 0:
				if toFD && strings.Trim(word.String(), "0123456789-") == "" {
					// 2>&1 is no file
				} else if writes {
					cur.to = append(cur.to, word.String())
				} else {
					cur.from = append(cur.from, word.String())
				}
			default:
				cur.words = append(cur.words, scanWord{word.String(), quoted, subs})
			}
			skipNext, hereString = false, false
		}
		word.Reset()
		subs = nil
		in, quoted = false, false
	}
	endSeg := func() {
		endWord()
		skipNext = false
		if cur.any() {
			segs = append(segs, cur)
		}
		cur = scanSegment{}
	}
	// substitution reads a $( ) or backtick body starting after the opener.
	paren := func(i int) (string, int) {
		end := closeParen(r, i)
		return string(r[min(i, len(r)):end]), end
	}
	tick := func(i int) (string, int) {
		start := i
		for ; i < len(r) && r[i] != '`'; i++ {
			if r[i] == '\\' {
				i++
			}
		}
		return string(r[start:min(i, len(r))]), i
	}
	for i := 0; i < len(r); i++ {
		c := r[i]
		at := func(n int) rune {
			if i+n < len(r) {
				return r[i+n]
			}
			return 0
		}
		switch {
		case c == '\\':
			if at(1) == '\n' {
				i++
				continue
			}
			if at(1) != 0 {
				word.WriteRune(at(1))
				in, quoted = true, true
				i++
			}
		case c == '$' && at(1) == '\'':
			text, end := ansiQuote(r, i+2)
			word.WriteString(text)
			in, quoted = true, true
			i = end
		case c == '\'':
			for i++; i < len(r) && r[i] != '\''; i++ {
				word.WriteRune(r[i])
			}
			in, quoted = true, true
		case c == '"':
			in, quoted = true, true
			for i++; i < len(r) && r[i] != '"'; i++ {
				switch {
				case r[i] == '\\' && i+1 < len(r):
					i++
					word.WriteRune(r[i])
				case r[i] == '$' && i+1 < len(r) && r[i+1] == '(':
					s, end := paren(i + 2)
					subs = append(subs, s)
					word.WriteString(ranHere)
					i = end
				case r[i] == '`':
					s, end := tick(i + 1)
					subs = append(subs, s)
					word.WriteString(ranHere)
					i = end
				default:
					word.WriteRune(r[i])
				}
			}
		case c == '$' && at(1) == '(' && at(2) != '(':
			s, end := paren(i + 2)
			subs = append(subs, s)
			word.WriteString(ranHere)
			in = true
			i = end
		case (c == '<' || c == '>') && at(1) == '(':
			s, end := paren(i + 2)
			subs = append(subs, s)
			in = true
			i = end
		case c == '`':
			s, end := tick(i + 1)
			subs = append(subs, s)
			word.WriteString(ranHere)
			in = true
			i = end
		case c == '#' && !in:
			for i < len(r) && r[i] != '\n' {
				i++
			}
			i--
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		case c == '\n':
			// Here-documents that this line opened: their bodies belong to their commands.
			endWord()
			if len(pending) > 0 {
				endSegIndex := len(segs)
				if cur.any() {
					segs = append(segs, cur)
				}
				cur = scanSegment{}
				for _, d := range pending {
					var body []string
					for i+1 <= len(r) {
						i++
						start := i
						for i < len(r) && r[i] != '\n' {
							i++
						}
						if start >= len(r) {
							break
						}
						line := string(r[start:i])
						test := line
						if d.strip {
							test = strings.TrimLeft(line, "\t")
						}
						if test == d.end {
							break
						}
						body = append(body, line)
					}
					idx := min(d.seg, endSegIndex)
					if idx < len(segs) {
						text := strings.Join(body, "\n")
						segs[idx].docs = append(segs[idx].docs, text)
						if !d.quoted {
							segs[idx].subs = append(segs[idx].subs, docSubs(text)...)
						}
					}
				}
				pending = nil
				i-- // the loop's own step lands on the newline or the end
				if i+1 < len(r) && r[i+1] == '\n' {
					i++
				}
				continue
			}
			endSeg()
		case c == ';' || c == '|' || c == '&':
			if c == '&' && at(1) == '>' { // &> file
				endWord()
				i++
				if at(1) == '>' {
					i++
				}
				skipNext, writes, toFD = true, true, false
				continue
			}
			endSeg()
		case c == '(' || c == ')':
			endSeg()
		case c == '<' || c == '>':
			// A file descriptor before the operator is not an argument.
			if in && !quoted && strings.Trim(word.String(), "0123456789") == "" {
				word.Reset()
				in = false
			}
			endWord()
			switch {
			case c == '<' && at(1) == '<' && at(2) == '<':
				i += 2
				hereString = true
			case c == '<' && at(1) == '<':
				i++
				d := doc{seg: len(segs)}
				if at(1) == '-' {
					d.strip = true
					i++
				}
				for at(1) == ' ' || at(1) == '\t' {
					i++
				}
				var end strings.Builder
				for i+1 < len(r) && !strings.ContainsRune(" \t\n;|&<>()", r[i+1]) {
					i++
					if r[i] != '\'' && r[i] != '"' && r[i] != '\\' {
						end.WriteRune(r[i])
					} else {
						d.quoted = true
					}
				}
				d.end = end.String()
				pending = append(pending, d)
			default:
				toFD = false
				for at(1) == '>' || at(1) == '&' || at(1) == '|' {
					toFD = toFD || at(1) == '&'
					i++
				}
				skipNext, writes = true, c == '>'
			}
		default:
			word.WriteRune(c)
			in = true
		}
	}
	endSeg()
	return segs
}
