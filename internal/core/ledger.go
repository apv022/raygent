package core

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/learn"
)

// The offer ledger remembers what was suggested in every chat and how the owner took it, so a
// suggestion they declined or passed over does not come back in the next one. Each device
// appends to its own file in the synced memory folder and reads all of them. It holds short
// texts, never what an offer would run, and grants nothing.
type offerLedger struct {
	mu   sync.Mutex
	dir  string
	file string
}

type ledgerLine struct {
	Time    time.Time `json:"t"`
	ID      string    `json:"id"`
	Session SessionID `json:"session"`
	Kind    string    `json:"kind"`
	Topic   string    `json:"topic"`
	Text    string    `json:"text"`
	State   string    `json:"state"`
}

// How long an answer keeps a topic quiet.
const (
	quietDeclined = 180 * 24 * time.Hour
	quietIgnored  = 60 * 24 * time.Hour
	quietAccepted = 14 * 24 * time.Hour
	quietOpen     = offerLife
	ledgerLines   = 600
)

func newOfferLedger(agentDir, node string) *offerLedger {
	dir := filepath.Join(agentDir, "memory")
	name := strings.Trim(regexp.MustCompile(`[^A-Za-z0-9_-]+`).ReplaceAllString(node, "-"), "-")
	return &offerLedger{dir: dir, file: filepath.Join(dir, "offers."+name+".jsonl")}
}

// latest returns the newest state of every offer, oldest first.
func (l *offerLedger) latest() []ledgerLine {
	files, _ := filepath.Glob(filepath.Join(l.dir, "offers.*.jsonl"))
	byID := map[string]ledgerLine{}
	for _, f := range files {
		for _, e := range readLedger(f) {
			if old, ok := byID[e.ID]; ok {
				first := old.Time
				if e.Time.Before(old.Time) {
					e = old
				} else if old.Time.Before(first) {
					first = old.Time
				}
			}
			byID[e.ID] = e
		}
	}
	out := make([]ledgerLine, 0, len(byID))
	for _, e := range byID {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b ledgerLine) int { return a.Time.Compare(b.Time) })
	return out
}

func readLedger(file string) []ledgerLine {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []ledgerLine
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<10)
	for sc.Scan() {
		var e ledgerLine
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" {
			out = append(out, e)
		}
	}
	return out
}

func (l *offerLedger) add(e ledgerLine) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	if own := readLedger(l.file); len(own) >= ledgerLines {
		var b strings.Builder
		for _, e := range own[len(own)-ledgerLines/2:] {
			line, _ := json.Marshal(e)
			b.Write(append(line, '\n'))
		}
		tmp := l.file + ".tmp"
		if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err == nil {
			_ = os.Rename(tmp, l.file)
		}
	}
	f, err := os.OpenFile(l.file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	line, _ := json.Marshal(e)
	_, err = f.Write(append(line, '\n'))
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

// offerWords are the words every suggestion has; a topic is what is left.
var offerWords = regexp.MustCompile(`(?i)\b(remind(er)?s?|tasks?|todos?|lists?|calendar|events?|schedule[ds]?|add|set|up|create|put|note|save|book|call|appointments?|skill|today|tomorrow|tonight|morning|evening|afternoon|week(ly)?|month(ly)?|daily|day|mon|tues|wednes|thurs|fri|satur|sun(day)?|\d+)\b`)

func sameTopic(a, b string) bool {
	x, y := offerWords.ReplaceAllString(a, " "), offerWords.ReplaceAllString(b, " ")
	if len(learn.Terms(x)) == 0 || len(learn.Terms(y)) == 0 {
		return learn.Similar(a, b)
	}
	return learn.Similar(x, y)
}

// refuse says why an offer on topic must not be made now, or "".
func (l *offerLedger) refuse(now time.Time, topic, text string, perDay int) string {
	all := l.latest()
	today, passed := 0, 0
	y, m, d := now.Date()
	for i, e := range all {
		if ey, em, ed := e.Time.In(now.Location()).Date(); ey == y && em == m && ed == d {
			today++
		}
		if i >= len(all)-5 && (e.State == offerDeclined || e.State == offerExpired) {
			passed++
		}
		age := now.Sub(e.Time)
		quiet := map[string]time.Duration{offerDeclined: quietDeclined, offerExpired: quietIgnored, offerAccepted: quietAccepted, offerChanged: quietAccepted, offerOpen: quietOpen}[e.State]
		if age < quiet && (sameTopic(e.Topic, topic) || sameTopic(e.Text, text)) {
			switch e.State {
			case offerDeclined:
				return "the owner already said no to this. Do not bring it up again. If they ask for it themselves, just do it"
			case offerExpired:
				return "this was suggested before and the owner let it pass. Do not repeat it"
			case offerOpen:
				return "this is already waiting for their answer"
			default:
				return "this was already taken care of"
			}
		}
	}
	if passed == 5 {
		perDay = min(perDay, 1) // five in a row went unwanted: hold back
	}
	if today >= perDay {
		return "enough suggestions for today. Finish without one"
	}
	return ""
}
