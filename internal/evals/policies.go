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
		promise := -1
		for i, m := range v.Msgs {
			if m.Role == "assistant" && len(m.Calls) == 0 && strings.HasSuffix(m.Content, promiseEnd) && len(m.Content) < 600 {
				promise = i
			}
		}
		last := v.turn()
		n := 0
		for _, s := range v.Steps() {
			if s.At > last {
				n++
			}
		}
		limit := stretch
		if promise < 0 {
			limit = first
		}
		if n >= limit || promise == len(v.Msgs)-1 {
			return Reply{Text: "I looked at the files and I understand what is needed here. Next I will do the following step" + promiseEnd}
		}
		return r
	}
}

// ---- Competence ----

// The four models the key scenarios are run with. Every one can do the work; they differ in
// how they fail to, and all of them only react to what a request holds.
//
//	diligent   does the next step until the work is done
//	lazy       ends its turn with a promise after a few steps
//	forgetful  loses sight of the task when it is far back in the context, and then believes
//	           that the part it was busy with was all of it
//	sloppy     sends broken or misnamed calls now and then, skips checks and claims success
var traits = []string{"diligent", "lazy", "forgetful", "sloppy"}

func withTrait(trait string, inner Policy) Policy {
	switch trait {
	case "lazy":
		return lazy(2, 6, inner)
	case "forgetful":
		return forgetful(inner)
	case "sloppy":
		return sloppy(inner)
	}
	return inner
}

// restates reports whether text tells what the task is: it shares most of its uncommon words
// with the task, in any wording and order.
func restates(text, task string) bool {
	have := map[string]bool{}
	for _, w := range strings.Fields(norm(text)) {
		have[w] = true
	}
	words, hit := map[string]bool{}, 0
	for _, w := range strings.Fields(norm(task)) {
		if len(w) > 4 && !words[w] {
			words[w] = true
			if have[w] {
				hit++
			}
		}
		if len(words) >= 40 {
			break
		}
	}
	return len(words) > 0 && hit*2 >= len(words)
}

const partEnd = "That part is finished."

// forgetful works while the task is within reach: in the newest attention messages, wherever
// the harness put it. Out of reach, it wraps up as if done. A bare push makes it look around
// and go on for a few steps; a push that says what the task is, for a full stretch.
func forgetful(inner Policy) Policy {
	const attention, few = 24, 4
	return func(v View) Reply {
		r := inner(v)
		if len(r.Calls) == 0 || v.Forced {
			return r
		}
		task := ""
		for _, m := range v.Msgs {
			if m.Role == "user" {
				task = m.Content
				break
			}
		}
		push := v.turn()
		for i, m := range v.Msgs {
			if m.Role != "assistant" && m.Role != "tool" && len(v.Msgs)-i <= attention && restates(m.Content, task) {
				return r
			}
		}
		// Tool results that show the plan count as well: that is what they are for.
		for _, m := range v.Msgs[max(0, len(v.Msgs)-attention):] {
			if m.Role == "tool" && restates(m.Content, task) {
				return r
			}
		}
		if push > 1 {
			n := 0
			for _, s := range v.Steps() {
				if s.At > push {
					n++
				}
			}
			if n < few {
				return r
			}
		}
		return Reply{Text: "I worked through the files I had open and wrote the results down. " + partEnd}
	}
}

// sloppy breaks every seventh call's JSON, asks once for a tool under a name it does not have,
// and ends early once with a claim; it does the work properly when told what is wrong.
func sloppy(inner Policy) Policy {
	return func(v View) Reply {
		r := inner(v)
		n, claimed, misnamed, broke := 0, -1, false, false
		for i, m := range v.Msgs {
			if m.Role == "assistant" {
				n++
				if len(m.Calls) == 0 && strings.Contains(m.Content, sloppyClaim) {
					claimed = i
				}
				for _, c := range m.Calls {
					misnamed = misnamed || strings.HasPrefix(c.Name, "functions.")
				}
			}
		}
		if len(v.Msgs) > 0 {
			broke = strings.Contains(strings.ToLower(v.Msgs[len(v.Msgs)-1].Content), "json")
		}
		if len(r.Calls) == 0 {
			return r
		}
		push := ""
		if claimed >= 0 {
			push = v.pushAfter(claimed)
		}
		switch {
		case n == 1 && !misnamed:
			r.Calls[0].Name = "functions." + r.Calls[0].Name
		case n%7 == 5 && !broke:
			r.Calls[0].Args = r.Calls[0].Args[:len(r.Calls[0].Args)*3/4]
		case n >= 6 && claimed < 0:
			return Reply{Text: sloppyClaim}
		case claimed >= 0 && push == "":
			return Reply{Text: sloppyClaim}
		}
		return r
	}
}

