package tui

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/core"
)

// Colours: truecolor, chosen to read on dark and light terminals alike.
const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	italic = "\x1b[3m"
	accent = "\x1b[38;2;255;214;10m" // SolarVim sun
	gold   = "\x1b[38;2;255;122;0m"  // orange: waiting on you
	red    = "\x1b[38;2;220;20;60m"  // crimson
	green  = "\x1b[38;2;217;224;74m"
	muted  = "\x1b[38;2;138;122;90m"
	codeBg = "\x1b[48;2;22;22;22m"
)

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Panel backgrounds.
const (
	userBg  = "\x1b[48;2;34;30;22m"
	toolBg  = "\x1b[48;2;22;22;22m"
	inputBg = "\x1b[48;2;34;30;22m"
	gateBg  = "\x1b[48;2;42;26;8m"
	ink     = "\x1b[38;2;255;233;176m"
)

// logo is RAYGENT in half-block letters; RAY in the accent, GENT in ink.
var logo = func() [3]string {
	letters := map[rune][3]string{
		'R': {"█▀▀▄", "█▀▀▄", "▀  ▀"}, 'A': {"▄▀▀▄", "█▀▀█", "▀  ▀"}, 'Y': {"█  █", "▀▄▄▀", " ▀▀ "},
		'G': {"█▀▀▀", "█ ▀█", "▀▀▀▀"}, 'E': {"█▀▀▀", "█▀▀ ", "▀▀▀▀"}, 'N': {"█▄ █", "█ ▀█", "▀  ▀"}, 'T': {"▀██▀", " ██ ", " ▀▀ "},
	}
	var out [3]string
	for i, r := range "RAYGENT" {
		c := ink
		if i < 3 {
			c = accent
		} else {
			c = gold
		}
		for row := 0; row < 3; row++ {
			out[row] += c + letters[r][row] + " " + reset
		}
	}
	return out
}()

// draw paints the whole screen: header, conversation, input panel, status line.
func (t *ui) draw() {
	if len(t.blocks) == 0 && !t.picker && t.view == nil {
		t.drawHome()
		return
	}
	var b strings.Builder
	b.WriteString("\x1b[H")
	w := t.w
	inner := min(w-4, 120)
	left := (w - inner) / 2
	pad := strings.Repeat(" ", left)

	// Header: the session's title, its context and cost.
	title := t.title
	if title == "" {
		title = "New session"
	}
	right := muted
	if t.ctxTok > 0 {
		right += short(t.ctxTok) + " context"
	}
	if t.costKnow && t.cost > 0 {
		right += fmt.Sprintf("  $%.4f", t.cost)
	}
	right += reset
	head := accent + "▌" + reset + " " + bold + trunc(title, inner-visLen(right)-6) + reset
	b.WriteString("\x1b[2K" + pad + head + strings.Repeat(" ", max(1, inner-visLen(head)-visLen(right))) + right + "\r\n")
	b.WriteString("\x1b[2K" + pad + muted + strings.Repeat("─", inner) + reset + "\r\n")

	inLines := wrapInput(t.input, inner-6)
	if len(inLines) > 8 {
		inLines = inLines[len(inLines)-8:]
	}
	boxH := len(inLines) + 2
	bodyH := t.h - 2 - boxH - 2 // header, input panel, gap, status line

	var body []string
	if t.view != nil {
		body = t.viewLines(inner)
	} else if t.picker {
		body = t.pickerLines(inner)
	} else {
		body = t.convLines(inner)
	}
	t.scroll = min(t.scroll, max(0, len(body)-bodyH))
	start := max(0, len(body)-bodyH-t.scroll)
	view := body[start:min(len(body), start+bodyH)]
	for i := 0; i < bodyH; i++ {
		line := ""
		if i < len(view) {
			line = view[i]
		}
		b.WriteString("\x1b[2K" + pad + line + reset + "\r\n")
	}
	b.WriteString("\x1b[2K" + pad + t.workLine(inner) + reset + "\r\n")
	t.drawInput(&b, pad, inner, inLines)
	b.WriteString("\x1b[2K" + pad + t.statusLine(inner) + reset)
	t.placeCursor(&b, 2+bodyH+1, left, inner)
	_, _ = t.out.Write([]byte(b.String()))
}

