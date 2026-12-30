package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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

// followUp is one thing that starts or joins a task: a message of the owner, or a schedule, a
// notice or a message of the engine's own.
type followUp struct {
	pic         *picture
	zone        string
	job         *scheduled
	notice      *Notice
	runner, why string // the engine's message and why, shown quietly
	id, text    string
	queued      bool
}

func (f followUp) fromOwner() bool { return f.job == nil && f.notice == nil && f.runner == "" }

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
	var image string
	if f.pic != nil {
		image = f.pic.url
	}
	digest := admissionDigest([]byte(f.id+"\x00"+f.text), image)
	if prev, ok := s.receipts[f.id]; ok {
		if prev.digest != digest {
			return false, errors.New("follow-up request ID already used for different text")
		}
		if prev.state == EvWaiting {
			return false, errors.New("delivery unconfirmed after interruption. Review this follow-up before sending it again")
		}
		return false, nil
	}
	if err := a.writeEntry(s, entry{Type: entAdmission, Zone: f.zone, RequestID: f.id, Digest: digest, Text: f.text, Queued: f.queued}); err != nil {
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

// The request ID is scoped to this runner and retained with its session.
// Compare the entire request, including project and grants, before returning
// an earlier admission. Never hold the agent mutex during container setup.
func admissionDigest(body []byte, image string) string {
	if image != "" {
		sum := sha256.Sum256([]byte(image))
		body = append(body, 0)
		body = append(body, sum[:]...)
	}
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func startDigest(ctx context.Context, ns NewSession) string {
	if ns.Origin == "" {
		ns.Origin = OriginClient
	}
	b, _ := json.Marshal(ns)
	url, _ := ctx.Value(pictureKey{}).(string)
	return admissionDigest(b, url)
}

func (a *Agent) reserveStart(ctx context.Context, ns NewSession) (*session, func(), error) {
	id := ns.RequestID
	if !validRequest.MatchString(id) {
		return nil, nil, errors.New("invalid session request ID")
	}
	digest := startDigest(ctx, ns)
	for {
		a.mu.Lock()
		if wait := a.starting[id]; wait != nil {
			a.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-wait:
				continue
			}
		}
		for _, s := range a.sessions {
			if s.startID != id {
				continue
			}
			a.mu.Unlock()
			if s.startDigest != digest {
				return nil, nil, errors.New("session request changed, check history before starting again")
			}
			return s, nil, nil
		}
		if a.starting == nil {
			a.starting = make(map[string]chan struct{})
		}
		done := make(chan struct{})
		a.starting[id] = done
		a.mu.Unlock()
		return nil, func() {
			a.mu.Lock()
			delete(a.starting, id)
			close(done)
			a.mu.Unlock()
		}, nil
	}
}
