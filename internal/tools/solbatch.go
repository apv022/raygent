package tools

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
)

// A batch of changes keeps a ledger: one file in the runner's private state, a line before and
// after each item. After a crash, a cancel or a lost connection it says which items are done,
// which never ran and which are unknown, so continuing never repeats a finished one.

// Item states.
const (
	itemNew     = ""        // not run yet
	itemStarted = "started" // sent; no answer recorded
	itemOK      = "ok"
	itemFailed  = "failed"  // the app answered with an error: nothing happened
	itemWaiting = "waiting" // filed in the Sol Inbox (Ref is the approval)
	itemUnknown = "unknown" // no answer: it may have happened

	notRun = "transient" // Ref of a failed item that never reached its app: worth running again
)

type batchHead struct {
	Action string            `json:"action"`
	Person string            `json:"person,omitempty"`
	Items  []json.RawMessage `json:"items"`
	Time   time.Time         `json:"time"`
}

type itemLine struct {
	I     int    `json:"i"`
	State string `json:"s"`
	Msg   string `json:"m,omitempty"`
	Ref   string `json:"ref,omitempty"`
	Out   string `json:"out,omitempty"`
}

var batchName = regexp.MustCompile(`^b-[0-9a-f]{12}$`)

// batchID names a batch by what it is, so the same request in the same chat, sent again after
// a crash, finds its own ledger.
func batchID(s *Session, p *solPlan, again bool) string {
	h := sha256.New()
	if s != nil {
		h.Write([]byte(s.ID))
	}
	fmt.Fprintf(h, "\x00%s\x00%s", p.spec.Name, p.person)
	for _, it := range p.items {
		h.Write([]byte{0})
		h.Write(it)
	}
	if again {
		var b [8]byte
		_, _ = rand.Read(b[:])
		h.Write(b[:])
	}
	return "b-" + hex.EncodeToString(h.Sum(nil))[:12]
}

func (c Config) batchDir() string {
	dir := c.StateDir
	if dir == "" {
		dir = c.AgentDir
	}
	return filepath.Join(dir, "sol-batches")
}

type ledger struct {
	id    string
	head  batchHead
	items []itemLine

	mu sync.Mutex
	f  *os.File
}

func readLedger(file, id string) (*ledger, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	first, err := r.ReadBytes('\n')
	if err != nil {
		return nil, errors.New("the batch record is damaged")
	}
	l := &ledger{id: id}
	if err := json.Unmarshal(first, &l.head); err != nil || len(l.head.Items) == 0 {
		return nil, errors.New("the batch record is damaged")
	}
	l.items = make([]itemLine, len(l.head.Items))
	for {
		b, err := r.ReadBytes('\n')
		if err != nil {
			break // a half-written last line was never acknowledged
		}
		var it itemLine
		if json.Unmarshal(b, &it) == nil && it.I >= 0 && it.I < len(l.items) {
			l.items[it.I] = it
		}
	}
	for i := range l.items {
		l.items[i].I = i
		if l.items[i].State == itemStarted {
			l.items[i].State, l.items[i].Msg = itemUnknown, "Raygent stopped before the answer came"
		}
	}
	return l, nil
}

func openLedger(dir, id string, p *solPlan) (*ledger, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	file := filepath.Join(dir, id+".jsonl")
	l, err := readLedger(file, id)
	fresh := errors.Is(err, os.ErrNotExist)
	if fresh {
		l = &ledger{id: id, head: batchHead{Action: p.spec.Name, Person: p.person, Items: p.items, Time: time.Now().UTC()}, items: make([]itemLine, len(p.items))}
		for i := range l.items {
			l.items[i].I = i
		}
	} else if err != nil {
		return nil, err
	}
	if l.f, err = os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err != nil {
		return nil, err
	}
	if fresh {
		b, _ := json.Marshal(l.head)
		if _, err := l.f.Write(append(b, '\n')); err != nil {
			l.f.Close()
			return nil, err
		}
	} else {
		_, _ = l.f.Write([]byte("\n")) // ends a line cut short by a crash
	}
	return l, nil
}

func (l *ledger) set(it itemLine) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, _ := json.Marshal(it)
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		return err
	}
	l.items[it.I] = it
	return nil
}

func (l *ledger) count(states ...string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, it := range l.items {
		if slices.Contains(states, it.State) {
			n++
		}
	}
	return n
}

// busy holds the batches running in this process: two calls never work on one ledger.
var busy sync.Map