// drawHome is the empty screen: the logo, the input panel and the keys, centred.
func (t *ui) drawHome() {
	var b strings.Builder
	b.WriteString("\x1b[H")
	inner := min(t.w-4, 76)
	left := (t.w - inner) / 2
	pad := strings.Repeat(" ", left)
	inLines := wrapInput(t.input, inner-6)
	if len(inLines) > 8 {
		inLines = inLines[len(inLines)-8:]
	}
	block := 3 + 2 + len(inLines) + 2 + 2
	top := max(0, (t.h-block)/2-1)
	for i := 0; i < top; i++ {
		b.WriteString("\x1b[2K\r\n")
	}
	logoW := visLen(logo[0])
	lpad := strings.Repeat(" ", max(0, (t.w-logoW)/2))
	for _, l := range logo {
		b.WriteString("\x1b[2K" + lpad + l + "\r\n")
	}
	b.WriteString("\x1b[2K\r\n\x1b[2K\r\n")
	t.drawInput(&b, pad, inner, inLines)
	b.WriteString("\x1b[2K\r\n")
	keys := muted + "enter " + reset + ink + "send" + reset + muted + "   /help " + reset + ink + "commands" + reset + muted + "   ctrl+p " + reset + ink + "sessions" + reset + muted + "   ctrl+c " + reset + ink + "quit" + reset
	b.WriteString("\x1b[2K" + strings.Repeat(" ", max(0, (t.w-visLen(keys))/2)) + keys + "\r\n")
	for i := top + block; i < t.h-1; i++ {
		b.WriteString("\x1b[2K\r\n")
	}
	b.WriteString("\x1b[2K" + strings.Repeat(" ", max(0, (t.w-min(t.w-4, 120))/2)) + t.statusLine(min(t.w-4, 120)) + reset)
	t.placeCursor(&b, top+5, left, inner)
	_, _ = t.out.Write([]byte(b.String()))
}

// drawInput is the input panel: a shaded box with the accent bar down its left side.
func (t *ui) drawInput(b *strings.Builder, pad string, inner int, lines []string) {
	bar := accent
	if t.pending() != nil || t.state == core.StatePaused {
		bar = gold
	} else if t.running() {
		bar = muted
	}
	blank := inputBg + strings.Repeat(" ", inner-1) + reset
	b.WriteString("\x1b[2K" + pad + bar + "▌" + reset + blank + "\r\n")
	for i, l := range lines {
		text := ink + l
		if len(t.input) == 0 && i == 0 {
			text = muted + t.placeholder()
		}
		b.WriteString("\x1b[2K" + pad + bar + "▌" + reset + inputBg + "  " + padRight(text, inner-3) + reset + "\r\n")
	}
	model := muted + "[" + t.o.Node + "] " + t.o.Model + reset + inputBg
	if t.o.Auto {
		model += muted + "  auto" + reset + inputBg
	}
	b.WriteString("\x1b[2K" + pad + bar + "▌" + reset + inputBg + "  " + padRight(model, inner-3) + reset + "\r\n")
}

