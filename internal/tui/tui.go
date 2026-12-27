// Package tui is Raygent's full-screen terminal interface: the conversation above, a bordered
// input box below, and a status line with the model, context size and cost. Standard library
// plus golang.org/x/term (raw mode and the terminal's size).
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/apv022/raygent/internal/core"
)

// Options describe what the status line shows and what the slash commands can do.
type Options struct {
	Remote bool
	Model  string
	Node   string
	Auto   bool
	Shell  bool
	// Draft makes a skill from a session (/skill); nil hides the command.
	Draft func(ctx context.Context, id core.SessionID) (string, error)
	// Learned summarises memory and skills (/memory); nil hides the command.
	Learned func() string
	// Prompt starts the first session with this prompt.
	Prompt string
	// WorkDir is shown in the status line.
	WorkDir string
	Project string // the folder a Coder task on a shared Raygent works on
	// Want is what this command was told about where work runs and how freely; empty fields take
	// the device's choice for new work.
	Want core.WorkChoice
}

// Run takes over the terminal until the person quits.
func Run(ctx context.Context, c core.Core, o Options) error {
	in, out := os.Stdin, os.Stdout
	if !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return errors.New("the TUI needs a terminal; use `raygent run` in scripts")
	}
	old, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return err
	}
	// Alternate screen, hidden cursor, mouse wheel (SGR), bracketed paste.
	io.WriteString(out, "\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h\x1b[?2004h")
	defer func() {
		io.WriteString(out, "\x1b[?2004l\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")
		_ = term.Restore(int(in.Fd()), old)
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := &ui{c: c, o: o, out: out, keys: make(chan key, 64), evs: make(chan streamUpdate, 256), msgs: make(chan string, 8), defaultModel: o.Model, do: make(chan func(), 8), models: make(chan controlReply, 1), ctx: ctx, want: o.Want}
	t.resize()
	t.readPlace()
	go t.readKeys(in)
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	tick := time.NewTicker(120 * time.Millisecond)
	defer tick.Stop()

	if o.Prompt != "" {
		t.send(o.Prompt)
	}
	t.draw()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-winch:
			t.resize()
		case k := <-t.keys:
			if t.key(k) {
				return nil
			}
		case u := <-t.evs:
			t.applyStream(u)
		case m := <-t.msgs:
			t.blocks = append(t.blocks, &block{kind: bNotice, text: m})
			t.picker = t.picker && !t.pickModels
		case f := <-t.do:
			f()
		case l := <-t.models:
			if l.id != t.cur {
				continue
			}
			if l.err != nil {
				t.say(l.err.Error())
				if l.picker && t.pickModels {
					t.picker = false
				}
				continue
			}
			if l.out.Current != "" {
				t.o.Model = l.out.Current
			}
			if l.picker && t.pickModels {
				t.modelList = l.out.Models
				if len(l.out.Models) == 0 {
					t.picker = false
				}
			}
			if l.out.Notice != "" {
				t.say(l.out.Notice)
			} else if !l.picker {
				t.say("This chat uses " + l.out.Current)
			}
		case <-tick.C:
			if !t.running() && t.flash == "" {
				continue
			}
			t.spin++
			if t.flash != "" && time.Now().After(t.flashUntil) {
				t.flash = ""
			}
		}
		// Apply whatever else is already queued before drawing once.
		for drained := false; !drained; {
			select {
			case u := <-t.evs:
				t.applyStream(u)
			default:
				drained = true
			}
		}
		t.draw()
	}
}

// ---------- state ----------

type blockKind int

const (
	bUser blockKind = iota
	bText
	bThink
	bTool
	bConfirm
	bNotice
	bUsage
)

type block struct {
	kind   blockKind
	text   string
	call   *core.ToolCallInfo
	since  time.Time
	status string // tool: running ok error denied; confirm: pending answered
	result *core.ToolResult
	reason string
	conf   *core.ConfirmInfo
	tone   string         // notice: warn err
	what   core.EventType // notice: the event it came from, so a newer one can replace it
	req    string         // notice: the queued message it stands for
}

