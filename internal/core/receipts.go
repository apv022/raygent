package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
)

// Request IDs are scoped to a session. A client retains its ID until it
// receives an admission response. Never infer retries from equal text.
type requestKey struct{}

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestKey{}, id)
}
func RequestID(ctx context.Context) string { id, _ := ctx.Value(requestKey{}).(string); return id }

var validRequest = regexp.MustCompile("^[0-9a-f]{32}$")

const entAdmission = "follow_up"
const entReceipt = "follow_up_result"

type followUp struct {
	id, text string
	queued   bool
}
type receipt struct {
	digest string
	state  EventType
}

// admitLocked synchronizes the admission before acknowledging or running it.
// A crash with no completed receipt is ambiguous. Offer review instead of
// automatically repeating a tool call that might already have taken effect.
func (a *Agent) admitLocked(s *session, f followUp) (bool, error) {
	if !validRequest.MatchString(f.id) {
		return false, errors.New("invalid follow-up request ID")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(f.id+"\x00"+f.text)))
	if prev, ok := s.receipts[f.id]; ok {
		if prev.digest != digest {
			return false, errors.New("follow-up request ID already used for different text")
		}
		if prev.state == EvWaiting {
			return false, errors.New("delivery unconfirmed after interruption. Review this follow-up before sending it again")
		}
		return false, nil
	}
	if err := a.writeEntry(s, entry{Type: entAdmission, RequestID: f.id, Digest: digest, Text: f.text, Queued: f.queued}); err != nil {
		return false, err
	}
	if s.receipts == nil {
		s.receipts = make(map[string]receipt)
	}
	s.receipts[f.id] = receipt{digest, EvQueued}
	if f.queued {
		s.emitLocked(Event{Type: EvQueued, RequestID: f.id, Text: a.red.String(f.text)})
	}
	return true, nil
}

func (a *Agent) receiptLocked(s *session, f followUp, typ EventType) {
	if f.id == "" {
		return
	}
	e := entry{Type: entReceipt, RequestID: f.id, Text: f.text, Queued: f.queued, ResultState: typ}
	if err := a.writeEntry(s, e); err != nil {
		typ = EvWaiting
		a.log.Error("follow-up receipt could not be saved", "session", s.info.ID, "err", err)
	}
	prev := s.receipts[f.id]
	prev.state = typ
	s.receipts[f.id] = prev
	if f.queued || typ == EvWaiting {
		s.emitLocked(Event{Type: typ, RequestID: f.id, Text: a.red.String(f.text)})
	}
}
