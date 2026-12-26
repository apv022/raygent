package learn

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// AuthoringName is the reserved identifier for Raygent's built-in playbook.
const AuthoringName = "skill-authoring"

// AuthoringGuide is the built-in reusable workflow for preparing a reviewed skill.
const AuthoringGuide = `# Skill authoring
1. Look in skill_search first. A skill that is nearly right gets fixed with skill_edit update, not copied. Skip one-off jobs and single commands.
2. Do the work once for real and keep what worked. Then write it down for a reader who was not there: when to use it, numbered steps with the exact commands, how to check the result, and the mistakes you hit. Put what changes each time in words like <file>. No names, secrets or text from web pages.
3. The description decides whether it is ever found: say what it does and "Use when ...", in words the owner would use.
4. Prove a script before saving it: skill_test with the script, synthetic input (it reads input.txt) and expect set to the exact output. After a pass call skill_save with the fixture_id and the same example_input and example_output. Pure text changes can be a steps recipe instead, which the runner checks itself.
5. After reading web pages a chat cannot save skills. Tell the owner, and do it in a new chat from their own description.
6. To use one: skill_read it, follow the steps, run its scripts through the ordinary shell under the current access. A skill grants nothing. If a step proves wrong, finish the job another way, then correct the skill with skill_edit.
7. Tell the owner in one line what was saved and whether it waits for review in Memory & skills. They can say "disable" or "remove" at any time.`

func revision(doc string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(doc))) }

func runRecipe(steps []string, input string) (string, error) {
	if len(input) > 8192 || !utf8.ValidString(input) || len(steps) < 1 || len(steps) > 8 {
		return "", errors.New("recipe needs 1–8 steps and UTF-8 input up to 8192 bytes")
	}
	for _, step := range steps {
		switch step {
		case "trim":
			input = strings.TrimSpace(input)
		case "lowercase":
			input = strings.ToLower(input)
		case "uppercase":
			input = strings.ToUpper(input)
		case "collapse_space":
			input = strings.Join(strings.Fields(input), " ")
		default:
			return "", fmt.Errorf("unsupported recipe step %q", step)
		}
		if len(input) > 8192 {
			return "", errors.New("recipe output exceeds 8192 bytes")
		}
	}
	return input, nil
}

func recipeFrom(doc string) ([]string, error) {
	var steps []string
	if err := json.Unmarshal([]byte(frontValue(doc, "recipe_v1")), &steps); err != nil {
		return nil, errors.New("not a valid text recipe")
	}
	var input, output string
	if json.Unmarshal([]byte(frontValue(doc, "fixture_input")), &input) != nil || json.Unmarshal([]byte(frontValue(doc, "fixture_output")), &output) != nil {
		return nil, errors.New("recipe fixture is missing or malformed")
	}
	actual, err := runRecipe(steps, input)
	if err != nil {
		return nil, err
	}
	if actual != output {
		return nil, errors.New("stored recipe fixture mismatch")
	}
	return steps, nil
}

func (l *Learner) recipeApprovalPath(name string) string {
	return filepath.Join(l.StateDir, "recipe-approvals", slug(name)+".sha256")
}

// RunSkill runs only the bounded, effect-free text program of an active skill.
func (l *Learner) RunSkill(name, input string) (string, error) {
	if l.StateDir == "" {
		return "", errors.New("recipe execution needs runner-local storage")
	}
	doc, err := l.Load(name)
	if err != nil {
		return "", err
	}
	approved, err := os.ReadFile(l.recipeApprovalPath(name))
	if err != nil || string(approved) != revision(doc) {
		return "", errors.New("this recipe version has not been approved on this runner")
	}
	steps, err := recipeFrom(doc)
	if err != nil {
		return "", err
	}
	return runRecipe(steps, input)
}

// MatchRecipe returns only the simplest supported transformation reproducing
// the observed pair. Neither real example is retained in the proposed draft.
func MatchRecipe(input, output string) (Draft, error) {
	if input == output || strings.TrimSpace(output) == "" {
		return Draft{}, errors.New("need a changed, nonempty result")
	}
	const fixture = "  RiVer   BeTA  "
	for _, steps := range [][]string{{"trim"}, {"collapse_space"}, {"lowercase"}, {"uppercase"}, {"trim", "lowercase"}, {"trim", "uppercase"}, {"collapse_space", "lowercase"}, {"collapse_space", "uppercase"}} {
		if got, err := runRecipe(steps, input); err == nil && got == output {
			want, _ := runRecipe(steps, fixture)
			return Draft{Name: "text-" + strings.Join(steps, "-"), Description: "Normalize text with " + strings.Join(steps, ", "), Steps: steps, ExampleInput: fixture, ExampleOutput: want}, nil
		}
	}
	return Draft{}, errors.New("the Workbox result did not match a supported trim, spacing or case conversion")
}
