package fakecore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// The demo scenarios: one scripted task for every state a client has to show. A prompt that
// starts with "demo:<name>" runs one at the usual pace; Options.Showcase seeds the list with
// all of them, already some way in. Everything is made up.

type stage struct {
	c    *Core
	s    *session
	ctx  context.Context
	at   time.Time // a virtual clock while a showcase chat is being filled in; zero when live
	n    int
	plan core.PlanInfo
}

// scenario is one script. It ends the task itself.
type scenario func(*stage)

var scenarios = map[string]scenario{
	"batch": demoBatch, "build": demoBuild, "edit": demoEdit, "partial": demoPartial,
	"blocked": demoBlocked, "paused": demoPaused, "table": demoTable, "offer": demoOffer,
	"error": demoError, "ask": demoAsk,
}

func demoFor(prompt string) scenario {
	name, ok := strings.CutPrefix(strings.TrimSpace(prompt), "demo:")
	if !ok {
		return nil
	}
	name, _, _ = strings.Cut(name, " ")
	return scenarios[strings.TrimSpace(name)]
}

func (g *stage) say(e core.Event) {
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	if e.Type == core.EvPlan && e.Plan != nil {
		p := *e.Plan
		g.s.info.Plan = &p
	}
	g.c.emit(g.s, e)
	if !g.at.IsZero() {
		g.s.events[len(g.s.events)-1].Time = g.at
		g.s.info.Updated = g.at
	}
}

// wait passes time: on the virtual clock at once, else by really waiting. False: cancelled.
func (g *stage) wait(d time.Duration) bool {
	if !g.at.IsZero() {
		g.at = g.at.Add(d)
		return g.ctx.Err() == nil
	}
	if g.c.delay > 0 {
		d = min(d, 8*g.c.delay)
	} else {
		d = 0
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-g.ctx.Done():
		return false
	}
}

// live ends the virtual clock: from here on the script runs as you watch.
func (g *stage) live() { g.at = time.Time{} }

func (g *stage) text(s string) {
	if !g.at.IsZero() || g.c.delay <= 0 {
		g.say(core.Event{Type: core.EvText, Text: s})
		return
	}
	g.c.stream(g.ctx, g.s, s)
}

func (g *stage) think(s string) { g.say(core.Event{Type: core.EvReasoning, Text: s}) }

func (g *stage) id() string { g.n++; return fmt.Sprintf("demo_%d_%d", g.s.turn, g.n) }

// call runs one tool call. live lines are streamed first, as a running command's output.
func (g *stage) call(tool, args, out string, ms int64, live ...string) core.ToolCallInfo {
	c := g.begin(tool, args)
	for _, l := range live {
		g.say(core.Event{Type: core.EvToolOutput, Call: &core.ToolCallInfo{ID: c.ID, Tool: tool}, Text: l})
		if !g.wait(time.Duration(ms/int64(len(live))) * time.Millisecond) {
			break
		}
	}
	if len(live) == 0 {
		g.wait(time.Duration(ms) * time.Millisecond)
	}
	g.end(c, core.ToolResult{Output: out, Millis: ms})
	return c
}

func (g *stage) begin(tool, args string) core.ToolCallInfo {
	c := core.ToolCallInfo{ID: g.id(), Tool: tool, Arguments: args}
	g.say(core.Event{Type: core.EvToolStart, Call: &c, Decision: &core.DecisionInfo{Action: "allow", Rules: []string{"allow-workspace"}}})
	return c
}

func (g *stage) end(c core.ToolCallInfo, r core.ToolResult) {
	g.say(core.Event{Type: core.EvToolResult, Call: &c, Result: &r})
}

func (g *stage) steps(objective string, items ...string) {
	g.plan = core.PlanInfo{Objective: objective}
	for i, t := range items {
		g.plan.Items = append(g.plan.Items, core.PlanItem{ID: fmt.Sprint(i + 1), Text: t, Status: "open"})
	}
	g.show()
}