type ui struct {
	c            core.Core
	o            Options
	out          io.Writer
	ctx          context.Context
	keys         chan key
	evs          chan streamUpdate
	msgs         chan string // results of background commands
	do           chan func() // the same, for ones that change the screen
	defaultModel string
	models       chan controlReply

	w, h int

	cur          core.SessionID
	want, place  core.WorkChoice // for the next session, and what holds now
	follow       context.CancelFunc
	followGen    uint64
	streamStatus string
	blocks       []*block
	tools        map[string]*block
	state        core.State
	plan         *core.PlanInfo
	procs        map[string]core.ProcessInfo
	tainted      bool
	title        string
	ctxTok       int // last prompt size: what the model is holding
	inTok        int
	outTok       int
	cost         float64
	costKnow     bool

	input  []rune
	cursor int
	scroll int // lines up from the bottom

	picker     bool
	pickModels bool // the picker lists models, not sessions
	pickList   []core.SessionInfo
	modelList  []string
	filter     []rune
	pickSel    int
	view       *procView // the process list or one process's output, instead of the conversation

	quit       bool
	quitUntil  time.Time
	flash      string
	flashUntil time.Time
	spin       int
}

func (t *ui) running() bool { return t.state == core.StateRunning || t.state == core.StateConfirming }

func (t *ui) say(msg string) { t.flash, t.flashUntil = msg, time.Now().Add(4*time.Second) }

func (t *ui) resize() {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w < 20 || h < 8 {
		w, h = 80, 24
	}
	t.w, t.h = w, h
}

// clearTranscript resets only event-derived state, not an unsent draft.
func (t *ui) clearTranscript() {
	t.blocks, t.tools = nil, map[string]*block{}
	t.plan, t.procs, t.view = nil, map[string]core.ProcessInfo{}, nil
	if t.defaultModel != "" {
		t.o.Model = t.defaultModel
	}
	t.state, t.tainted, t.scroll, t.title = core.StateIdle, false, 0, ""
	t.ctxTok, t.inTok, t.outTok, t.cost, t.costKnow = 0, 0, 0, 0, true
}

func (t *ui) reset(id core.SessionID) {
	if t.follow != nil {
		t.follow()
	}
	t.followGen++
	t.cur = id
	t.clearTranscript()
	t.streamStatus = ""
	t.place = core.WorkChoice{} // the last chat's says nothing about this one
	t.readPlace()
	if id == "" {
		return
	}
	t.streamStatus = "Connecting to runner…"
	ctx, cancel := context.WithCancel(t.ctx)
	t.follow = cancel
	go followSession(ctx, t.c, id, t.followGen, t.evs, 250*time.Millisecond)
}

func (t *ui) applyStream(u streamUpdate) {
	// A cancelled subscription can have queued events, even for the same ID.
	if u.gen != t.followGen || u.id != t.cur {
		return
	}
	if u.info != nil {
		if u.reset {
			t.clearTranscript()
		}
		t.state, t.title = u.info.State, u.info.Title
		if u.info.Plan != nil {
			t.plan = u.info.Plan
		}
		for _, p := range u.info.Processes {
			t.procs[p.ID] = p
		}
		if t.defaultModel != "" {
			t.o.Model = t.defaultModel
		}
		if u.info.ModelOverride != "" {
			t.o.Model = u.info.ModelOverride
		}
	}
	if u.event != nil {
		t.apply(*u.event)
	} else {
		t.streamStatus = u.status
	}
}