// resume continues a batch by its request id, or collects one approved answer.
func (t *solDoTool) resume(s *Session, link SolApps, a doArgs) (*Prepared, error) {
	if a.Action != "" || a.Items != nil {
		return nil, errors.New("request continues earlier work by itself; leave out action, args and items")
	}
	if !batchName.MatchString(a.Request) {
		if !strings.HasPrefix(a.Request, "in-") && !strings.HasPrefix(a.Request, "in") {
			return nil, fmt.Errorf("unknown request %q", a.Request)
		}
		// The call itself was decided when it was filed. This only fetches its answer.
		return (&solPlan{spec: sol.ActionSpec{Name: "(approved call " + a.Request + ")"}, effect: EffectRead}).prepared(func(ctx context.Context) Result {
			Output(ctx)("Waiting for your answer in the Sol Inbox.\n")
			out, err := link.Collect(ctx, a.Request, approvalWait)
			if err != nil {
				return errorf("%s: %v", a.Request, err)
			}
			return Result{Output: a.Request + a.view().render(out, false)}
		}), nil
	}
	l, err := readLedger(filepath.Join(t.cfg.batchDir(), a.Request+".jsonl"), a.Request)
	if err != nil {
		return nil, fmt.Errorf("batch %s cannot be continued: %v", a.Request, err)
	}
	var retry []int
	for _, n := range a.Retry {
		if n < 1 || n > len(l.items) {
			return nil, fmt.Errorf("retry: there is no item %d", n)
		}
		if l.items[n-1].State == itemOK {
			return nil, fmt.Errorf("retry: item %d is done already", n)
		}
		retry = append(retry, n-1)
	}
	p, err := t.plan(s, link, doArgs{Action: l.head.Action, Person: l.head.Person, Items: l.head.Items}, len(l.due(retry)))
	if err != nil {
		return nil, err
	}
	p.items = l.head.Items
	return t.batch(link, p, a.Request, retry), nil
}

func (t *solDoTool) batch(link SolApps, p *solPlan, id string, retry []int) *Prepared {
	return p.prepared(func(ctx context.Context) Result {
		if _, taken := busy.LoadOrStore(id, true); taken {
			return errorf("batch %s is running already in another call; wait for it", id)
		}
		defer busy.Delete(id)
		l, err := openLedger(t.cfg.batchDir(), id, p)
		if err != nil {
			return errorf("the batch record could not be kept (%v), so nothing was run", err)
		}
		defer l.f.Close()
		before := l.count(itemOK)
		if before == len(l.items) {
			return Result{Output: fmt.Sprintf("%s: this chat already did all %d of these (request %s). Nothing was run again. To repeat them on purpose, set again to true.", p.spec.Name, before, id)}
		}
		stop := p.runBatch(ctx, link, l, retry)
		return l.report(p, before, stop)
	})
}

// due are the items to run now: those never run, those whose failure was only that something
// was not available, and those asked for by number. An unknown one runs again only by number.
func (l *ledger) due(retry []int) []int {
	var out []int
	for i, it := range l.items {
		switch {
		case it.State == itemNew, it.State == itemWaiting, it.State == itemFailed && it.Ref == notRun, slices.Contains(retry, i):
			out = append(out, i)
		}
	}
	return out
}

const sameFailures = 5 // this many equal failures in a row, with nothing done, end a batch early

// runBatch runs what is due, in order, and returns why it ended early ("" when it did not).
func (p *solPlan) runBatch(ctx context.Context, link SolApps, l *ledger, retry []int) string {
	due := l.due(retry)
	tell := Output(ctx)
	var last time.Time
	progress := func(force bool) {
		if force || time.Since(last) > 2*time.Second {
			last = time.Now()
			tell(fmt.Sprintf("%s: %d of %d done\n", p.spec.Name, l.count(itemOK), len(l.items)))
		}
	}
	defer progress(true)
	one := func(i int) (stop string) {
		if err := runner.CheckAccess(ctx); err != nil {
			return err.Error()
		}
		it := itemLine{I: i, State: itemStarted}
		var out json.RawMessage
		var err error
		if prev := l.items[i]; prev.State == itemWaiting && prev.Ref != "" {
			it.Ref = prev.Ref
			out, err = link.Collect(ctx, prev.Ref, approvalWait) // filed before: never file it twice
		} else {
			if err := l.set(it); err != nil {
				return "the batch record could not be written: " + err.Error()
			}
			out, err = p.call(ctx, link, l.head.Items[i], func(id string) {
				it.Ref = id
				_ = l.set(itemLine{I: i, State: itemWaiting, Ref: id})
			})
		}
		it.State = itemOK
		var pe *sollink.PendingError
		switch {
		case err == nil:
			it.Ref, it.Out = "", clipBytes(string(out), 2<<10)
			it.Msg = strings.TrimSpace(dateNote(l.head.Items[i], out))
		case errors.As(err, &pe), it.Ref != "" && ctx.Err() != nil:
			it.State, it.Msg = itemWaiting, "waiting for the owner"
		case uncertain(err):
			it.State, it.Msg = itemUnknown, err.Error()
			stop = "Sol gave no final answer: " + err.Error()
			if ctx.Err() != nil {
				stop = "it was stopped"
			}
		default:
			it.State, it.Msg, it.Ref = itemFailed, strings.TrimPrefix(err.Error(), "sol: "), ""
			if errors.Is(err, sol.ErrUnavailable) {
				it.Ref, stop = notRun, "the app is not available: "+it.Msg
			}
		}
		if err := l.set(it); err != nil {
			return "the batch record could not be written: " + err.Error()
		}
		return stop
	}
	if p.route == sollink.RouteInbox { // file them together, so the owner answers in one go
		var wg sync.WaitGroup
		stops := make([]string, len(due))
		for n, i := range due {
			wg.Go(func() { stops[n] = one(i) })
		}
		wg.Wait()
		for _, s := range stops {
			if s != "" {
				return s
			}
		}
		return ""
	}
	same, msg, done := 0, "", 0
	for _, i := range due {
		if ctx.Err() != nil {
			return "it was stopped"
		}
		if stop := one(i); stop != "" {
			return stop
		}
		if it := l.items[i]; it.State == itemFailed {
			if it.Msg == msg {
				same++
			} else {
				same, msg = 1, it.Msg
			}
			if same >= sameFailures && done == 0 {
				return fmt.Sprintf("the first %d all failed the same way", same)
			}
		} else {
			done++
			same = 0
		}
		progress(false)
	}
	return ""
}

