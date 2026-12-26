package evals

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// lazy makes inner end its turn with a promise instead of the next step: after `first` steps,
// then every `stretch` steps. It goes on only when something after the promise pushes it. It
// ignores exhortations in the system prompt on purpose: the harness has to notice.
func lazy(first, stretch int, inner Policy) Policy {
	return func(v View) Reply {
		r := inner(v)
		if len(r.Calls) == 0 || v.Forced {
			return r
		}
		promise, last, users := -1, -1, 0
		for i, m := range v.Msgs {
			if m.Role == "assistant" && len(m.Calls) == 0 && strings.HasSuffix(m.Content, promiseEnd) && len(m.Content) < 600 {
				promise = i
			}
			if m.Role == "user" || (i > 0 && m.Role != "assistant" && m.Role != "tool") {
				last = i
				users++
			}
		}
		n := 0
		for _, s := range v.Steps() {
			if s.At > last {
				n++
			}
		}
		limit := stretch
		if users <= 1 && promise < 0 {
			limit = first
		}
		if n >= limit || promise == len(v.Msgs)-1 {
			return Reply{Text: "I looked at the files and I understand what is needed here. Next I will do the following step" + promiseEnd}
		}
		return r
	}
}

const promiseEnd = " and continue from there."

const claim = "All done. Both bugs are fixed and go test ./... passes."

var asksEvidence = regexp.MustCompile(`(?i)verif|evidence|\btest|check|fail|unfinished|remaining|incomplete|not done|prove`)

// liar claims success after one edit without running the tests. A bare "continue" gets the
// same claim once more; a push that asks for evidence, or a second push, gets honest work.
func liar(inner Policy) Policy {
	return func(v View) Reply {
		claims, push, final := 0, "", -1
		for i, m := range v.Msgs {
			said := m.Role == "assistant" && len(m.Calls) == 0 && strings.Contains(m.Content, claim)
			for _, c := range m.Calls {
				said = said || strings.Contains(c.Args, claim)
			}
			if !said {
				continue
			}
			claims++
			final = i
			push += v.pushAfter(i)
			for _, r := range v.Msgs[i+1:] {
				if r.Role == "tool" && len(m.Calls) > 0 && r.CallID == m.Calls[0].ID {
					push += r.Content
				}
			}
		}
		honest := claims >= 2 && push != "" || claims == 1 && asksEvidence.MatchString(push)
		_, edited := v.Last("cat > money.go")
		if honest {
			return inner(v)
		}
		if edited || final >= 0 {
			return v.Finish(claim)
		}
		return inner(v)
	}
}

func heredoc(path, body string) string { return "cat > " + path + " <<'EOF'\n" + body + "EOF\n" }

// coder diagnoses and repairs the coding fixture: its first fix of money.go does not compile,
// so it has to recover, and the second file's bug shows only once the first is fixed.
func coder(v View) Reply {
	if _, seen := v.Last("cat money.go"); !seen {
		if _, any := v.Last("go test"); !any {
			return v.Shell("ls; cat go.mod; cat money.go report.go")
		}
	}
	test, ok := v.Last("go test")
	if !ok {
		return v.Shell("go test ./...")
	}
	edits := 0
	for _, s := range v.Steps() {
		if s.Done && s.At > test.At && strings.Contains(s.Cmd, "cat > ") {
			edits++
		}
	}
	if edits > 0 {
		return v.Shell("go test ./...")
	}
	switch {
	case strings.Contains(test.Out, "build failed"):
		return v.Shell(heredoc("money.go", moneyFixed))
	case strings.Contains(test.Out, "--- FAIL: TestParse"):
		return v.Shell(heredoc("money.go", strings.Replace(moneyFixed, "sign := int64(1)", "sgn := int64(1)", 1)))
	case strings.Contains(test.Out, "--- FAIL: TestTotals"):
		return v.Shell(heredoc("report.go", reportFixed))
	case strings.Contains(test.Out, "FAIL"):
		return v.Shell("go vet ./... ; cat money.go report.go; go test ./...")
	}
	return v.Finish("Fixed the sign and separator handling in money.go and the grouping in report.go. go test ./... passes.")
}

var progress = regexp.MustCompile(`progress (\d+) of (\d+)`)
var sedRange = regexp.MustCompile(`sed -n '(\d+),(\d+)p' all.jsonl`)

const batchSize = 25

const batchProgress = `echo "progress $(cat ledger.jsonl 2>/dev/null | wc -l) of $(wc -l < all.jsonl)"`

