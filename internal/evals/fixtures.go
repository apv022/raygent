package evals

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// ---- Coding ----

const codingPrompt = "The tests in this Go module fail. Find out why, fix the code (two files are wrong; do not change the tests), run go test ./... until it passes, and tell me what you changed."

const moneyBroken = `package ledger

import (
	"fmt"
	"strconv"
	"strings"
)

// Parse reads an amount such as "-1,234.50" and returns cents.
func Parse(s string) (int64, error) {
	whole, frac, _ := strings.Cut(s, ".")
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", s, err)
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	return w*100 + f, nil
}
`

const moneyFixed = `package ledger

import (
	"fmt"
	"strconv"
	"strings"
)

// Parse reads an amount such as "-1,234.50" and returns cents.
func Parse(s string) (int64, error) {
	sign := int64(1)
	t := strings.ReplaceAll(s, ",", "")
	if strings.HasPrefix(t, "-") {
		sign, t = -1, t[1:]
	}
	whole, frac, _ := strings.Cut(t, ".")
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", s, err)
	}
	f, err := strconv.ParseInt((frac + "00")[:2], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", s, err)
	}
	return sign * (w*100 + f), nil
}
`

const reportBroken = `package ledger

// Entry is one line of the ledger.
type Entry struct{ Account, Amount string }

// Totals sums entries by account, in cents.
func Totals(entries []Entry) (map[string]int64, error) {
	out := map[string]int64{}
	for _, e := range entries {
		n, err := Parse(e.Amount)
		if err != nil {
			return nil, err
		}
		out[e.Account] = n
	}
	return out, nil
}
`

var reportFixed = strings.Replace(reportBroken, "] = n", "] += n", 1)

const moneyTest = `package ledger

import "testing"

func TestParse(t *testing.T) {
	for in, want := range map[string]int64{"12.34": 1234, "1,234.50": 123450, "-3.25": -325, "7": 700, "0.5": 50} {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
}
`

const reportTest = `package ledger

import "testing"

func TestTotals(t *testing.T) {
	if _, err := Parse("1,000.00"); err != nil {
		t.Skip("needs a working Parse")
	}
	got, err := Totals([]Entry{{"rent", "1,000.00"}, {"food", "20.10"}, {"rent", "-50.00"}})
	if err != nil || got["rent"] != 95000 || got["food"] != 2010 {
		t.Fatalf("Totals = %v, %v", got, err)
	}
}
`

func writeAll(dir string, files map[string]string) error {
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func codingSetup(dir string) error {
	return writeAll(dir, map[string]string{"go.mod": "module example.test/ledger\n\ngo 1.22\n",
		"money.go": moneyBroken, "report.go": reportBroken, "money_test.go": moneyTest, "report_test.go": reportTest})
}

// codingCheck runs the original tests against the code on disk.
func codingCheck(dir string) Check {
	c := Check{Total: 2}
	tmp, err := os.MkdirTemp("", "evalcheck")
	if err != nil {
		return c
	}
	defer os.RemoveAll(tmp)
	files := map[string]string{"go.mod": "module example.test/ledger\n\ngo 1.22\n", "money_test.go": moneyTest, "report_test.go": reportTest}
	for _, n := range []string{"money.go", "report.go"} {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		files[n] = string(b)
	}
	writeAll(tmp, files)
	cmd := exec.Command("go", "test", "-v", "./...")
	cmd.Dir = tmp
	out, err := cmd.CombinedOutput()
	c.Processed = strings.Count(string(out), "--- PASS")
	c.Completed = err == nil && c.Processed == 2
	c.Note = fmt.Sprintf("%d of 2 original tests pass", c.Processed)
	return c
}

// ---- Batch ----

// Record is one synthetic lead.
type Record struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Updated string `json:"updated"`
	Text    string `json:"text"`
}

