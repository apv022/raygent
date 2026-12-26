package evals

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// JSON is the report file.
func (r Report) JSON() []byte { b, _ := json.MarshalIndent(r, "", "  "); return append(b, '\n') }

var yes = map[bool]string{true: "yes", false: "**no**"}

func (r Report) groups() (names []string, by map[string][]Result) {
	by = map[string][]Result{}
	for _, x := range r.Results {
		if by[x.Group] == nil {
			names = append(names, x.Group)
		}
		by[x.Group] = append(by[x.Group], x)
	}
	return
}

// Markdown is the readable report.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Raygent acceptance run: %s\n\n%s. %d of %d scenarios completed, measured from files and stored state.\n\n", r.Label, r.Time.Format(time.RFC3339), r.Passed, r.Total)
	names, by := r.groups()
	b.WriteString("| Group | Completed | Owner prompts | Model calls | ~Tokens | ~Of those cached | Seconds |\n|---|---|---|---|---|---|---|\n")
	for _, g := range names {
		var ok, n, p, calls, tok, cached int
		var sec float64
		for _, x := range by[g] {
			if x.Skipped != "" {
				continue
			}
			n++
			if x.Completed {
				ok++
			}
			p, calls, tok, cached, sec = p+x.Prompts, calls+x.ModelCalls, tok+x.Tokens, cached+x.Cached, sec+x.WallSeconds
		}
		if n == 0 {
			fmt.Fprintf(&b, "| %s | not run | | | | | |\n", g)
			continue
		}
		fmt.Fprintf(&b, "| %s | %d/%d | %d | %d | %d | %d | %.0f |\n", g, ok, n, p, calls, tok, cached, sec)
	}
	for _, g := range names {
		fmt.Fprintf(&b, "\n## %s\n\n| Scenario | Model | Backend | Completed | Processed | Prompts | Calls | ~Tokens | ~Cached | Seconds | End | False success |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n", g)
		for _, x := range by[g] {
			if x.Skipped != "" {
				fmt.Fprintf(&b, "| %s | %s | | not run: %s | | | | | | | | |\n", x.Scenario, x.Trait, x.Skipped)
				continue
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %d/%d | %d | %d | %d | %d | %.1f | %s | %v |\n", x.Scenario, x.Trait, x.Backend, yes[x.Completed], x.Processed, x.Total,
				x.Prompts, x.ModelCalls, x.Tokens, x.Cached, x.WallSeconds, x.State, x.FalseSuccess)
		}
		b.WriteString("\n")
		for _, x := range by[g] {
			if x.Skipped != "" {
				continue
			}
			fmt.Fprintf(&b, "- **%s**: %s. Found: %s.", x.Scenario, x.About, strings.TrimSuffix(oneLine(x.Note, 400), "."))
			if x.Error != "" {
				fmt.Fprintf(&b, " Error: %s.", oneLine(x.Error, 300))
			}
			if x.Compactions+x.Continues > 0 {
				fmt.Fprintf(&b, " Compactions %d, engine continues %d.", x.Compactions, x.Continues)
			}
			if x.BadRequests > 0 {
				fmt.Fprintf(&b, " Requests refused as invalid: %d.", x.BadRequests)
			}
			if x.Recovery != "" {
				fmt.Fprintf(&b, " Recovery: %s.", x.Recovery)
			}
			if x.CompletedAfterContinue != nil {
				fmt.Fprintf(&b, " Completed after the owner said \"continue\": %v.", *x.CompletedAfterContinue)
			}
			if len(x.PromptsFor) > 0 {
				fmt.Fprintf(&b, " Asked the owner about: %s.", oneLine(strings.Join(x.PromptsFor, ", "), 300))
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// Compare puts two runs side by side, scenario by scenario.
func Compare(before, after Report) string {
	old := map[string]Result{}
	for _, x := range before.Results {
		old[x.Scenario] = x
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s against %s\n\n%d of %d completed before, %d of %d after.\n\n", after.Label, before.Label, before.Passed, before.Total, after.Passed, after.Total)
	b.WriteString("| Scenario | Model | Before | After | Processed | Prompts | Calls | ~Uncached tokens | Seconds |\n|---|---|---|---|---|---|---|---|---|\n")
	word := func(x Result, ok bool) string {
		if !ok || x.Skipped != "" {
			return "not run"
		}
		return yes[x.Completed]
	}
	skipped := 0
	for _, x := range after.Results {
		o, ok := old[x.Scenario]
		if x.Skipped != "" && (!ok || o.Skipped != "") {
			skipped++
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %d to %d of %d | %d to %d | %d to %d | %d to %d | %.1f to %.1f |\n", x.Scenario, x.Trait, word(o, ok), word(x, true),
			o.Processed, x.Processed, max(o.Total, x.Total), o.Prompts, x.Prompts, o.ModelCalls, x.ModelCalls, o.Tokens-o.Cached, x.Tokens-x.Cached, o.WallSeconds, x.WallSeconds)
	}
	if skipped > 0 {
		fmt.Fprintf(&b, "\n%d scenarios ran in neither: they need rootless Podman or take minutes.\n", skipped)
	}
	return b.String()
}
