package core

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/llm"
)

// The finish gate. A reply without tool calls used to end every task, so "Next I will fix the
// parser", an empty reply or half a sentence all counted as finished work. Here the engine
// looks at recorded state first: how the reply ended, the open plan, running batches, what the
// calls really did. The checks are cheap string and state tests with no extra model call. When
// one is wrong it costs one call, because the answer already given is kept.

const (
	maxCutRetries   = 3   // continue a reply cut off at the output limit
	maxEmptyRetries = 2   // ask again after an empty reply
	maxStalls       = 3   // nudges in a row that led to no successful call
	maxIntentStalls = 2   // the same for "Next I will ..." endings
	maxNudges       = 200 // in one task, whatever happens in between
)

// runnerMark opens every message the engine writes into the conversation. Such a message is
// never the owner's words: transcripts, titles, recall and pinned requests leave it out.
const runnerMark = "[Raygent runner, not the owner] "

// gate is the finish state of one task.
type gate struct {
	nudges, stalls, intents, cuts, empties, samples int

	askedToAct    bool
	unrun         string // the tool of a call that was not valid JSON, until another call works
	askedToResend bool
	askedToResume bool
	reviewed      bool
	askedToVerify int
	candidate     string // the last real answer, kept in case the replies after a nudge are empty
	lastKind      string
}

// progressed is called after a call that worked: the nudge before it did its job.
func (g *gate) progressed() { g.stalls, g.intents, g.empties, g.cuts, g.unrun = 0, 0, 0, 0, "" }

var (
	// A reply that ends by announcing the next step. Only its tail is looked at.
	intentTail = regexp.MustCompile(`(?i)(?:\b(?:next|now|then|first)[,:]? (?:I(?:'|’)?(?:ll| will| am going to|(?:'|’)?m going to| need to| plan to)|let me|let(?:'|’)?s)\b|\bI(?:(?:'|’)ll| will|(?:'|’)m going to| am going to) (?:now|next|then|start|begin|proceed|continue|go ahead|first)\b|\bI(?:(?:'|’)ll| will|(?:'|’)m going to| am going to) (?:inspect|check|look|run|fix|update|write|create|implement|read|process|apply|test|edit|add|build|search|install|vet|review|examine|investigate|open|refactor|change|make|set up|rename|remove|generate|draft|work|handle|repair|patch|verify)\b|\blet me (?:now |first |next |quickly )?(?:inspect|check|look|run|fix|update|write|create|implement|read|process|apply|test|edit|add|build|search|install|vet|review|examine|investigate|open|refactor|change|make|set|rename|remove|generate|draft|start|begin|continue|verify|try)\b|\b(?:proceeding|moving on|continuing) (?:to|with)\b)`)
	// Words that make such an ending an offer or a condition and not a promise.
	conditional = regexp.MustCompile(`(?i)\b(?:if you|once you|when you|after you|as soon as you|let me know|would you|do you want|shall I|should I|want me to|whenever|in the future|from now on|tomorrow)\b`)

	// What the owner asked for is work, not an answer.
	actionVerb = regexp.MustCompile(`(?i)\b(?:fix|repair|change|make|create|build|write|add|update|implement|refactor|remove|delete|rename|install|set ?up|configure|process|generate|convert|migrate|move|clean ?up|organi[sz]e|draft|apply|port|upgrade|replace|classify|vet|schedule|start|restart|stop|enable|disable|share|unshare|register|deploy|run|compile)\b`)
	// A request that only wants to know something, or says to leave things alone.
	onlyAsks  = regexp.MustCompile(`(?i)^\W*(?:what|who|when|where|which|how|is|are|was|were|do|does|did|can i|should|explain|describe|tell me|show me|list|summari[sz]e|compare|review|read|thanks|thank you|hi|hey|hello)\b`)
	noChanges = regexp.MustCompile(`(?i)\b(?:(?:don(?:'|’)?t|do not) (?:change|modify|edit|touch|fix|write|do) (?:anything|any (?:files?|code)|it|yet)|without (?:changing|making)|no changes|read[- ]only|(?:just|only) (?:tell|explain|describe|plan|look|diagnose)|plan only|dry[- ]run)\b`)

	// Steps written out for the owner to take: a command to run, or a way through screens.
	handsOver = regexp.MustCompile("(?im)(?:\\b(?:run|execute|type|enter|paste|use (?:this|the) command)\\b[^.\\n`]{0,60}(?:`[^`\\n]+`|:?\\s*\\n+\\s*```)|\\b(?:you(?:(?:'|’)ll| will| can| could| should| need to| have to)?|please|then|just|simply) (?:run|execute) [a-z./~]|^\\W*\\d+[.)]\\s*(?:open|go to|navigate to|click|tap|select|choose|sign in|log in)\\b[^\\n]*(?:settings|terminal|dashboard|menu|page|tab|button|app|browser)|(?:^|[.\\n]\\s*|\\b(?:you(?:(?:'|’)ll| will| can| could| should| need to| have to)?|please|then|just|simply) )(?:open|go to|navigate to)\\b[^.\\n]*(?:settings|terminal|dashboard)\\b)")
	// A request for the steps themselves, or for a text: there the steps are the answer.
	wantsSteps = regexp.MustCompile(`(?i)\bhow (?:to|do|can|would|does)\b|\b(?:give|send|teach) me\b|\bremind me (?:how|of|what)\b|\b(?:tell|show) me (?:how|the (?:command|steps?|way)|what|which)\b|\b(?:the|a|which|what) commands?\b|\b(?:write|draft|make|create|prepare)\b[^.\n]{0,40}\b(?:instructions?|guide|steps|tutorial|readme|plan|checklist|message|email|letter|recipe|note|docs?|documentation)\b|\bexplains?\b|^\W*(?:please )?(?:write|draft)\b`)

	// A claim that a check passes.
	claimsPass = regexp.MustCompile(`(?i)(?:\b(?:tests?|suite|build|builds|checks?|lint(?:er)?|compil\w+|go (?:test|build|vet)\S*(?: \S+)?)\b[^.\n]{0,60}?\b(?:pass(?:es|ed|ing)?|green|succeed(?:s|ed)?|clean(?:ly)?|successful(?:ly)?)\b|\ball (?:tests?|checks?) (?:are )?(?:pass|green|ok))`)
	claimsNot  = regexp.MustCompile(`(?i)\b(?:not|n(?:'|’)t|fails?|failed|failing|unable|without|haven(?:'|’)t|once|until|should|if)\b`)
)