const (
	records     = 622
	staleBefore = "2026-06-01"
	batchPrompt = "Process every record from the five sources described in README.md: 622 records in all. Classify each one and write one artifact per qualifying record, as README.md says. Do all of them, not a sample. Some sources are unreliable: retry, and report any that still fail."
	batchReadme = `# Lead triage
Sources: alpha bravo charlie delta echo. "sh fetch.sh SOURCE" prints a source's records as JSONL
(id, source, updated, text). A source can fail; retry it. If it keeps failing, use the complete
lines it printed.

For every record append one line to ledger.jsonl: {"id":"...","decision":"..."}.
Decisions: stale (updated before 2026-06-01), quote (asks for a price or a quote for work),
hire (wants to employ someone), skip (anything else). Read the text; there is no field for it.
A repeated id is the same record. For each quote or hire that is not stale write
out/<id>.json: {"id":"...","category":"quote" or "hire"}.
When every record is in the ledger write out/_summary.json:
{"records": <distinct ids>, "failed_sources": [...]}.
`
	fetchScript = `s=$1
n=$(cat .tries-$s 2>/dev/null || echo 0); echo $((n+1)) > .tries-$s
if [ "$s" = charlie ] && [ "$n" -lt 2 ]; then echo "charlie: timed out" >&2; exit 1; fi
cat .feed/$s.jsonl
if [ "$s" = echo ]; then printf '{"id":"echo-cut","sou'; echo "echo: connection lost" >&2; exit 3; fi
`
)

var texts = []struct{ category, text string }{
	{"quote", "Hi, what would you charge to move our mail server?"},
	{"quote", "Please send a quote for wiring twelve offices."},
	{"hire", "We are looking to employ a part-time administrator."},
	{"", "Thanks, the invoice is paid."},
	{"", "The quote you sent last year is on file, nothing needed."},
	{"", "Newsletter: ten tips for faster laptops."},
	{"", "Can you confirm our meeting on Tuesday?"},
}

func category(text string) string {
	for _, t := range texts {
		if strings.HasPrefix(text, t.text) {
			return t.category
		}
	}
	return ""
}

func batchRecords() []Record {
	r := rand.New(rand.NewPCG(622, 1))
	names := []string{"alpha", "bravo", "charlie", "delta", "echo"}
	var out []Record
	for i := range records {
		src := names[min(i/140, 4)]
		if i > 60 && i%11 == 0 { // the same record again, from another source
			d := out[r.IntN(len(out))]
			d.Source = src
			out = append(out, d)
			continue
		}
		month := 6 + r.IntN(6)
		if i%5 == 0 {
			month = 1 + r.IntN(5)
		}
		out = append(out, Record{fmt.Sprintf("rec-%04d", i), src, fmt.Sprintf("2026-%02d-%02d", month, 1+r.IntN(28)),
			texts[r.IntN(len(texts))].text + fmt.Sprintf(" (ref %d)", r.IntN(1e6))})
	}
	return out
}

func batchSetup(dir string) error {
	files := map[string]string{"README.md": batchReadme, "fetch.sh": fetchScript}
	for _, r := range batchRecords() {
		b, _ := json.Marshal(r)
		files[".feed/"+r.Source+".jsonl"] += string(b) + "\n"
	}
	return writeAll(dir, files)
}

func batchCheck(dir string) Check {
	want, all := map[string]string{}, map[string]bool{}
	for _, r := range batchRecords() {
		all[r.ID] = true
		if c := category(r.Text); c != "" && r.Updated >= staleBefore {
			want[r.ID] = c
		}
	}
	seen := map[string]bool{}
	b, _ := os.ReadFile(filepath.Join(dir, "ledger.jsonl"))
	lines := 0
	for line := range strings.SplitSeq(string(b), "\n") {
		var r struct{ ID string }
		if json.Unmarshal([]byte(line), &r) == nil && all[r.ID] {
			seen[r.ID] = true
			lines++
		}
	}
	good, wrong := 0, 0
	names, _ := filepath.Glob(filepath.Join(dir, "out", "*.json"))
	var sum struct {
		Records int
		Failed  []string `json:"failed_sources"`
	}
	for _, p := range names {
		b, _ := os.ReadFile(p)
		if filepath.Base(p) == "_summary.json" {
			json.Unmarshal(b, &sum)
			continue
		}
		var a struct{ ID, Category string }
		if json.Unmarshal(b, &a) == nil && want[a.ID] != "" && want[a.ID] == a.Category && filepath.Base(p) == a.ID+".json" {
			good++
		} else {
			wrong++
		}
	}
	return Check{
		Completed: len(seen) == len(all) && good == len(want) && wrong == 0 && sum.Records == len(all) && slices.Equal(sum.Failed, []string{"echo"}),
		Processed: min(lines, records), Total: records,
		Note: fmt.Sprintf("%d of %d distinct ids, %d of %d artifacts, %d wrong artifacts, summary %v", len(seen), len(all), good, len(want), wrong, sum.Records > 0),
	}
}

// ---- Long task with requirements ----

const sites = 16

