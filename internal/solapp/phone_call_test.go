package solapp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type fixturePhone struct {
	core.Core
	t             *testing.T
	revoked       atomic.Bool
	mu            sync.Mutex
	keys          []string
	played, heard int
	blocking      chan struct{}
	paired        core.Core
	events        []core.Event
	news          chan struct{}
	spoken        []string // when not nil, any words may be spoken
	words         string   // what recognition hears, "same words" when empty
	cancels       int
	answers       []core.Answer
	silent        bool // prompts get no answer by themselves
}

// emit adds events to the fixture chat; its followers see them.
func (p *fixturePhone) emit(evs ...core.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.emitLocked(evs...)
}

func (p *fixturePhone) emitLocked(evs ...core.Event) {
	for _, e := range evs {
		e.Seq, e.Session = int64(len(p.events)+1), "fixture-chat"
		p.events = append(p.events, e)
	}
	if p.news != nil {
		close(p.news)
	}
	p.news = make(chan struct{})
}

func (p *fixturePhone) answerLocked(text string) {
	if p.silent {
		return
	}
	p.emitLocked(core.Event{Type: core.EvState, State: core.StateRunning}, core.Event{Type: core.EvUser, Text: text},
		core.Event{Type: core.EvText, Text: "synthetic answer"}, core.Event{Type: core.EvDone, Text: "synthetic answer", Outcome: core.OutcomeDone},
		core.Event{Type: core.EvState, State: core.StateIdle})
}

