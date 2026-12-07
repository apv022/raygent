package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Colours: truecolor, chosen to read on dark and light terminals alike.
const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	italic = "\x1b[3m"
	accent = "\x1b[38;2;112;146;255m" // the beam
	gold   = "\x1b[38;2;245;184;46m"
	red    = "\x1b[38;2;255;99;120m"
	green  = "\x1b[38;2;94;201;140m"
	muted  = "\x1b[38;2;139;151;168m"
	codeBg = "\x1b[48;2;38;46;60m"
)

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// draw paints the whole screen: conversation, input box, status line.
func (t *ui) draw() {
	var b strings.Builder
	b.WriteString("\x1b[H")
	w := t.w
	inner := min(w-4, 110) // a readable column, like a chat
	left := (w - inner) / 2

	inLines := wrapInput(t.input, inner-4)
	if len(inLines) > 8 {
		inLines = inLines[len(inLines)-8:]
	}
	boxH := len(inLines) + 2
	bodyH := t.h - boxH - 2 // status line and a gap

	var body []string
	if t.picker {
		body = t.pickerLines(inner)
	} else {
		body = t.convLines(inner)
	}
	maxScroll := max(0, len(body)-bodyH)
	t.scroll = min(t.scroll, maxScroll)
	start := max(0, len(body)-bodyH-t.scroll)
	view := body[start:min(len(body), start+bodyH)]
	pad := strings.Repeat(" ", left)
	for i := 0; i < bodyH; i++ {
		line := ""
		if top := bodyH - len(view); i >= top {
			line = view[i-top]
		}
		b.WriteString("\x1b[2K" + pad + line + reset + "\r\n")
	}

	// Input box.
	border := muted
	if t.pending() != nil {
		border = gold
	} else if t.running() {
		border = accent
	}
	b.WriteString("\x1b[2K" + pad + border + "╭" + strings.Repeat("─", inner-2) + "╮" + reset + "\r\n")
	for i, l := range inLines {
		prompt := "  "
		if i == 0 {
			prompt = accent + "› " + reset
		}
		text := l
		if len(t.input) == 0 && i == 0 {
			text = muted + t.placeholder() + reset
		}
		b.WriteString("\x1b[2K" + pad + border + "│" + reset + " " + prompt + padRight(text, inner-5) + border + "│" + reset + "\r\n")
	}
	b.WriteString("\x1b[2K" + pad + border + "╰" + strings.Repeat("─", inner-2) + "╯" + reset + "\r\n")
	b.WriteString("\x1b[2K" + pad + t.statusLine(inner) + reset)

	// The cursor, in the input box.
	row, col := cursorPos(t.input, t.cursor, inner-4)
	if lines := len(wrapInput(t.input, inner-4)); lines > 8 {
		row -= lines - 8
	}
	fmt.Fprintf(&b, "\x1b[%d;%dH", bodyH+2+row, left+5+col)
	if t.picker {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
	_, _ = t.out.Write([]byte(b.String()))
}

func (t *ui) placeholder() string {
	switch {
	case t.pending() != nil:
		return "Allow? o once · t this task · a always · d deny"
	case t.running():
		return "Add to the task (esc to stop)"
	case t.cur == "":
		return "What should we work on?  (/help)"
	}
	return "Reply…"
}

func (t *ui) statusLine(w int) string {
	l := accent + bold + "raygent" + reset + muted + "  " + t.o.Model
	if t.ctxTok > 0 {
		l += "  " + short(t.ctxTok) + " ctx"
	}
	if t.costKnow && t.cost > 0 {
		l += fmt.Sprintf("  $%.4f", t.cost)
	}
	if t.o.Auto {
		l += "  auto"
	}
	if !t.o.Shell {
		l += "  no shell"
	}
	l += reset
	r := muted + "esc stop  ctrl+p sessions  ctrl+n new  /help" + reset
	if t.flash != "" {
		r = gold + t.flash + reset
	} else if t.running() {
		r = accent + spinner[t.spin%len(spinner)] + " working" + reset + muted + "   esc to stop" + reset
	}
	gap := w - visLen(l) - visLen(r)
	if gap < 1 {
		return l
	}
	return l + strings.Repeat(" ", gap) + r
}

func (t *ui) pickerLines(w int) []string {
	out := []string{bold + "Sessions" + reset + muted + "   ↑↓ choose · enter open · esc close" + reset, ""}
	for i, s := range t.pickList {
		title := s.Title
		if title == "" {
			title = "Untitled"
		}
		mark := "  "
		style := ""
		if i == t.pickSel {
			mark, style = accent+"› "+reset, bold
		}
		when := s.Updated.Local().Format("Jan 2 15:04")
		line := mark + style + trunc(title, w-20) + reset
		out = append(out, padRight(line, w-14)+muted+when+reset)
	}
	if len(t.pickList) == 0 {
		out = append(out, muted+"No sessions yet."+reset)
	}
	return out
}

func (t *ui) convLines(w int) []string {
	var out []string
	add := func(ls ...string) { out = append(out, ls...) }
	if len(t.blocks) == 0 {
		add("", "", accent+"┃"+reset+bold+" Raygent"+reset, accent+"┃"+reset+muted+" "+t.o.Node+" · "+t.o.Model+reset, "")
		add(muted + "Ask for anything: fix the failing tests, explain this repo, clean up a folder." + reset)
		add(muted + "Type /help for commands." + reset)
		return out
	}
	for _, b := range t.blocks {
		switch b.kind {
		case bUser:
			add("")
			for _, l := range wrap(b.text, w-2) {
				add(accent + "┃ " + reset + l)
			}
			add("")
		case bText:
			add(markdownLines(b.text, w)...)
		case bThink:
			ls := wrap(strings.TrimSpace(b.text), w-2)
			if len(ls) > 3 {
				ls = append(ls[:3], "…")
			}
			for _, l := range ls {
				add(muted + italic + "  " + l + reset)
			}
		case bTool:
			add(t.toolLines(b, w)...)
		case bConfirm:
			if b.status == "answered" {
				add(muted + "  " + b.conf.Call.Tool + " · " + b.text + reset)
				continue
			}
			add("", gold+"┃ "+bold+"Allow this?"+reset)
			for _, l := range wrap(b.conf.Call.Tool+" "+argSummary(b.conf.Call.Arguments, 300), w-4) {
				add(gold + "┃ " + reset + l)
			}
			if b.conf.Reason != "" {
				add(gold + "┃ " + reset + muted + b.conf.Reason + reset)
			}
			add(gold+"┃ "+reset+bold+"o"+reset+" once   "+bold+"t"+reset+" this task   "+bold+"a"+reset+" always   "+bold+"d"+reset+" deny", "")
		case bNotice:
			c := muted
			switch b.tone {
			case "err":
				c = red
			case "warn":
				c = gold
			}
			for _, l := range wrap(b.text, w-2) {
				add(c + "  " + l + reset)
			}
		case bUsage:
			add(muted+"  "+b.text+reset, "")
		}
	}
	if t.running() && t.pending() == nil {
		add(accent + spinner[t.spin%len(spinner)] + reset + muted + " working…" + reset)
	}
	return out
}

func (t *ui) toolLines(b *block, w int) []string {
	icon := accent + spinner[t.spin%len(spinner)] + reset
	switch b.status {
	case "ok":
		icon = green + "✓" + reset
	case "error":
		icon = red + "✗" + reset
	case "denied":
		icon = red + "⊘" + reset
	}
	end := ""
	if b.result != nil {
		end = muted + "  " + ms(b.result.Millis) + reset
	}
	head := fmt.Sprintf("  %s %s%s%s %s%s", icon, bold, b.call.Tool, reset, muted+trunc(argSummary(b.call.Arguments, w), w-len(b.call.Tool)-14)+reset, end)
	out := []string{head}
	if b.status == "denied" && b.reason != "" {
		out = append(out, red+"    "+trunc(b.reason, w-6)+reset)
	}
	if b.result != nil && strings.TrimSpace(b.result.Output) != "" {
		ls := strings.Split(strings.TrimRight(b.result.Output, "\n"), "\n")
		show := ls
		if len(ls) > 6 {
			show = append(append([]string{}, ls[:3]...), ls[len(ls)-2:]...)
		}
		for i, l := range show {
			if len(ls) > 6 && i == 3 {
				out = append(out, muted+"    │ … "+fmt.Sprint(len(ls)-5)+" more lines"+reset)
			}
			out = append(out, muted+"    │ "+trunc(strings.ReplaceAll(l, "\t", "  "), w-8)+reset)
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
	for _, k := range []string{`"command":`, `"path":`, `"url":`, `"args":`, `"prompt":`} {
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
