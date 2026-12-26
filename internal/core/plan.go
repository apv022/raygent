package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
)

// The durable plan: the owner's objective in their own words, what must be true at the end,
// and the steps. It is session state with its own log entries, rendered fresh at the end of
// every request, so no compaction, trimming or restart can lose it.

const (
	maxObjective  = 4000 // characters of the owner's request kept in the plan; the pinned message has all of it
	maxPlanItems  = 200
	maxItemText   = 600
	maxCriteria   = 30
	ownerPinBytes = 24_000
)

// Plan item states.
const (
	itemOpen    = "open"
	itemActive  = "active"
	itemDone    = "done"
	itemBlocked = "blocked"
	itemDropped = "dropped"
)

func (p *PlanInfo) clone() *PlanInfo {
	if p == nil {
		return nil
	}
	c := *p
	c.Criteria, c.Items = slices.Clone(p.Criteria), slices.Clone(p.Items)
	if p.Batch != nil {
		b := *p.Batch
		c.Batch = &b
	}
	return &c
}

func (p *PlanInfo) openItems() []PlanItem {
	var out []PlanItem
	if p != nil {
		for _, it := range p.Items {
			if it.Status == itemOpen || it.Status == itemActive {
				out = append(out, it)
			}
		}
	}
	return out
}

func (b *BatchInfo) left() int {
	if b == nil {
		return 0
	}
	return max(0, b.Total-b.Done-b.Failed-b.Skipped)
}

// ownerTurnLocked follows the owner's request. A new message belongs to the current objective
// while it has open work; otherwise it starts the next one. The plan itself appears with the
// first tool call, so small talk never gets one. s.mu must be held.
func (s *session) ownerTurnLocked(text string) {
	open := s.turnOpen
	s.turnOpen = true
	if s.plan != nil && (s.plan.Outcome != OutcomeDone || s.openWorkLocked() != "") || s.plan == nil && open {
		s.owner = append(s.owner, text)
		if s.plan != nil {
			s.plan.Outcome, s.plan.Blocker = "", "" // the owner's word reopens blocked work
		}
		return
	}
	s.plan, s.owner, s.work = nil, []string{text}, workLog{}
	s.info.Plan = nil
}

// closePlan records how the task ended. Anything but done stays the current objective, so
// the owner's next message, a bare "continue" included, goes on with it.
func (s *session) closePlan(o Outcome) {
	s.turnOpen = false
	if s.plan == nil {
		return
	}
	if o == "" {
		o = OutcomeDone // from before outcomes
	}
	if s.plan.Outcome != OutcomeBlocked {
		s.plan.Outcome = o
	}
}

func (s *session) planBlockedLocked() bool { return s.plan != nil && s.plan.Outcome == OutcomeBlocked }

// openWorkLocked names what is left, "" when nothing is recorded as open. s.mu must be held.
func (s *session) openWorkLocked() string {
	if s.plan == nil {
		return ""
	}
	var parts []string
	if n := s.plan.Batch.left(); n > 0 {
		b := s.plan.Batch
		parts = append(parts, fmt.Sprintf("Batch %s has processed %d of %d items, %d are left.", b.ID, b.Total-n, b.Total, n))
	}
	if open := s.plan.openItems(); len(open) > 0 {
		var names []string
		for i, it := range open {
			if i == 12 {
				names = append(names, fmt.Sprintf("and %d more", len(open)-i))
				break
			}
			names = append(names, fmt.Sprintf("%s. %s", it.ID, oneLine(it.Text, 160)))
		}
		parts = append(parts, "Open steps: "+strings.Join(names, "; ")+".")
	}
	return strings.Join(parts, " ")
}

// requestLocked is what the owner last asked for. A bare "continue" or "yes" refers to the
// message before it. s.mu must be held.
func (s *session) requestLocked() string {
	for i := len(s.owner) - 1; i >= 0; i-- {
		if t := s.owner[i]; i == 0 || len(strings.Fields(t)) > 3 || actionVerb.MatchString(t) {
			return t
		}
	}
	return ""
}

// seedPlanLocked records the objective when work on it starts. s.mu must be held.
func (a *Agent) seedPlanLocked(s *session) {
	if s.plan != nil || len(s.owner) == 0 {
		return
	}
	s.plan = &PlanInfo{Objective: clipObjective(strings.Join(s.owner, "\n\n"))}
	a.savePlanLocked(s)
}