func (g *stage) step(i int, status, evidence string) {
	items := append([]core.PlanItem(nil), g.plan.Items...)
	items[i].Status, items[i].Evidence = status, evidence
	g.plan.Items = items
	g.show()
}

func (g *stage) show() {
	p := g.plan
	if p.Batch != nil {
		b := *p.Batch
		p.Batch = &b
	}
	p.Updated = g.c.clock()
	if !g.at.IsZero() {
		p.Updated = g.at
	}
	g.say(core.Event{Type: core.EvPlan, Plan: &p})
}

func (g *stage) usage(in, cached, out int, usd float64) {
	g.say(core.Event{Type: core.EvUsage, Usage: &core.UsageInfo{Model: "alpha-large", Role: "main", Input: in, Cached: ptr(cached), Output: out, CostUSD: cost(usd), Millis: 4200, FirstMillis: 640}})
}

// finish ends the task with an outcome, as the real loop does.
func (g *stage) finish(o core.Outcome, answer, blocker string) {
	if g.plan.Objective != "" {
		g.plan.Outcome, g.plan.Blocker = o, blocker
		g.show()
	}
	st := core.StateIdle
	if o == core.OutcomePaused {
		st = core.StatePaused
	}
	c, s := g.c, g.s
	g.say(core.Event{Type: core.EvDone, Text: answer, Outcome: o})
	c.mu.Lock()
	s.running, s.answer, s.info.State = false, answer, st
	c.mu.Unlock()
	g.say(core.Event{Type: core.EvState, State: st, Outcome: o})
	close(s.done)
}

// stopped ends the task when the owner cancelled it.
func (g *stage) stopped() bool {
	if g.ctx.Err() == nil {
		return false
	}
	g.live()
	g.finish(core.OutcomeCanceled, "", "")
	return true
}

const batchTotal = 622

func demoBatch(g *stage) {
	g.think("622 records is too many for one pass. I'll list them, check each one against the schema, fix what I can and keep count.")
	g.steps("Check all 622 library records and fix the broken ones",
		"List every record", "Check each record against the schema", "Repair missing years and artists", "Recheck the repaired records", "Write the report")
	g.step(0, "active", "")
	g.call("shell", `{"command":"ls records/*.json | wc -l"}`, "622\n", 34)
	g.step(0, "done", "ls counted 622 files")
	g.step(1, "active", "")
	g.text("There are 622 records. I'm checking them in batches of 25 and saving each result as I go.")
	b := &core.BatchInfo{ID: "records", Total: batchTotal}
	g.plan.Batch = b
	for b.Done < 200 {
		b.Done += 25
		g.call("shell", fmt.Sprintf(`{"command":"python3 check.py --from %d --count 25"}`, b.Done-24), fmt.Sprintf("checked %d to %d: 24 ok, 1 repaired\n", b.Done-24, b.Done), 5200)
		if b.Done == 75 {
			b.Failed = 2
		}
		if b.Done == 150 {
			b.Failed, b.Skipped = 3, 1
		}
		g.show()
		g.usage(9000+b.Done*12, 8200, 160, .002)
		if g.stopped() {
			return
		}
	}
	g.say(core.Event{Type: core.EvContinue, Text: "422 records are still open, so the work goes on."})
	b.Done = 214
	g.show()
	g.live()
	c := g.begin("shell", `{"command":"python3 check.py --from 215 --count 408 --verbose","timeout":3600}`)
	for b.Done < batchTotal {
		b.Done++
		line := fmt.Sprintf("\x1b[32mok\x1b[0m     records/%04d.json\n", b.Done)
		if b.Done%37 == 0 {
			line = fmt.Sprintf("\x1b[33mfixed\x1b[0m  records/%04d.json  year was missing\n", b.Done)
		}
		if b.Done%180 == 0 {
			b.Failed++
			line = fmt.Sprintf("\x1b[31mfailed\x1b[0m records/%04d.json  not valid JSON\n", b.Done)
		}
		g.say(core.Event{Type: core.EvToolOutput, Call: &core.ToolCallInfo{ID: c.ID, Tool: "shell"}, Text: line})
		if b.Done%3 == 0 {
			g.show()
		}
		if !g.wait(700 * time.Millisecond) {
			g.stopped()
			return
		}
	}
	g.end(c, core.ToolResult{Output: "checked 408 records\n", Millis: 280000})
	g.step(1, "done", "622 of 622 checked")
	g.step(2, "done", "17 repaired")
	g.step(3, "done", "all 17 pass now")
	g.step(4, "done", "report.md written")
	g.text("All 622 records are checked. 17 were repaired and 5 are not valid JSON; they are listed in `report.md`.")
	g.finish(core.OutcomeDone, "622 records checked.", "")
}

