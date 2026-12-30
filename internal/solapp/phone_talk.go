package solapp

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/voice"
)

// Frames of the held response. The phone ends the call at anything else.
const (
	frameReplyEnd byte = 4 // opt-in native assistant only, after the last audio frame
	frameAlive    byte = 1 // nothing follows
	frameAudio    byte = 2 // four bytes of length, big endian, then mono PCM16 at 16 kHz
	framePhase    byte = 3 // one byte of length, then what the call shows while no one speaks
)

const (
	phoneRead    = 3000 // characters of one reply that are read before asking whether to go on
	phonePiece   = 330  // characters made into sound at a time
	phoneCueWait = 6 * time.Second
)

// phoneTalk is the talking half of a phone call. It follows the chat's events, so a reply is
// spoken as it is written and however long the work takes, and speech while a task runs joins
// that task. ui/voice.js does the same for a call on the page.
type phoneTalk struct {
	ctx     context.Context
	end     context.CancelFunc // ends the call
	target  core.Core
	speech  voice.Service
	current func() bool
	out     chan []byte   // frames for the phone
	wake    chan struct{} // something was put in the queue
	phase   chan struct{} // shown changed

	mu        sync.Mutex
	assistant bool
	shown     string
	chat      core.SessionID
	queue     []string
	waiting   bool // a reply is owed
	cue       *time.Timer
	cued      bool
	retried   bool
	text      string // the piece of the reply being written
	read      int    // how much of it was said
	said      int    // characters of this reply that were said
	any       bool   // this reply had text
	all       strings.Builder
	rest      []string          // what is left of a long reply
	made      []string          // artifacts of this turn
	sent      map[string]string // messages that joined a running task and were not picked up yet

	state   core.State
	started time.Time
	plan    *core.PlanInfo
	tool    *core.ToolCallInfo
	confirm *core.ConfirmInfo
	procs   map[string]core.ProcessInfo
}

func newPhoneTalk(ctx context.Context, end context.CancelFunc, target core.Core, speech voice.Service, current func() bool) *phoneTalk {
	t := &phoneTalk{ctx: ctx, end: end, target: target, speech: speech, current: current,
		out: make(chan []byte), wake: make(chan struct{}, 1), phase: make(chan struct{}, 1), sent: map[string]string{}, procs: map[string]core.ProcessInfo{}}
	go t.speaker()
	return t
}

func (t *phoneTalk) live() bool { return t.ctx.Err() == nil && t.current() }

func (t *phoneTalk) status() (core.SessionID, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.chat, t.waiting
}

func (t *phoneTalk) frame(b []byte) {
	select {
	case t.out <- b:
	case <-t.ctx.Done():
	}
}

// ---------- speaking ----------

