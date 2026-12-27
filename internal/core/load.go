package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
)

// interruptedText is what the model is told about a call that started but never
// finished, because the process stopped. It is not re-run (spec section 3);
// asking whether to re-run comes with replay after a forced move.
const interruptedText = "interrupted: the process stopped while this call ran; it was not re-run and its effect is unknown"

// notRunText is what the model is told about a call that never started.
const notRunText = "not run: the process stopped before this call was decided"

// logFile is one node's log for one term.
type logFile struct {
	path string
	node string
	term int
}

// loadSessions rebuilds every session in agent/sessions. A session is idle
// after a restart whatever it was doing.
func (a *Agent) loadSessions() error {
	dirs, err := os.ReadDir(filepath.Join(a.state, "sessions"))
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		s, err := a.loadSession(SessionID(d.Name()))
		if err != nil {
			// One damaged session must not keep the node from starting.
			a.log.Warn("skipping session that does not load", "session", d.Name(), "err", err)
			continue
		}
		if s != nil {
			a.sessions[s.info.ID] = s
			if s.info.ChatParent != "" && s.info.Owner == a.node && s.info.Mode == ModeCoder && s.info.Project != "" {
				a.linked[s.info.ChatParent] = s
			}
		}
	}
	return nil
}

// loadSession replays a session's log files in term order.
func (a *Agent) loadSession(id SessionID) (*session, error) {
	files, err := logFiles(filepath.Join(a.state, "sessions", string(id)))
	if err != nil || len(files) == 0 {
		return nil, err
	}
	r := &replay{a: a, s: &session{a: a}, started: map[string]bool{}}
	for _, f := range files {
		if err := r.file(f); err != nil {
			return nil, err
		}
	}
	if r.s.info.ID == "" {
		return nil, fmt.Errorf("no session entry")
	}
	r.flushOutstanding()
	s := r.s
	if s.batch = a.loadBatch(s, r.batch); s.batch != nil && s.plan != nil {
		s.plan.Batch = s.batch.info()
	}
	s.info.Plan, s.info.Processes = a.redactPlan(s.plan), nil
	s.info.StreamEpoch = randomHex(16)
	if r.first != "" {
		s.emitLocked(Event{Type: EvWaiting, RequestID: s.startID, Text: r.first})
	}
	for _, f := range r.admitted {
		if prev := s.receipts[f.id]; prev.state == EvQueued {
			prev.state = EvWaiting
			s.receipts[f.id] = prev
			s.emitLocked(Event{Type: EvWaiting, RequestID: f.id, Text: f.text})
		}
	}
	last := files[len(files)-1]
	s.info.Owner, s.term = last.node, last.term
	s.info.State = StateIdle
	if r.paused {
		s.info.State = StatePaused
	}
	s.interrupted, s.noticeWake = r.running && !r.job, r.wake
	if s.info.Mode == "" {
		// From before modes: it was a full-tool session. It stays coder with the tools its
		// log names (toolsNamed never adds one), so loading it widens nothing.
		s.info.Mode = ModeCoder
	}
	s.tools = a.toolsNamed(r.toolNames, r.s.info.Mode)
	if _, ok := a.toolCfg.Sandbox.(approvedProjects); ok && s.info.Mode == ModeChat && slices.Contains(r.toolNames, "coder_task") {
		s.tools = append([]tools.Tool{coderTask{a}}, s.tools...)
	}
	s.defs = tools.Defs(s.tools)
	s.initToolSession(a)
	if s.info.Owner == a.node {
		if s.log, err = openLog(a.state, s.info.ID, a.node, s.term, a.red); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// logFiles lists a session directory's logs, lowest term first.
func logFiles(dir string) ([]logFile, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []logFile
	for _, e := range ents {
		if node, term, ok := parseLogName(e.Name()); ok && !e.IsDir() {
			out = append(out, logFile{path: filepath.Join(dir, e.Name()), node: node, term: term})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].term != out[j].term {
			return out[i].term < out[j].term
		}
		return out[i].node < out[j].node
	})
	return out, nil
}

// toolsNamed returns the node's tools that the session was offered, in the
// session's order. A tool this node no longer has is left out.
func (a *Agent) toolsNamed(names []string, m Mode) []tools.Tool {
	var out []tools.Tool
	for _, n := range names {
		if t := a.tools.Lookup(n, m == ModeChat); t != nil {
			out = append(out, t)
		}
	}
	return out
}

// replay rebuilds a session's history and events from log entries.
type replay struct {
	first     string
	admitted  []followUp
	a         *Agent
	s         *session
	toolNames []string
	// outstanding are the tool calls of the last assistant message without a
	// result yet; started marks those that began running.
	outstanding []ToolCallInfo
	started     map[string]bool

	job, jobNext    bool // the running task is a scheduled run, which its schedule settles
	running, paused bool // a task began and has no end; the last one ended in a pause
	wake            bool // an unread notice asked for a turn
	last            time.Time
	batch           string
}

func (r *replay) file(f logFile) error {
	fh, err := os.Open(f.path)
	if err != nil {
		return err
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for n := 1; sc.Scan(); n++ {
		var e entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			// A torn last line after a crash is expected; skip it, keep the rest.
			r.a.log.Warn("skipping bad session log line", "file", f.path, "line", n, "err", err)
			continue
		}
		r.entry(e)
	}
	return sc.Err()
}

// entry applies one log entry.
func (r *replay) entry(e entry) {
	s := r.s
	ev := Event{Time: e.Time}
	if e.Call != nil {
		s.offerRan(e.Call.ID)
	}
	switch e.Type {
	case entOffer:
		o := s.replayOffer(e.Offer)
		if o == nil {
			return
		}
		info := o.OfferInfo
		ev.Type, ev.Offer = EvOffer, &info
	case entSession:
		if e.RequestID != "" {
			s.startID, s.startDigest = e.RequestID, e.Digest
			r.first = e.Text
		}
		if e.Session != nil {
			s.info = *e.Session
			if s.info.ChatParent != "" {
				s.info.CoderStatus = "interrupted"
			}
		}
		s.system, r.toolNames, s.promptVer = e.System, e.Tools, e.Version
		return
	case entSystem:
		s.system, r.toolNames, s.promptVer = e.System, e.Tools, e.Version
		return
	case entTask:
		r.running, r.paused, s.resumes, r.last = true, false, e.Attempt, e.Time
		r.job, r.jobNext = r.jobNext, false
		return
	case entStopped:
		r.last = e.Time
		return
	case entPlan:
		s.plan = e.Plan.clone()
		ev.Type, ev.Plan = EvPlan, e.Plan
	case entNudge:
		r.flushOutstanding()
		s.history = append(s.history, llm.Message{Role: llm.RoleUser, Content: runnerMark + e.Text})
		ev.Type, ev.Text = EvContinue, e.Reason
	case entNotice:
		if e.Notice == nil {
			return
		}
		s.noticeSeen(e.Notice.ID)
		s.notices = append(s.notices, *e.Notice)
		r.wake = r.wake || e.Wake
		if e.Wake {
			s.wakes++
		}
		return
	case entNoticed:
		if e.Notice == nil {
			return
		}
		r.flushOutstanding()
		s.noticeSeen(e.Notice.ID)
		s.notices = slices.DeleteFunc(s.notices, func(n Notice) bool { return n.ID == e.Notice.ID })
		if len(s.notices) == 0 {
			r.wake = false
		}
		s.history = append(s.history, noticeMessage(*e.Notice))
		ev.Type, ev.Notice = EvNotice, e.Notice
	case entBatch:
		r.batch = e.Text
		return
	case entAdmission:
		if s.receipts == nil {
			s.receipts = make(map[string]receipt)
		}
		s.receipts[e.RequestID] = receipt{e.Digest, EvQueued}
		r.admitted = append(r.admitted, followUp{zone: e.Zone, id: e.RequestID, text: e.Text, queued: e.Queued})
		if !e.Queued {
			return
		}
		ev.Type, ev.RequestID, ev.Text = EvQueued, e.RequestID, e.Text
	case entReceipt:
		prev := s.receipts[e.RequestID]
		if prev.digest == "" {
			return
		}
		prev.state = e.ResultState
		s.receipts[e.RequestID] = prev
		if !e.Queued && e.ResultState != EvWaiting {
			return
		}
		ev.Type, ev.RequestID, ev.Text = e.ResultState, e.RequestID, e.Text
	case entModel:
		s.info.ModelOverride = e.Text
		s.setReasoningEffort(nil)
		return
	case entEffort:
		s.setReasoningEffort(e.Effort)
		return
	case entTitle:
		s.info.Title = e.Text
		ev.Type, ev.Text = EvSessionTitle, e.Text
	case entArchived:
		s.info.Archived = e.Text == "archived"
		return
	case entGrants:
		if e.Session != nil {
			s.info.Grants = e.Session.Grants
		}
		r.toolNames = e.Tools
		if e.Text != "" {
			r.flushOutstanding()
			s.history = append(s.history, llm.Message{Role: llm.RoleUser, Content: e.Text})
		}
		return
	case entArtifact:
		if e.Artifact == nil {
			return
		}
		ev.Type, ev.Artifact = EvArtifact, e.Artifact
	case "project_access":
		s.info.ProjectAccess, s.accessRev = AccessMode(e.Text), e.RequestID // v0.3.33 and older
		return
	case entAccess:
		s.replayAccess(e) // a call may be open meanwhile, and its result comes after this
		ev.Type, ev.Text = EvAccess, placeLabel(WorkChoice{s.info.Location, s.info.Access})
	case entReminder:
		r.reminder(e)
		return
	case "scheduled":
		s.noteRun(e.RequestID)
		r.jobNext = true
		r.flushOutstanding()
		ev.Type, ev.Text = "scheduled", e.Text
	case "schedule_notice":
		s.info.ScheduleNotice = e.RequestID
		ev.Type, ev.RequestID = "schedule_notice", e.RequestID
	case entUser:
		if validZone(e.Zone) {
			s.zone = e.Zone
		}
		if s.info.ChatParent != "" {
			s.info.CoderStatus = "interrupted"
		}
		r.first, s.wakes = "", 0
		r.flushOutstanding()
		s.lastUser = int64(len(s.events)) + 1
		s.ownerTurnLocked(e.Text)
		s.history = append(s.history, llm.Message{Role: llm.RoleUser, Content: e.Text})
		ev.Type, ev.Text = EvUser, e.Text
	case entAssistant:
		r.flushOutstanding()
		s.history = append(s.history, assistantMessage(e))
		r.outstanding = append([]ToolCallInfo(nil), e.ToolCalls...)
		if e.Text == "" {
			return
		}
		ev.Type, ev.Text = EvText, e.Text
	case entStarted:
		if e.Call != nil {
			r.started[e.Call.ID] = true
		}
		ev.Type, ev.Call, ev.Decision = EvToolStart, e.Call, e.Decision
	case entFinished:
		out := ""
		if e.Result != nil {
			out = e.Result.Output
		}
		r.answer(e.Call, out)
		if e.Call != nil && e.Result != nil {
			s.work.observe(*e.Call, *e.Result, true)
		}
		ev.Type, ev.Call, ev.Result = EvToolResult, e.Call, e.Result
	case entDenied, entRejected:
		r.answer(e.Call, e.Text)
		if e.Type == entDenied && e.Call != nil {
			s.work.observe(*e.Call, ToolResult{Output: e.Text, IsError: true}, false)
		}
		if e.Type == entRejected {
			ev.Type, ev.Call, ev.Result = EvToolResult, e.Call, &ToolResult{Output: e.Text, IsError: true}
		} else {
			ev.Type, ev.Call, ev.Decision = EvToolDenied, e.Call, e.Decision
		}
	case entConfirm:
		ev.Type, ev.Confirm = EvConfirm, e.Confirm
	case entConfirmed:
		ev.Type, ev.Confirm, ev.Answer = EvConfirmed, &ConfirmInfo{ID: e.ConfirmID}, e.Answer
	case entTainted:
		s.info.Tainted = true
		ev.Type, ev.Text = EvTainted, e.Text
	case entUsage:
		ev.Type, ev.Usage = EvUsage, e.Usage
	case entCompacted:
		r.compacted(e)
		ev.Type, ev.Text = EvCompacted, compactedText(e)
	case entDone:
		r.running, r.paused, r.last = false, e.Outcome == OutcomePaused, e.Time
		s.lastAnswer, s.lastErr = e.Text, nil
		if r.paused {
			s.lastErr = fmt.Errorf("%w: %s", errPaused, e.Reason)
		}
		s.coderFinished(!r.paused, false)
		s.closePlan(e.Outcome)
		ev.Type, ev.Text, ev.Usage, ev.Outcome = EvDone, e.Text, e.Usage, e.Outcome
	case entError:
		r.running, r.paused = false, false
		s.closePlan(errorOutcome(e.Cancelled))
		s.coderFinished(false, e.Cancelled)
		s.lastErr = fmt.Errorf("%s", e.Text)
		ev.Type, ev.Text = EvError, e.Text
	default:
		return
	}
	s.emitLocked(ev)
}

// answer records a tool message for one of the outstanding calls.
func (r *replay) answer(c *ToolCallInfo, out string) {
	if c == nil {
		return
	}
	for i, o := range r.outstanding {
		if o.ID == c.ID {
			r.s.history = append(r.s.history, llm.Message{Role: llm.RoleTool, ToolCallID: c.ID, Content: out})
			r.outstanding = append(r.outstanding[:i], r.outstanding[i+1:]...)
			return
		}
	}
}

// flushOutstanding gives every call still without a result a synthetic one, so
// the history stays valid for the model: each tool call must be answered.
// A call that had started is shown to clients as interrupted.
func (r *replay) flushOutstanding() {
	for _, c := range r.outstanding {
		text := notRunText
		if r.started[c.ID] {
			text = interruptedText
			call := c
			r.s.work.observe(c, ToolResult{Output: text, IsError: true, Interrupted: true}, true)
			r.s.emitLocked(Event{Type: EvToolResult, Call: &call, Result: &ToolResult{Output: text, IsError: true, Interrupted: true}})
		}
		r.s.history = append(r.s.history, llm.Message{Role: llm.RoleTool, ToolCallID: c.ID, Content: text})
	}
	r.outstanding = nil
}

// compacted replays a compaction: the summary replaces everything but the last
// Kept messages. An entry without a summary only stubbed outputs, which replay
// does not need to repeat.
func (r *replay) compacted(e entry) {
	if e.Text == "" {
		return
	}
	r.flushOutstanding()
	h := r.s.history
	keep := min(e.Kept, len(h))
	pins := e.Pins
	if e.Version < 2 {
		// Older versions dropped the owner's messages here. They are still in the log.
		pins = r.s.pinnedLocked(len(h) - keep)
	}
	r.s.history = append(pinnedHistory(pins, notesMessage(e.Text, e.Version)), h[len(h)-keep:]...)
}

func assistantMessage(e entry) llm.Message {
	m := llm.Message{Role: llm.RoleAssistant, Content: e.Text, State: e.State, StateModel: e.StateModel}
	for _, c := range e.ToolCalls {
		m.ToolCalls = append(m.ToolCalls, llm.ToolCall{ID: c.ID, Name: c.Tool, Arguments: c.Arguments})
	}
	return m
}