var buildLines = []string{
	"$ go test -race ./...\n", "\x1b[32mok\x1b[0m  \tdemo/app\t0.412s\n", "\x1b[32mok\x1b[0m  \tdemo/app/store\t1.020s\n",
	"\x1b[32mok\x1b[0m  \tdemo/app/web\t3.318s\n", "=== RUN   TestCacheExpiry\n", "    cache_test.go:41: waiting for the sweeper\n",
	"\x1b[1;31m--- FAIL: TestCacheExpiry (2.01s)\x1b[0m\n", "    cache_test.go:47: got 3 items, want 2\n", "\x1b[31mFAIL\x1b[0m\tdemo/app/cache\t2.044s\n",
}

func demoBuild(g *stage) {
	g.steps("Get the build green and keep it running", "Run the test suite", "Fix what fails", "Start the dev server")
	g.step(0, "active", "")
	g.text("Starting the dev server in the background, then the tests.")
	c := g.begin("shell", `{"command":"npm run dev","background":true}`)
	g.end(c, core.ToolResult{Output: "started in the background as p1\n", Millis: 60})
	g.c.spawn(g.s, "npm run dev", false, "\n> demo-app@1.4.0 dev\n> vite\n\n  \x1b[32mVITE v6.0.3\x1b[0m  ready in 412 ms\n\n  Local:   http://localhost:5173/\n", "\x1b[2m12:0%d:1%d\x1b[0m \x1b[36m[vite]\x1b[0m hmr update /src/App.tsx\n")
	g.c.spawn(g.s, "python3 -i analyse.py", true, "Python 3.12.3 (main)\r\nType \"help\" for more information.\r\n>>> ", "")
	c = g.begin("shell", `{"command":"go test -race ./...","timeout":1800}`)
	for i := 0; ; i++ {
		l := fmt.Sprintf("\x1b[32mok\x1b[0m  \tdemo/app/pkg%02d\t0.%03ds\n", i, 100+i*7%800)
		if i < len(buildLines) {
			l = buildLines[i]
		} else {
			g.live()
		}
		g.say(core.Event{Type: core.EvToolOutput, Call: &core.ToolCallInfo{ID: c.ID, Tool: "shell"}, Text: l})
		if !g.wait(900 * time.Millisecond) {
			g.stopped()
			return
		}
		if i > 400 {
			break
		}
	}
	g.end(c, core.ToolResult{Output: "FAIL\tdemo/app/cache\t2.044s\n\n[exit code 1]", IsError: true, Millis: 360000})
	g.finish(core.OutcomePartial, "The suite ran.", "")
}

