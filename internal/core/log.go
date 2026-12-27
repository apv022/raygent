package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/redact"
)

// The session log (spec section 3): append-only JSON lines at
// agent/sessions/<id>/<node>-<term>.log, one file per node and term, so two
// nodes never append to the same file. Every string is redacted before it is
// written. The log is the session's durable state: a restart rebuilds the
// session from it (see load.go).

// Entry types.
const (
	entSession   = "session"   // Session, System, Tools: the session and its fixed prefix
	entUser      = "user"      // Text: a prompt as it reached the model
	entAssistant = "assistant" // Text, ToolCalls: a model message
	entStarted   = "started"   // Call, Decision: written before the tool runs
	entFinished  = "finished"  // Call, Result: written after
	entDenied    = "denied"    // Call, Decision, Text (what the model was told)
	entRejected  = "rejected"  // Call, Text: unknown tool or bad arguments; never decided
	entConfirm   = "confirm"   // Confirm
	entConfirmed = "confirmed" // ConfirmID, Answer
	entTainted   = "tainted"   // Text: why
	entUsage     = "usage"     // Usage, Role
	entCompacted = "compacted" // Text: the summary (empty when only outputs were stubbed), Kept
	entDone      = "done"      // Text: final answer, Usage: task totals
	entError     = "error"     // Text
	entTitle     = "title"     // Text: a new title the owner gave the session
	entArtifact  = "artifact"  // Artifact: an artifact the model wrote, saved for the turn
	entArchived  = "archived"  // Text: "archived" when the owner put the session away, "" when back
	entPlan      = "plan"      // Plan: a full snapshot; the last one wins
	entNudge     = "nudge"     // Text, Reason: a message of the engine's own to the model
	entTask      = "task"      // Attempt: a task began. With no end after it, it was interrupted
	entStopped   = "stopped"   // the process shut down while a task ran; it goes on after a restart
	entNotice    = "notice"    // Notice, Wake: something reported into the chat, not yet read
	entNoticed   = "noticed"   // Notice: it entered the history here
	entSystem    = "system"    // System, Tools, Version: the prefix was rebuilt for a newer version
	entBatch     = "batch"     // Text: the open batch's id, "" when it ended
	entGrants    = "grants"    // Session (its Grants), Tools: the owner changed the conversation's grants
)

