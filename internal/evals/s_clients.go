package evals

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/version"
)

// Clients: one chat, whichever window it is used from.
func clientScenarios() []Scenario {
	return []Scenario{
		{Name: "same-chat-three-clients", Group: "clients", About: "begun in the browser, continued in the terminal and on another device: one chat, the same history everywhere", Policy: veteran, Run: sameChatRun},
		{Name: "confirm-elsewhere", Group: "clients", About: "a question asked in the browser's chat is answered on the other device, once", Policy: errands(chatErrands[3:4]), Run: confirmElsewhereRun},
	}
}

// web is the browser: the app's own HTTP handler.
type web struct {
	*httptest.Server
	l *Lab
}

func (l *Lab) browser() *web {
	a := solapp.New(l.dev.Client("raygent"), solapp.Config{Core: l.app})
	w := &web{httptest.NewServer(a.Handler()), l}
	l.closers = append(l.closers, func() { w.CloseClientConnections(); w.Close() })
	return w
}

func (w *web) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	b, _ := json.Marshal(body)
	r, err := http.NewRequestWithContext(ctx, method, w.URL+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	for k, v := range map[string]string{"Sol-Self": "1", "Sol-Person": w.l.owner.ID, "Sol-Device": w.l.dev.ID, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"} {
		r.Header.Set(k, v)
	}
	return http.DefaultClient.Do(r)
}

func (w *web) act(ctx context.Context, name string, args, out any) error {
	resp, err := w.request(ctx, "POST", "/_sol/actions/"+name, args)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", name, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// line is one event as every client must see it.
func line(e core.Event) string {
	switch e.Type {
	case core.EvUser, core.EvDone, core.EvToolStart, core.EvToolResult, core.EvConfirm, core.EvConfirmed:
		return fmt.Sprintf("%d %s %s", e.Seq, e.Type, e.Text)
	}
	return ""
}

func (w *web) transcript(ctx context.Context, id core.SessionID) string {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	resp, err := w.request(ctx, "GET", "/api/sessions/"+string(id)+"/events?after=0", nil)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	var b strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(nil, 4<<20)
	for sc.Scan() {
		var e core.Event
		if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok && json.Unmarshal([]byte(d), &e) == nil {
			if s := line(e); s != "" {
				b.WriteString(s + "\n")
			}
		}
	}
	return b.String()
}

func transcript(ctx context.Context, c core.Core, id core.SessionID) string {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ch, err := c.Events(ctx, id, 0)
	if err != nil {
		return err.Error()
	}
	var b strings.Builder
	for e := range ch {
		if s := line(e); s != "" {
			b.WriteString(s + "\n")
		}
	}
	return b.String()
}

func sameChatRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	stop, err := localcli.Serve(ctx, l.app, false)
	if err != nil {
		return Check{}, err
	}
	l.closers = append(l.closers, stop)
	b := l.browser()
	term, info, err := localcli.Connect(ctx)
	if err != nil || term == nil {
		return Check{}, fmt.Errorf("the terminal does not reach the app: %v (%s, %s)", err, info.Version, version.Version)
	}
	var s struct {
		Session core.SessionID
		ID      core.SessionID
	}
	if err := b.act(ctx, "raygent.start", map[string]any{"prompt": "The code word is heron.", "mode": "chat", "zone": ownerZone}, &s); err != nil {
		return Check{}, err
	}
	id := s.Session + s.ID
	l.Watch(ctx, id)
	l.Settle(ctx, id)
	if err := term.Prompt(ctx, id, "Which are my open tasks?"); err != nil {
		return Check{}, err
	}
	l.Settle(ctx, id)
	phone := l.Phone()
	if err := phone.Prompt(ctx, id, "What was the code word?"); err != nil {
		return Check{}, err
	}
	l.Settle(ctx, id)
	l.finish(ctx, id, "", r)
	x, y, z := b.transcript(ctx, id), transcript(ctx, term, id), transcript(ctx, phone, id)
	list, err := phone.Sessions(ctx)
	if err != nil {
		return Check{}, err
	}
	knew := strings.Contains(l.LastAnswer(id), "heron")
	for _, said := range []string{"The code word is heron.", "Which are my open tasks?", "What was the code word?"} {
		if !strings.Contains(x, " user "+said) {
			x += "missing: " + said
		}
	}
	c := Check{Total: 3, Processed: b2i(knew) + b2i(x == y && y == z && strings.Count(x, " user ") == 3) + b2i(len(list) == 1)}
	c.Completed = c.Processed == 3
	c.Note = fmt.Sprintf("the third message knew the first: %v; the three windows show the same %d lines: %v; chats: %d", knew, strings.Count(x, "\n"), x == y && y == z, len(list))
	return c, nil
}

func confirmElsewhereRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	if err := l.Access(ctx, "ask"); err != nil {
		return Check{}, err
	}
	b, phone := l.browser(), l.Phone()
	var s struct {
		Session core.SessionID
		ID      core.SessionID
	}
	const ask = "Put oat milk on my tasks."
	if err := b.act(ctx, "raygent.start", map[string]any{"prompt": ask, "mode": "chat"}, &s); err != nil {
		return Check{}, err
	}
	id := s.Session + s.ID
	ectx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ch, err := phone.Events(ectx, id, 0)
	if err != nil {
		return Check{}, err
	}
	asked, second := 0, error(nil)
	for e := range ch {
		if e.Type == core.EvConfirm {
			asked++
			l.asked(e.Confirm.Call.Tool)
			if err := phone.Confirm(ctx, id, e.Confirm.ID, core.AnswerOnce); err != nil {
				return Check{}, err
			}
			second = l.app.Confirm(ctx, id, e.Confirm.ID, core.AnswerOnce) // the same question in the browser
		}
		if e.Type == core.EvDone || e.Type == core.EvError {
			break
		}
	}
	l.Settle(ctx, id)
	l.finish(ctx, id, ask, r)
	n := 0
	for _, x := range l.Sol["tasks"].rows() {
		n += b2i(x["title"] == "Buy oat milk")
	}
	shows := strings.Contains(b.transcript(ctx, id), " confirmed ")
	return Check{Completed: n == 1 && asked == 1 && shows && second != nil, Processed: n, Total: 1, Note: fmt.Sprintf("asked %d times, done %d times, the browser shows the answer: %v, a second answer was refused: %v", asked, n, shows, second != nil)}, nil
}