// sayLocked puts words in line. Short pieces that wait together become one, without gaps.
func (t *phoneTalk) sayLocked(text string) {
	for _, p := range voice.SpeechParts(text) {
		if n := len(t.queue); n > 1 && t.queue[n-1] != "" && len([]rune(t.queue[n-1]))+len([]rune(p)) < phonePiece {
			t.queue[n-1] += " " + p
		} else {
			t.queue = append(t.queue, p)
		}
	}
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// replyLocked says a piece of a reply, and keeps what goes past a comfortable length.
func (t *phoneTalk) replyLocked(text string) {
	if text == "" {
		return
	}
	t.cued = true
	for _, p := range voice.SpeechParts(text) {
		if t.said >= phoneRead {
			t.rest = append(t.rest, p)
			continue
		}
		t.said += len([]rune(p))
		t.sayLocked(p)
	}
}

func (t *phoneTalk) speaker() {
	var until time.Time // when the phone has played what it was sent
	for {
		t.mu.Lock()
		piece := ""
		if len(t.queue) > 0 && t.queue[0] == "" {
			t.queue = t.queue[1:]
			t.mu.Unlock()
			t.frame([]byte{frameReplyEnd})
			continue
		}
		if len(t.queue) > 0 && time.Until(until) < 8*time.Second {
			piece, t.queue = t.queue[0], t.queue[1:]
		}
		more := len(t.queue) > 0
		t.mu.Unlock()
		if piece == "" {
			var later <-chan time.Time
			if more {
				later = time.After(500 * time.Millisecond)
			}
			select {
			case <-t.ctx.Done():
				return
			case <-t.wake:
			case <-later:
			}
			continue
		}
		pcm := t.sound(piece)
		if len(pcm) == 0 {
			continue // the words are in the chat
		}
		b := append([]byte{frameAudio, 0, 0, 0, 0}, pcm...)
		binary.BigEndian.PutUint32(b[1:], uint32(len(pcm)))
		t.frame(b)
		if now := time.Now(); until.Before(now) {
			until = now
		}
		until = until.Add(time.Duration(len(pcm)/32) * time.Millisecond)
	}
}

func (t *phoneTalk) sound(text string) []byte {
	for try := 0; try < 3 && t.live(); try++ {
		ctx, cancel := context.WithTimeout(t.ctx, 60*time.Second)
		out, err := t.speech.Voice(ctx, voice.Request{Op: "speak", Text: text})
		cancel()
		if err == nil && out.Error == "" {
			pcm, err := playbackPCM(out.WAV)
			if err != nil {
				return nil
			}
			return pcm
		}
		select {
		case <-t.ctx.Done():
		case <-time.After(time.Second):
		}
	}
	return nil
}

// phaseLocked tells the phone what to show while no one speaks.
func (t *phoneTalk) phaseLocked() {
	// A phase update may overtake queued speech. Only end the one-shot
	// assistant after the speaker has flushed the final words.
	if t.assistant && (!t.waiting || t.confirm != nil) {
		t.assistant = false
		t.queue = append(t.queue, "")
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
	p := "Listening"
	if t.waiting {
		p = "Working"
		if t.state == core.StateConfirming {
			p = "Waiting for your approval"
		}
	}
	if p == t.shown {
		return
	}
	t.shown = p
	select {
	case t.phase <- struct{}{}:
	default:
	}
}

func (t *phoneTalk) phaseFrame() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte{framePhase, byte(len(t.shown))}, t.shown...)
}

// ---------- the owner's words ----------

// heard acts on one utterance: a control word, or a message for the chat. Nothing is sent
// twice: a message whose delivery failed is reported and left to the owner.
func (t *phoneTalk) heard(ctx context.Context, text string) {
	word := voice.ControlOf(text)
	t.mu.Lock()
	chat, works, ask, owed := t.chat, t.waiting || t.state == core.StateRunning || t.state == core.StateConfirming, t.confirm, len(t.queue) > 0
	say := func(s string) { t.mu.Lock(); t.sayLocked(s); t.phaseLocked(); t.mu.Unlock() }
	switch {
	case word == voice.ControlStop:
		t.queue, t.rest = nil, nil
		if works && chat != "" {
			t.mu.Unlock()
			if err := t.target.Cancel(ctx, chat); err != nil {
				say("I could not stop it. Please check the chat.")
				return
			}
			t.mu.Lock()
			t.endLocked()
			t.sayLocked("Stopped.")
		} else if !owed {
			t.sayLocked("Nothing is running.")
		}
		t.phaseLocked()
		t.mu.Unlock()
		return
	case word == voice.ControlStatus && chat != "" && (works || t.state == core.StatePaused || t.runningLocked() > 0):
		queued := t.queue
		t.queue = nil
		t.sayLocked(t.statusLocked(time.Now()))
		t.queue = append(t.queue, queued...)
		if works && !t.waiting {
			t.beginLocked()
			t.cued = true
		}
		t.mu.Unlock()
		return
	case ask != nil && word == voice.ControlYes:
		t.sayLocked("For your safety I only take a yes in the chat. " + approvalWords(*ask))
		t.mu.Unlock()
		return
	case ask != nil && word == voice.ControlNo:
		t.mu.Unlock()
		if err := t.target.Confirm(ctx, chat, ask.ID, core.AnswerDeny); err != nil {
			say("I could not send that answer. Please check the chat.")
			return
		}
		say("All right, I will leave that step out.")
		return
	case word == voice.ControlContinue && !works && t.state != core.StatePaused && len(t.rest) > 0:
		rest := strings.Join(t.rest, " ")
		t.rest, t.said = nil, 0
		t.replyLocked(rest)
		t.moreLocked()
		t.mu.Unlock()
		return
	case word == voice.ControlContinue && !works && t.state == core.StatePaused:
		if r, ok := t.target.(core.Resumer); ok {
			t.beginLocked()
			t.mu.Unlock()
			if err := r.Resume(ctx, chat); err != nil {
				t.mu.Lock()
				t.endLocked()
				t.mu.Unlock()
				say("I could not go on. Please check the chat.")
				return
			}
			say("Going on from where it stopped.")
			return
		}
	}
	t.queue, t.rest = nil, nil
	t.mu.Unlock()
	t.send(ctx, chat, text, works)
}

