package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
)

// The decision path of one tool call: prepare, decide, confirm. loop.go runs what is allowed.

// runCall prepares, decides and runs one call and returns what the model sees.
func (a *Agent) runCall(ctx context.Context, s *session, t *task, c llm.ToolCall, invalidShell *bool) string {
	info := ToolCallInfo{ID: c.ID, Tool: c.Name, Arguments: a.red.String(c.Arguments)}
	tool := s.callTool(t, c.Name)
	if tool == nil {
		s.mu.Lock()
		off := s.revoked != nil
		s.mu.Unlock()
		if off {
			return a.reject(s, info, fmt.Sprintf("tool %q is not available: the owner turned tools off for this conversation; not run", c.Name))
		}
		if c.Name == "run" {
			for _, g := range a.GrantStatus(ctx) {
				if g.Name == "run" && !g.Available {
					return a.reject(s, info, "unknown tool run: nothing was run. Check the selected runner in Settings. "+a.red.String(g.Reason))
				}
			}
		}
		return a.reject(s, info, fmt.Sprintf("unknown tool %q", c.Name))
	}
	prep, err := tool.Prepare(s.tsess, c.Arguments)
	if err != nil {
		*invalidShell = c.Name == "shell"
		return a.reject(s, info, "bad arguments: "+err.Error())
	}
	if err := context.Cause(ctx); err != nil {
		return "not run: " + err.Error()
	}

	s.mu.Lock()
	chat := s.info.Mode == ModeChat
	project := s.info.Project != ""
	accessName := batchAccess(c.Name, prep.Rule.Tool, chat)
	projectShell := project && !chat && accessName == "shell"
	level := s.info.ProjectAccess
	s.mu.Unlock()
	var d rules.Decision
	if prep.NoRule != "" {
		// Remembering procedures (the skills grant): no permission is involved or granted.
		d = rules.Decision{Action: rules.Allow, Reason: prep.NoRule}
	} else {
		d = a.decider.Decide(prep.Rule, s.rulesSession())
	}
	// The Chat access level, enforced here at the tool boundary, never in a client.
	fromAccess := false
	var gen string
	var mode AccessMode
	if !chat && a.access != nil && workboxTool(c.Name) {
		return a.reject(s, info, "the Chat Workbox is unavailable in Coder")
	}
	// A project's shell runs untrusted packages, so its changes to the owner's apps wait for a yes
	// unless the owner gave this task full access. Reads run.
	solChange := c.Name == "sol_do" && prep.Effect != tools.EffectRead && level != AccessFull
	if project && (prep.Effect == tools.EffectExternal || solChange || c.Name == "sol_call" || c.Name == "delegate") {
		d, fromAccess = stricter(d, rules.Decision{Action: rules.Confirm, Reason: "This Coder call may publish, transfer data or act outside the project. Check the complete command and destination."})
	}
	if chat && a.access != nil {
		mode, gen = a.accessMode()
		effect := prep.Effect
		if !project && prep.PublicLookup && (c.Name == tools.GrantWebSearch || c.Name == tools.GrantWebRead) {
			effect = tools.EffectRead
		}
		if c.Name != "wait_for_next_check" && c.Name != "follow_up" && !engineTools[c.Name] {
			d, fromAccess = stricter(d, accessDecision(mode, accessName, effect))
		}
	}
	if projectShell && level != "" {
		d, fromAccess = stricter(d, accessDecision(level, accessName, prep.Effect))
	}
	if prep.ConfirmOnce != "" && d.Action != rules.Deny && !(projectShell && level == AccessFull && prep.Effect == tools.EffectChange) {
		d.Action, d.Reason, fromAccess = rules.Confirm, prep.ConfirmOnce, true
	}
	di := &DecisionInfo{Action: string(d.Action), Rules: d.Rules, Reason: a.red.String(d.Reason)}
	key := callKey(c.Name, c.Arguments)

	s.mu.Lock()
	stuck := t.stuckLocked(ToolCallInfo{Tool: c.Name, Arguments: c.Arguments})
	taskApproved := !fromAccess && t.approvals[key]
	s.mu.Unlock()
	if stuck != "" && d.Action != rules.Deny {
		return a.reject(s, info, stuck)
	}

	needConfirm := d.Action == rules.Confirm && !taskApproved
	reason := d.Reason
	if d.Action == rules.Deny {
		return a.deny(s, t, info, di, d)
	}
	if needConfirm {
		ans, err := a.confirm(ctx, s, t, info, prep.Rule, d, reason, fromAccess)
		if err != nil {
			return "not run: " + err.Error()
		}
		if chat && a.access != nil {
			if _, now := a.accessMode(); now != gen {
				return a.reject(s, info, "approval revoked because Chat access changed. Nothing ran.")
			}
		}
		switch ans {
		case AnswerDeny:
			di.Action, di.Reason = string(rules.Deny), "declined by the owner"
			return a.deny(s, t, info, di, rules.Decision{Action: rules.Deny, Rules: d.Rules, Reason: "declined by the owner"})
		case AnswerTask:
			s.mu.Lock()
			t.approvals[key] = true
			s.mu.Unlock()
		}

		di.Action = string(rules.Allow)
	}
	if s.callTool(t, c.Name) == nil {
		return a.reject(s, info, "tool access revoked. Nothing ran.")
	}
	if chat && a.access != nil {
		check := func() error {
			if _, now := a.accessMode(); now != gen || s.callTool(t, c.Name) == nil {
				return errors.New("Chat access changed or was revoked. Nothing ran.")
			}
			return nil
		}
		if err := check(); err != nil {
			return a.reject(s, info, err.Error())
		}
		ctx = runner.WithAccessCheck(ctx, check)
	}
	return a.finishCall(ctx, s, t, info, c.Arguments, di, d, prep)
}

