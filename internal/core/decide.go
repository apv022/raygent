package core

import (
	"context"
	"encoding/json"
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
		if c.Name == "run" || c.Name == "shell" {
			for _, g := range a.GrantStatus(ctx) {
				if g.Name == "run" && !g.Available {
					return a.reject(s, info, "unknown tool "+c.Name+": nothing was run. Check the selected runner in Settings. "+a.red.String(g.Reason))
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

	// Rules first. Raygent's own bookkeeping needs none, and grants nothing.
	d := rules.Decision{Action: rules.Allow, Reason: prep.NoRule}
	if prep.NoRule == "" {
		d = a.decider.Decide(prep.Rule, s.rulesSession())
		for _, more := range prep.Also {
			if x := a.decider.Decide(more, s.rulesSession()); x.Action == rules.Deny && d.Action != rules.Deny || x.Action == rules.Confirm && d.Action == rules.Allow {
				d = x
			}
		}
		if prep.Folder {
			d.Taints = false // the shell of the same box reads the same files
		}
	}
	s.mu.Lock()
	projectBox := s.info.Project != ""
	s.mu.Unlock()
	s.mu.Lock()
	stuck := t.stuckLocked(ToolCallInfo{Tool: c.Name, Arguments: c.Arguments})
	if stuck != "" {
		t.refused++
	}
	s.mu.Unlock()
	if stuck != "" && d.Action != rules.Deny {
		return a.reject(s, info, stuck)
	}

	effect := tools.Classify(c.Name, c.Arguments, prep)
	in := policyInput{Rule: d, NoRule: prep.NoRule != "", Effect: effect, Review: prep.ConfirmOnce,
		Folder: prep.Folder || prep.Rule.Tool == "shell" || projectBox && prep.NoRule == "" && fileRule(prep.Rule.Tool) && c.Name != "memory",
		Secret: a.leaksSecret(c, prep, effect)}
	scope := tools.ApprovalScope(c.Name, c.Arguments, prep, effect)
	if d.Action == rules.Confirm {
		// The owner's own rule asks. An answer to the access level's question about the same
		// kind of call, such as every file edit, does not answer that.
		for i, p := range scope.Parts {
			scope.Parts[i] = "rule " + strings.Join(d.Rules, ", ") + ": " + p
		}
	}
	chat := s.info.Mode == ModeChat
	var gate accessGate
	for {
		gate = s.gate(t)
		in.Mode = gate.mode
		in.FirstLook = chat && in.Folder && a.unchosenDrive()
		s.mu.Lock()
		in.Approved = !in.Secret && d.Action != rules.Deny && s.approvedLocked(t, gate.mode, scope)
		s.mu.Unlock()
		v := decidePolicy(in)
		di := &DecisionInfo{Action: string(v.Action), Rules: d.Rules, Reason: a.red.String(v.Reason)}
		if v.Action == rules.Deny {
			return a.deny(s, t, info, di, rules.Decision{Action: rules.Deny, Rules: d.Rules, Reason: v.Reason})
		}
		if v.Action == rules.Allow {
			return a.runAllowed(ctx, s, t, info, c.Arguments, di, d, prep, gate)
		}
		if t.unattended() {
			return a.skipForOwner(s, t, info, prep.Rule, d, v, scope)
		}
		ans, err := a.confirm(ctx, s, t, info, prep.Rule, d, v, scope, gate)
		if err != nil {
			return "not run: " + err.Error()
		}
		switch ans {
		case answerRecheck: // the owner chose a wider level instead of answering
			continue
		case answerRevoked:
			return a.reject(s, info, "approval revoked because the access level changed. Nothing ran.")
		case AnswerDeny:
			di.Action, di.Reason = string(rules.Deny), "declined by the owner"
			return a.deny(s, t, info, di, rules.Decision{Action: rules.Deny, Rules: d.Rules, Reason: "declined by the owner"})
		case AnswerTask:
			s.mu.Lock()
			for _, p := range scope.Parts {
				t.approvals[p] = true
			}
			s.settleLocked(t, gate.mode)
			s.mu.Unlock()
		case AnswerAlways:
			s.mu.Lock()
			s.settleLocked(t, gate.mode)
			s.mu.Unlock()
		}
		di.Action = string(rules.Allow)
		return a.runAllowed(ctx, s, t, info, c.Arguments, di, d, prep, gate)
	}
}

// Answers the engine gives itself when the level changes while a prompt is open.
const (
	answerRecheck Answer = "recheck"
	answerRevoked Answer = "revoked"
)

// accessGate is the level a call was decided under.
type accessGate struct {
	mode   AccessMode
	narrow int64 // how often access had been narrowed by then
}

// modeLocked is the session's access level now. One answer for every surface: Chat follows the
// runner's Chat level, a Coder task its own, and everything else (the terminal) runs at Full
// Access under the rules. A Coder task without a choice runs at Full Access too.
func (s *session) modeLocked() AccessMode {
	switch {
	case s.info.Mode == ModeChat && s.a.access != nil:
		m, _ := s.a.accessMode()
		return m
	case s.info.Project != "" && s.info.ProjectAccess != "":
		return s.info.ProjectAccess
	}
	return AccessFull
}

func (s *session) gate(t *task) accessGate {
	s.mu.Lock()
	defer s.mu.Unlock()
	return accessGate{s.modeLocked(), s.narrowed}
}

// stillOpen reports whether a call decided under g may still run: a wider level is fine, a
// narrower one or a revocation since then is not.
func (s *session) stillOpen(g accessGate) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.narrowed == g.narrow && s.modeLocked().rank() >= g.mode.rank()
}

// unattended reports a task no person is watching. Such a task never waits for an answer.
func (t *task) unattended() bool { return t.job != nil }

func fileRule(tool string) bool { return tool == "read" || tool == "write" || tool == "edit" }

// leaksSecret reports a call that leaves the runner and carries something the redactor knows
// or recognises as a secret.
func (a *Agent) leaksSecret(c llm.ToolCall, prep *tools.Prepared, effect tools.Effect) bool {
	leaves := effect == tools.EffectExternal || prep.Rule.Tool == "fetch" || prep.Rule.Tool == "shell" && tools.UsesNetwork(tools.ScriptOf(c.Name, c.Arguments))
	return leaves && a.red.String(c.Arguments) != c.Arguments
}

// runAllowed runs a decided call, unless access narrowed in the meantime.
func (a *Agent) runAllowed(ctx context.Context, s *session, t *task, info ToolCallInfo, args string, di *DecisionInfo, d rules.Decision, prep *tools.Prepared, gate accessGate) string {
	check := func() error {
		if s.callTool(t, info.Tool) == nil {
			return errors.New("tool access revoked. Nothing ran.")
		}
		if !s.stillOpen(gate) {
			return errors.New("access changed or was revoked. Nothing ran.")
		}
		return nil
	}
	if err := check(); err != nil {
		return a.reject(s, info, err.Error())
	}
	return a.finishCall(runner.WithAccessCheck(ctx, check), s, t, info, args, di, d, prep)
}

// skipForOwner declines a call that needs an answer nobody is there to give. The run goes on,
// and the approval waits in the conversation.
func (a *Agent) skipForOwner(s *session, t *task, info ToolCallInfo, rc rules.Call, d rules.Decision, v policyResult, scope tools.Scope) string {
	ci := a.confirmInfo(info, d, v, scope)
	ci.Later = true
	id := s.info.ID
	kept, fresh := a.approvals.wait(waitingApproval{Session: id, Confirm: *ci, Scope: scope, Created: a.now()})
	msg := fmt.Sprintf("skipped: this step needs the owner's approval and nobody is here to give it (%s). It was not run. The approval is waiting for the owner in this chat. Do not retry it or work around it. Finish everything else, then say in your report that this step is waiting: %s", v.Reason, scope.Label)
	s.mu.Lock()
	defer s.mu.Unlock()
	t.toolCalls++
	for _, r := range d.Rules {
		t.confirms[r]++
	}
	di := &DecisionInfo{Action: string(rules.Confirm), Rules: d.Rules, Reason: "waiting for the owner: " + a.red.String(v.Reason)}
	a.logEntry(s, entry{Type: entDenied, Call: &info, Decision: di, Text: msg})
	s.emitLocked(Event{Type: EvToolDenied, Call: &info, Decision: di})
	if fresh {
		a.logEntry(s, entry{Type: entConfirm, Confirm: &kept})
		s.emitLocked(Event{Type: EvConfirm, Confirm: &kept})
		if a.notify != nil {
			go a.notify("confirm", string(id), randomHex(16), 0)
		}
	}
	return msg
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
	if s.task != nil && !json.Valid([]byte(info.Arguments)) {
		s.task.gate.unrun = info.Tool // cut off or garbled: the model's slip, not the harness's no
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

func (a *Agent) confirmInfo(info ToolCallInfo, d rules.Decision, v policyResult, scope tools.Scope) *ConfirmInfo {
	ci := &ConfirmInfo{
		OnceOnly: v.OnceOnly,
		ID:       randomHex(8),
		Call:     info,
		Rules:    d.Rules,
		Reason:   a.red.String(v.Reason),
		Node:     a.node,
		Match:    a.red.String(scope.Label),
	}
	if info.Tool == "schedule" { // internal/remote lets only an administrator answer these
		ci.ID = "follow-" + randomHex(12)
	}
	return ci
}

// confirm pauses the call until the owner answers or the task ends. It never times out into
// yes, and the time it takes does not count against the task.
func (a *Agent) confirm(ctx context.Context, s *session, t *task, info ToolCallInfo, rc rules.Call, d rules.Decision, v policyResult, scope tools.Scope, gate accessGate) (Answer, error) {
	ci := a.confirmInfo(info, d, v, scope)
	ch := make(chan Answer, 1)
	s.mu.Lock()
	// The owner may have answered a twin of this call, or changed the level, since it was decided.
	if gate.mode != s.modeLocked() || gate.narrow != s.narrowed || !v.OnceOnly && s.coveredLocked(t, gate.mode, scope) {
		s.mu.Unlock()
		return answerRecheck, nil
	}
	t.pending[ci.ID] = ch
	if t.asking == nil {
		t.asking = map[string]tools.Scope{}
	}
	if !v.OnceOnly {
		t.asking[ci.ID] = scope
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
	if t.waitFrom.IsZero() {
		t.waitFrom = time.Now() // the owner's time is not the task's
	}
	mode, place := s.modeLocked(), s.placeLocked()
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
	if (ans == AnswerAlways || ans == AnswerTask) && v.OnceOnly {
		ans = AnswerOnce
	}
	if ans == AnswerAlways {
		// The rules keep their own approvals. The access level keeps the kind of call.
		err := a.approvals.grant(place, mode, scope.Parts, a.now())
		if err == nil && v.ByRule && a.save != nil {
			err = a.save(Approval{Call: rc, Confirm: *ci})
		}
		if err != nil {
			a.log.Error("saving approval failed; treating always as for this task", "err", err)
		}
		if err != nil || v.ByRule && a.save == nil {
			ans = AnswerTask
		}
	}
	shown := ans
	switch ans {
	case answerRecheck:
		shown = AnswerOnce
	case answerRevoked:
		shown = AnswerDeny
	}
	s.mu.Lock()
	t.answeredLocked()
	if len(t.pending) == 0 {
		s.setStateLocked(StateRunning)
	}
	a.logEntry(s, entry{Type: entConfirmed, ConfirmID: ci.ID, Answer: shown})
	s.emitLocked(Event{Type: EvConfirmed, Confirm: &ConfirmInfo{ID: ci.ID}, Answer: shown})
	s.mu.Unlock()
	return ans, nil
}

// settleLocked answers other open prompts that the owner's reusable answer just covered, so a
// reply with ten calls of one kind asks once.
func (s *session) settleLocked(t *task, mode AccessMode) {
	for id, ch := range t.pending {
		if s.coveredLocked(t, mode, t.asking[id]) {
			delete(t.pending, id)
			ch <- answerRecheck
		}
	}
}

// coveredLocked reports whether reusable answers given in this task or for good cover scope.
func (s *session) coveredLocked(t *task, mode AccessMode, scope tools.Scope) bool {
	for _, p := range scope.Parts {
		if !t.approvals[p] && !s.a.approvals.allows(s.placeLocked(), mode, []string{p}) {
			return false
		}
	}
	return len(scope.Parts) > 0
}

// accessChangedLocked applies a level change to the session's running task. Widening never stops
// anything: an open prompt is decided again at the new level. Narrowing refuses open prompts,
// forgets the task's approvals and fails calls that were decided but have not started.
func (s *session) accessChangedLocked(narrowed bool) {
	ans := answerRecheck
	if narrowed {
		s.narrowed++
		s.approvedLater = nil
		ans = answerRevoked
	}
	if s.task == nil {
		return
	}
	if narrowed {
		s.task.approvals = map[string]bool{}
	}
	for id, ch := range s.task.pending {
		delete(s.task.pending, id)
		ch <- ans
	}
}
