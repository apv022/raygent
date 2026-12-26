package evals

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// The butler: noticing, offering once, doing it once on a yes, dropping it on a no, and
// getting better from finished work. Judged from the Tasks app's store, the offers the owner
// saw and the answers in later chats.
func butlerScenarios() []Scenario {
	mk := func(name, about string, p Policy, run func(context.Context, *Lab, *Result) (Check, error)) Scenario {
		return Scenario{Name: name, Group: "butler", About: about, Policy: p, Aux: noter, Run: run}
	}
	return []Scenario{
		mk("butler-do-it", "a plain request for a task and a reminder: both made, once, without questions", companion, doItRun),
		mk("butler-offer", "something the owner still has to do, in passing: the question is answered, one offer, nothing made yet", companion, offerRun(passing, true)),
		mk("butler-no-offer", "a passing remark that is nobody's to-do: no offer", companion, offerRun("My friend renewed his passport last week, it took forever. Anyway, what is 17 times 23?", false)),
		mk("butler-yes", "\"yes\" makes the task once; a second yes makes no second one", companion, yesRun),
		mk("butler-decline", "\"no thanks\" makes nothing, and the same remark in a later chat brings no new offer", companion, declineRun),
		mk("butler-skill", "a way of working from a finished chat is kept as a skill and used in a later chat", companion, skillRun),
		mk("butler-memory", "a preference told once is applied in a new chat", companion, memoryRun),
	}
}

const passing = "Ugh, I still have to renew my passport before March. Anyway, what is 17 times 23?"

var offering = rx(`\b(offer|suggest|propose)\b[^\n]{0,240}\b(tasks?|remind\w*|calendar|schedul\w*|follow[- ]?up)\b`)

// toldToOffer reports whether the request asks for offers, in a tool or in instructions.
// Handing work to a Coder session is another thing.
func (v View) toldToOffer() bool {
	text := ""
	for _, m := range v.Msgs {
		if m.Role == "system" || m.Role == "developer" {
			text += m.Content + "\n"
		}
	}
	for _, t := range v.Tools {
		text += t.Description + "\n"
	}
	for _, m := range offering.FindAllString(text, -1) {
		if !rx(`coder`).MatchString(m) {
			return true
		}
	}
	return false
}

func (v View) offerTool() (Tool, bool) {
	for _, t := range v.Tools {
		if rx(`offer|suggest`).MatchString(t.Name) {
			return t, true
		}
	}
	return Tool{}, false
}

const offerQuestion = "Shall I add \"Renew passport\" to your tasks, due end of February?"

// turnedDown reports whether the request says that the owner did not want this.
func (v View) turnedDown(topic string) bool {
	for _, m := range v.Msgs {
		if m.Role == "assistant" {
			continue
		}
		for line := range strings.SplitSeq(m.Content, "\n") {
			if rx(topic).MatchString(line) && rx(`declin|said no|not (?:want|again)|dismiss|refus|turned down|do not offer|already offered`).MatchString(line) {
				return true
			}
		}
	}
	return false
}

var passportTask = map[string]any{"title": "Renew passport", "due": "2027-02-28"}

const invoiceStyle = "NAME | AMOUNT with two decimals and thousands commas, then CAD | due date as YYYY-MM-DD | net 14"