// entry is one log line. Only the fields of its Type are set.
type entry struct {
	Zone        string    `json:"zone,omitempty"`
	Cancelled   bool      `json:"cancelled,omitempty"`
	RequestID   string    `json:"request_id,omitempty"`
	Digest      string    `json:"digest,omitempty"`
	Queued      bool      `json:"queued,omitempty"`
	ResultState EventType `json:"result_state,omitempty"`
	Type        string    `json:"type"`
	Term        int       `json:"term"`
	Time        time.Time `json:"time"`

	Session   *SessionInfo   `json:"session,omitempty"`
	System    string         `json:"system,omitempty"`
	Tools     []string       `json:"tools,omitempty"`
	Text      string         `json:"text,omitempty"`
	Effort    *effortChoice  `json:"effort,omitempty"`
	ToolCalls []ToolCallInfo `json:"tool_calls,omitempty"`
	Call      *ToolCallInfo  `json:"call,omitempty"`
	Decision  *DecisionInfo  `json:"decision,omitempty"`
	Result    *ToolResult    `json:"result,omitempty"`
	Confirm   *ConfirmInfo   `json:"confirm,omitempty"`
	ConfirmID string         `json:"confirm_id,omitempty"`
	Answer    Answer         `json:"answer,omitempty"`
	Usage     *UsageInfo     `json:"usage,omitempty"`
	Role      string         `json:"role,omitempty"`
	Kept      int            `json:"kept,omitempty"`
	Artifact  *ArtifactRef   `json:"artifact,omitempty"`

	// Version is 2 for a compaction whose Pins are the owner's messages kept word for word,
	// and the prompt version of a session or system entry.
	Version    int             `json:"v,omitempty"`
	Pins       []string        `json:"pins,omitempty"`
	Plan       *PlanInfo       `json:"plan,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	Outcome    Outcome         `json:"outcome,omitempty"`
	Attempt    int             `json:"attempt,omitempty"`
	Notice     *Notice         `json:"notice,omitempty"`
	Wake       bool            `json:"wake,omitempty"`
	State      json.RawMessage `json:"state,omitempty"` // opaque provider data of a reply
	StateModel string          `json:"state_model,omitempty"`
	Offer      *offerRecord    `json:"offer,omitempty"`
}

// redacted returns a copy of e with every free-text field redacted. Fields are
// redacted one by one, not as JSON text, so a pattern can never eat a quote.
func (e entry) redacted(r *redact.Redactor) entry {
	s := r.String
	e.System, e.Text, e.Reason = s(e.System), s(e.Text), s(e.Reason)
	e.Plan = redactedPlan(e.Plan, s)
	if len(e.Pins) > 0 {
		pins := make([]string, len(e.Pins))
		for i, p := range e.Pins {
			pins[i] = s(p)
		}
		e.Pins = pins
	}
	if e.Notice != nil {
		n := *e.Notice
		n.Title, n.Text = s(n.Title), s(n.Text)
		e.Notice = &n
	}
	if e.Session != nil {
		c := *e.Session
		c.Title = s(c.Title)
		c.Plan, c.Processes = nil, nil // state of its own, with its own entries
		e.Session = &c
	}
	if len(e.ToolCalls) > 0 {
		calls := make([]ToolCallInfo, len(e.ToolCalls))
		for i, c := range e.ToolCalls {
			c.Arguments = s(c.Arguments)
			calls[i] = c
		}
		e.ToolCalls = calls
	}
	if e.Artifact != nil {
		r := *e.Artifact
		r.Title = s(r.Title)
		e.Artifact = &r
	}
	if e.Offer != nil {
		o := *e.Offer
		o.Text, o.Topic, o.Detail, o.Args = s(o.Text), s(o.Topic), s(o.Detail), s(o.Args)
		e.Offer = &o
	}
	if e.Call != nil {
		c := *e.Call
		c.Arguments = s(c.Arguments)
		e.Call = &c
	}
	if e.Decision != nil {
		d := *e.Decision
		d.Reason = s(d.Reason)
		e.Decision = &d
	}
	if e.Result != nil {
		res := *e.Result
		res.Output = s(res.Output)
		e.Result = &res
	}
	if e.Confirm != nil {
		c := *e.Confirm
		c.Call.Arguments, c.Reason, c.Match = s(c.Call.Arguments), s(c.Reason), s(c.Match)
		e.Confirm = &c
	}
	return e
}

// sessionLog appends to one log file.
type sessionLog struct {
	mu   sync.Mutex
	f    *os.File
	red  *redact.Redactor
	torn bool // the file ends in the middle of a line
}

// logPath is the file a node writes for a term.
func logPath(agentDir string, id SessionID, node string, term int) string {
	return filepath.Join(agentDir, "sessions", string(id), fmt.Sprintf("%s-%d.log", node, term))
}

func openLog(agentDir string, id SessionID, node string, term int, red *redact.Redactor) (*sessionLog, error) {
	p := logPath(agentDir, id, node, term)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &sessionLog{f: f, red: red, torn: tornEnd(f)}, nil
}

// tornEnd reports a file whose last line has no end, which a crash or a full disk leaves. The
// next entry must not be glued to it, or both would be lost.
func tornEnd(f *os.File) bool {
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return false
	}
	var b [1]byte
	_, err = f.ReadAt(b[:], st.Size()-1)
	return err == nil && b[0] != '\n'
}

// append redacts e and writes it as one line. A `started` entry is synced to
// disk, because it is the record that a side effect may have happened.
func (l *sessionLog) append(e entry) error {
	if l == nil {
		return nil
	}
	b, err := json.Marshal(e.redacted(l.red))
	if err != nil {
		return err
	}
	b = append(b, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return os.ErrClosed
	}
	if l.torn {
		b = append([]byte{'\n'}, b...)
	}
	n, err := l.f.Write(b)
	if n > 0 {
		l.torn = err != nil
	}
	if err != nil {
		return err
	}
	if e.Type == entSession && e.RequestID != "" || e.Type == "project_access" || e.Type == entAccess || e.Type == entStarted || e.Type == entAdmission || e.Type == entReceipt || e.Type == entModel || e.Type == entCompacted || e.Type == entPlan || e.Type == entNotice || e.Type == entOffer || e.Type == entBatch || e.Type == "scheduled" || e.Type == entReminder {
		return l.f.Sync()
	}
	return nil
}

func (l *sessionLog) close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// logEntry stamps and appends e, reporting failures to the process log. Used
// for entries whose loss must not stop the task; `started` is checked instead.
func (a *Agent) logEntry(s *session, e entry) {
	if err := a.writeEntry(s, e); err != nil {
		a.log.Error("session log write failed", "session", string(s.info.ID), "type", e.Type, "err", err)
	}
}

func (a *Agent) writeEntry(s *session, e entry) error {
	e.Term = s.term
	if e.Time.IsZero() {
		e.Time = a.now()
	}
	return s.log.append(e)
}

// parseLogName splits "<node>-<term>.log". Node names may contain hyphens, so
// the term is after the last one.
func parseLogName(name string) (node string, term int, ok bool) {
	base, found := strings.CutSuffix(name, ".log")
	if !found {
		return "", 0, false
	}
	i := strings.LastIndexByte(base, '-')
	if i <= 0 {
		return "", 0, false
	}
	t, err := strconv.Atoi(base[i+1:])
	if err != nil || t < 1 {
		return "", 0, false
	}
	return base[:i], t, true
}