// placeCursor puts the terminal cursor where the next typed character goes.
func (t *ui) placeCursor(b *strings.Builder, topRow, left, inner int) {
	row, col := cursorPos(t.input, t.cursor, inner-6)
	if n := len(wrapInput(t.input, inner-6)); n > 8 {
		row -= n - 8
	}
	fmt.Fprintf(b, "\x1b[%d;%dH", topRow+2+row, left+4+col)
	if t.picker || t.view != nil || len(t.input) == 0 && t.pending() != nil {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
}

func (t *ui) placeholder() string {
	switch {
	case t.pending() != nil:
		if t.pending().conf.OnceOnly {
			return "Allow?  o once   d deny"
		}
		return "Allow?  o once   t this task   a always   d deny"
	case t.state == core.StatePaused:
		return "Paused. Enter goes on, or write what to change"
	case t.running():
		return "Add to the task, or esc to stop"
	case t.cur == "":
		return "Ask anything… fix the tests, explain this repo"
	}
	return "Reply…"
}

func (t *ui) statusLine(w int) string {
	dir := t.o.WorkDir
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(dir, home) {
		dir = "~" + dir[len(home):]
	}
	if at := placeText(t.place); at != "" {
		dir = strings.TrimSuffix(at+"  "+dir, "  ")
	}
	l := muted + dir + reset
	r := muted + "/models  ctrl+p sessions  ctrl+n new  /help" + reset
	if t.flash != "" {
		r = gold + t.flash + reset
	} else if t.streamStatus != "" {
		r = gold + t.streamStatus + reset
	} else if t.running() {
		r = accent + spinner[t.spin%len(spinner)] + " working" + reset + muted + "   esc stop" + reset
	} else if strings.HasPrefix(string(t.input), "/") {
		r = accent + slashHints(string(t.input)) + reset
	} else if !t.o.Shell && !t.o.Remote {
		r = muted + "no shell  " + reset + r
	}
	gap := w - visLen(l) - visLen(r)
	if gap < 1 {
		return r
	}
	return l + strings.Repeat(" ", gap) + r
}

func (t *ui) pickerLines(w int) []string {
	if t.pickModels {
		return t.modelLines(w)
	}
	out := []string{bold + "Sessions" + reset + muted + "   ↑↓ choose · enter open · esc close" + reset, ""}
	for i, s := range t.pickList {
		title := s.Title
		if title == "" {
			title = "Untitled"
		}
		when := muted + s.Updated.Local().Format("Jan 2 15:04") + reset
		if i == t.pickSel {
			line := accent + "▌" + reset + userBg + " " + bold + trunc(title, w-20) + reset + userBg
			out = append(out, padRight(line, w-14)+when+reset)
			continue
		}
		out = append(out, padRight("  "+trunc(title, w-20), w-14)+when)
	}
	if len(t.pickList) == 0 {
		out = append(out, muted+"No sessions yet."+reset)
	}
	return out
}

func (t *ui) modelLines(w int) []string {
	out := []string{bold + "Models" + reset + muted + "   type to filter · ↑↓ choose · enter switch · esc close" + reset,
		accent + "› " + reset + ink + string(t.filter) + reset + muted + "▏" + reset, ""}
	if t.modelList == nil {
		return append(out, muted+"Fetching the list from your endpoint…"+reset)
	}
	vis := t.visibleModels()
	if len(vis) == 0 {
		return append(out, muted+"No match. Enter uses \""+string(t.filter)+"\" as typed."+reset)
	}
	// Keep the selection in view.
	first := max(0, t.pickSel-(t.h-14))
	for i := first; i < len(vis) && i < first+max(5, t.h-12); i++ {
		m := vis[i]
		cur := ""
		if m == t.o.Model {
			cur = muted + "  current" + reset
		}
		if i == t.pickSel {
			out = append(out, accent+"▌"+reset+userBg+" "+bold+ink+padRight(trunc(m, w-14)+reset+userBg+cur, w-3)+reset)
			continue
		}
		out = append(out, "  "+trunc(m, w-14)+cur)
	}
	return out
}

// panel is one line of a shaded panel the full width of the column.
func panel(bg, bar, text string, w int) string {
	return bar + "▌" + reset + bg + " " + padRight(text+reset+bg, w-2) + reset
}

func (t *ui) convLines(w int) []string {
	var out []string
	add := func(ls ...string) { out = append(out, ls...) }
	for i, b := range t.blocks {
		switch b.kind {
		case bUser:
			if i > 0 {
				add("")
			}
			add(panel(userBg, accent, "", w))
			for _, l := range wrap(b.text, w-4) {
				add(panel(userBg, accent, ink+l, w))
			}
			add(panel(userBg, accent, "", w), "")
		case bText:
			add(markdownLines(b.text, w)...)
			add("")
		case bThink:
			ls := wrap(strings.TrimSpace(b.text), w-12)
			if len(ls) > 3 {
				ls = append(ls[:3], "…")
			}
			for j, l := range ls {
				label := "          "
				if j == 0 {
					label = "Thinking  "
				}
				add(muted + label + italic + l + reset)
			}
			add("")
		case bTool:
			add(t.toolLines(b, w)...)
			add("")
		case bConfirm:
			if b.status == "answered" {
				add(muted+"  "+b.conf.Call.Tool+" · "+b.text+reset, "")
				continue
			}
			if !b.conf.Later && t.state != core.StateConfirming {
				add(muted+"  "+b.conf.Call.Tool+" · not answered"+reset, "")
				continue
			}
			ask := "Allow this?"
			if b.conf.Later {
				ask = "Skipped while you were away. Do it now?"
			}
			add(panel(gateBg, gold, bold+ask+reset, w))
			for _, l := range wrap(b.conf.Call.Tool+" "+argSummary(b.conf.Call.Arguments, 300), w-4) {
				add(panel(gateBg, gold, ink+l, w))
			}
			if b.conf.Location != "" {
				add(panel(gateBg, gold, muted+"runs in "+core.LocationLabels[b.conf.Location]+" on "+b.conf.Node, w))
			}
			if b.conf.Reason != "" {
				add(panel(gateBg, gold, muted+b.conf.Reason, w))
			}
			key := func(k, text string) string { return bold + k + reset + gateBg + " " + text + "   " }
			keys := key("o", "once")
			if !b.conf.OnceOnly {
				keys += key("t", "this task") + key("a", "always")
				if b.conf.Match != "" {
					for _, l := range wrap("This task and always cover "+b.conf.Match, w-4) {
						add(panel(gateBg, gold, muted+l, w))
					}
				}
			}
			add(panel(gateBg, gold, keys+key("d", "deny"), w), "")
		case bNotice:
			c := muted
			switch b.tone {
			case "err":
				c = red
			case "warn":
				c = gold
			}
			for _, l := range wrap(b.text, w-2) {
				add(c + l + reset)
			}
			add("")
		case bUsage:
			add(muted+b.text+reset, "")
		}
	}
	return out
}

var toolNames = map[string]string{"shell": "Shell", "read": "Read", "list": "List", "write": "Write", "edit": "Edit", "fetch": "Fetch", "sol": "Sol", "delegate": "Delegate", "process": "Process", "search": "Search", "patch": "Patch"}

func (t *ui) toolLines(b *block, w int) []string {
	icon := accent + spinner[t.spin%len(spinner)] + reset + toolBg
	bar := muted
	switch b.status {
	case "ok":
		icon = green + "✓" + reset + toolBg
	case "error":
		icon, bar = red+"✗"+reset+toolBg, red
	case "denied":
		icon, bar = red+"⊘"+reset+toolBg, red
	}
	name := toolNames[b.call.Tool]
	if name == "" {
		name = b.call.Tool
	}
	arg := argSummary(b.call.Arguments, w)
	if b.call.Tool == "shell" {
		arg = "$ " + arg
	}
	end := ""
	if b.result != nil {
		end = muted + ms(b.result.Millis) + reset + toolBg
	} else if d := time.Since(b.since); b.status == "running" && !b.since.IsZero() && d >= time.Second {
		end = muted + d.Round(time.Second).String() + reset + toolBg
	}
	headText := icon + " " + bold + ink + name + reset + toolBg + "  " + muted + trunc(arg, w-len(name)-16) + reset + toolBg
	head := headText + strings.Repeat(" ", max(1, w-3-visLen(headText)-visLen(end))) + end
	out := []string{panel(toolBg, bar, head, w)}
	if b.status == "denied" && b.reason != "" {
		out = append(out, panel(toolBg, bar, red+trunc(b.reason, w-6), w))
	}
	if b.result != nil && strings.TrimSpace(b.result.Output) != "" {
		ls := strings.Split(strings.TrimRight(b.result.Output, "\n"), "\n")
		show := ls
		if len(ls) > 8 {
			show = append(append([]string{}, ls[:5]...), ls[len(ls)-2:]...)
		}
		for i, l := range show {
			if len(ls) > 8 && i == 5 {
				out = append(out, panel(toolBg, bar, muted+fmt.Sprintf("  … %d more lines", len(ls)-7), w))
			}
			out = append(out, panel(toolBg, bar, muted+"  "+trunc(plain(l), w-8), w))
		}
	}
	if b.result == nil && strings.TrimSpace(b.text) != "" { // still running: the newest lines
		ls := strings.Split(strings.TrimRight(b.text, "\n"), "\n")
		for _, l := range ls[max(0, len(ls)-3):] {
			out = append(out, panel(toolBg, bar, muted+"  "+trunc(plain(l), w-8), w))
		}
	}
	return out
}

// markdownLines renders the little markdown models write: fenced code shaded, the rest wrapped.
func markdownLines(s string, w int) []string {
	var out []string
	inCode := false
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			out = append(out, codeBg+" "+padRight(trunc(strings.ReplaceAll(l, "\t", "    "), w-2), w-1)+reset)
			continue
		}
		heading := strings.HasPrefix(l, "#")
		l = strings.TrimLeft(l, "# ")
		l = strings.ReplaceAll(l, "**", "")
		for _, wl := range wrap(l, w) {
			if heading {
				wl = bold + wl + reset
			}
			out = append(out, wl)
		}
	}
	return out
}