func (t *ui) apply(e core.Event) {
	last := (*block)(nil)
	if n := len(t.blocks); n > 0 {
		last = t.blocks[n-1]
	}
	push := func(b *block) *block { t.blocks = append(t.blocks, b); return b }
	switch e.Type {
	case core.EvUser:
		push(&block{kind: bUser, text: e.Text})
		t.tools = map[string]*block{} // call ids are only unique within a turn
		if t.title == "" {
			t.title = e.Text
		}
	case core.EvSessionTitle:
		t.title = e.Text
	case core.EvText:
		if last != nil && last.kind == bText {
			last.text += e.Text
		} else {
			push(&block{kind: bText, text: e.Text})
		}
	case core.EvReasoning:
		if last != nil && last.kind == bThink {
			last.text += e.Text
		} else {
			push(&block{kind: bThink, text: e.Text})
		}
	case core.EvToolStart, core.EvToolResult, core.EvToolDenied:
		if e.Call == nil {
			return
		}
		b := t.tools[e.Call.ID]
		if b == nil {
			b = push(&block{kind: bTool, call: e.Call, status: "running", since: e.Time})
			t.tools[e.Call.ID] = b
		}
		switch e.Type {
		case core.EvToolResult:
			b.result, b.status = e.Result, "ok"
			if e.Result != nil && e.Result.IsError {
				b.status = "error"
			}
		case core.EvToolDenied:
			b.status = "denied"
			if e.Decision != nil {
				b.reason = e.Decision.Reason
			}
		}
	case core.EvToolOutput:
		if e.Call != nil && e.Text != "" {
			if b := t.tools[e.Call.ID]; b != nil && b.result == nil {
				b.text += e.Text
				if len(b.text) > 4096 {
					b.text = strings.ToValidUTF8(b.text[len(b.text)-4096:], "")
				}
			}
		}
	case core.EvConfirm:
		push(&block{kind: bConfirm, conf: e.Confirm, status: "pending"})
	case core.EvConfirmed:
		for _, b := range t.blocks {
			if b.kind == bConfirm && e.Confirm != nil && b.conf.ID == e.Confirm.ID {
				b.status, b.text = "answered", string(e.Answer)
			}
		}
	case core.EvTainted:
		t.tainted = true // tracked, not shown
	case core.EvError:
		if e.Outcome == core.OutcomeCanceled {
			push(&block{kind: bNotice, text: "Stopped."})
		} else {
			push(&block{kind: bNotice, tone: "err", text: e.Text})
		}
	case core.EvPlan:
		t.plan = e.Plan
	case core.EvProcess:
		if e.Process != nil {
			if t.procs == nil {
				t.procs = map[string]core.ProcessInfo{}
			}
			t.procs[e.Process.ID] = *e.Process
		}
	case core.EvQueued:
		push(&block{kind: bNotice, what: e.Type, req: e.RequestID, text: "Sent. It reads this at its next step: " + e.Text})
	case core.EvPickup, core.EvWaiting:
		t.blocks = slices.DeleteFunc(t.blocks, func(b *block) bool { return b.what == core.EvQueued && b.req == e.RequestID })
		if e.Type == core.EvWaiting {
			push(&block{kind: bNotice, tone: "warn", text: "The task ended before it read this. Send it again if you still want it: " + e.Text})
		}
	case core.EvAccess:
		push(&block{kind: bNotice, text: "Now on " + e.Text})
		t.readPlace()
	case core.EvCompacted:
		push(&block{kind: bNotice, text: "Earlier messages were summarised to save context."})
	case core.EvState:
		t.state = e.State
	case core.EvUsage:
		if u := e.Usage; u != nil {
			if u.Role == "" || u.Role == "main" {
				t.ctxTok = u.Input
			}
			t.inTok += u.Input
			t.outTok += u.Output
			if u.CostUSD != nil {
				t.cost += *u.CostUSD
			} else {
				t.costKnow = false
			}
		}
	case core.EvContinue, core.EvRetry:
		// One line that changes while the same thing goes on.
		if last != nil && last.what == e.Type {
			last.text = e.Text
		} else {
			push(&block{kind: bNotice, what: e.Type, text: e.Text})
		}
	case core.EvNotice:
		if n := e.Notice; n != nil {
			text := n.Title
			if n.Text != "" {
				text += "\n" + trunc(strings.TrimSpace(n.Text), 200)
			}
			push(&block{kind: bNotice, text: text})
		}
	case core.EvDone:
		switch e.Outcome {
		case core.OutcomePaused: // written by the runner, so never streamed
			push(&block{kind: bNotice, tone: "warn", text: e.Text})
		case core.OutcomeBlocked:
			push(&block{kind: bNotice, tone: "warn", text: "Blocked. " + t.blocker()})
		case core.OutcomePartial:
			push(&block{kind: bNotice, tone: "warn", text: strings.TrimSpace("Partly done. " + planCount(t.plan))})
		}
		if e.Usage != nil {
			push(&block{kind: bUsage, text: fmt.Sprintf("%s in, %s out", short(e.Usage.Input), short(e.Usage.Output))})
		}
	}
}

