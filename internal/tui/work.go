package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// The work in hand: the plan and its counted progress on the line above the input, the
// commands that go on running, and continuing what paused.

func planSteps(p *core.PlanInfo) (done, all int) {
	for _, i := range p.Items {
		if i.Status != "dropped" {
			all++
		}
		if i.Status == "done" {
			done++
		}
	}
	return done, all
}

// planCount is the progress in numbers: items of a batch, which the runner counts, or steps.
func planCount(p *core.PlanInfo) string {
	if p == nil {
		return ""
	}
	if b := p.Batch; b != nil && b.Total > 0 {
		s := fmt.Sprintf("%d of %d done", b.Done, b.Total)
		if b.Failed > 0 {
			s += fmt.Sprintf(", %d failed", b.Failed)
		}
		if b.Skipped > 0 {
			s += fmt.Sprintf(", %d skipped", b.Skipped)
		}
		return s
	}
	if done, all := planSteps(p); all > 0 {
		return fmt.Sprintf("%d of %d steps", done, all)
	}
	return ""
}

func planText(p *core.PlanInfo) string {
	if p == nil {
		return "This chat has no plan."
	}
	marks := map[string]string{"done": "✓", "active": "▸", "blocked": "!", "dropped": "–"}
	out := []string{p.Objective}
	for _, i := range p.Items {
		m := marks[i.Status]
		if m == "" {
			m = "·"
		}
		l := m + " " + i.Text
		if i.Evidence != "" {
			l += " (" + i.Evidence + ")"
		}
		out = append(out, l)
	}
	if c := planCount(p); c != "" {
		out = append(out, c)
	}
	if p.Blocker != "" {
		out = append(out, "Blocked: "+p.Blocker)
	}
	return strings.Join(out, "\n")
}

func (t *ui) blocker() string {
	if t.plan != nil && t.plan.Blocker != "" {
		return t.plan.Blocker
	}
	return "It needs something from you."
}

func (t *ui) liveProcs() int {
	n := 0
	for _, p := range t.procs {
		if p.State == "running" {
			n++
		}
	}
	return n
}

// workLine is the one line above the input. It is empty when nothing is in hand.
func (t *ui) workLine(w int) string {
	right := ""
	if n := t.liveProcs(); n > 0 {
		right = green + "●" + reset + muted + fmt.Sprintf(" %d running  /ps", n) + reset
	}
	left := ""
	paused := t.state == core.StatePaused
	if p := t.plan; p != nil && (t.running() || paused) {
		step := p.Objective
		if i := slices.IndexFunc(p.Items, func(i core.PlanItem) bool { return i.Status == "active" }); i >= 0 {
			step = p.Items[i].Text
		}
		share := 0.0
		if b := p.Batch; b != nil && b.Total > 0 {
			share = float64(b.Done+b.Failed+b.Skipped) / float64(b.Total)
		} else if done, all := planSteps(p); all > 0 {
			share = float64(done) / float64(all)
		}
		const cells = 8
		full := min(cells, int(share*cells+0.5))
		c := accent
		if paused {
			c, step = gold, "Paused · "+step
		}
		if n := planCount(p); n != "" {
			left = c + strings.Repeat("━", full) + muted + strings.Repeat("─", cells-full) + reset + " " + ink + n + reset + "  "
		}
		if room := w - visLen(left) - visLen(right) - 2; room > 8 {
			left += muted + trunc(step, room) + reset
		}
	} else if paused {
		left = gold + "Paused" + reset + muted + "  enter goes on" + reset
	}
	if visLen(left)+visLen(right) >= w {
		right = ""
	}
	if visLen(left) > w {
		left = muted + trunc(planCount(t.plan), w) + reset
	}
	return left + strings.Repeat(" ", max(0, w-visLen(left)-visLen(right))) + right
}

// resume goes on with paused work.
func (t *ui) resume() {
	id := t.cur
	r, ok := t.c.(core.Resumer)
	t.say("Going on…")
	go func() {
		var err error
		if ok {
			err = r.Resume(t.ctx, id)
		} else {
			err = t.c.Prompt(t.ctx, id, "Continue.") // any message goes on with paused work
		}
		if err != nil {
			t.later(func() { t.say(err.Error()) })
		}
	}()
}

func (t *ui) later(f func()) {
	select {
	case t.do <- f:
	case <-t.ctx.Done():
	}
}

// ---------- processes ----------

type procView struct {
	list []core.ProcessInfo
	sel  int
	open string // the process whose output is shown
	text string
	err  string
}

func (t *ui) openProcs() {
	keeper, ok := t.c.(core.ProcessKeeper)
	if !ok || t.cur == "" {
		t.say("Open a conversation on a supported runner first.")
		return
	}
	v := &procView{}
	t.view, t.scroll = v, 0
	id := t.cur
	go func() {
		list, err := keeper.Processes(t.ctx, id)
		t.later(func() {
			if t.view != v {
				return
			}
			v.list = list
			if err != nil {
				v.err = err.Error()
			} else if len(list) == 0 {
				v.err = "No commands run in the background of this chat."
			}
			for _, p := range list {
				t.procs[p.ID] = p
			}
		})
	}()
}