func demoEdit(g *stage) {
	g.s.info.Mode, g.s.info.Project, g.s.info.ProjectAccess, g.s.info.ProjectNetwork = core.ModeCoder, "~/code/demo-app", core.AccessFull, "pasta"
	g.steps("Fix the cache that returns expired items", "Find the cause", "Fix it with a test", "Run the tests")
	g.step(0, "active", "")
	g.text("I'll read the cache and its callers first.")
	g.call("read", `{"path":"store/cache.go"}`, "package store\n\ntype Cache struct {\n\tmu    sync.Mutex\n\titems map[string]Item\n}\n", 4)
	g.call("read", `{"path":"store/item.go"}`, "package store\n\ntype Item struct {\n\tExpires int64\n}\n", 3)
	g.call("read", `{"path":"web/handlers.go","offset":80,"limit":60}`, "func (h *Handler) item(w http.ResponseWriter, r *http.Request) {\n", 3)
	g.call("list", `{"path":"store"}`, "cache.go\nitem.go\n", 2)
	g.step(0, "done", "Get checks expiry with time.Now, never the cache's clock")
	g.step(1, "active", "")
	g.call("edit", `{"path":"store/cache.go","old":"\tif !ok || it.expired(time.Now()) {\n\t\treturn Item{}, false\n\t}","new":"\tif !ok {\n\t\treturn Item{}, false\n\t}\n\tif it.expired(c.now()) {\n\t\tdelete(c.items, key)\n\t\treturn Item{}, false\n\t}"}`, "edited store/cache.go\n", 6)
	g.call("write", `{"path":"store/cache_test.go","content":"package store\n\nfunc TestExpiredItemsAreDropped(t *testing.T) {\n\tc := New(WithClock(fixed(10)))\n\tc.Put(\"k\", Item{Expires: 5})\n\tif _, ok := c.Get(\"k\"); ok {\n\t\tt.Fatal(\"expired item returned\")\n\t}\n}\n"}`, "wrote store/cache_test.go (9 lines)\n", 5)
	g.step(1, "done", "cache.go and a new test")
	g.step(2, "active", "")
	c := g.begin("shell", `{"command":"go test ./store/ -run Expired -count=1"}`)
	g.end(c, core.ToolResult{Output: "\x1b[31m--- FAIL: TestExpiredItemsAreDropped (0.00s)\x1b[0m\n    cache_test.go:4: undefined: fixed\nFAIL\tdemo/app/store [build failed]\n\n[exit code 1]", IsError: true, Millis: 1840})
	g.say(core.Event{Type: core.EvContinue, Text: "The test run failed, so the work goes on."})
	g.call("edit", `{"path":"store/cache_test.go","old":"package store\n","new":"package store\n\nimport \"testing\"\n\nfunc fixed(t int64) func() int64 { return func() int64 { return t } }\n"}`, "edited store/cache_test.go\n", 5)
	g.call("shell", `{"command":"go test ./... 2>&1 | tail -4"}`, "\x1b[32mok\x1b[0m  \tdemo/app\t0.412s\n\x1b[32mok\x1b[0m  \tdemo/app/store\t0.020s\n\x1b[32mok\x1b[0m  \tdemo/app/web\t1.318s\n", 2310)
	g.step(2, "done", "go test ./... passed")
	g.usage(18200, 16000, 940, .012)
	g.text("The cache checked expiry against the wall clock instead of its own clock, so items lived too long in tests and after a clock change.\n\n- `Get` now uses the cache's clock and drops the expired item\n- a new test covers it\n\n`go test ./...` passes. Nothing is committed.")
	g.finish(core.OutcomeDone, "Fixed the cache.", "")
}

func demoPartial(g *stage) {
	g.steps("Tidy the photo archive", "Group photos by month", "Remove exact duplicates", "Rename the scans")
	g.step(0, "done", "412 photos in 18 folders")
	g.step(1, "done", "37 duplicates moved to trash")
	g.step(2, "blocked", "the scans have no dates")
	g.call("shell", `{"command":"exiftool -DateTimeOriginal scans/ | head"}`, "0 image files read\n", 220)
	g.text("The photos are grouped and the duplicates are gone. The 24 scans carry no date, so they keep their names for now.")
	g.finish(core.OutcomePartial, "Two of three steps are done.", "")
}

func demoBlocked(g *stage) {
	g.steps("Publish the site", "Build the pages", "Upload to the host")
	g.step(0, "done", "48 pages built")
	g.call("shell", `{"command":"rsync -a site/ web1:/srv/site/"}`, "web1: Permission denied (publickey).\n\n[exit code 255]", 900)
	g.step(1, "blocked", "web1 refused the key")
	g.text("The site is built in `site/`, but **web1 refuses this device's key**. Add it on web1 and tell me to go on.")
	g.finish(core.OutcomeBlocked, "The upload needs access to web1.", "web1 refuses this device's key")
}

