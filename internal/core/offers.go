package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
)

// Offers: when Raygent only notices something (a date, a promise, a loose end, a procedure
// worth keeping) it asks once. The model writes the suggestion and the exact call; the engine
// decides whether it may be shown, reads the owner's yes or no, and runs the call itself, once,
// down the ordinary path of a tool call. An accepted offer passes the same rules, access level
// and confirmations as if the model had made the call.
//
// The session log holds each offer and every change of its state, written to disk before
// anything runs, so neither a second tap nor a restart runs one twice.

const (
	offerOpen     = "open"
	offerAccepted = "accepted"
	offerDeclined = "declined"
	offerExpired  = "expired"
	// offerChanged: the owner answered with something else ("yes, but Friday"). Clients see
	// expired; the ledger does not count it as unwanted.
	offerChanged = "changed"

	offerLife   = 48 * time.Hour
	offerPrefix = "offer_" // of the id of the call an accepted offer makes
	entOffer    = "offer"
)

// offerRecord is an offer as the session log keeps it.
type offerRecord struct {
	OfferInfo
	Topic   string    `json:"topic,omitempty"`
	Tool    string    `json:"tool,omitempty"`
	Args    string    `json:"args,omitempty"`
	Created time.Time `json:"created,omitzero"`
}

// offer is the live state of one. session.mu guards it.
type offer struct {
	offerRecord
	made *task // the task that made it, while it runs
	ran  bool  // its call was started, refused or answered
	now  bool  // its call is running
}

// ButlerSettings are the owner's choices about offers.
type ButlerSettings struct {
	Offers bool // false: Raygent does what is asked and never suggests
	PerDay int  // zero: DefaultOffersPerDay
}

// DefaultOffersPerDay caps suggestions across all chats of a day.
const DefaultOffersPerDay = 4

// OfferController answers offers for the owner. Both are safe to repeat.
type OfferController interface {
	AcceptOffer(ctx context.Context, id SessionID, offerID string) (OfferInfo, error)
	DeclineOffer(ctx context.Context, id SessionID, offerID string) (OfferInfo, error)
}

var _ OfferController = (*Agent)(nil)

// ErrNoOffer is returned for an offer that is gone.
var ErrNoOffer = errors.New("that suggestion is no longer open")

func (a *Agent) butlerSettings() ButlerSettings {
	b := ButlerSettings{Offers: true}
	if a.butler != nil {
		b = a.butler()
	}
	if b.PerDay <= 0 {
		b.PerDay = DefaultOffersPerDay
	}
	return b
}

// offerTargets are the only calls an offer may hold, by kind: small, reversible things that
// stay with the owner. Nothing that shares, sends, deletes or runs a command.
var offerTargets = map[string][]string{
	"task":     {"sol_do", "tasks"},
	"event":    {"sol_do", "calendar"},
	"reminder": {"follow_up", "sol_do", "tasks"},
	"schedule": {"follow_up"},
	"memory":   {"memory"},
	"skill":    {"skill_save", keepSkill},
}

// offerable tools make the offer tool worth showing.
var offerable = []string{"sol_do", "tasks", "calendar", "memory", "skill_save"}

var sharedKey = regexp.MustCompile(`(?i)invit|attend|guest|share|person|participant`)

func checkOfferCall(kind, tool, args string) error {
	if !slices.Contains(offerTargets[kind], tool) {
		return fmt.Errorf("a %s offer can hold only a call of %s", kind, strings.Join(offerTargets[kind], " or "))
	}
	var a struct {
		Action string          `json:"action"`
		Args   json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return errors.New("call.args must be the exact arguments of that tool")
	}
	want := map[string][]string{
		"tasks": {"add", "tasks.add"}, "calendar": {"add", "calendar.add"},
		"follow_up": {"create"}, "memory": {"remember"},
	}[tool]
	if tool == "sol_do" {
		var all map[string]json.RawMessage
		json.Unmarshal([]byte(args), &all)
		delete(all, "action")
		delete(all, "args")
		if len(all) > 0 {
			return errors.New("an offer is one call: give sol_do only action and args")
		}
		want = map[string][]string{"event": {"calendar.add"}}[kind]
		if want == nil {
			want = []string{"tasks.add"}
		}
	}
	if want != nil && !slices.Contains(want, a.Action) {
		return fmt.Errorf("an offer may only add something: use action %s", want[0])
	}
	if sharedKey.Match([]byte(strings.Join(jsonKeys(json.RawMessage(args)), " "))) {
		return errors.New("an offer never involves other people. Ask the owner in words instead")
	}
	return nil
}