func (p *fixturePhone) Events(ctx context.Context, id core.SessionID, after int64) (<-chan core.Event, error) {
	if id != "fixture-chat" {
		p.t.Error("wrong session")
	}
	out := make(chan core.Event)
	go func() {
		defer close(out)
		for {
			p.mu.Lock()
			if p.news == nil {
				p.news = make(chan struct{})
			}
			next, news := slices.Clone(p.events[min(int(after), len(p.events)):]), p.news
			p.mu.Unlock()
			for _, e := range next {
				select {
				case out <- e:
					after = e.Seq
				case <-ctx.Done():
					return
				}
			}
			select {
			case <-news:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (p *fixturePhone) Session(context.Context, core.SessionID) (core.SessionInfo, error) {
	return core.SessionInfo{ID: "fixture-chat", Mode: core.ModeChat}, nil
}

func (p *fixturePhone) Cancel(context.Context, core.SessionID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancels++
	p.emitLocked(core.Event{Type: core.EvError, Text: "cancelled", Outcome: core.OutcomeCanceled}, core.Event{Type: core.EvState, State: core.StateFailed})
	return nil
}

func (p *fixturePhone) Confirm(_ context.Context, _ core.SessionID, id string, a core.Answer) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answers = append(p.answers, a)
	p.emitLocked(core.Event{Type: core.EvConfirmed, Confirm: &core.ConfirmInfo{ID: id}, Answer: a}, core.Event{Type: core.EvState, State: core.StateRunning})
	return nil
}

// Speech is a local PCM fixture. The rest crosses the real paired Chat protocol.
type pairedSpeech struct {
	core.Core
	voice.Service
}

func (p *fixturePhone) PhoneRunner(_ context.Context, host string) (core.Core, func() bool) {
	if host != "anchor" {
		return nil, nil
	}
	return pairedSpeech{p.paired, p}, func() bool { return !p.revoked.Load() }
}

func fixtureWAV(rate int) []byte {
	b := make([]byte, 44+rate/5)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	copy(b[36:], "data")
	u := binary.LittleEndian
	for i, v := range map[int]int{4: len(b) - 8, 16: 16, 24: rate, 28: 2 * rate, 40: len(b) - 44} {
		u.PutUint32(b[i:], uint32(v))
	}
	b[20], b[22], b[32], b[34] = 1, 1, 2, 16
	b[44] = 42
	return b
}

func (p *fixturePhone) Voice(ctx context.Context, q voice.Request) (voice.Result, error) {
	switch q.Op {
	case "status":
		return voice.Result{Ready: true, Playback: voice.Playback, Packs: []phonon.Pack{{Checkpoint: phonon.Checkpoints[0], Voices: []phonon.Preset{{ID: phonon.Toby}}}}}, nil
	case "transcribe":
		if !voice.ValidWAV(q.WAV) || bytes.Count(q.WAV[44:], []byte{0}) == len(q.WAV)-44 {
			p.t.Error("expected nonzero PCM")
		}
		p.mu.Lock()
		p.heard++
		blocking := p.blocking
		p.mu.Unlock()
		if blocking != nil {
			close(blocking)
			<-ctx.Done()
			return voice.Result{}, ctx.Err()
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return voice.Result{Text: cmp.Or(p.words, "same words")}, nil
	case "speak":
		p.mu.Lock()
		if p.spoken != nil {
			p.spoken = append(p.spoken, q.Text)
			p.mu.Unlock()
			return voice.Result{}, q.PCM(fixtureWAV(16000)[44:])
		}
		p.mu.Unlock()
		if q.Text != "synthetic answer" {
			p.t.Error("response not from provider")
		}
		p.mu.Lock()
		p.played++
		multiple := p.paired != nil
		p.mu.Unlock()
		if multiple {
			for i := 0; i < 3; i++ {
				if err := q.PCM(fixtureWAV(16000)[44:]); err != nil {
					return voice.Result{}, err
				}
			}
		}
		return voice.Result{}, q.PCM(fixtureWAV(16000)[44:])
	}
	panic("unexpected speech op")
}

func (p *fixturePhone) Start(ctx context.Context, s core.NewSession) (core.SessionInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paired != nil && core.Zone(ctx) != "America/Vancouver" {
		p.t.Error("missing start zone")
	}
	if len(p.keys) != 0 || s.Mode != core.ModeChat || s.Prompt != cmp.Or(p.words, "same words")+"\n\n(Spoken on a voice call.)" || len(s.RequestID) != 32 {
		p.t.Error("invalid start")
	}
	p.keys = append(p.keys, s.RequestID)
	p.answerLocked(s.Prompt)
	return core.SessionInfo{ID: "fixture-chat", Mode: core.ModeChat}, nil
}
func (p *fixturePhone) Prompt(ctx context.Context, id core.SessionID, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paired != nil && core.Zone(ctx) != "America/Vancouver" {
		p.t.Error("missing prompt zone")
	}
	key := core.RequestID(ctx)
	if id != "fixture-chat" || len(p.keys) == 0 || slices.Contains(p.keys, key) || len(key) != 32 || !strings.HasPrefix(text, cmp.Or(p.words, "same words")) {
		p.t.Error("wrong follow-up")
	}
	p.keys = append(p.keys, key)
	p.answerLocked(text)
	return nil
}
func TestPhonePCMWithJava(t *testing.T) {
	classes := os.Getenv("RAYGENT_PHONE_CLASSES")
	if classes == "" {
		t.Skip("run android/test.sh to compile the native Java client")
	}
	p := &fixturePhone{t: t, Core: fakecore.New("phone", fakecore.Options{})}
	owner := memsol.New().AddPerson("owner")
	phone := owner.AddDevice("phone", false)
	owner.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { remote.ServeConn(t.Context(), p, conn, caller) })
	p.paired = remote.NewClient(remote.Dialer(phone.Client("raygent"), owner.ID, owner.Devices[0].ID), "anchor")
	a := New(nil, Config{Core: p, Settings: voiceControlSettings{}})
	a.dev = "phone"
	s := httptest.NewUnstartedServer(nil)
	handler := a.AndroidExternalHandler(s.Listener.Addr().String(), "fixture", "native-fixture")
	// The synthetic audio source can finish the next turn while a slow
	// Stop speaking POST is still in flight. A late cut must not drop it.
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == androidVoicePrefix+"interrupt" {
			time.Sleep(200 * time.Millisecond)
		}
		handler.ServeHTTP(w, r)
	})
	s.Start()
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("RAYGENT_TEST_JAVA"), "-Duser.timezone=America/Vancouver", "-Dsun.net.http.allowRestrictedHeaders=true", "-cp", classes, "app.raygent.PhoneConversationTest", s.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Log(string(out))
	p.mu.Lock()
	p.blocking = make(chan struct{})
	p.mu.Unlock()
	cmd = exec.CommandContext(ctx, os.Getenv("RAYGENT_TEST_JAVA"), "-Duser.timezone=America/Vancouver", "-Dsun.net.http.allowRestrictedHeaders=true", "-cp", classes, "app.raygent.PhoneConversationTest", s.URL, "stop")
	signal, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer signal.Close()
		select {
		case <-ctx.Done():
		case <-p.blocking:
			_, _ = signal.Write([]byte{1})
		}
	}()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stop: %v %s", err, out)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.keys) != 2 || p.played != 2 || p.heard != 3 {
		t.Fatalf("prompts %d playback %d transcriptions %d", len(p.keys), p.played, p.heard)
	}
}