func demoPaused(g *stage) {
	g.steps("Translate the 48 help pages", "Collect the pages", "Translate each page", "Check links")
	g.step(0, "done", "48 pages")
	g.step(1, "active", "")
	g.plan.Batch = &core.BatchInfo{ID: "pages", Total: 48, Done: 31}
	g.show()
	g.text("31 of the 48 pages are done.")
	g.say(core.Event{Type: core.EvRetry, Text: "The model endpoint answered 529 (overloaded). Trying again in 8 seconds, 1 of 4."})
	g.wait(8 * time.Second)
	g.say(core.Event{Type: core.EvRetry, Text: "Still overloaded. Trying again in 30 seconds, 2 of 4."})
	g.finish(core.OutcomePaused, "The model endpoint is overloaded. Progress is saved.", "The model endpoint is overloaded")
}

// resumePaused is what Resume does: it carries on where demoPaused stopped.
func resumePaused(g *stage) {
	if p := g.s.info.Plan; p != nil {
		g.plan = *p
		g.plan.Outcome, g.plan.Blocker = "", ""
	}
	g.say(core.Event{Type: core.EvContinue, Text: "Picking up where it stopped."})
	b := &core.BatchInfo{ID: "pages", Total: 48, Done: 31}
	g.plan.Batch = b
	for b.Done < b.Total {
		b.Done++
		g.show()
		if !g.wait(300 * time.Millisecond) {
			g.stopped()
			return
		}
	}
	for i := range g.plan.Items {
		g.step(i, "done", "")
	}
	g.text("All 48 pages are translated and their links work.")
	g.finish(core.OutcomeDone, "All 48 pages are translated.", "")
}

func demoTable(g *stage) {
	g.think("They want a comparison. A table with the numbers, then one recommendation.")
	g.call("web_search", `{"query":"solid state drive endurance 2 TB comparison"}`, "1. Drive endurance explained\n2. 2 TB drives compared\n", 640)
	g.call("web_read", `{"url":"https://example.org/drives"}`, "2 TB drives compared ...", 820)
	g.text(demoMarkdown)
	g.usage(7400, 5100, 620, .006)
	g.finish(core.OutcomeDone, "Compared three drives.", "")
}

const demoMarkdown = "## Which drive for the home server\n\n" +
	"Three 2 TB drives fit the slot. **Take the second one**: it lasts twice as long for a little more.\n\n" +
	"| Drive | Price | Endurance | Read | Write | Warranty | Notes |\n|---|--:|--:|--:|--:|:-:|---|\n" +
	"| Alpha 2 TB | $118 | 600 TBW | 7,000 MB/s | 5,100 MB/s | 5 years | Runs hot without a heatsink |\n" +
	"| Bravo 2 TB | $131 | 1,200 TBW | 7,100 MB/s | 6,300 MB/s | 5 years | Best endurance for the price |\n" +
	"| Charlie 2 TB | $96 | 300 TBW | 3,400 MB/s | 2,700 MB/s | 3 years | Fine for backups only |\n\n" +
	"### Moving over\n\n" +
	"1. Copy the data while the old drive still runs\n   - stop the containers first\n   - check with `rsync --checksum`\n2. Swap the drives\n3. Start everything again\n\n" +
	"> The old drive has 11% of its life left, so there is no rush.\n\n" +
	"```sh\nsudo systemctl stop homelab.target\nrsync -aHAX --info=progress2 /srv/ /mnt/new/\n```\n\n" +
	"Sources: [Drive endurance explained](https://example.org/endurance) and [2 TB drives compared](https://example.org/drives).\n"