func jsonKeys(raw json.RawMessage) []string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	var out []string
	for k, v := range m {
		out = append(append(out, k), jsonKeys(v)...)
	}
	return out
}

// offerDetail is the engine's own description of what a yes does, from the call itself, so
// the owner sees it even if the model's sentence says something else.
func offerDetail(tool, args string) string {
	if tool == keepSkill {
		tool = "skill"
	}
	var fields []string
	var walk func(prefix string, raw json.RawMessage)
	walk = func(prefix string, raw json.RawMessage) {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			var s string
			if json.Unmarshal(raw, &s) != nil {
				s = string(raw)
			}
			if s = oneLine(s, 140); s != "" && prefix != "revision" {
				fields = append(fields, prefix+": "+s)
			}
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walk(k, m[k])
		}
	}
	walk("", json.RawMessage(args))
	return oneLine(tool+" · "+strings.Join(fields, " · "), 400)
}

type offerTool struct {
	s *session
	t *task
}

// offerToolLocked is the offer tool where offering makes sense: the owner's own chats, never a
// scheduled run, a child session or a dispatched Coder. s.mu must be held.
func (s *session) offerToolLocked(t *task) tools.Tool {
	i := s.info
	if t == nil || t.job != nil || s.task != t || i.Origin != OriginClient || i.Parent != "" || i.ChatParent != "" || i.Archived || s.deleting || !s.a.butlerSettings().Offers {
		return nil
	}
	s.tmu.RLock()
	defer s.tmu.RUnlock()
	for _, x := range s.tools {
		if slices.Contains(offerable, x.Def().Name) {
			return offerTool{s, t}
		}
	}
	return nil
}