// finishCall runs a decided call.
func (a *Agent) finishCall(ctx context.Context, s *session, t *task, info ToolCallInfo, args string, di *DecisionInfo, d rules.Decision, prep *tools.Prepared) string {
	if a.onRead != nil && prep.Rule.Tool == "read" && prep.Rule.Path != "" {
		a.onRead(prep.Rule.Path)
	}
	return a.execute(ctx, s, t, info, args, di, d, prep.Run)
}

// reject answers a call that was never decided: unknown tool or bad arguments.
func (a *Agent) reject(s *session, info ToolCallInfo, msg string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info.Tool == "skill_save" {
		msg = "skill_save FAILED. Nothing saved. " + msg
	}
	a.logEntry(s, entry{Type: entRejected, Call: &info, Text: msg})
	s.emitLocked(Event{Type: EvToolResult, Call: &info, Result: &ToolResult{Output: a.red.String(msg), IsError: true}})
	return msg
}

// deny answers a denied call and tells the model which rule denied it.
func (a *Agent) deny(s *session, t *task, info ToolCallInfo, di *DecisionInfo, d rules.Decision) string {
	who := "a hard floor"
	if len(d.Rules) > 0 {
		who = "rule " + strings.Join(d.Rules, ", ")
	}
	msg := fmt.Sprintf("denied by %s: %s", who, d.Reason)
	s.mu.Lock()
	defer s.mu.Unlock()
	t.toolCalls++
	for _, r := range d.Rules {
		t.denials[r]++
	}
	if len(d.Rules) == 0 {
		t.denials["(floor)"]++
	}
	s.work.observe(info, ToolResult{Output: msg, IsError: true}, false)
	a.logEntry(s, entry{Type: entDenied, Call: &info, Decision: di, Text: msg})
	s.emitLocked(Event{Type: EvToolDenied, Call: &info, Decision: di})
	return msg
}

// confirm pauses the call until the owner answers or the task ends. It never
// times out into yes.
func (a *Agent) confirm(ctx context.Context, s *session, t *task, info ToolCallInfo, rc rules.Call, d rules.Decision, reason string, fromAccess bool) (Answer, error) {
	ci := &ConfirmInfo{
		OnceOnly: fromAccess,
		ID:       randomHex(4),
		Call:     info,
		Rules:    d.Rules,
		Reason:   a.red.String(reason),
		Node:     a.node,
		Match:    a.red.String(rules.DescribeCall(rc)),
	}
	if info.Tool == "follow_up" {
		ci.ID = "follow-" + randomHex(12)
	}
	ch := make(chan Answer, 1)
	s.mu.Lock()
	t.pending[ci.ID] = ch
	if t.waitFrom.IsZero() {
		t.waitFrom = time.Now() // the owner's time is not the task's
	}
	for _, r := range d.Rules {
		t.confirms[r]++
	}
	s.setStateLocked(StateConfirming)
	a.logEntry(s, entry{Type: entConfirm, Confirm: ci})
	s.emitLocked(Event{Type: EvConfirm, Confirm: ci})
	if a.notify != nil {
		go a.notify("confirm", string(s.info.ID), randomHex(16), 0)
	}
	s.mu.Unlock()

	var ans Answer
	select {
	case ans = <-ch:
	case <-ctx.Done():
		s.mu.Lock()
		delete(t.pending, ci.ID)
		t.answeredLocked()
		if len(t.pending) == 0 {
			s.setStateLocked(StateRunning)
		}
		s.mu.Unlock()
		return "", context.Cause(ctx)
	}
	if (ans == AnswerAlways || ans == AnswerTask) && fromAccess {
		ans = AnswerOnce
	}
	if ans == AnswerAlways {
		if a.save == nil {
			a.log.Warn("no approval store; treating always as for this task")
			ans = AnswerTask
		} else if err := a.save(Approval{Call: rc, Confirm: *ci}); err != nil {
			a.log.Error("saving approval failed; treating always as for this task", "err", err)
			ans = AnswerTask
		}
	}
	s.mu.Lock()
	t.answeredLocked()
	if len(t.pending) == 0 {
		s.setStateLocked(StateRunning)
	}
	a.logEntry(s, entry{Type: entConfirmed, ConfirmID: ci.ID, Answer: ans})
	s.emitLocked(Event{Type: EvConfirmed, Confirm: &ConfirmInfo{ID: ci.ID}, Answer: ans})
	s.mu.Unlock()
	return ans, nil
}
