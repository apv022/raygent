package voice

import (
	"regexp"
	"strings"
	"unicode"
)

// The words of a call, for the phone's own call. ui/lib.js and ui/call-words.js hold the same
// rules for the browser; ui/test/speech.json is the list of examples both must pass.

// Control is an utterance that is exactly an instruction to the call.
type Control string

const (
	ControlNone     Control = ""
	ControlStop     Control = "stop"
	ControlStatus   Control = "status"
	ControlYes      Control = "yes"
	ControlNo       Control = "no"
	ControlContinue Control = "continue"
)

var controls = func() map[string]Control {
	m := map[string]Control{}
	for c, list := range map[Control]string{
		ControlStop: "stop|stop it|stop that|stop there|stop now|stop working|stop the task|cancel|cancel it|cancel that|cancel the task|abort|never mind|nevermind|forget it",
		ControlStatus: "status|whats the status|what is the status|hows it going|how is it going|hows that going|how is that going|how is it coming along|hows it coming along|" +
			"how far are you|how far along are you|how much is left|what are you doing|what are you doing now|what are you working on|whats happening|what is happening|" +
			"where are you at|are you done|are you done yet|is it done|is it done yet|are you still working|are you still there|are you there|any progress|any news",
		ControlYes:      "yes|yeah|yep|ok|okay|sure|allow|allow it|approve|approve it|approved|go ahead|do it|yes do it|yes go ahead|always allow",
		ControlNo:       "no|nope|deny|deny it|dont|dont do it|dont do that|do not|do not do that|reject|reject it|refuse|no dont|no dont do that",
		ControlContinue: "continue|go on|keep going|carry on|resume|resume it|continue it|pick it up again",
	} {
		for _, w := range strings.Split(list, "|") {
			m[w] = c
		}
	}
	return m
}()

var (
	notWord  = regexp.MustCompile(`[^a-z0-9]+`)
	politeIn = regexp.MustCompile(`^(?:(?:hey|ok|okay|so|and|please|raygent|just) )+`)
	politeTo = regexp.MustCompile(`(?: (?:please|raygent|now|thanks|thank you|for now))+$`)
)

// ControlOf reads an utterance that is exactly a control. "Stop the server on port 80" is a
// request and not one.
func ControlOf(text string) Control {
	w := strings.NewReplacer("'", "", "’", "").Replace(strings.ToLower(text))
	w = strings.TrimSpace(notWord.ReplaceAllString(w, " "))
	if c, ok := controls[w]; ok {
		return c
	}
	return controls[politeTo.ReplaceAllString(politeIn.ReplaceAllString(w, ""), "")]
}

var artifactOpen = regexp.MustCompile("^(`{3,}|~{3,})[ \\t]*artifact[ \\t]+(?:html|markdown|md)(?:[ \\t]+(.*))?$")

// namedArtifacts replaces the artifact blocks of a reply with their titles.
func namedArtifacts(md string) string {
	lines := strings.Split(md, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		m := artifactOpen.FindStringSubmatch(strings.TrimRight(lines[i], " \t\r"))
		if m == nil {
			out = append(out, lines[i])
			continue
		}
		title := strings.TrimSpace(m[2])
		if n := len(title); n > 1 && (title[0] == '"' || title[0] == '\'') && title[n-1] == title[0] {
			title = strings.TrimSpace(title[1 : n-1])
		}
		if title == "" {
			title = "Untitled"
		}
		out = append(out, "", title+" is on the screen.", "")
		for i++; i < len(lines) && !closesFence(lines[i], m[1]); i++ {
		}
	}
	return strings.Join(out, "\n")
}

func closesFence(line, fence string) bool {
	l := strings.TrimSpace(line)
	return len(l) >= len(fence) && strings.Trim(l, fence[:1]) == ""
}