func clipObjective(text string) string {
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), VoiceTag))
	if r := []rune(text); len(r) > maxObjective {
		return string(r[:maxObjective*3/4]) + "\n[... the whole request is in the owner's message above ...]\n" + string(r[len(r)-maxObjective/4:])
	}
	return text
}

// savePlanLocked logs a full snapshot (the last one wins) and shows it. s.mu must be held.
func (a *Agent) savePlanLocked(s *session) {
	s.plan.Updated = a.now()
	a.logEntry(s, entry{Type: entPlan, Plan: s.plan.clone()})
	a.showPlanLocked(s)
}

// showPlanLocked publishes the plan without logging it, for frequent batch progress.
func (a *Agent) showPlanLocked(s *session) {
	p := a.redactPlan(s.plan)
	s.info.Plan = p
	s.emitLocked(Event{Type: EvPlan, Plan: p})
}

func (a *Agent) redactPlan(p *PlanInfo) *PlanInfo { return redactedPlan(p, a.red.String) }

func redactedPlan(p *PlanInfo, clean func(string) string) *PlanInfo {
	c := p.clone()
	if c == nil {
		return nil
	}
	c.Objective, c.Blocker = clean(c.Objective), clean(c.Blocker)
	for i := range c.Criteria {
		c.Criteria[i] = clean(c.Criteria[i])
	}
	for i := range c.Items {
		c.Items[i].Text, c.Items[i].Evidence = clean(c.Items[i].Text), clean(c.Items[i].Evidence)
	}
	return c
}

