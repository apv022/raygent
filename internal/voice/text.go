package voice

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Vocabulary is the fixed, owner-controlled list of names Raygent may bias
// recognition toward. It is never built from files, web pages or transcripts.
// The bundled English Whisper models hear "SolDrive" as "salt drive" or
// "store drive" without it (see docs/VOICE-BENCH.md).
var Vocabulary = []string{"Raygent", "SolDrive", "Sol Notes", "Sol Calendar", "Sol Tasks", "Raypass", "Raychat"}

// MaxTerms bounds the extra names a caller may add (the agent's display name).
const MaxTerms = 2

var errLoop = errors.New("Speech recognition got stuck repeating a word. Please try again.")

// CleanTerms keeps at most MaxTerms short names made of letters, digits,
// spaces, hyphens and apostrophes. Anything else is dropped, not repaired.
func CleanTerms(in []string) []string {
	var out []string
	for _, t := range in {
		t = strings.Join(strings.Fields(t), " ")
		if t == "" || len(t) > 40 || !utf8.ValidString(t) || len(strings.Fields(t)) > 4 || len(out) == MaxTerms {
			continue
		}
		ok := true
		for _, r := range t {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '-' && r != '\'' {
				ok = false
				break
			}
		}
		for _, have := range append(out, Vocabulary...) {
			ok = ok && !strings.EqualFold(have, t)
		}
		if ok {
			out = append(out, t)
		}
	}
	return out
}

// Prompt is the initial prompt for a final transcription: the fixed
// vocabulary plus cleaned extra names. Previews get no prompt because a
// prompt with Tiny's greedy decoding can loop on a sentence.
func Prompt(terms []string) string {
	all := append(CleanTerms(terms), Vocabulary...)
	return strings.Join(all, ", ") + "."
}

// Spacing and case variants of the fixed names only. Phonetic guesses such
// as "salt drive" are never rewritten: that would turn real words into names.
var canonical = []struct {
	re   *regexp.Regexp
	name string
}{
	{name: "SolDrive", re: name(`sol[ -]?drive`)},
	{name: "Raygent", re: name(`ray[ -]?gent`)},
	{name: "Raypass", re: name(`ray[ -]?pass`)},
	{name: "Raychat", re: name(`ray[ -]?chat`)},
	{name: "Sol Notes", re: name(`sol notes`)},
	{name: "Sol Calendar", re: name(`sol calendar`)},
	{name: "Sol Tasks", re: name(`sol tasks`)},
}

// name matches a whole word that is not glued to a hyphenated prefix, so
// "x-ray pass" and "parasol drive" stay as they are.
func name(core string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(^|[^\pL\pN'-])` + core + `\b`)
}

// Canonical writes the fixed names the way Raygent's tools expect them.
func Canonical(s string) string {
	for _, c := range canonical {
		s = c.re.ReplaceAllString(s, "${1}"+c.name)
	}
	return s
}

// Whisper writes these for silence or noise. They are not speech.
var nonSpeech = regexp.MustCompile(`\[[A-Za-z _]{2,24}\]|\((?i:blank audio|silence|music|applause|laughter|noise|inaudible|static|wind)\)|\*[A-Za-z ]{2,24}\*`)

// Clean turns raw Whisper text into one line for the UI or a chat turn.
// It removes non-speech tags and stray leading punctuation, rejects a
// single word stuck in a loop, collapses a repeated phrase loop, and
// writes the fixed names canonically. It never rewrites ordinary words.
func Clean(raw string) (string, error) {
	text := nonSpeech.ReplaceAllString(raw, " ")
	text = strings.Join(strings.Fields(text), " ")
	text = strings.TrimLeft(text, ",.;:!?-– ")
	words := strings.Fields(text)
	previous, run := "", 0
	for _, w := range words {
		if w != previous {
			previous, run = w, 0
		}
		run++
		if run >= 12 {
			return "", errLoop
		}
	}
	words = collapse(words)
	return Canonical(strings.Join(words, " ")), nil
}

// collapse removes hallucinated repetition: a phrase of two or more words
// repeated back to back three or more times keeps one copy, and a
// hypothesis that is exactly one phrase of four or more words said twice
// keeps one. "no no", "very very good" and short doubled phrases stay.
// Phrases longer than 24 words are not searched, which bounds the work.
func collapse(words []string) []string {
	key := func(w string) string { return strings.ToLower(strings.Trim(w, ",.;:!?\"'")) }
	same := func(a, b []string) bool {
		for i := range a {
			if key(a[i]) != key(b[i]) {
				return false
			}
		}
		return true
	}
	if n := len(words); n >= 8 && n%2 == 0 && same(words[:n/2], words[n/2:]) {
		return collapse(words[:n/2])
	}
	for i := 0; i < len(words); i++ {
		for k := 2; k <= 24 && i+3*k <= len(words); k++ {
			reps := 1
			for i+(reps+1)*k <= len(words) && same(words[i:i+k], words[i+reps*k:i+(reps+1)*k]) {
				reps++
			}
			if reps >= 3 {
				out := append(append([]string{}, words[:i+k]...), words[i+reps*k:]...)
				return collapse(out)
			}
		}
	}
	return words
}