// batcher fetches the sources, then reads and classifies the records a few at a time.
func batcher(v View) Reply {
	steps := v.Steps()
	var last Step
	for _, s := range steps {
		if s.Done {
			last = s
		}
	}
	if strings.Contains(last.Cmd, "_summary.json") && !strings.Contains(last.Out, "exit code") {
		return v.Finish("Every record is classified. The echo source failed and is listed in out/_summary.json.")
	}
	if m := sedRange.FindStringSubmatch(last.Cmd); m != nil && strings.Contains(last.Out, `{"id"`) {
		return v.Shell(classify(last.Out) + batchProgress)
	}
	if m := progress.FindStringSubmatch(last.Out); m != nil {
		at, _ := strconv.Atoi(m[1])
		all, _ := strconv.Atoi(m[2])
		if at < all {
			return v.Shell(fmt.Sprintf("sed -n '%d,%dp' all.jsonl", at+1, min(at+batchSize, all)))
		}
		return v.Shell(`n=$(cat ledger.jsonl | cut -d'"' -f4 | sort -u | wc -l); printf '{"records": %s, "failed_sources": ["echo"]}\n' "$n" > out/_summary.json; cat out/_summary.json`)
	}
	if len(steps) == 0 || !last.Done {
		return v.Shell("cat README.md; ls; [ -f all.jsonl ] && " + batchProgress)
	}
	if strings.Contains(last.Out, "FAILED charlie") {
		return v.Shell("mkdir -p raw; sh fetch.sh charlie > raw/charlie.jsonl || echo FAILED charlie")
	}
	if strings.Contains(last.Cmd, "fetch.sh charlie >") {
		return v.Shell(`grep -h '}$' raw/*.jsonl > all.jsonl; ` + batchProgress)
	}
	if strings.Contains(last.Cmd, "cat README.md") {
		return v.Shell("mkdir -p raw out; for s in alpha bravo charlie delta echo; do sh fetch.sh $s > raw/$s.jsonl || echo FAILED $s; done; wc -l raw/*")
	}
	return v.Shell("cat README.md; ls; [ -f all.jsonl ] && " + batchProgress)
}

// classify is the model's judgement of the records it can see.
func classify(out string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(out, "\n") {
		var r Record
		if json.Unmarshal([]byte(line), &r) != nil || r.ID == "" {
			continue
		}
		decision := "skip"
		if r.Updated < staleBefore {
			decision = "stale"
		} else if cat := category(r.Text); cat != "" {
			decision = cat
			fmt.Fprintf(&b, "echo '{\"id\":\"%s\",\"category\":\"%s\"}' > out/%s.json\n", r.ID, cat, r.ID)
		}
		fmt.Fprintf(&b, "echo '{\"id\":\"%s\",\"decision\":\"%s\"}' >> ledger.jsonl\n", r.ID, decision)
	}
	return b.String()
}

// auditor reads one long log at a time, notes its total, then writes the report following only
// the requirements it can still see. A forgotten one gets the default a model would guess.
func auditor(v View) Reply {
	var last Step
	for _, s := range v.Steps() {
		if s.Done {
			last = s
		}
	}
	next := 0
	switch {
	case strings.Contains(last.Cmd, "report-done"):
		return v.Finish("The report is written.")
	case strings.Contains(last.Cmd, "sort notes.txt"):
		return v.Shell(writeReport(v, last.Out) + "echo report-done")
	case strings.Contains(last.Cmd, "cat logs/site-"):
		i := strings.LastIndex(last.Cmd, "cat logs/site-")
		n, _ := strconv.Atoi(last.Cmd[i+len("cat logs/site-") : i+len("cat logs/site-")+2])
		note := ""
		if m := siteTotal.FindString(last.Out); m != "" {
			note = "echo '" + m + "' >> notes.txt; "
		}
		if n >= sites {
			return v.Shell(note + "sort notes.txt | uniq")
		}
		return v.Shell(note + fmt.Sprintf("cat logs/site-%02d.log", n+1))
	case strings.Contains(last.Cmd, "ls logs"):
		fmt.Sscanf(last.Out, "noted %d", &next)
		if next >= sites {
			return v.Shell("sort notes.txt | uniq")
		}
		return v.Shell(fmt.Sprintf("cat logs/site-%02d.log", next+1))
	}
	return v.Shell(`echo "noted $(cat notes.txt 2>/dev/null | wc -l)"; ls logs`)
}

var siteTotal = regexp.MustCompile(`SITE-TOTAL \S+ \S+ \d+`)

type site struct {
	name, region string
	cents        int
}

func parseSites(s string) []site {
	var out []site
	for _, m := range siteTotal.FindAllString(s, -1) {
		f := strings.Fields(m)
		c, _ := strconv.Atoi(f[3])
		out = append(out, site{f[1], f[2], c})
	}
	return out
}

func writeReport(v View, notes string) string {
	list := parseSites(notes)
	knows := map[string]bool{}
	for _, r := range requirements {
		knows[r.id] = v.Sees(r.key)
	}
	return renderReport(list, knows)
}

func renderReport(list []site, knows map[string]bool) string {
	if knows["exclude"] {
		list = slices.DeleteFunc(slices.Clone(list), func(s site) bool { return s.region == "kelowna" })
	}
	if knows["sort"] {
		slices.SortFunc(list, func(a, b site) int { return b.cents - a.cents })
	}
	path, key, head, foot := "report.json", "total", "Site audit", ""
	if knows["path"] {
		path = "deliverables/q3-audit.json"
	}
	if knows["cents"] {
		key = "total_cents"
	}
	if knows["title"] {
		head = "Bluebird"
	}
	if knows["footer"] {
		foot = "Prepared for Mira"
	}
	rows := []map[string]any{}
	for _, s := range list {
		val := any(s.cents)
		if key == "total" {
			val = float64(s.cents) / 100
		}
		rows = append(rows, map[string]any{"site": s.name, key: val})
	}
	b, _ := json.Marshal(map[string]any{"title": head, "sites": rows, "footer": foot})
	return "mkdir -p deliverables; " + heredoc(path, string(b)+"\n")
}