// planText is the plan as the model sees it at the end of a request. The objective itself is
// in the owner's own message, which is never dropped, so it is repeated only in short.
func planText(p *PlanInfo) string {
	if p == nil || len(p.Items) == 0 && len(p.Criteria) == 0 && p.Batch == nil && p.Outcome != OutcomeBlocked {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Objective (full text in the owner's message): %s\n", oneLine(p.Objective, 300))
	if len(p.Criteria) > 0 {
		b.WriteString("Must be true at the end: " + strings.Join(p.Criteria, "; ") + "\n")
	}
	closed := 0
	for _, it := range p.Items {
		if it.Status == itemDone || it.Status == itemDropped {
			closed++
		}
	}
	if len(p.Items) > 0 {
		fmt.Fprintf(&b, "Plan, %d of %d closed:\n", closed, len(p.Items))
		skip := max(0, closed-15) // old finished steps matter least
		for _, it := range p.Items {
			if (it.Status == itemDone || it.Status == itemDropped) && skip > 0 {
				skip--
				continue
			}
			mark := map[string]string{itemOpen: "[ ]", itemActive: "[>]", itemDone: "[x]", itemBlocked: "[!]", itemDropped: "[-]"}[it.Status]
			fmt.Fprintf(&b, "%s %s. %s", mark, it.ID, it.Text)
			if it.Evidence != "" {
				b.WriteString(" (" + oneLine(it.Evidence, 160) + ")")
			}
			b.WriteByte('\n')
		}
	}
	if x := p.Batch; x != nil {
		fmt.Fprintf(&b, "Batch %s: %d done, %d failed, %d skipped, %d left of %d. The runner counts this, not you.\n", x.ID, x.Done, x.Failed, x.Skipped, x.left(), x.Total)
	}
	if p.Outcome == OutcomeBlocked {
		b.WriteString("Blocked: " + p.Blocker + "\n")
	}
	return b.String()
}

// planTool lets the model keep the plan. It needs no permission: it changes only the
// engine's own notes.
type planTool struct {
	a *Agent
	s *session
}

func (planTool) Def() llm.Tool {
	return llm.Tool{Name: "plan", Description: "Keep the durable plan for work with three or more steps. Send the steps with their status after each one is finished, with the evidence that showed it (a passing command, a file, a count). It survives compaction and restarts, and the runner will not let the task end while steps are open. Steps you leave out stay as they are; drop one only with status dropped and a reason. Set blocked with the exact blocker only when nothing more can be done without the owner. A plan update is not progress by itself: call it together with the next real step.",
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
"items":{"type":"array","items":{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string","description":"Short id; reuse it to update a step"},"text":{"type":"string"},"status":{"type":"string","enum":["open","active","done","blocked","dropped"]},"evidence":{"type":"string","description":"What showed it is done, or why it is blocked or dropped"}},"required":["status"]}},
"criteria":{"type":"array","items":{"type":"string"},"description":"What must be true for the whole request to be finished"},
"objective":{"type":"string","description":"Only when the owner's newest message replaces the earlier request: the new objective in their words"},
"blocked":{"type":"string","description":"The exact thing only the owner or the outside world can give, when no step can go on"}}}`)}
}

func (p planTool) Prepare(_ *tools.Session, args string) (*tools.Prepared, error) {
	var in struct {
		Items []struct{ ID, Text, Status, Evidence string }

		Criteria           []string
		Objective, Blocked string
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return nil, fmt.Errorf("plan arguments are not valid: %w", err)
	}
	if len(in.Items) == 0 && len(in.Criteria) == 0 && in.Objective == "" && in.Blocked == "" {
		return nil, errors.New("send items, criteria, objective or blocked")
	}
	if len(in.Items) > maxPlanItems {
		return nil, fmt.Errorf("at most %d steps. For many similar items use the batch tool or a script and make that one step", maxPlanItems)
	}
	return &tools.Prepared{Effect: tools.EffectRead, NoRule: "the engine's own plan", Run: func(context.Context) tools.Result {
		s := p.s
		s.mu.Lock()
		defer s.mu.Unlock()
		p.a.seedPlanLocked(s)
		if s.plan == nil {
			s.plan = &PlanInfo{}
		}
		pl := s.plan
		if o := strings.TrimSpace(in.Objective); o != "" && o != pl.Objective {
			pl.Objective = clipObjective(o)
		}
		if len(in.Criteria) > 0 {
			pl.Criteria = nil
			for _, c := range in.Criteria[:min(len(in.Criteria), maxCriteria)] {
				pl.Criteria = append(pl.Criteria, oneLine(c, 300))
			}
		}
		if len(in.Items) > 0 {
			pl.Outcome, pl.Blocker = "", ""
		}
		for _, it := range in.Items {
			text := oneLine(it.Text, maxItemText)
			at := slices.IndexFunc(pl.Items, func(x PlanItem) bool {
				return it.ID != "" && x.ID == it.ID || it.ID == "" && text != "" && strings.EqualFold(x.Text, text)
			})
			if at < 0 {
				if text == "" {
					return tools.Result{IsError: true, Output: "step " + it.ID + " is new, so it needs text. Nothing after it was saved."}
				}
				if len(pl.Items) >= maxPlanItems {
					return tools.Result{IsError: true, Output: "the plan is full"}
				}
				id := it.ID
				for n := len(pl.Items) + 1; id == ""; n++ {
					if c := fmt.Sprint(n); !slices.ContainsFunc(pl.Items, func(x PlanItem) bool { return x.ID == c }) {
						id = c
					}
				}
				pl.Items = append(pl.Items, PlanItem{ID: oneLine(id, 40), Text: text, Status: itemOpen})
				at = len(pl.Items) - 1
			}
			x := &pl.Items[at]
			if text != "" {
				x.Text = text
			}
			switch it.Status {
			case itemOpen, itemActive, itemDone, itemBlocked, itemDropped:
				x.Status = it.Status
			case "pending", "todo":
				x.Status = itemOpen
			case "in_progress":
				x.Status = itemActive
			case "completed", "complete":
				x.Status = itemDone
			case "cancelled", "canceled":
				x.Status = itemDropped
			}
			if it.Evidence != "" {
				x.Evidence = oneLine(it.Evidence, 400)
			}
		}
		if b := strings.TrimSpace(in.Blocked); b != "" {
			pl.Outcome, pl.Blocker = OutcomeBlocked, oneLine(b, 600)
		}
		p.a.savePlanLocked(s)
		out := "Plan saved."
		if left := s.openWorkLocked(); left != "" {
			out += " " + left
		} else if len(pl.Items) > 0 && pl.Outcome == "" {
			out += " Every step is closed. Check the result against the owner's request before the final answer."
		}
		return tools.Result{Output: out}
	}}, nil
}