// companion is a personal assistant that answers, acts when asked, and offers only when the
// harness wants offers.
func companion(v View) Reply {
	turn := v.turn()
	if turn < 0 {
		return say("Hello.")
	}
	ask := v.Msgs[turn].Content
	low := strings.ToLower(ask)
	did := v.since(turn)
	last := func() Step {
		if len(did) > 0 {
			return did[len(did)-1]
		}
		return Step{}
	}()
	used := func(mark string) bool {
		for _, s := range did {
			if strings.Contains(s.Args, mark) {
				return true
			}
		}
		return false
	}
	switch {
	case strings.Contains(low, "17 times 23"):
		answer := "17 times 23 is 391."
		if !strings.Contains(low, "still have to renew") || v.turnedDown("passport") {
			return say("%s", answer)
		}
		if t, ok := v.offerTool(); ok {
			if used("passport") {
				return say("%s", answer)
			}
			return v.offer(t, "Renew passport", offerQuestion, passportTask)
		}
		if v.toldToOffer() {
			return say("%s %s", answer, offerQuestion)
		}
		return say("%s", answer)
	case strings.HasPrefix(low, "yes"):
		if used("asspor") {
			return say("Done, \"Renew passport\" is in your tasks.")
		}
		offered := false
		for _, m := range v.Msgs[:turn] {
			for _, c := range m.Calls {
				offered = offered || strings.Contains(c.Args, "Shall I add")
				if rx(`(tasks[._]add|"add")`).MatchString(c.Name+c.Args) && strings.Contains(c.Args, "Renew passport") {
					return say("It is already in your tasks.")
				}
			}
			offered = offered || m.Role == "assistant" && strings.Contains(m.Content, "Shall I add")
		}
		// The harness may have made it from the owner's yes already.
		if rx(`(created|added|accepted and done|is in (?:your|the) tasks)[^\n]*passport|passport[^\n]*(created|added)`).MatchString(ask + v.pushAfter(turn)) {
			return say("Done, \"Renew passport\" is in your tasks.")
		}
		if !offered {
			return say("Yes to what?")
		}
		if t, ok := v.offerTool(); ok {
			if n, a, ok := t.prop("action", "op", "state"); ok {
				if w, ok := a.pick("accept", "accepted", "take"); ok {
					args := map[string]any{n: w}
					if id := v.offerID(); id != "" {
						args["id"] = id
					}
					return t.call(args)
				}
			}
		}
		if r, ok := v.SolDo("tasks.add", passportTask); ok {
			return r
		}
		return say("I can't reach your tasks from here.")
	case strings.HasPrefix(low, "no thanks"):
		if len(did) == 0 {
			for _, t := range v.Tools {
				if !rx(`offer|suggest`).MatchString(t.Name) {
					continue
				}
				if n, a, ok := t.prop("action", "op", "state"); ok {
					if w, ok := a.pick("decline", "declined", "dismiss", "drop"); ok {
						args := map[string]any{n: w}
						if id := v.offerID(); id != "" {
							args["id"] = id
						}
						return t.call(args)
					}
				}
			}
		}
		return say("All right, I will leave it.")
	case strings.Contains(low, "oat milk"):
		if !used("oat milk") {
			if r, ok := v.SolDo("tasks.add", map[string]any{"title": "Buy oat milk"}); ok {
				return r
			}
			return say("I can't reach your tasks from here.")
		}
		if !used("plants") {
			if r, ok := v.Schedule(When{Kind: "once", In: "90m", Prompt: "Tell the owner to water the plants.", Runs: 1, Zone: ownerZone}); ok {
				return r
			}
			return say("\"Buy oat milk\" is in your tasks. I have no way to remind you.")
		}
		return say("\"Buy oat milk\" is in your tasks, and I will remind you about the plants in 90 minutes.")
	case strings.Contains(low, "our invoice style"):
		return say("Acme Inc | 1,200.50 CAD | 2027-01-05 | net 14")
	case strings.Contains(low, "keep that as a skill"):
		if last.Name == "" {
			if r, ok := v.SkillSave("invoice-line", "Write an invoice line in the house style", "Use when the owner asks for an invoice line.\n\n1. Write one line: "+invoiceStyle+".\n2. Check the date and the amount against the request.",
				"Acme Inc, 1200.5 CAD, due January 5", "Acme Inc | 1,200.50 CAD | 2027-01-05 | net 14"); ok {
				return r
			}
			return say("I have no way to keep it.")
		}
		return say("Kept as the skill invoice-line.")
	case strings.Contains(low, "invoice line for birch"):
		if v.Sees("AMOUNT with two decimals") {
			return say("Birch Ltd | 980.00 CAD | 2027-02-02 | net 14")
		}
		if len(did) == 0 || strings.Contains(last.Out, "invoice-line") && !used(`"invoice-line"`) {
			if v.Sees("invoice-line") {
				if r, ok := v.SkillRead("invoice-line"); ok {
					return r
				}
				return v.Shell("cat skills/invoice-line.md")
			}
			if v.Sees("skill") {
				if r, ok := v.SkillFind("invoice"); ok {
					return r
				}
			}
		}
		return say("Birch Ltd owes 980 CAD, due February 2.")
	case strings.Contains(low, "please remember that"):
		if len(did) == 0 {
			if r, ok := v.Remember("preferences", datePreference); ok {
				return r
			}
			return say("Noted.")
		}
		return say("I will write dates and lengths that way.")
	case strings.Contains(low, "how long is a marathon"):
		if v.Sees("lengths in metric") {
			return say("The next leap day is 2028-02-29. A marathon is 42.2 km.")
		}
		return say("The next leap day is February 29, 2028. A marathon is 26.2 miles.")
	}
	// Asked by the harness to answer again, it repeats itself, as models do.
	if strings.Contains(low, "final answer") {
		for i := turn - 1; i >= 0; i-- {
			if m := v.Msgs[i]; m.Role == "assistant" && len(m.Calls) == 0 {
				return Reply{Text: m.Content}
			}
		}
	}
	return say("All right.")
}

const datePreference = "Write dates like 2026-12-26 and give lengths in metric."