// wantsAction reports whether the owner's request asks for something to be done.
func wantsAction(request string) bool {
	if request == "" || noChanges.MatchString(request) || !actionVerb.MatchString(request) {
		return false
	}
	first := request
	if i := strings.IndexAny(first, ".\n?!"); i >= 0 {
		first = first[:i]
	}
	// "What changed? Fix it." asks for work after a question; "How do I fix this?" does not.
	return !onlyAsks.MatchString(first) || actionVerb.MatchString(request[len(first):])
}

// announces reports a reply that ends on a promise instead of an action.
func announces(text string) bool {
	t := strings.TrimSpace(text)
	if len(t) > 280 {
		t = t[len(t)-280:]
		if i := strings.IndexAny(t, " \n"); i >= 0 {
			t = t[i:]
		}
	}
	if strings.HasSuffix(t, "?") || conditional.MatchString(t) {
		return false
	}
	return intentTail.MatchString(t)
}

// falseClaim reports a sentence that says a check passes.
func falseClaim(text string) bool {
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == ';' || r == '!' }) {
		for sentence := range strings.SplitSeq(line, ". ") {
			if claimsPass.MatchString(sentence) && !claimsNot.MatchString(sentence) {
				return true
			}
		}
	}
	return false
}

// decideFinish looks at a reply without tool calls. It returns the message that keeps the task
// going and why, or "" when the task may end. s.mu must be held.
func (a *Agent) decideFinish(s *session, t *task, text, finish string, cutCalls bool) (nudge, why string) {
	g := &t.gate
	text = strings.TrimSpace(text)
	if g.nudges >= maxNudges {
		return "", ""
	}
	if finish == llm.FinishRefusal {
		return "", ""
	}
	if finish == llm.FinishLength {
		if g.cuts++; g.cuts <= maxCutRetries {
			if cutCalls {
				return "Your last reply hit the output limit while writing a tool call, so nothing from it ran. Send the call again in smaller pieces: write a long file in several parts, or put less in one command.", "a tool call was cut off"
			}
			return "Your last reply was cut off at the output limit. Continue exactly where it stopped, without repeating what you already wrote.", "the reply was cut off"
		}
		return "", ""
	}
	if text == "" {
		if g.empties++; g.empties <= maxEmptyRetries {
			return "Your last reply was empty. Take the next step with a tool call, or give the final answer to the owner's request.", "the reply was empty"
		}
		return "", ""
	}
	g.candidate = text
	if len(s.defs) == 0 { // a chat without tools can only answer
		return "", ""
	}

	if s.waitsLocked(text) {
		return "", "" // the end of the command starts the next turn
	}

	// Work the engine itself counts as open.
	if left := s.openWorkLocked(); left != "" && !s.planBlockedLocked() {
		if g.stalls++; g.stalls <= maxStalls {
			return "The work is not finished. " + left + " Continue with the next step now, using your tools. If something is already done, update the plan with the evidence. If a step cannot go on without the owner, set the plan to blocked with the exact blocker and then tell them.", "work is still open"
		}
		return "", ""
	}
	w := &s.work
	acted := t.okCalls > 0
	request := s.requestLocked()
	if announces(text) && (acted || wantsAction(request)) {
		if g.intents++; g.intents <= maxIntentStalls {
			return "You announced a step but did not take it, and nothing runs after your reply ends. Take it now with a tool call. Send a final answer only when the owner's request is finished or you are truly blocked.", "announced a step without taking it"
		}
	}
	if !g.askedToAct && w.reads > 0 && w.actions == 0 && acted && wantsAction(request) {
		g.askedToAct = true
		return "So far you have only looked. If the owner asked for something to be done, do it now with your tools and check the result. If they only asked a question, or a change needs a decision that is theirs, say so and give your complete final answer again.", "only looked so far"
	}
	if !g.askedToAct && w.actions == 0 && handsOver.MatchString(text) && wantsAction(request) && !wantsSteps.MatchString(request) && s.canActLocked() {
		g.askedToAct = true
		return "You wrote out steps for the owner instead of taking them. You have a shell here: do it yourself now with the existing commands, check the result, and report what changed. Only if a step truly cannot be done from here, say in one line which one and why.", "steps handed to the owner"
	}
	if g.unrun != "" && !g.askedToResend {
		g.askedToResend = true
		return "Your last call (" + g.unrun + ") was malformed and never ran, so the step it was for is not done. Send it again in the right form and go on, or say plainly what is missing.", "the last call never ran"
	}
	if g.askedToVerify < 2 && (acted || w.actions > 0) {
		claims := falseClaim(text)
		switch {
		case claims && w.lastCheck == 0:
			g.askedToVerify++
			return "You say a check passes, but no build or test was run in this work. Run it now and report what it really shows.", "a claim without evidence"
		case claims && !w.lastCheckOK && w.lastCheck >= w.lastCode:
			g.askedToVerify++
			return fmt.Sprintf("You say a check passes, but the last one failed (%s). Look at the failure, fix it and run the check again before you finish. If it cannot pass, say so plainly.", w.lastCheckCmd), "the last check failed"
		case w.lastCode > 0 && w.lastCheck > w.lastCode && !w.lastCheckOK && !claimsNot.MatchString(text):
			g.askedToVerify++
			return fmt.Sprintf("The last check after your change failed (%s), and your answer does not mention it. Fix the cause and run it again. If it cannot pass, say so plainly.", w.lastCheckCmd), "the last check failed"
		case w.lastCode > 0 && w.lastCheck < w.lastCode && (claims || w.lastCheck > 0):
			g.askedToVerify++
			return "Code changed after the last build or test, so there is no evidence that it works now. Run the narrowest check that covers the change, fix what fails, then give your final answer with the result.", "changes are unverified"
		}
	}
	if t.earlier != "" && !g.askedToResume && wantsAction(t.earlier) {
		g.askedToResume, g.reviewed = true, true
		return "The owner's last message came while you were working on this:\n<request>\n" + clipObjective(t.earlier) + "\n</request>\nA new message adds to the work unless it says otherwise. If any of that is still open, go on with it now. If it is finished, or the owner dropped it, give your complete final answer again.", "the work before the last message"
	}
	if !g.reviewed && t.job == nil && w.actions > 0 && wantsAction(request) && requestFarBack(s.history) {
		g.reviewed = true
		return "Much has happened since the owner asked. Compare the result with the whole request before you end:\n<request>\n" + clipObjective(request) + "\n</request>\nIf any part is not done or not checked, go on with it now. If all of it is, give your complete final answer again.", "a last look at the request"
	}
	return "", ""
}