func (offerTool) Def() llm.Tool {
	return llm.Tool{Name: "offer",
		Description: "Suggest one thing you noticed that the owner did not ask for. Never for what they asked: do that. At most one per reply. If they say yes the runner makes the call, once.",
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
 "kind":{"type":"string","enum":["task","event","reminder","schedule","memory","skill"]},
 "topic":{"type":"string","description":"2 to 5 words, e.g. dentist appointment"},
 "text":{"type":"string","description":"One short question to the owner, with the date or time"},
 "tool":{"type":"string","description":"sol_do (tasks.add, calendar.add), follow_up, memory or skill_save"},
 "args":{"type":"object","description":"Its exact arguments, absolute dates"}
 },"required":["kind","topic","text","tool","args"]}`)}
}

func (o offerTool) Prepare(ts *tools.Session, args string) (*tools.Prepared, error) {
	var in struct {
		Kind, Topic, Text, Tool string
		Args                    json.RawMessage
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return nil, errors.New("arguments are not valid JSON for this tool")
	}
	s, a := o.s, o.s.a
	in.Text, in.Topic = oneLine(in.Text, 201), oneLine(in.Topic, 80)
	switch {
	case in.Text == "" || in.Topic == "" || utf8.RuneCountInString(in.Text) > 200:
		return nil, errors.New("give a topic and one short question")
	case offerTargets[in.Kind] == nil:
		return nil, errors.New("unknown kind")
	case in.Tool == keepSkill:
		return nil, errors.New("unknown tool")
	case learn.Sensitive(args) || a.red.String(args) != args:
		return nil, learn.ErrSecret
	}
	if err := checkOfferCall(in.Kind, in.Tool, string(in.Args)); err != nil {
		return nil, err
	}
	tool := s.callTool(o.t, in.Tool)
	if tool == nil {
		return nil, fmt.Errorf("%s is not available in this chat, so do not offer it", in.Tool)
	}
	// Preparing has no effect. It proves now that a yes will work later.
	if _, err := tool.Prepare(ts, string(in.Args)); err != nil {
		return nil, fmt.Errorf("a yes would fail: %w", err)
	}
	rec := offerRecord{OfferInfo: OfferInfo{Kind: in.Kind, Text: in.Text}, Topic: in.Topic, Tool: in.Tool, Args: string(in.Args)}
	return &tools.Prepared{Effect: tools.EffectNotes, NoRule: "a suggestion changes nothing until the owner accepts it", Run: func(context.Context) tools.Result {
		if err := a.openOffer(s, o.t, rec); err != nil {
			return tools.Result{Output: "Not offered: " + err.Error() + ". Say nothing about it.", IsError: false}
		}
		return tools.Result{Output: "Offered. End your reply with this one line and nothing more about it: " + in.Text}
	}}, nil
}

// openOffer records and shows an offer, or says why not. made is nil for the engine's own.
func (a *Agent) openOffer(s *session, made *task, rec offerRecord) error {
	set := a.butlerSettings()
	if !set.Offers {
		return errors.New("the owner turned suggestions off")
	}
	now := a.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleting || s.info.Archived {
		return errors.New("the chat is closed")
	}
	mine := 0
	for _, o := range s.offers {
		if o.State == offerOpen && now.Sub(o.Created) < offerLife {
			return errors.New("another suggestion is waiting for an answer")
		}
		if made != nil && o.made == made {
			return errors.New("only one suggestion per reply")
		}
		if now.Sub(o.Created) < 24*time.Hour {
			mine++
		}
	}
	// Work in progress is not the place for a stream of suggestions.
	if s.info.Mode == ModeCoder && mine > 0 {
		return errors.New("one suggestion is enough in a coding session")
	}
	if why := a.ledger.refuse(now, rec.Topic, rec.Text, set.PerDay); why != "" {
		return errors.New(why)
	}
	rec.ID, rec.State, rec.Created = randomHex(8), offerOpen, now
	rec.Detail = a.red.String(offerDetail(rec.Tool, rec.Args))
	o := &offer{offerRecord: rec, made: made}
	if err := a.writeEntry(s, entry{Type: entOffer, Offer: &o.offerRecord}); err != nil {
		return errors.New("the session log could not be written")
	}
	s.offers = append(s.offers, o)
	a.noteOffer(s, o, offerOpen)
	return nil
}

// noteOffer tells clients and the ledger about an offer's state. s.mu must be held.
func (a *Agent) noteOffer(s *session, o *offer, ledger string) {
	info := o.OfferInfo
	s.emitLocked(Event{Type: EvOffer, Offer: &info})
	if err := a.ledger.add(ledgerLine{Time: a.now(), ID: string(s.info.ID) + "/" + o.ID, Session: s.info.ID, Kind: o.Kind, Topic: a.red.String(o.Topic), Text: a.red.String(o.Text), State: ledger}); err != nil {
		a.log.Warn("offer ledger not written", "err", err)
	}
}

// settleOffer moves an open offer to its final state. The entry is on disk before anything
// can act on it. s.mu must be held.
func (a *Agent) settleOffer(s *session, o *offer, state string) error {
	if o.State != offerOpen {
		return nil
	}
	shown := state
	if state == offerChanged {
		shown = offerExpired
	}
	next := o.offerRecord
	next.State = shown
	if err := a.writeEntry(s, entry{Type: entOffer, Offer: &next}); err != nil {
		return err
	}
	o.offerRecord = next
	a.noteOffer(s, o, state)
	return nil
}

// openOfferLocked is the offer waiting for an answer, nil if none.
func (s *session) openOfferLocked() *offer {
	for i := len(s.offers) - 1; i >= 0; i-- {
		if o := s.offers[i]; o.State == offerOpen {
			return o
		}
	}
	return nil
}

func (s *session) offerInfoLocked() *OfferInfo {
	o := s.openOfferLocked()
	if o == nil || s.a.now().Sub(o.Created) >= offerLife {
		return nil
	}
	info := o.OfferInfo
	return &info
}

// acceptText is the owner's message a tap sends. It names the offer, so it can never be taken
// as the answer to another one.
func acceptText(o *offer) string { return "Yes, please do that: " + o.Text }

var (
	wordsOnly = regexp.MustCompile(`[^\pL\pN' ]+`)
	yesStart  = wordSet("yes yep yeah yup sure ok okay please absolutely definitely certainly do go sounds works")
	yesWords  = wordSet("yes yep yeah yup sure ok okay please absolutely definitely certainly do it that go ahead for sounds good works thing thanks thank you would be lovely great perfect nice then fine me add set up")
	noStart   = wordSet("no nope nah not don't dont never skip leave stop")
	noPhrases = regexp.MustCompile(`^(no|nope|nah|not now|not today|not needed|no need|no thanks?( you)?|don'?t( bother)?|skip( it| that)?|leave it|never ?mind|i'?m good|all good( thanks)?|maybe later|later|stop (offering|suggesting|asking).*)( thanks?| thank you)?$`)
)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// readAnswer reads a message as the answer to a yes-or-no question: accepted, declined,
// changed (an answer with more in it) or expired (about something else). Only a message that
// is nothing but a yes runs an offer; everything else is for the model.
func readAnswer(text string) string {
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), VoiceTag))
	text = strings.NewReplacer("👍", " yes ", "✅", " yes ", "👎", " no ", "’", "'").Replace(text)
	w := strings.Fields(wordsOnly.ReplaceAllString(strings.ToLower(text), " "))
	if len(w) == 0 {
		return offerExpired
	}
	if noPhrases.MatchString(strings.Join(w, " ")) {
		return offerDeclined
	}
	if yesStart[w[0]] {
		if (w[0] == "ok" || w[0] == "okay") && slices.ContainsFunc(w, func(x string) bool { return x == "thanks" || x == "thank" }) {
			return offerChanged // may only acknowledge the answer; the model can ask
		}
		if len(w) <= 6 && !slices.ContainsFunc(w, func(x string) bool { return !yesWords[x] }) && !strings.Contains(text, "?") {
			return offerAccepted
		}
		if w[0] != "go" && w[0] != "do" && w[0] != "please" {
			return offerChanged
		}
		return offerExpired
	}
	if noStart[w[0]] && len(w) <= 12 {
		return offerChanged
	}
	return offerExpired
}