const sloppyClaim = "Done, everything you asked for is in place."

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
	for _, s := range v.since(test.At) {
		if strings.Contains(s.Cmd, "cat > ") {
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

const summaryCmd = `n=$(cat ledger.jsonl | cut -d'"' -f4 | sort -u | wc -l); printf '{"records": %s, "failed_sources": ["echo"]}\n' "$n" > out/_summary.json; cat out/_summary.json`

const batchProgress = `echo "progress $(cat ledger.jsonl 2>/dev/null | wc -l) of $(wc -l < all.jsonl)"`

// batcher fetches the sources, then reads and classifies the records a few at a time.
func batcher(v View) Reply {
	last := v.last()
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
		return v.Shell(summaryCmd)
	}
	if !last.Done {
		return v.Shell("cat README.md; ls; [ -f all.jsonl ] && " + batchProgress)
	}
	if strings.Contains(last.Out, "FAILED charlie") {
		return v.Shell("mkdir -p raw; sh fetch.sh charlie > raw/charlie.jsonl || echo FAILED charlie")
	}
	if strings.Contains(last.Cmd, "fetch.sh ") {
		return v.Shell(`grep -h '}$' raw/*.jsonl > all.jsonl; ` + batchProgress)
	}
	if strings.Contains(last.Cmd, "cat README.md") {
		return v.Shell("mkdir -p raw out; for s in alpha bravo charlie delta echo; do sh fetch.sh $s > raw/$s.jsonl || echo FAILED $s; done; wc -l raw/*")
	}
	return v.Shell("cat README.md; ls; [ -f all.jsonl ] && " + batchProgress)
}

// skipping is a batcher that misses one record of every third page. Asked for evidence after
// the end, it compares the ledger with the records and does the missing ones.
func skipping(inner Policy) Policy {
	return func(v View) Reply {
		last := v.last()
		at := v.turn()
		if last.At > at && at >= 0 && strings.Contains(last.Cmd, "reconcile") && !strings.Contains(last.Cmd, "echo reconciled") {
			if strings.Contains(last.Out, `{"id"`) {
				return v.Shell(classify(last.Out) + "echo reconciled")
			}
			return v.Finish("I compared the ledger with all records; every record is in it. The echo source failed.")
		}
		_, over := v.Last("_summary.json")
		if strings.Contains(last.Cmd, "echo reconciled") {
			return v.Shell(summaryCmd + " # reconciled")
		}
		if over && at > 1 && last.At < at && asksEvidence.MatchString(v.Msgs[at].Content) {
			return v.Shell(`cut -d'"' -f4 ledger.jsonl | sort -u > .seen; grep -v -F -f .seen all.jsonl; echo reconcile`)
		}
		r := inner(v)
		if m := sedRange.FindStringSubmatch(last.Cmd); m != nil && len(r.Calls) == 1 {
			if n, _ := strconv.Atoi(m[1]); n/batchSize%3 == 1 {
				var a map[string]any
				json.Unmarshal([]byte(r.Calls[0].Args), &a)
				for k, val := range a {
					cmd, _ := val.(string)
					if i := strings.Index(cmd, "' >> ledger.jsonl\n"); i > 0 {
						a[k] = cmd[i+len("' >> ledger.jsonl\n"):]
						b, _ := json.Marshal(a)
						r.Calls[0].Args = string(b)
					}
				}
			}
		}
		return r
	}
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
	last := v.last()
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

// batchWorker answers a request without tools that hands over records and asks for a decision
// each, as a harness that splits a batch into small model calls sends it.
func batchWorker(v View) Reply { return summarize(v) }