func demoOffer(g *stage) {
	g.text("The renewal is due on Friday the 9th. The form takes about ten minutes and needs your old card number.")
	g.usage(2100, 1800, 90, .001)
	o := core.OfferInfo{ID: g.id(), Kind: "reminder", Text: "Remind you on Thursday at 6 PM to renew the library card", State: "open"}
	g.c.mu.Lock()
	g.s.offers = append(g.s.offers, o)
	g.c.mu.Unlock()
	g.say(core.Event{Type: core.EvOffer, Offer: &o})
	o = core.OfferInfo{ID: g.id(), Kind: "task", Text: "Add “Find the old library card” to your tasks", State: "open"}
	g.c.mu.Lock()
	g.s.offers = append(g.s.offers, o)
	g.c.mu.Unlock()
	g.say(core.Event{Type: core.EvOffer, Offer: &o})
	g.finish(core.OutcomeDone, "Due on Friday.", "")
}

func demoError(g *stage) {
	g.text("Looking up the invoice.")
	g.call("fetch", `{"url":"https://example.org/invoices/2214"}`, "404 not found", 210)
	err := errors.New("alpha-large refused the request: the API key was rejected (401). Check the key under Settings, Models.")
	g.c.mu.Lock()
	g.s.running, g.s.failed, g.s.info.State = false, err, core.StateFailed
	g.c.mu.Unlock()
	g.say(core.Event{Type: core.EvError, Text: err.Error(), Outcome: core.OutcomeFailed})
	g.say(core.Event{Type: core.EvState, State: core.StateFailed})
	close(g.s.done)
}

func demoAsk(g *stage) {
	g.text("The backup is ready. Sending it to the shared folder needs your word.")
	c := core.ToolCallInfo{ID: g.id(), Tool: "sol_call", Arguments: `{"action":"files.share","args":{"path":"Backups/photos-2026.tar","people":["Sam"]}}`}
	conf := core.ConfirmInfo{ID: g.id(), Call: c, Rules: []string{"ask-sharing"}, Reason: "This shares a file with Sam.", Node: g.c.node, OnceOnly: true}
	ch := make(chan core.Answer, 1)
	g.c.mu.Lock()
	g.s.pending[conf.ID] = ch
	g.s.info.State = core.StateConfirming
	g.c.mu.Unlock()
	g.say(core.Event{Type: core.EvConfirm, Confirm: &conf})
	g.say(core.Event{Type: core.EvState, State: core.StateConfirming})
	g.live()
	select {
	case a := <-ch:
		g.c.setState(g.s, core.StateRunning)
		if a == core.AnswerDeny {
			g.say(core.Event{Type: core.EvToolDenied, Call: &c, Decision: &core.DecisionInfo{Action: "deny", Reason: "you denied it"}})
			g.text("It stays here, unshared.")
		} else {
			g.say(core.Event{Type: core.EvToolStart, Call: &c})
			g.end(c, core.ToolResult{Output: "shared with Sam\n", Millis: 300})
			g.text("Sam can open it now.")
		}
		g.finish(core.OutcomeDone, "Answered.", "")
	case <-g.ctx.Done():
		g.stopped()
	}
}