// phoneTalkFixture is a call without the phone: turns go in over HTTP, speech frames come out.
func phoneTalkFixture(t *testing.T, p *fixturePhone) (c *androidVoiceControl, end context.CancelFunc) {
	ctx, cancel := context.WithCancel(t.Context())
	current := func() bool { return !p.revoked.Load() }
	call := &phoneCall{ctx: ctx, id: "exact", next: 1, target: p, speech: p, current: current, talk: newPhoneTalk(ctx, cancel, p, p, current, phonon.Default())}
	return &androidVoiceControl{phone: call}, cancel
}

func sendTurn(c *androidVoiceControl, id, seq string) int {
	r := httptest.NewRequest("POST", "/turn", bytes.NewReader(fixtureWAV(16000)))
	r.Header.Set("X-Raygent-Call", id)
	r.Header.Set("X-Raygent-Turn", seq)
	w := httptest.NewRecorder()
	c.turn(w, r)
	return w.Code
}

func TestPhoneTurnStopAndReplay(t *testing.T) {
	for _, block := range []bool{false, true} {
		p := &fixturePhone{t: t}
		if block {
			p.blocking = make(chan struct{})
		}
		c, cancel := phoneTalkFixture(t, p)
		if sendTurn(c, "stale", "1") != 409 || sendTurn(c, "exact", "2") != 409 {
			t.Fatal("wrong generation or skip accepted")
		}
		result := make(chan int, 1)
		go func() { result <- sendTurn(c, "exact", "1") }()
		if block {
			select {
			case <-p.blocking:
			case <-time.After(2 * time.Second):
				t.Fatal("no audio")
			}
			if sendTurn(c, "exact", "2") != 409 {
				t.Fatal("concurrent audio admitted")
			}
			cancel()
			if <-result != 503 || len(p.keys) != 0 {
				t.Fatal("Stop allowed a late prompt")
			}
		} else {
			if <-result != http.StatusOK || sendTurn(c, "exact", "1") != 409 {
				t.Fatal("replayed turn")
			}
			select {
			case f := <-c.phone.talk.out:
				if len(f) != 5+3200 || f[0] != frameAudio || binary.BigEndian.Uint32(f[1:]) != 3200 || f[5] != 42 {
					t.Fatalf("bad audio frame of %d bytes", len(f))
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no speech")
			}
			p.revoked.Store(true)
			if sendTurn(c, "exact", "2") != 409 || len(p.keys) != 1 {
				t.Fatal("runner changed")
			}
		}
		cancel()
	}
}

// phoneScript talks through a call in words.
type phoneScript struct {
	t   *testing.T
	p   *fixturePhone
	c   *androidVoiceControl
	seq int
	at  int
}

func (s *phoneScript) say(words string) {
	s.t.Helper()
	s.p.mu.Lock()
	s.p.words = words
	s.p.mu.Unlock()
	s.seq++
	if code := sendTurn(s.c, "exact", strconv.Itoa(s.seq)); code != 200 {
		s.t.Fatalf("%q: %d", words, code)
	}
}

func (s *phoneScript) hears(want string) {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.p.mu.Lock()
		all := strings.Join(s.p.spoken[s.at:], " ")
		n := len(s.p.spoken)
		s.p.mu.Unlock()
		if strings.Contains(all, want) {
			s.at = n
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("want %q, heard %q", want, all)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func newPhoneScript(t *testing.T) *phoneScript {
	p := &fixturePhone{t: t, spoken: []string{}, silent: true}
	c, end := phoneTalkFixture(t, p)
	t.Cleanup(end)
	go func() { // the phone plays what it gets
		for {
			select {
			case <-c.phone.talk.out:
			case <-c.phone.talk.phase:
			case <-c.phone.ctx.Done():
				return
			}
		}
	}()
	return &phoneScript{t: t, p: p, c: c}
}

func TestPhoneCallTalksWhileATaskRuns(t *testing.T) {
	s := newPhoneScript(t)
	s.say("Translate the pages")
	run := core.Event{Type: core.EvState, State: core.StateRunning, Time: time.Now().Add(-4 * time.Minute)}
	s.p.emit(run, core.Event{Type: core.EvText, Text: "I will **collect** the pages first. Then"})
	s.hears("I will collect the pages first.")
	s.p.emit(core.Event{Type: core.EvText, Text: " I start."}, core.Event{Type: core.EvPlan, Plan: &core.PlanInfo{Batch: &core.BatchInfo{Total: 48, Done: 31}, Items: []core.PlanItem{{Text: "Translate each page", Status: "active"}}}},
		core.Event{Type: core.EvToolStart, Call: &core.ToolCallInfo{ID: "a", Tool: "shell", Arguments: `{"command":"make pages"}`}})
	s.hears("Then I start.")

	s.say("How's it going?")
	s.hears("Still working, for about 4 minutes now. 31 of 48 are done. The current step is: Translate each page. The step in hand is to run the command make pages.")

	s.say("Skip the drafts")
	s.hears("Got it. I will work that in.")
	s.p.mu.Lock()
	keys := slices.Clone(s.p.keys)
	s.p.mu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("%d messages", len(keys))
	}
	// The task ends before it read the message: the next one answers it.
	s.p.emit(core.Event{Type: core.EvText, Text: "The pages are done."}, core.Event{Type: core.EvDone, Text: "The pages are done.", Outcome: core.OutcomeDone})
	s.hears("The pages are done.")
	if _, waiting := s.c.phone.talk.status(); !waiting {
		t.Fatal("the second message was forgotten")
	}
	s.p.emit(run, core.Event{Type: core.EvPickup, RequestID: keys[1]}, core.Event{Type: core.EvText, Text: "| a | b |\n|---|---|\n\nDrafts are left out."}, core.Event{Type: core.EvDone, Outcome: core.OutcomeDone}, core.Event{Type: core.EvState, State: core.StateIdle})
	s.hears("There is a table on the screen. Drafts are left out.")
	s.say("Stop")
	s.hears("Nothing is running.")
	s.say("Skip the rest")
	s.p.emit(run)
	s.say("Stop.")
	s.hears("Stopped.")
	if s.p.cancels != 1 {
		t.Fatal("not cancelled")
	}
}

func TestPhoneCallSaysApprovalsPausesAndLongReplies(t *testing.T) {
	s := newPhoneScript(t)
	s.say("Clean up")
	s.p.emit(core.Event{Type: core.EvState, State: core.StateRunning},
		core.Event{Type: core.EvConfirm, Confirm: &core.ConfirmInfo{ID: "c1", Reason: "it deletes a file", Call: core.ToolCallInfo{Tool: "shell", Arguments: `{"command":"rm old.txt"}`}}},
		core.Event{Type: core.EvState, State: core.StateConfirming})
	s.hears("I want to run the command rm old.txt. It deletes a file.")
	s.say("Yes")
	s.hears("I only take a yes in the chat.")
	if len(s.p.answers) != 0 {
		t.Fatal("approved by voice")
	}
	s.say("No")
	s.hears("I will leave that step out.")
	if len(s.p.answers) != 1 || s.p.answers[0] != core.AnswerDeny {
		t.Fatalf("%v", s.p.answers)
	}
	s.p.emit(core.Event{Type: core.EvDone, Text: "The endpoint is overloaded. Everything so far is saved. Say continue to go on.", Outcome: core.OutcomePaused}, core.Event{Type: core.EvState, State: core.StatePaused})
	s.hears("I had to pause. The endpoint is overloaded.")

	s.say("Tell me everything")
	long := strings.Repeat("This sentence is one of very many in a long reply. ", 100)
	s.p.emit(core.Event{Type: core.EvState, State: core.StateRunning}, core.Event{Type: core.EvText, Text: long + "And that is all."},
		core.Event{Type: core.EvDone, Outcome: core.OutcomeDone}, core.Event{Type: core.EvState, State: core.StateIdle})
	s.hears("There is more. Say go on to hear it, or read it in the chat.")
	s.say("Go on")
	s.hears("And that is all.")
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	if n := strings.Count(strings.Join(s.p.spoken, " "), "This sentence is one of"); n != 100 {
		t.Fatalf("%d of 100 sentences were spoken", n)
	}
	for _, piece := range s.p.spoken {
		if len(piece) > voice.MaxText {
			t.Fatal("a piece is too long for the engine")
		}
	}
}