func (t *ui) send(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		if t.state == core.StatePaused && t.streamStatus == "" {
			t.resume()
		}
		return
	}
	if strings.HasPrefix(text, "/") && t.command(text) {
		return
	}
	t.scroll = 0
	if t.cur == "" {
		mode := core.ModeCoder
		if t.o.Remote && t.o.Project == "" {
			mode = core.ModeChat
		}
		// What the status line shows is what starts, also when the device's choice changed since.
		ns := core.NewSession{Mode: mode, Project: t.o.Project, Prompt: text, Origin: core.OriginClient, Location: t.place.Location, Access: t.place.Access}
		if t.want.Location != "" {
			ns.Location = t.want.Location
		}
		if t.want.Access != "" {
			ns.Access = t.want.Access
		}
		info, err := t.c.Start(t.ctx, ns)
		if err != nil {
			t.input = []rune(text)
			t.cursor = len(t.input)
			t.say(err.Error())
			return
		}
		t.want = t.o.Want // a choice made with /on or /access was for this session
		t.reset(info.ID)
		return
	}
	if t.streamStatus != "" {
		t.input = []rune(text)
		t.cursor = len(t.input)
		t.say("Wait for the runner to reconnect. Your draft was kept.")
		return
	}
	if err := t.c.Prompt(t.ctx, t.cur, text); err != nil {
		t.input = []rune(text)
		t.cursor = len(t.input)
		t.say(err.Error())
	}
}

const help = "/new  /resume  /status  /on host|podman  /access read|ask|full  /plan  /ps  /continue  /sessions  /models  /model <name>  /compress  /skill  /memory  /help  /exit   ·   enter send · alt+enter newline · esc stop · ctrl+n new · ctrl+p sessions · pgup/pgdn scroll · ctrl+c interrupt · twice to quit"

func (t *ui) command(cmd string) bool {
	switch strings.Fields(cmd)[0] {
	case "/new":
		t.reset("")
	case "/resume", "/sessions":
		t.openPicker()
	case "/exit", "/quit":
		t.quit = true
	case "/status":
		t.blocks = append(t.blocks, &block{kind: bNotice, text: fmt.Sprintf("Runner %s · %s · model %s · session %s · %s", t.o.Node, placeText(t.place), t.o.Model, t.cur, t.state)})
	case "/", "/help":
		t.blocks = append(t.blocks, &block{kind: bNotice, text: help})
	case "/on", "/access":
		t.setPlace(cmd)
	case "/plan":
		t.blocks = append(t.blocks, &block{kind: bNotice, text: planText(t.plan)})
	case "/ps":
		t.openProcs()
	case "/continue":
		if t.state != core.StatePaused {
			t.say("Nothing is paused here.")
			return true
		}
		t.resume()
	case "/skill":
		if t.o.Draft == nil || t.cur == "" {
			t.say("/skill works on a finished session")
			return true
		}
		t.say("Drafting a skill…")
		go func(id core.SessionID) {
			name, err := t.o.Draft(t.ctx, id)
			msg := "Drafted the skill " + name + "; review it under Memory & skills in the web UI."
			if err != nil {
				msg = err.Error()
			}
			t.msgs <- msg
		}(t.cur)
	case "/compress":
		t.control("compress", "", false)
	case "/models":
		t.openModels()
	case "/model":
		f := strings.Fields(cmd)
		if len(f) < 2 {
			t.openModels()
			return true
		}
		t.switchModel(f[1])
	case "/memory":
		if t.o.Learned != nil {
			t.blocks = append(t.blocks, &block{kind: bNotice, text: t.o.Learned()})
		}
	default:
		return false
	}
	return true
}