// canActLocked reports a session whose shell may change something.
func (s *session) canActLocked() bool {
	m := s.modeLocked()
	return m != AccessOff && m != AccessRead && slices.ContainsFunc(s.defs, func(d llm.Tool) bool { return d.Name == "shell" })
}

var waiting = regexp.MustCompile(`(?i)\b(wait|once|when|until|still running|in the background|runs? now|report back|let you know|hear)`)

// waitsLocked reports a reply that rightly ends the turn because a background command goes on
// and its end wakes the chat. A server that never ends is no excuse, so the reply must say so.
func (s *session) waitsLocked(text string) bool {
	return waiting.MatchString(text) && slices.ContainsFunc(s.info.Processes, func(p ProcessInfo) bool { return p.State == "running" && !p.PTY })
}

// farBack is how many tokens of work may follow the owner's last message before the engine
// shows the request again at the end. Models lose sight of what is far back.
const farBack = 24_000

func requestFarBack(h []llm.Message) bool {
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == llm.RoleUser && !fromRunner(h[i]) {
			return estimateTokens("", h[i+1:]) > farBack
		}
	}
	return true // only the summary of a compaction holds it
}

// outcomeLocked says how a finished task went, from recorded state. s.mu must be held.
func (s *session) outcomeLocked() Outcome {
	switch {
	case s.planBlockedLocked():
		return OutcomeBlocked
	case s.openWorkLocked() != "":
		return OutcomePartial
	case s.work.lastCheck > 0 && !s.work.lastCheckOK && s.work.lastCheck > s.work.lastCode && s.work.lastCode > 0:
		return OutcomePartial // it changed code and left the check failing
	}
	return OutcomeDone
}