func (t *ui) viewKey(k key) {
	v := t.view
	switch k.kind {
	case kEsc, kCtrlC:
		if v.open != "" {
			v.open, v.text, t.scroll = "", "", 0
		} else {
			t.view = nil
		}
		return
	case kUp, kWheelUp:
		if v.open != "" {
			t.scroll += 3
		} else {
			v.sel = max(0, v.sel-1)
		}
	case kDown, kWheelDown:
		if v.open != "" {
			t.scroll = max(0, t.scroll-3)
		} else {
			v.sel = min(max(0, len(v.list)-1), v.sel+1)
		}
	case kPgUp:
		t.scroll += t.h / 2
	case kPgDn:
		t.scroll = max(0, t.scroll-t.h/2)
	}
	if v.sel >= len(v.list) {
		return
	}
	p := v.list[v.sel]
	switch {
	case k.kind == kEnter:
		v.open, v.text = p.ID, ""
		t.readProc(v, p.ID, 0)
	case k.kind == kRune && k.r == 'x' && p.State == "running":
		t.stopProc(v, p.ID)
	}
}

// readProc shows the end of a process's output and follows it while it stays open.
func (t *ui) readProc(v *procView, id string, after int64) {
	keeper, session := t.c.(core.ProcessKeeper), t.cur
	go func() {
		for {
			log, err := keeper.ProcessLog(t.ctx, session, core.ProcessQuery{ID: id, After: after})
			shown := make(chan bool, 1)
			t.later(func() {
				ok := t.view == v && v.open == id && t.cur == session
				if ok && err != nil {
					v.err = err.Error()
				} else if ok {
					v.err = ""
					v.text += log.Text
					if len(v.text) > 200_000 {
						v.text = strings.ToValidUTF8(v.text[len(v.text)-150_000:], "")
					}
					t.sawProc(v, log.Process)
				}
				shown <- ok
			})
			select {
			case ok := <-shown:
				if !ok || err != nil || log.Process.State != "running" && log.Next <= after {
					return
				}
			case <-t.ctx.Done():
				return
			}
			after = max(after, log.Next)
			select {
			case <-time.After(700 * time.Millisecond):
			case <-t.ctx.Done():
				return
			}
		}
	}()
}

func (t *ui) stopProc(v *procView, id string) {
	keeper, session := t.c.(core.ProcessKeeper), t.cur
	t.say("Stopping " + id + "…")
	go func() {
		p, err := keeper.StopProcess(t.ctx, session, id)
		t.later(func() {
			if err != nil {
				t.say(err.Error())
				return
			}
			t.sawProc(v, p)
			t.say("Stopped " + id)
		})
	}()
}

func (t *ui) sawProc(v *procView, p core.ProcessInfo) {
	if p.ID == "" {
		return
	}
	t.procs[p.ID] = p
	if i := slices.IndexFunc(v.list, func(x core.ProcessInfo) bool { return x.ID == p.ID }); i >= 0 {
		v.list[i] = p
	}
}

func procState(p core.ProcessInfo, now time.Time) string {
	switch p.State {
	case "running":
		return "running " + now.Sub(p.Started).Round(time.Second).String()
	case "killed":
		return "stopped"
	case "lost":
		return "lost in a restart"
	}
	if p.ExitCode != nil {
		return fmt.Sprintf("ended, exit %d", *p.ExitCode)
	}
	return "ended"
}

func (t *ui) viewLines(w int) []string {
	v, now := t.view, time.Now()
	if v.open != "" {
		p := t.procs[v.open]
		out := []string{bold + trunc(p.Command, w-46) + reset + muted + "   " + procState(p, now) + " · x stop · esc back" + reset, ""}
		if v.err != "" {
			return append(out, red+v.err+reset)
		}
		if v.text == "" {
			return append(out, muted+"No output yet."+reset)
		}
		for _, l := range strings.Split(strings.TrimRight(v.text, "\n"), "\n") {
			out = append(out, trunc(plain(l), w))
		}
		return out
	}
	out := []string{bold + "Processes" + reset + muted + "   ↑↓ choose · enter output · x stop · esc close" + reset, ""}
	if v.err != "" {
		return append(out, muted+v.err+reset)
	}
	for i, p := range v.list {
		state := muted
		if p.State == "running" {
			state = green
		}
		when := state + procState(p, now) + reset
		line := "  " + trunc(plain(p.Command), w-30)
		if i == v.sel {
			line = accent + "▌" + reset + userBg + " " + bold + trunc(plain(p.Command), w-30) + reset + userBg
		}
		out = append(out, padRight(line, w-24)+when+reset)
	}
	return out
}

// escapes are the terminal codes a command may print: colours, cursor moves, window titles.
var escapes = regexp.MustCompile(`\x1b(?:\[[0-9;:?<=>]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[()][A-Za-z0-9]|.)`)

// plain keeps output from moving the cursor or changing the terminal: no control characters,
// tabs as spaces, and of a line redrawn in place only its last state.
func plain(s string) string {
	s = escapes.ReplaceAllString(s, "")
	s = strings.TrimRight(s, "\r")
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\t", "  "))
}