func (t *phoneTalk) send(ctx context.Context, chat core.SessionID, text string, joins bool) {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	key := hex.EncodeToString(raw[:])
	text += "\n\n" + core.VoiceTag
	t.mu.Lock()
	if !t.waiting {
		t.beginLocked()
	}
	if joins {
		t.sent[key] = text
	}
	t.mu.Unlock()
	var err error
	if chat == "" {
		var info core.SessionInfo
		info, err = t.target.Start(ctx, core.NewSession{RequestID: key, Prompt: text, Origin: core.OriginClient, Mode: core.ModeChat})
		if err == nil && (info.ID == "" || info.Mode != core.ModeChat) {
			err = errors.New("the runner started something else")
		}
		if err == nil {
			t.mu.Lock()
			t.chat = info.ID
			t.mu.Unlock()
			go t.follow(info)
		}
	} else {
		err = t.target.Prompt(core.WithRequestID(ctx, key), chat, text)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case err != nil:
		delete(t.sent, key)
		if !joins {
			t.endLocked()
		}
		t.sayLocked("That may not have gone through. Please check the chat before you say it again.")
	case joins && t.waiting:
		t.cued = true
		if t.confirm != nil {
			t.sayLocked("Noted. The step in the chat still needs your answer first.")
		} else {
			t.sayLocked("Got it. I will work that in.")
		}
	}
	t.phaseLocked()
}

// beginLocked starts waiting for a reply.
func (t *phoneTalk) beginLocked() {
	t.waiting, t.cued, t.retried, t.any = true, false, false, false
	t.said, t.rest, t.made = 0, nil, nil
	t.all.Reset()
	if t.cue != nil {
		t.cue.Stop()
	}
	t.cue = time.AfterFunc(phoneCueWait, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.waiting && !t.cued && t.ctx.Err() == nil {
			t.cued = true
			t.sayLocked("I'm on it. I'll tell you when it's done.")
		}
	})
}

func (t *phoneTalk) endLocked() {
	t.waiting = false
	clear(t.sent)
	if t.cue != nil {
		t.cue.Stop()
	}
}

func (t *phoneTalk) moreLocked() {
	if len(t.rest) > 0 {
		t.sayLocked("There is more. Say go on to hear it, or read it in the chat.")
	}
}

func (t *phoneTalk) runningLocked() (n int) {
	for _, p := range t.procs {
		if p.State == "running" {
			n++
		}
	}
	return n
}

// statusLocked answers "how is it going" from what the chat recorded. No model is asked.
func (t *phoneTalk) statusLocked(now time.Time) string {
	if t.confirm != nil {
		return approvalWords(*t.confirm)
	}
	var out []string
	running, paused := t.state == core.StateRunning || t.waiting, t.state == core.StatePaused
	switch {
	case paused && t.plan != nil && t.plan.Blocker != "":
		out = append(out, "It is paused. "+capital(spokenSentence(spokenShort(t.plan.Blocker, 140))))
	case paused:
		out = append(out, "It is paused, and everything so far is saved.")
	case running && !t.started.IsZero():
		out = append(out, "Still working, for "+spanWords(now.Sub(t.started))+" now.")
	case running:
		out = append(out, "Still working.")
	default:
		out = append(out, "That work is finished.")
	}
	if s := planCounts(t.plan); s != "" {
		out = append(out, s)
	}
	if t.plan != nil && (running || paused) {
		if i := slices.IndexFunc(t.plan.Items, func(i core.PlanItem) bool { return i.Status == "active" }); i >= 0 {
			out = append(out, "The current step is: "+capital(spokenSentence(spokenShort(t.plan.Items[i].Text, 90))))
		}
	}
	if running && t.tool != nil {
		out = append(out, "The step in hand is to "+spokenSentence(callWords(*t.tool)))
	}
	if n := t.runningLocked(); n == 1 {
		out = append(out, "One command runs in the background.")
	} else if n > 1 {
		out = append(out, countOf(n, "command", "commands")+" run in the background.")
	}
	if paused {
		out = append(out, "Say continue and I will go on.")
	}
	return strings.Join(out, " ")
}