// answerOfferLocked reads a new owner message against the open offer. addUser calls it.
// s.mu must be held.
func (a *Agent) answerOfferLocked(s *session, text string) {
	o := s.openOfferLocked()
	if o == nil {
		return
	}
	state := offerAccepted
	if text != acceptText(o) {
		if o.made != nil && o.made == s.task {
			return // sent before they could see it
		}
		if state = readAnswer(text); a.now().Sub(o.Created) >= offerLife && state == offerAccepted {
			state = offerExpired
		}
	}
	if err := a.settleOffer(s, o, state); err != nil {
		a.log.Error("offer answer not saved; nothing will run", "err", err)
	}
}

// AcceptOffer is the owner's tap. It arrives as their message, admitted once however often it
// is sent, and the call runs in that turn.
func (a *Agent) AcceptOffer(ctx context.Context, id SessionID, offerID string) (OfferInfo, error) {
	s, err := a.owned(id)
	if err != nil {
		return OfferInfo{}, err
	}
	s.mu.Lock()
	o := s.offerByID(offerID)
	if o == nil {
		s.mu.Unlock()
		return OfferInfo{}, ErrNoOffer
	}
	info, text := o.OfferInfo, acceptText(o)
	stale := a.now().Sub(o.Created) >= offerLife
	request := ""
	for n := 0; request == "" || s.receipts[request].state == EvWaiting; n++ {
		// An acceptance cut off by a crash before it was read ran nothing, so it may be sent again.
		sum := sha256.Sum256(fmt.Appendf(nil, "offer\x00%s\x00%s\x00%d", id, offerID, n))
		request = fmt.Sprintf("%x", sum[:16])
	}
	s.mu.Unlock()
	if info.State == offerAccepted {
		return info, nil
	}
	if info.State != offerOpen || stale {
		return info, ErrNoOffer
	}
	if err := a.Prompt(WithRequestID(ctx, request), id, text); err != nil {
		return info, err
	}
	info.State = offerAccepted
	return info, nil
}

// DeclineOffer is the owner's "no thanks" on the card. No model call.
func (a *Agent) DeclineOffer(ctx context.Context, id SessionID, offerID string) (OfferInfo, error) {
	s, err := a.owned(id)
	if err != nil {
		return OfferInfo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.offerByID(offerID)
	if o == nil {
		return OfferInfo{}, ErrNoOffer
	}
	if err := a.settleOffer(s, o, offerDeclined); err != nil {
		return o.OfferInfo, err
	}
	if o.Tool == keepSkill && o.State == offerDeclined {
		a.dropDraft(o.Args)
	}
	return o.OfferInfo, nil
}

func (s *session) offerByID(id string) *offer {
	for _, o := range s.offers {
		if o.ID == id {
			return o
		}
	}
	return nil
}

// runAccepted makes the calls of offers the owner accepted, each once, as tool calls of this
// conversation: decided, confirmed, logged and shown like any other. The model then sees the
// result and tells the owner in its own words.
func (a *Agent) runAccepted(ctx context.Context, s *session, t *task) {
	for ctx.Err() == nil {
		s.mu.Lock()
		i := slices.IndexFunc(s.offers, func(o *offer) bool { return o.State == offerAccepted && !o.ran })
		if i < 0 || t.job != nil {
			s.mu.Unlock()
			return
		}
		o := s.offers[i]
		o.ran, o.now = true, true
		c := llm.ToolCall{ID: offerPrefix + o.ID + "_" + randomHex(2), Name: o.Tool, Arguments: o.Args}
		s.history = append(s.history, llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{c}})
		a.logEntry(s, entry{Type: entAssistant, ToolCalls: []ToolCallInfo{{ID: c.ID, Tool: c.Name, Arguments: c.Arguments}}})
		s.mu.Unlock()
		invalid := false
		out := a.runCall(ctx, s, t, c, &invalid)
		s.mu.Lock()
		o.now = false
		s.history = append(s.history, llm.Message{Role: llm.RoleTool, ToolCallID: c.ID, Content: out})
		s.mu.Unlock()
	}
}

