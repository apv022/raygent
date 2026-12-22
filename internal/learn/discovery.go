package learn

import (
	"os"
	"strings"
	"unicode"
)

func (l *Learner) reviewedScript(name, doc string) bool {
	if frontValue(doc, "script_v1") == "" {
		return true
	}
	if l.StateDir == "" {
		return false
	}
	b, err := os.ReadFile(l.recipeApprovalPath(name))
	return err == nil && string(b) == revision(doc)
}

func searchTerms(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

func rankSkill(h Hit, doc string, words []string) int {
	if len(words) == 0 {
		return 1
	}
	name := strings.Join(searchTerms(h.Name), " ")
	if name == strings.Join(words, " ") {
		return 10000
	}
	desc := strings.ToLower(h.Description)
	// Never match examples or script literals.
	_, body, _ := strings.Cut(doc, "\n---\n")
	body, _, _ = strings.Cut(body, "## Tested on")
	body, _, _ = strings.Cut(body, "## Workbox script")
	body = strings.ToLower(body)
	score := 0
	for _, w := range words {
		switch {
		case strings.Contains(name, w):
			score += 8
		case strings.Contains(desc, w):
			score += 4
		case len(w) >= 3 && strings.Contains(body, w):
			score++
		default:
			return 0
		}
	}
	return score
}

// A synced directory link must never redirect a skill into another folder.
func (l *Learner) checkSkillDirs() error {
	for _, sd := range stateDirs {
		fi, err := os.Lstat(l.path(sd.dir))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return &os.PathError{Op: "expected plain skill directory", Path: sd.dir, Err: os.ErrInvalid}
		}
	}
	return nil
}