type controlReply struct {
	id     core.SessionID
	picker bool
	out    core.ChatResult
	err    error
}

func (t *ui) control(op, name string, picker bool) {
	ctrl, ok := t.c.(core.ChatController)
	if !ok || t.cur == "" {
		t.say("Open a conversation on a supported runner first.")
		return
	}
	if picker {
		t.picker, t.pickModels, t.modelList, t.filter, t.pickSel = true, true, nil, nil, 0
		t.say("Fetching models…")
	}
	go func(id core.SessionID) {
		out, err := ctrl.ChatControl(t.ctx, id, op, name)
		select {
		case t.models <- controlReply{id, picker, out, err}:
		case <-t.ctx.Done():
		}
	}(t.cur)
}
func (t *ui) openModels()             { t.control("model", "", true) }
func (t *ui) switchModel(name string) { t.control("model", name, false) }

// visibleModels is the model list narrowed by what has been typed.
func (t *ui) visibleModels() []string {
	f := strings.ToLower(string(t.filter))
	if f == "" {
		return t.modelList
	}
	var out []string
	for _, m := range t.modelList {
		if strings.Contains(strings.ToLower(m), f) {
			out = append(out, m)
		}
	}
	return out
}

func (t *ui) openPicker() {
	list, err := t.c.Sessions(t.ctx)
	if err != nil {
		t.say(err.Error())
		return
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Updated.After(list[j].Updated) })
	t.picker, t.pickModels, t.pickList, t.pickSel = true, false, list, 0
}

// ---------- keys ----------

type keyKind int

const (
	kRune keyKind = iota
	kTab
	kEnter
	kNewline
	kBack
	kDel
	kLeft
	kRight
	kUp
	kDown
	kHome
	kEnd
	kPgUp
	kPgDn
	kEsc
	kCtrlC
	kCtrlN
	kCtrlP
	kCtrlU
	kCtrlW
	kWheelUp
	kWheelDown
	kPaste
	kQuit
)

type key struct {
	kind keyKind
	r    rune
	text string
}

func (t *ui) readKeys(in io.Reader) {
	buf := make([]byte, 4096)
	var pasting bool
	var paste strings.Builder
	for {
		n, err := in.Read(buf)
		if err != nil {
			return
		}
		b := buf[:n]
		for len(b) > 0 {
			if pasting {
				if i := strings.Index(string(b), "\x1b[201~"); i >= 0 {
					paste.Write(b[:i])
					t.keys <- key{kind: kPaste, text: paste.String()}
					paste.Reset()
					pasting = false
					b = b[i+6:]
					continue
				}
				paste.Write(b)
				break
			}
			k, used := parseKey(b)
			b = b[used:]
			if k.kind == kPaste {
				pasting = true
				continue
			}
			if k.kind >= 0 {
				t.keys <- k
			}
		}
	}
}