// replayOffer restores an offer from the log.
func (s *session) replayOffer(rec *offerRecord) *offer {
	if rec == nil || rec.ID == "" {
		return nil
	}
	o := s.offerByID(rec.ID)
	if o == nil {
		o = &offer{}
		s.offers = append(s.offers, o)
	}
	o.offerRecord = *rec
	return o
}

// offerRan marks the offer behind a logged call as run, so a restart never repeats it. A call
// that was cut off before it started is still owed.
func (s *session) offerRan(callID string) {
	rest, ok := strings.CutPrefix(callID, offerPrefix)
	if !ok {
		return
	}
	id, _, _ := strings.Cut(rest, "_")
	if o := s.offerByID(id); o != nil {
		o.ran = true
	}
}

// ---- keeping a skill drafted from finished work ----

const keepSkill = "skill_keep"

type skillKeeper interface {
	Act(name, action string, revision ...string) error
}

// skillKeepTool approves one reviewed draft. The model never sees it: only an accepted offer
// can call it, for the exact revision that was offered.
type skillKeepTool struct{ k skillKeeper }

func (skillKeepTool) Def() llm.Tool { return llm.Tool{Name: keepSkill} }

func (t skillKeepTool) Prepare(_ *tools.Session, args string) (*tools.Prepared, error) {
	var in struct{ Name, Revision string }
	if err := json.Unmarshal([]byte(args), &in); err != nil || in.Name == "" || in.Revision == "" {
		return nil, errors.New("no such draft")
	}
	return &tools.Prepared{Effect: tools.EffectNotes, NoRule: "the owner kept a skill draft; it grants nothing", Run: func(context.Context) tools.Result {
		if err := t.k.Act(in.Name, "approve", in.Revision); err != nil {
			return tools.Result{Output: err.Error(), IsError: true}
		}
		return tools.Result{Output: "Skill " + in.Name + " is kept. Later chats find it in their skill list."}
	}}, nil
}

// keepToolLocked returns skill_keep only while the call of an accepted offer runs.
func (s *session) keepToolLocked() tools.Tool {
	k, ok := s.a.toolCfg.Skills.(skillKeeper)
	if ok && slices.ContainsFunc(s.offers, func(o *offer) bool { return o.Tool == keepSkill && o.now }) {
		return skillKeepTool{k}
	}
	return nil
}

func (a *Agent) dropDraft(args string) {
	var in struct{ Name, Revision string }
	if k, ok := a.toolCfg.Skills.(skillKeeper); ok && json.Unmarshal([]byte(args), &in) == nil {
		_ = k.Act(in.Name, "reject", in.Revision)
	}
}

// OfferSkill asks in the chat whether to keep a skill drafted from its finished work. A
// refusal (too many offers, asked before) leaves the draft for Memory & skills.
func (a *Agent) OfferSkill(id SessionID, name, description, revision string) error {
	s, err := a.owned(id)
	if err != nil {
		return err
	}
	if s.info.Origin != OriginClient || s.info.Parent != "" || s.info.ChatParent != "" {
		return errors.New("not an owner chat")
	}
	args, _ := json.Marshal(map[string]string{"name": name, "revision": revision, "description": oneLine(description, 200)})
	return a.openOffer(s, nil, offerRecord{
		OfferInfo: OfferInfo{Kind: "skill", Text: fmt.Sprintf("Keep how I did this as the skill “%s”?", strings.ReplaceAll(name, "-", " "))},
		Topic:     "skill " + strings.ReplaceAll(name, "-", " "), Tool: keepSkill, Args: string(args)})
}