// ---------- text helpers ----------

// argSummary turns JSON tool arguments into the part worth reading.
func argSummary(args string, n int) string {
	s := strings.TrimSpace(args)
	for _, k := range []string{`"command":`, `"path":`, `"url":`, `"args":`, `"prompt":`, `"pattern":`, `"input":`, `"action":`} {
		if i := strings.Index(s, k); i >= 0 {
			v := strings.TrimSpace(s[i+len(k):])
			if strings.HasPrefix(v, `"`) {
				v = v[1:]
				if j := strings.Index(v, `"`); j >= 0 {
					for j > 0 && v[j-1] == '\\' {
						if k := strings.Index(v[j+1:], `"`); k >= 0 {
							j += k + 1
						} else {
							break
						}
					}
					v = v[:j]
				}
				return trunc(strings.ReplaceAll(strings.ReplaceAll(v, `\n`, " ⏎ "), `\"`, `"`), n)
			}
		}
	}
	return trunc(s, n)
}

func wrap(s string, w int) []string {
	if w < 8 {
		w = 8
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		line := ""
		for _, word := range strings.Fields(para) {
			for utf8.RuneCountInString(word) > w {
				if line != "" {
					out = append(out, line)
					line = ""
				}
				rs := []rune(word)
				out = append(out, string(rs[:w]))
				word = string(rs[w:])
			}
			switch {
			case line == "":
				line = word
			case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= w:
				line += " " + word
			default:
				out = append(out, line)
				line = word
			}
		}
		out = append(out, line)
	}
	return out
}