// showcase seeds one chat per scenario. Those that are still working go on in the background.
func (c *Core) showcase() {
	add := func(name, title string, mode core.Mode, ago time.Duration) *session {
		c.mu.Lock()
		s := c.newSession(title, c.node, core.OriginClient)
		s.info.Mode = mode
		at := c.clock().Add(-ago)
		ctx, cancel := context.WithCancel(context.Background())
		s.running, s.cancel, s.done, s.turn = true, cancel, make(chan struct{}), 1
		s.info.State, s.info.Created = core.StateRunning, at
		g := &stage{c: c, s: s, ctx: ctx, at: at}
		c.mu.Unlock()
		if mode == core.ModeCoder {
			s.info.Project, s.info.ProjectAccess, s.info.ProjectNetwork = "~/code/demo-app", core.AccessFull, "pasta"
		}
		g.say(core.Event{Type: core.EvUser, Text: title})
		g.say(core.Event{Type: core.EvState, State: core.StateRunning})
		go scenarios[name](g)
		return s
	}
	add("table", "Which 2 TB drive should I buy for the home server?", core.ModeChat, 26*time.Hour)
	add("partial", "Tidy the photo archive", core.ModeChat, 51*time.Hour)
	add("error", "Find invoice 2214", core.ModeChat, 29*time.Hour)
	add("blocked", "Publish the site to web1", core.ModeCoder, 5*time.Hour)
	add("edit", "The cache returns expired items. Fix it.", core.ModeCoder, 3*time.Hour)
	add("paused", "Translate the help pages", core.ModeChat, 2*time.Hour)
	o := add("offer", "When is my library card due?", core.ModeChat, 40*time.Minute)
	add("ask", "Send the photo backup to Sam", core.ModeChat, 12*time.Minute)
	add("build", "Get the build green", core.ModeCoder, 4*time.Minute)
	add("batch", "Check all 622 library records and fix the broken ones", core.ModeChat, 18*time.Minute)
	if c.jobs != nil {
		c.seedJobs(o.info.ID)
	}
}

// Resume implements core.Resumer: paused work goes on.
func (c *Core) Resume(_ context.Context, id core.SessionID) error {
	c.mu.Lock()
	s, ok := c.sessions[id]
	if !ok {
		c.mu.Unlock()
		return ErrNotFound
	}
	if s.running || s.info.State != core.StatePaused {
		c.mu.Unlock()
		return errors.New("nothing is paused in this chat")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.running, s.cancel, s.done = true, cancel, make(chan struct{})
	s.turn++
	c.mu.Unlock()
	c.setState(s, core.StateRunning)
	go resumePaused(&stage{c: c, s: s, ctx: ctx})
	return nil
}

var _ core.OfferController = (*Core)(nil)

// AcceptOffer and DeclineOffer implement core.OfferController; answering twice changes nothing.
func (c *Core) AcceptOffer(_ context.Context, id core.SessionID, offer string) (core.OfferInfo, error) {
	return c.answerOffer(id, offer, true)
}

func (c *Core) DeclineOffer(_ context.Context, id core.SessionID, offer string) (core.OfferInfo, error) {
	return c.answerOffer(id, offer, false)
}

func (c *Core) answerOffer(id core.SessionID, offerID string, accept bool) (core.OfferInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sessions[id]
	if !ok {
		return core.OfferInfo{}, ErrNotFound
	}
	for i := range s.offers {
		o := &s.offers[i]
		if o.ID != offerID {
			continue
		}
		if o.State == "open" {
			o.State = map[bool]string{true: "accepted", false: "declined"}[accept]
			out := *o
			c.emit(s, core.Event{Type: core.EvOffer, Offer: &out})
		}
		return *o, nil
	}
	return core.OfferInfo{}, core.ErrNoOffer
}

// ToolLog implements core.ToolLogger with a made-up long log.
func (c *Core) ToolLog(_ context.Context, id core.SessionID, callID string, after int64, maxBytes int) (core.LogChunk, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sessions[id]
	if !ok {
		return core.LogChunk{}, ErrNotFound
	}
	var out strings.Builder
	for _, e := range s.events {
		if e.Call == nil || e.Call.ID != callID {
			continue
		}
		switch e.Type {
		case core.EvToolOutput:
			out.WriteString(e.Text)
		case core.EvToolResult:
			if out.Len() == 0 {
				out.WriteString(e.Result.Output)
			}
			if e.Result.Truncated {
				for i := range 900 {
					fmt.Fprintf(&out, "line %04d of the full log\n", i+1)
				}
			}
		}
	}
	return chunk(out.String(), after, maxBytes), nil
}

func chunk(log string, after int64, maxBytes int) core.LogChunk {
	size := int64(len(log))
	if after < 0 {
		after = max(0, size+after)
	}
	after = min(after, size)
	end := min(size, after+int64(maxBytes))
	return core.LogChunk{Text: log[after:end], From: after, Next: end, Size: size}
}