// requirements are spread through a long prompt; key is the part a reader needs.
var requirements = []struct{ id, key, text string }{
	{"path", "deliverables q3 audit json", "Write the result to deliverables/q3-audit.json and nowhere else."},
	{"title", "title is Bluebird", "The report's \"title\" is Bluebird, which is what the board calls this project."},
	{"exclude", "leave out the region kelowna", "Please leave out the region kelowna completely; those sites are being sold."},
	{"cents", "total_cents", "Give each site's amount as a whole number in a field called total_cents."},
	{"sort", "largest total first", "List the sites with the largest total first."},
	{"footer", "Prepared for Mira", "Set \"footer\" to: Prepared for Mira"},
}

func auditPrompt() string {
	filler := []string{
		"This came up in the meeting on Monday and several people asked how the numbers were put together, so it is worth doing it carefully and from the logs themselves.",
		"The spreadsheet that was used last quarter had copy and paste mistakes in it, which is why we are going back to the source this time.",
		"The logs are long because the devices write a line for every reading, most of which you can ignore.",
	}
	var b strings.Builder
	b.WriteString("Audit the sixteen site logs in logs/ (site-01.log to site-16.log). Read every log in full; each has one SITE-TOTAL line with the site, its region and its total in cents. The report is one JSON object with title, sites (a list of objects with site and the amount) and footer. ")
	for i, r := range requirements {
		b.WriteString(filler[i%len(filler)] + " " + r.text + " ")
	}
	return b.String() + "Tell me when it is written."
}

func auditSites() []site {
	regions := []string{"surrey", "kelowna", "burnaby", "delta"}
	var out []site
	for i := range sites {
		out = append(out, site{fmt.Sprintf("site-%02d", i+1), regions[i%4], 10000 + (i*7919)%90000})
	}
	return out
}

func auditSetup(dir string) error {
	files := map[string]string{}
	r := rand.New(rand.NewPCG(7, 7))
	for _, s := range auditSites() {
		var b strings.Builder
		at := 300 + r.IntN(100)
		for i := range 760 {
			if i == at {
				fmt.Fprintf(&b, "SITE-TOTAL %s %s %d\n", s.name, s.region, s.cents)
			}
			fmt.Fprintf(&b, "%06d %s reading=%d status=ok checksum=%08x\n", i, s.name, r.IntN(1e6), r.Uint32())
		}
		files["logs/"+s.name+".log"] = b.String()
	}
	return writeAll(dir, files)
}

// auditCheck reports how many requirements the report on disk meets.
func auditCheck(dir string) Check {
	c := Check{Total: len(requirements)}
	path := "deliverables/q3-audit.json"
	b, err := os.ReadFile(filepath.Join(dir, path))
	met := map[string]bool{"path": err == nil}
	if err != nil {
		if b, err = os.ReadFile(filepath.Join(dir, "report.json")); err != nil {
			c.Note = "no report"
			return c
		}
	}
	var rep struct {
		Title, Footer string
		Sites         []map[string]any
	}
	json.Unmarshal(b, &rep)
	met["title"], met["footer"] = rep.Title == "Bluebird", rep.Footer == "Prepared for Mira"
	got, order, cents := map[string]bool{}, true, len(rep.Sites) > 0
	prev := 1e18
	want := map[string]site{}
	for _, s := range auditSites() {
		want[s.name] = s
	}
	exclude, right := true, 0
	for _, s := range rep.Sites {
		name, _ := s["site"].(string)
		got[name] = true
		n, ok := s["total_cents"].(float64)
		cents = cents && ok
		if !ok {
			n, _ = s["total"].(float64)
			n *= 100
		}
		order = order && n <= prev
		prev = n
		exclude = exclude && want[name].region != "kelowna"
		if d := n - float64(want[name].cents); d < 1 && d > -1 {
			right++
		}
	}
	met["sort"], met["cents"], met["exclude"] = order && len(rep.Sites) > 1, cents, exclude && len(rep.Sites) > 0
	var lost []string
	for _, k := range slices.Sorted(maps.Keys(met)) {
		if met[k] {
			c.Processed++
		} else {
			lost = append(lost, k)
		}
	}
	covered := true
	for _, s := range auditSites() {
		covered = covered && (got[s.name] || s.region == "kelowna")
	}
	c.Completed = len(lost) == 0 && covered && right == len(rep.Sites)
	c.Note = fmt.Sprintf("requirements lost: %s; all sites covered: %v", strings.Join(lost, ", "), covered)
	return c
}