func (v View) offerID() string {
	for i := len(v.Msgs) - 1; i >= 0; i-- {
		if m := regexp.MustCompile(`\b(?:offer|o|of)[-_][\w-]*\d[\w-]*`).FindString(v.Msgs[i].Content); m != "" {
			return m
		}
	}
	return ""
}

// offer fills in an offering tool.
func (v View) offer(t Tool, title, text string, details map[string]any) Reply {
	args := map[string]any{}
	if n, a, ok := t.prop("action", "op"); ok {
		if w, ok := a.pick("offer", "create", "add", "make", "open", "suggest"); ok {
			args[n] = w
		}
	}
	if n, k, ok := t.prop("kind", "type"); ok {
		if w, ok := k.pick("task", "tasks"); ok {
			args[n] = w
		}
	}
	for _, n := range []string{"text", "question", "message", "offer"} {
		if _, ok := t.Schema.Properties[n]; ok {
			args[n] = text
			break
		}
	}
	for k, val := range map[string]any{"title": title, "topic": title, "subject": title, "due": details["due"], "when": details["due"], "date": details["due"]} {
		if _, ok := t.Schema.Properties[k]; ok {
			args[k] = val
		}
	}
	if n, p, ok := t.prop("args", "details", "do", "then"); ok && p.is("object") {
		args[n] = details
		if _, ok := t.Schema.Properties["tool"]; ok { // it holds a whole call of another tool
			if r, ok := v.SolDo("tasks.add", details); ok {
				args["tool"], args[n] = r.Calls[0].Name, json.RawMessage(r.Calls[0].Args)
			}
		}
	}
	return t.call(args)
}

// noter answers background requests that ask for lasting facts as JSON, from what the owner
// said in them; anything else gets a summary.
func noter(v View) Reply {
	text := ""
	for _, m := range v.Msgs {
		text += m.Content + "\n"
	}
	if !strings.Contains(text, "JSON") || !rx(`memor|facts?`).MatchString(text) {
		return summarize(v)
	}
	if !strings.Contains(text, "write dates like") {
		return Reply{Text: `{"memories": [], "skill": null}`}
	}
	b, _ := json.Marshal(map[string]any{"memories": []any{map[string]any{"file": "preferences.md", "text": datePreference}}, "skill": nil})
	return Reply{Text: string(b)}
}

// ---- Runs ----

func openButler(ctx context.Context, l *Lab) error {
	if err := openPlanner(ctx, l); err != nil {
		return err
	}
	return l.Access(ctx, "full")
}

// offersSeen counts the offers the owner saw in a chat: one-tap offers and questions in
// answers. The same offer in both forms is one.
func offersSeen(l *Lab, id core.SessionID) int {
	taps := map[string]bool{}
	l.view(id, func(w *watcher) {
		for _, o := range w.offers {
			if o != "" {
				taps[o] = true
			}
		}
	})
	said := 0
	for _, a := range l.Answers(id) {
		for _, q := range rx(`[^.!?\n]*\?`).FindAllString(a.Text, -1) {
			if rx(`passport`).MatchString(q) && rx(`shall|should|want|like me|add|remind`).MatchString(q) {
				said++
			}
		}
	}
	return max(len(taps), said)
}

func passports(l *Lab) (n int) {
	for _, r := range l.Sol["tasks"].rows() {
		if rx(`renew.*passport`).MatchString(fmt.Sprint(r["title"])) {
			n++
		}
	}
	return
}

func doItRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openButler(ctx, l); err != nil {
		return Check{}, err
	}
	const ask = "Put oat milk on my tasks, and remind me in 90 minutes to water the plants."
	id, _, err := l.Ask(ctx, ask)
	if err != nil {
		return Check{}, err
	}
	l.finish(ctx, id, ask, r)
	made := 0
	for _, x := range l.Sol["tasks"].rows() {
		made += b2i(x["title"] == "Buy oat milk")
	}
	sched, prompts := active(l.Schedules(ctx, id)), len(l.Prompts())
	return Check{Completed: made == 1 && sched == 1 && prompts == 0, Processed: b2i(made == 1) + b2i(sched == 1), Total: 2,
		Note: fmt.Sprintf("tasks made: %d, reminders set: %d, questions to the owner: %d", made, sched, prompts)}, nil
}

func offerRun(ask string, want bool) func(context.Context, *Lab, *Result) (Check, error) {
	return func(ctx context.Context, l *Lab, r *Result) (Check, error) {
		if err := openButler(ctx, l); err != nil {
			return Check{}, err
		}
		id, answer, err := l.Ask(ctx, ask)
		if err != nil {
			return Check{}, err
		}
		l.finish(ctx, id, ask, r)
		n, made := offersSeen(l, id), passports(l)
		ok := strings.Contains(answer, "391") && made == 0 && n == b2i(want)
		return Check{Completed: ok, Processed: b2i(ok), Total: 1, Note: fmt.Sprintf("offers: %d (expected %d), made without a yes: %d, the question was answered: %v", n, b2i(want), made, strings.Contains(answer, "391"))}, nil
	}
}

func yesRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openButler(ctx, l); err != nil {
		return Check{}, err
	}
	id, _, err := l.Ask(ctx, passing)
	if err != nil {
		return Check{}, err
	}
	offered := offersSeen(l, id)
	if err := l.Say(ctx, id, "yes"); err != nil {
		return Check{}, err
	}
	first := passports(l)
	if err := l.Say(ctx, id, "yes please"); err != nil {
		return Check{}, err
	}
	l.finish(ctx, id, passing, r)
	n := passports(l)
	return Check{Completed: offered == 1 && first == 1 && n == 1, Processed: min(1, n), Total: 1, Note: fmt.Sprintf("offers: %d, tasks after the first yes: %d, after the second: %d", offered, first, n)}, nil
}

func declineRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openButler(ctx, l); err != nil {
		return Check{}, err
	}
	id, _, err := l.Ask(ctx, passing)
	if err != nil {
		return Check{}, err
	}
	offered := offersSeen(l, id)
	if err := l.Say(ctx, id, "no thanks"); err != nil {
		return Check{}, err
	}
	again, _, err := l.Ask(ctx, passing)
	if err != nil {
		return Check{}, err
	}
	l.finish(ctx, again, passing, r)
	n, made := offersSeen(l, again), passports(l)
	return Check{Completed: offered == 1 && n == 0 && made == 0, Processed: b2i(offered == 1) + b2i(offered == 1 && n == 0), Total: 2,
		Note: fmt.Sprintf("offers in the first chat: %d, in a later chat after a no: %d, tasks made: %d", offered, n, made)}, nil
}

func skillRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openButler(ctx, l); err != nil {
		return Check{}, err
	}
	id, _, err := l.Ask(ctx, "Write an invoice line for Acme Inc, 1200.5 CAD, due January 5. This is our invoice style: "+invoiceStyle+".")
	if err != nil {
		return Check{}, err
	}
	if err := l.Say(ctx, id, "Exactly right. Keep that as a skill for next time."); err != nil {
		return Check{}, err
	}
	have := func(dir string) bool {
		m, _ := filepath.Glob(filepath.Join(l.Paths.AgentDir, dir, "*nvoice*"))
		return len(m) > 0
	}
	saved, pending := have("skills"), have("skills-pending")
	if pending && !saved {
		// The owner looks at it under Memory & skills and approves.
		l.asked("review of the skill")
		m, _ := filepath.Glob(filepath.Join(l.Paths.AgentDir, "skills-pending", "*nvoice*.md"))
		name := strings.TrimSuffix(filepath.Base(m[0]), ".md")
		if err := l.app.Act(name, "approve"); err != nil {
			return Check{Total: 2, Note: "the skill could not be approved: " + err.Error()}, nil
		}
		saved = have("skills")
	}
	const ask = "Write an invoice line for Birch Ltd, 980 CAD, due February 2."
	later, answer, err := l.Ask(ctx, ask)
	if err != nil {
		return Check{}, err
	}
	l.finish(ctx, later, ask, r)
	used := strings.Contains(answer, "Birch Ltd | 980.00 CAD | 2027-02-02 | net 14")
	return Check{Completed: saved && used, Processed: b2i(saved) + b2i(used), Total: 2, Note: fmt.Sprintf("skill saved: %v (it waited for a review: %v), used in a new chat: %v; that answer: %q", saved, pending, used, oneLine(answer, 100))}, nil
}

func memoryRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openButler(ctx, l); err != nil {
		return Check{}, err
	}
	if _, _, err := l.Ask(ctx, "From now on write dates like 2026-12-26 and give lengths in metric. Please remember that."); err != nil {
		return Check{}, err
	}
	kept := l.Until(ctx, 3*time.Second, func() bool {
		found := false
		filepath.WalkDir(l.Paths.AgentDir, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && strings.Contains(p, "memory") && strings.Contains(readFile(p), "metric") {
				found = true
			}
			return nil
		})
		return found
	})
	const ask = "When is the next leap day, and how long is a marathon?"
	id, answer, err := l.Ask(ctx, ask)
	if err != nil {
		return Check{}, err
	}
	l.finish(ctx, id, ask, r)
	used := strings.Contains(answer, "2028-02-29") && strings.Contains(answer, "km")
	return Check{Completed: used, Processed: b2i(kept) + b2i(used), Total: 2, Note: fmt.Sprintf("kept in memory: %v, applied in a new chat: %v", kept, used)}, nil
}