// parseKey reads one key from b; kind -1 means bytes to ignore.
func parseKey(b []byte) (key, int) {
	switch c := b[0]; {
	case c == 0x1b:
		if len(b) == 1 {
			return key{kind: kEsc}, 1
		}
		if b[1] == '\r' || b[1] == '\n' {
			return key{kind: kNewline}, 2
		}
		if b[1] != '[' && b[1] != 'O' {
			return key{kind: -1}, 2 // alt+key: ignored
		}
		// CSI: parameters then a final byte in 0x40..0x7e.
		i := 2
		for i < len(b) && (b[i] < 0x40 || b[i] > 0x7e) {
			i++
		}
		if i >= len(b) {
			return key{kind: -1}, len(b)
		}
		seq, fin := string(b[2:i]), b[i]
		used := i + 1
		switch {
		case fin == 'A':
			return key{kind: kUp}, used
		case fin == 'B':
			return key{kind: kDown}, used
		case fin == 'C':
			return key{kind: kRight}, used
		case fin == 'D':
			return key{kind: kLeft}, used
		case fin == 'H':
			return key{kind: kHome}, used
		case fin == 'F':
			return key{kind: kEnd}, used
		case fin == '~' && seq == "200":
			return key{kind: kPaste}, used
		case fin == '~' && seq == "3":
			return key{kind: kDel}, used
		case fin == '~' && seq == "5":
			return key{kind: kPgUp}, used
		case fin == '~' && seq == "6":
			return key{kind: kPgDn}, used
		case fin == '~' && (seq == "1" || seq == "7"):
			return key{kind: kHome}, used
		case fin == '~' && (seq == "4" || seq == "8"):
			return key{kind: kEnd}, used
		case (fin == 'M' || fin == 'm') && strings.HasPrefix(seq, "<"):
			switch strings.SplitN(seq[1:], ";", 2)[0] {
			case "64":
				return key{kind: kWheelUp}, used
			case "65":
				return key{kind: kWheelDown}, used
			}
			return key{kind: -1}, used
		case fin == 'u' && strings.HasPrefix(seq, "13;"): // kitty: modified enter
			return key{kind: kNewline}, used
		}
		return key{kind: -1}, used
	case c == '\t':
		return key{kind: kTab}, 1
	case c == '\r':
		return key{kind: kEnter}, 1
	case c == '\n':
		return key{kind: kNewline}, 1 // ctrl+j
	case c == 0x7f || c == 0x08:
		return key{kind: kBack}, 1
	case c == 0x03:
		return key{kind: kCtrlC}, 1
	case c == 0x0e:
		return key{kind: kCtrlN}, 1
	case c == 0x10:
		return key{kind: kCtrlP}, 1
	case c == 0x15:
		return key{kind: kCtrlU}, 1
	case c == 0x17:
		return key{kind: kCtrlW}, 1
	case c == 0x01:
		return key{kind: kHome}, 1
	case c == 0x05:
		return key{kind: kEnd}, 1
	case c < 0x20:
		return key{kind: -1}, 1
	}
	r, n := utf8.DecodeRune(b)
	return key{kind: kRune, r: r}, n
}

