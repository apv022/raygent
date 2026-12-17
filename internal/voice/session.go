package voice

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
)

// ErrSessionDenied does not distinguish missing sessions from a wrong owner.
var ErrSessionDenied = errors.New("voice session unavailable")

// SessionID is a process-local call generation, not an authorization grant.
type SessionID [16]byte

// Call is the state a UI may observe without acquiring control of audio.
type Call struct {
	ID     SessionID
	Runner string
}

// Sessions owns one call per core, independently of attached UI renderers.
// Callers must supply the authenticated principal and approved runner from
// the existing backend authorization path, never from an untrusted payload.
type Sessions struct {
	mu      sync.Mutex
	owner   string
	call    Call
	ctx     context.Context
	cancel  context.CancelFunc
	claimed bool
}

// Start admits one explicitly initiated call. A disconnected or stopped call
// never restarts from a UI attach or a replay of its old generation.
func (s *Sessions) Start(owner, runner string, consent bool) (Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !consent || owner == "" || runner == "" || s.cancel != nil {
		return Call{}, ErrSessionDenied
	}
	var id SessionID
	if _, err := rand.Read(id[:]); err != nil {
		return Call{}, err
	}
	s.owner = owner
	s.call = Call{ID: id, Runner: runner}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s.call, nil
}

// Observe attaches no audio and does not renew or create a call.
func (s *Sessions) Observe(owner string) (Call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel == nil || s.owner != owner {
		return Call{}, ErrSessionDenied
	}
	return s.call, nil
}

// claim returns a lifetime for the exact active call and selected runner.
// The audio transport must stop on cancellation and must not retain UI tokens.
func (s *Sessions) claim(owner string, call Call) (context.Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel == nil || s.owner != owner || s.call != call || s.claimed {
		return nil, ErrSessionDenied
	}
	s.claimed = true
	return s.ctx, nil
}

// Run gives the audio transport exclusive control until it returns. UI loss
// does not affect Run, but transport loss invalidates the generation.
func (s *Sessions) Run(owner string, call Call, stream func(context.Context) error) error {
	if stream == nil {
		return ErrSessionDenied
	}
	ctx, err := s.claim(owner, call)
	if err != nil {
		return err
	}
	defer s.Stop(owner, call.ID)
	return stream(ctx)
}

// Stop cancels the exact current call. A stale Stop never cancels a later call.
func (s *Sessions) Stop(owner string, id SessionID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel == nil || s.owner != owner || s.call.ID != id {
		return false
	}
	s.cancel()
	s.claimed = false
	s.owner, s.call, s.ctx, s.cancel = "", Call{}, nil, nil
	return true
}