func (l *ledger) report(p *solPlan, before int, stop string) Result {
	ok, failed, unknown := l.count(itemOK), l.count(itemFailed), l.count(itemUnknown)
	waiting, left := l.count(itemWaiting), l.count(itemNew, itemStarted)
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d of %d done", p.spec.Name, ok, len(l.items))
	if before > 0 {
		fmt.Fprintf(&b, " (%d of them earlier)", before)
	}
	for _, x := range []struct {
		n    int
		what string
	}{{failed, "failed"}, {unknown, "unknown"}, {waiting, "waiting in the Sol Inbox"}, {left, "not run"}} {
		if x.n > 0 {
			fmt.Fprintf(&b, ", %d %s", x.n, x.what)
		}
	}
	b.WriteString(".")
	if stop != "" {
		b.WriteString(" It ended early because " + stop + ".")
	}
	b.WriteString("\n")
	list := func(state, title string) {
		n := 0
		for i, it := range l.items {
			if it.State != state || state == itemOK && it.Msg == "" {
				continue
			}
			if n == 0 {
				b.WriteString(title + "\n")
			}
			if n++; n > 20 {
				b.WriteString("- and more of these\n")
				return
			}
			fmt.Fprintf(&b, "- item %d %s: %s\n", i+1, clipLine(string(l.head.Items[i]), 120), clipLine(it.Msg, 200))
		}
	}
	list(itemFailed, "Failed, nothing happened for these:")
	list(itemUnknown, "Unknown, check with a read whether they happened before retrying:")
	list(itemOK, "Done, but look at these dates:")
	if ok > before {
		b.WriteString("Answers of the first ones done:\n")
		n := 0
		for _, it := range l.items {
			if it.State == itemOK && n < 3 {
				n++
				b.WriteString(clipLine(it.Out, 300) + "\n")
			}
		}
	}
	if ok < len(l.items) {
		fmt.Fprintf(&b, "Continue what was not run or is waiting with sol_do {\"request\":%q}; run failed or unknown items again with retry and their numbers.", l.id)
	}
	return Result{Output: strings.TrimRight(b.String(), "\n"), IsError: ok < len(l.items)}
}

// runReads runs many reads at once, a few at a time, and shows every answer it can.
func runReads(ctx context.Context, link SolApps, p *solPlan, v view) Result {
	type answer struct {
		out json.RawMessage
		err error
	}
	got := make([]answer, len(p.items))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range p.items {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if err := runner.CheckAccess(ctx); err != nil {
				got[i].err = err
				return
			}
			got[i].out, got[i].err = p.call(ctx, link, p.items[i], func(string) {})
		})
	}
	wg.Wait()
	var b, bad strings.Builder
	ok, shown, cut := 0, 0, false
	for i, g := range got {
		if g.err != nil {
			fmt.Fprintf(&bad, "- item %d %s: %v\n", i+1, clipLine(string(p.items[i]), 120), g.err)
			continue
		}
		ok++
		if i < v.Offset || cut || v.Limit > 0 && shown >= v.Limit {
			continue
		}
		var val any = g.out
		var m map[string]any
		if len(v.Fields) > 0 && json.Unmarshal(g.out, &m) == nil {
			val = pick(m, v.Fields)
		}
		l := fmt.Sprintf("%d: %s\n", i+1, clipBytes(compact(val), 4<<10))
		if b.Len()+len(l) > maxShow {
			cut = true
			fmt.Fprintf(&b, "(more: offset %d)\n", i)
			continue
		}
		b.WriteString(l)
		shown++
	}
	out := fmt.Sprintf("%s: %d of %d answered.\n%s", p.spec.Name, ok, len(got), b.String())
	if bad.Len() > 0 {
		out += "Failed:\n" + clipBytes(bad.String(), 4<<10)
	}
	return Result{Output: strings.TrimRight(out, "\n"), IsError: ok < len(got)}
}