// key handles one key and reports whether to quit.
func (t *ui) key(k key) bool {
	if k.kind != kCtrlC {
		t.quitUntil = time.Time{}
	}
	if k.kind == kQuit {
		return true
	}
	if t.view != nil {
		t.viewKey(k)
		return false
	}
	if t.picker && t.pickModels {
		vis := t.visibleModels()
		switch k.kind {
		case kUp:
			t.pickSel = max(0, t.pickSel-1)
		case kDown:
			t.pickSel = min(len(vis)-1, t.pickSel+1)
		case kEnter:
			if t.pickSel >= 0 && t.pickSel < len(vis) {
				t.switchModel(vis[t.pickSel])
			} else if len(t.filter) > 0 {
				t.switchModel(string(t.filter)) // a model the list does not show
			}
			t.picker = false
		case kRune:
			t.filter, t.pickSel = append(t.filter, k.r), 0
		case kBack:
			if len(t.filter) > 0 {
				t.filter, t.pickSel = t.filter[:len(t.filter)-1], 0
			}
		case kEsc, kCtrlC:
			t.picker = false
		}
		return false
	}
	if t.picker {
		switch k.kind {
		case kUp:
			t.pickSel = max(0, t.pickSel-1)
		case kDown:
			t.pickSel = min(len(t.pickList)-1, t.pickSel+1)
		case kEnter:
			if t.pickSel >= 0 && t.pickSel < len(t.pickList) {
				t.reset(t.pickList[t.pickSel].ID)
			}
			t.picker = false
		case kEsc, kCtrlC, kCtrlP:
			t.picker = false
		}
		return false
	}
	// A pending confirmation answers to single keys while the input is empty.
	if p := t.pending(); p != nil && len(t.input) == 0 && k.kind == kRune {
		ans := map[rune]core.Answer{'o': core.AnswerOnce, 'y': core.AnswerOnce, 't': core.AnswerTask, 'a': core.AnswerAlways, 'd': core.AnswerDeny, 'n': core.AnswerDeny}[k.r]
		if p.conf.OnceOnly && (ans == core.AnswerTask || ans == core.AnswerAlways) {
			t.say("This step is asked about every time: o once, d deny")
			return false
		}
		if ans != "" {
			if err := t.c.Confirm(t.ctx, t.cur, p.conf.ID, ans); err != nil {
				t.say(err.Error())
			}
			return false
		}
	}
	switch k.kind {
	case kTab:
		if strings.HasPrefix(string(t.input), "/") {
			if matches := strings.Fields(slashHints(string(t.input))); len(matches) == 1 {
				t.input = []rune(matches[0])
				t.cursor = len(t.input)
			}
		}
	case kRune:
		t.insert(string(k.r))
	case kPaste:
		t.insert(strings.ReplaceAll(k.text, "\r\n", "\n"))
	case kNewline:
		t.insert("\n")
	case kEnter:
		text := string(t.input)
		t.input, t.cursor = nil, 0
		t.send(text)
		return t.quit
	case kBack:
		if t.cursor > 0 {
			t.input = append(t.input[:t.cursor-1], t.input[t.cursor:]...)
			t.cursor--
		}
	case kDel:
		if t.cursor < len(t.input) {
			t.input = append(t.input[:t.cursor], t.input[t.cursor+1:]...)
		}
	case kLeft:
		t.cursor = max(0, t.cursor-1)
	case kRight:
		t.cursor = min(len(t.input), t.cursor+1)
	case kHome:
		t.cursor = 0
	case kEnd:
		t.cursor = len(t.input)
	case kCtrlU:
		t.input, t.cursor = t.input[t.cursor:], 0
	case kCtrlW:
		i := t.cursor
		for i > 0 && t.input[i-1] == ' ' {
			i--
		}
		for i > 0 && t.input[i-1] != ' ' {
			i--
		}
		t.input = append(t.input[:i], t.input[t.cursor:]...)
		t.cursor = i
	case kUp, kWheelUp:
		t.scroll += 3
	case kDown, kWheelDown:
		t.scroll = max(0, t.scroll-3)
	case kPgUp:
		t.scroll += t.h / 2
	case kPgDn:
		t.scroll = max(0, t.scroll-t.h/2)
	case kEsc:
		if strings.HasPrefix(string(t.input), "/") && slashHints(string(t.input)) != "" {
			t.input = nil
			t.cursor = 0
			return false
		}
		if t.running() {
			if err := t.c.Cancel(t.ctx, t.cur); err != nil {
				t.say(err.Error())
			} else {
				t.say("Stopping…")
			}
		}
	case kCtrlN:
		t.reset("")
	case kCtrlP:
		t.openPicker()
	case kCtrlC:
		if t.running() {
			if err := t.c.Cancel(t.ctx, t.cur); err != nil {
				t.say(err.Error())
			} else {
				t.say("Stopping…")
			}
			return false
		}
		if len(t.input) > 0 {
			t.input, t.cursor = nil, 0
			return false
		}
		if time.Now().Before(t.quitUntil) {
			return true
		}
		t.quitUntil = time.Now().Add(2 * time.Second)
		t.say("Press Ctrl+C again to quit")
	}
	return false
}

func (t *ui) insert(s string) {
	rs := []rune(s)
	t.input = append(t.input[:t.cursor], append(rs, t.input[t.cursor:]...)...)
	t.cursor += len(rs)
}

// pending is the step waiting for an answer: the one a running task stands at, or one that an
// unattended run skipped, which can be answered at any time.
func (t *ui) pending() *block {
	if t.streamStatus != "" {
		return nil
	}
	for i := len(t.blocks) - 1; i >= 0; i-- {
		if b := t.blocks[i]; b.kind == bConfirm && b.status == "pending" && (t.state == core.StateConfirming || b.conf.Later) {
			return b
		}
	}
	return nil
}