// wrapInput wraps the input at w columns by characters, keeping newlines.
func wrapInput(rs []rune, w int) []string {
	out := []string{""}
	col := 0
	for _, r := range rs {
		if r == '\n' {
			out = append(out, "")
			col = 0
			continue
		}
		if col == w {
			out = append(out, "")
			col = 0
		}
		out[len(out)-1] += string(r)
		col++
	}
	return out
}

func cursorPos(rs []rune, cur, w int) (row, col int) {
	for _, r := range rs[:cur] {
		if r == '\n' {
			row, col = row+1, 0
			continue
		}
		if col == w {
			row, col = row+1, 0
		}
		col++
	}
	if col == w {
		row, col = row+1, 0
	}
	return row, col
}

// visLen is the printed width of s: runes, not counting escape sequences.
func visLen(s string) int {
	n, esc := 0, false
	for _, r := range s {
		switch {
		case esc:
			if r >= 0x40 && r <= 0x7e && r != '[' {
				esc = false
			}
		case r == 0x1b:
			esc = true
		default:
			n++
		}
	}
	return n
}

func padRight(s string, w int) string {
	if n := visLen(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

func trunc(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if n < 2 {
		n = 2
	}
	if rs := []rune(s); len(rs) > n {
		return string(rs[:n-1]) + "…"
	}
	return s
}

func short(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func ms(n int64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fs", float64(n)/1000)
	}
	return fmt.Sprintf("%dms", n)
}

func slashHints(prefix string) string {
	var found []string
	for _, cmd := range strings.Fields("/new /resume /status /plan /ps /continue /memory /model /models /compress /skill /help /quit") {
		if strings.HasPrefix(cmd, prefix) {
			found = append(found, cmd)
		}
	}
	return strings.Join(found, "  ")
}