var spoken = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile("(?s)```.*?(?:```|\\z)"), " I put some code on the screen. "},
	{regexp.MustCompile(`(?m)^\|.*\|[ \t]*$(?:\n\|.*\|[ \t]*$)*`), " There is a table on the screen. "},
	{regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`), "$1"},
	{regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`), "$1"},
	{regexp.MustCompile(`https?://\S+`), "a link on the screen"},
	{regexp.MustCompile("`([^`]*)`"), "$1"},
	{regexp.MustCompile(`(?m)^[ \t]*(?:[-*_][ \t]*){3,}$`), ""},
	{regexp.MustCompile(`(?m)^[ \t]{0,3}#{1,6}[ \t]+`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*[-*+][ \t]+(?:\[[ xX]\][ \t]+)?`), ""},
	{regexp.MustCompile(`(?m)^[ \t]*>[ \t]?`), ""},
	{regexp.MustCompile(`\*\*(\S(?:[^\n]*?\S)?)\*\*`), "$1"},
	{regexp.MustCompile(`\*(\S(?:[^*\n]*?\S)?)\*`), "$1"},
	{regexp.MustCompile(`~~(\S(?:[^\n]*?\S)?)~~`), "$1"},
	{regexp.MustCompile(`\b__(\S(?:[^\n]*?\S)?)__\b`), "$1"},
	{regexp.MustCompile(`\b_(\S(?:[^\n]*?\S)?)_\b`), "$1"},
	{regexp.MustCompile(`\$\$([^$]+)\$\$`), "$1"},
	{regexp.MustCompile(`\$(\S|\S[^$\n]*\S)\$(\D|\z)`), "$1$2"},
	{regexp.MustCompile(`[ \t]+`), " "},
	{regexp.MustCompile(` ?\n ?`), "\n"},
	{regexp.MustCompile(`([\p{L}\p{N})%"'”’])\n+([^\p{Ll}\n])`), "$1.\n$2"},
	{regexp.MustCompile(`\n{2,}`), "\n"},
}

// Speakable turns a Markdown reply into text for a voice to read: code, tables and links stay in
// the chat and are named instead of read out, and markup is dropped.
func Speakable(md string) string {
	t := namedArtifacts(md)
	for _, r := range spoken {
		t = r.re.ReplaceAllString(t, r.to)
	}
	return strings.TrimSpace(t)
}

var (
	sentenceStop = regexp.MustCompile(`[.!?]["'”’)*_]*\s`)
	listNumber   = regexp.MustCompile(`^\s*(?:[-*+]\s+)?\d+[.)]\s$`)
	shortForm    = regexp.MustCompile(`(?:^|\s)(?:e\.g|i\.e|etc|vs|Mr|Mrs|Ms|Dr|No|approx)\.\s$`)
	bullet       = regexp.MustCompile(`^\s*[*]\s`)
	fenceLine    = regexp.MustCompile("^[ \\t]*(`{3,}|~{3,})")
	tableLine    = regexp.MustCompile(`^[ \t]*\|`)
	blockLine    = regexp.MustCompile("^[ \\t]*[`~|]")
)

// closedMarkup says that markup opened in s also closes in it.
func closedMarkup(s string) bool {
	for _, mark := range []string{"`", "*", "**", "~~"} {
		if strings.Count(s, mark)%2 != 0 {
			return false
		}
	}
	return strings.Count(s, "[") == strings.Count(s, "]") && strings.Count(s, "(") == strings.Count(s, ")")
}

// SentenceEnd is how much of a streaming reply can be read out: the index after the last
// finished sentence or line that no later character can change. Code, tables and artifacts
// count only when they are complete.
func SentenceEnd(text string, from int) int {
	at, end, table := from, from, false
	for at < len(text) {
		nl := strings.IndexByte(text[at:], '\n')
		whole, next := nl >= 0, len(text)
		line := text[at:]
		if whole {
			next = at + nl + 1
			line = text[at : next-1]
		}
		if m := fenceLine.FindStringSubmatch(line); m != nil {
			i, done := next, false
			for i < len(text) && !done {
				e := strings.IndexByte(text[i:], '\n')
				if e < 0 {
					return end
				}
				done = closesFence(text[i:i+e], m[1])
				i += e + 1
			}
			if !done {
				return end
			}
			at, end, table = i, i, false
			continue
		}
		if blockLine.MatchString(line) && (!whole || tableLine.MatchString(line)) {
			if !whole {
				return end
			}
			at, table = next, true
			continue
		}
		if table && (whole || strings.TrimSpace(line) != "") {
			end, table = at, false
		}
		if whole && (strings.TrimSpace(line) == "" || closedMarkup(line)) {
			at, end = next, next
			continue
		}
		for _, m := range sentenceStop.FindAllStringIndex(line, -1) {
			said := line[:m[1]]
			if !listNumber.MatchString(said) && !shortForm.MatchString(said) && closedMarkup(bullet.ReplaceAllString(said, "")) {
				end = at + m[1]
			}
		}
		at = next
	}
	return end
}

// SpeechParts splits text for the speech engine at word boundaries. The first part is the first
// sentence, so a reply starts early; the others hold at most 330 characters.
func SpeechParts(text string) []string {
	const most = 330
	var parts []string
	for chars := []rune(text); len(chars) > 0; {
		stop := min(most, len(chars))
		first := -1
		if len(parts) == 0 {
			for i := 15; i < stop && first < 0; i++ {
				if strings.ContainsRune(".!?", chars[i]) && (i+1 == len(chars) || unicode.IsSpace(chars[i+1])) {
					first = i
				}
			}
		}
		if first >= 0 {
			stop = first + 1
		} else if stop < len(chars) { // best between two sentences, else between two words
			at := func(from int, fits func(rune) bool) int {
				for i := stop - 1; i >= from; i-- {
					if unicode.IsSpace(chars[i]) && fits(chars[i-1]) {
						return i + 1
					}
				}
				return 0
			}
			if i := at(100, func(r rune) bool { return strings.ContainsRune(".!?", r) }); i > 0 {
				stop = i
			} else if i := at(210, func(rune) bool { return true }); i > 0 {
				stop = i
			}
		}
		if p := strings.TrimSpace(string(chars[:stop])); p != "" {
			parts = append(parts, p)
		}
		chars = chars[stop:]
	}
	return parts
}
