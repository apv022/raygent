package sollink

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// Sol hands an approved action's output over once, to whoever lists the Inbox next. So one
// goroutine per Link lists it for everybody, keeps what it was handed, and gives each caller
// the result of its own approval.

// PendingError says an approval is still open. The call was filed and must not be sent again:
// Collect(ID) picks its result up later.
type PendingError struct {
	ID string
	// Title is what the owner sees in the Sol Inbox.
	Title string
}

func (e *PendingError) Error() string {
	return fmt.Sprintf("still waiting for the owner's approval in the Sol Inbox (%s). It is filed; do not send it again. Collect it later with sol_do {\"request\":%q}", e.ID, e.ID)
}

const (
	keepOutcomes = 30 * time.Minute
	missingPolls = 5 // an approval absent from this many good listings is gone
)

type outcome struct {
	out  json.RawMessage
	err  error
	when time.Time
}

type inbox struct {
	mu      sync.Mutex
	waiting map[string]map[chan struct{}]bool
	missing map[string]int
	done    map[string]outcome
	running bool
}

// await waits up to wait for the owner's answer to approval id and returns that call's result.
func (l *Link) await(ctx context.Context, id string, wait time.Duration) (json.RawMessage, error) {
	in := &l.inbox
	ch := make(chan struct{}, 1)
	in.mu.Lock()
	if in.waiting == nil {
		in.waiting, in.missing, in.done = map[string]map[chan struct{}]bool{}, map[string]int{}, map[string]outcome{}
	}
	if o, ok := in.done[id]; ok {
		in.mu.Unlock()
		return o.out, o.err
	}
	if in.waiting[id] == nil {
		in.waiting[id] = map[chan struct{}]bool{}
	}
	in.waiting[id][ch] = true
	if !in.running {
		in.running = true
		go l.watchInbox()
	}
	in.mu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	var err error
	select {
	case <-ch:
	case <-ctx.Done():
		err = ctx.Err()
	case <-t.C:
		err = &PendingError{ID: id}
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	delete(in.waiting[id], ch)
	if len(in.waiting[id]) == 0 {
		delete(in.waiting, id)
		delete(in.missing, id)
	}
	if o, ok := in.done[id]; ok { // also when both happened at once
		return o.out, o.err
	}
	return nil, err
}

// Collect returns the result of an approval filed earlier, waiting up to wait for the answer.
func (l *Link) Collect(ctx context.Context, id string, wait time.Duration) (json.RawMessage, error) {
	return l.await(ctx, id, wait)
}

// watchInbox is the one reader of the Inbox. It runs while somebody waits.
func (l *Link) watchInbox() {
	in := &l.inbox
	delay := 250 * time.Millisecond
	for {
		time.Sleep(delay)
		delay = min(delay*3/2, 2*time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		items, err := l.api.Inbox(ctx)
		cancel()
		in.mu.Lock()
		now := time.Now()
		if err == nil {
			seen := map[string]bool{}
			for _, it := range items {
				seen[it.ID] = true
				if o, ok := settled(it); ok {
					if _, had := in.done[it.ID]; !had {
						o.when = now
						in.done[it.ID] = o
					}
				}
			}
			for id := range in.waiting {
				if seen[id] {
					in.missing[id] = 0
				} else if in.missing[id]++; in.missing[id] >= missingPolls {
					in.done[id] = outcome{err: fmt.Errorf("the approval %s is no longer in the Sol Inbox, so its result is unknown. Check whether the change happened before trying again", id), when: now}
				}
			}
		}
		for id, chans := range in.waiting {
			if _, ok := in.done[id]; ok {
				for ch := range chans {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
				delete(in.waiting, id)
			}
		}
		for id, o := range in.done {
			if now.Sub(o.when) > keepOutcomes {
				delete(in.done, id)
			}
		}
		if len(in.waiting) == 0 {
			in.running = false
			in.mu.Unlock()
			return
		}
		in.mu.Unlock()
	}
}

// settled is an Inbox item's final outcome, when it has one.
func settled(it sol.InboxItem) (outcome, bool) {
	if it.Kind != "approval" {
		return outcome{}, false
	}
	switch it.Answer {
	case "":
		return outcome{}, false
	case "approved":
		if it.Error != nil {
			return outcome{err: it.Error}, true
		}
		return outcome{out: it.Result}, it.Outcome != ""
	case "denied":
		return outcome{err: ErrDenied}, true
	}
	return outcome{err: sol.Errorf("forbidden", "the approval "+it.Answer+" before the owner answered; nothing was run")}, true
}