// ---------- the chat's events ----------

// follow reads the chat until the call ends. A dropped connection goes on after the last event
// seen; a runner that restarted numbers its events anew, and old speech must never play again.
func (t *phoneTalk) follow(info core.SessionInfo) {
	var after int64
	wait := 500 * time.Millisecond
	for t.live() {
		events, err := t.target.Events(t.ctx, info.ID, after)
		for err == nil {
			ev, ok := <-events
			if !ok {
				break
			}
			if ev.Seq > after {
				after, wait = ev.Seq, 500*time.Millisecond
				t.saw(ev)
			}
		}
		select {
		case <-t.ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, 8*time.Second)
		if now, err := t.target.Session(t.ctx, info.ID); err == nil {
			if now.StreamEpoch != info.StreamEpoch {
				t.end()
				return
			}
		} else if errors.Is(err, core.ErrNoSession) {
			t.end()
			return
		}
	}
}

// readLocked says the finished sentences that were not said yet. all: this piece is complete.
func (t *phoneTalk) readLocked(all bool) {
	end := len(t.text)
	if !all {
		end = voice.SentenceEnd(t.text, t.read)
	}
	if end > t.read {
		t.replyLocked(voice.Speakable(t.text[t.read:end]))
		t.read = end
	}
	if all {
		t.text, t.read = "", 0
	}
}

func (t *phoneTalk) saw(ev core.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch ev.Type {
	case core.EvState:
		if ev.State == core.StateRunning && t.state != core.StateRunning && t.state != core.StateConfirming {
			t.started = ev.Time
		}
		t.state = ev.State
		if ev.State != core.StateConfirming {
			t.confirm = nil
		}
		t.phaseLocked()
		return
	case core.EvPlan:
		t.plan = ev.Plan
		return
	case core.EvProcess:
		if ev.Process != nil {
			t.procs[ev.Process.ID] = *ev.Process
		}
		return
	case core.EvPickup:
		delete(t.sent, ev.RequestID)
		return
	case core.EvUser:
		for id, text := range t.sent {
			if text == ev.Text || len(t.sent) == 1 {
				delete(t.sent, id)
			}
		}
		return
	case core.EvWaiting:
		if _, ours := t.sent[ev.RequestID]; ours {
			delete(t.sent, ev.RequestID)
			if len(t.sent) == 0 && t.state != core.StateRunning {
				t.waiting = false
			}
			t.sayLocked("The work ended before I read your last message. Please say it again if you still want it.")
			t.phaseLocked()
		}
		return
	case core.EvConfirmed:
		t.confirm = nil
	case core.EvToolStart:
		t.tool = ev.Call
	case core.EvToolResult, core.EvToolDenied:
		t.tool = nil
	case core.EvConfirm:
		t.confirm = ev.Confirm
	}
	if !t.waiting {
		return
	}
	switch ev.Type {
	case core.EvText:
		t.text += ev.Text
		t.all.WriteString(ev.Text)
		t.any = t.any || strings.TrimSpace(ev.Text) != ""
		t.readLocked(false)
	case core.EvToolStart, core.EvReasoning:
		t.readLocked(true)
	case core.EvArtifact:
		t.readLocked(true)
		if ev.Artifact != nil {
			t.made = append(t.made, cmp.Or(ev.Artifact.Title, "an artifact"))
		}
	case core.EvRetry:
		if !t.retried {
			t.retried, t.cued = true, true
			t.sayLocked("The model is not answering right now. I am trying again.")
		}
	case core.EvConfirm:
		t.readLocked(true)
		t.cued = true
		if ev.Confirm != nil {
			t.sayLocked(approvalWords(*ev.Confirm))
			t.phaseLocked()
		}
	case core.EvDone, core.EvError:
		t.readLocked(true)
		read := t.any
		if ev.Outcome == core.OutcomePaused {
			read = strings.Contains(t.all.String(), strings.TrimSpace(ev.Text))
		}
		t.replyLocked(endWords(ev, t.plan, read))
		if len(t.made) > 0 {
			t.sayLocked("I put " + strings.Join(slices.Compact(t.made), " and ") + " in the chat.")
		}
		t.moreLocked()
		t.tool, t.confirm = nil, nil
		if len(t.sent) == 0 {
			t.endLocked()
		} else { // the next task answers the message that missed this one
			t.beginLocked()
		}
		t.phaseLocked()
	}
}
