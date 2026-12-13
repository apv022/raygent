package chatgpt

import (
	"context"
	"errors"
	"sync"
	"time"
)

// LoginTimeout bounds one browser sign-in.
const LoginTimeout = 10 * time.Minute

// Flow is the one browser sign-in of a Settings panel: started once, followed by Wait, its
// outcome kept for the panel until the next start.
type Flow struct {
	mu    sync.Mutex
	login *flowLogin
}

type flowLogin struct {
	url  string
	done chan struct{}
	err  error // set before done closes
}

// Start begins a sign-in with a on port (see Begin) and returns the address to open; while one
// runs, it returns that one's address. onDone runs when it ends well, before Wait returns.
func (f *Flow) Start(a *Auth, port int, onDone func()) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.login; l != nil {
		select {
		case <-l.done:
		default:
			return l.url, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), LoginTimeout)
	login, err := a.Begin(ctx, port)
	if err != nil {
		cancel()
		return "", err
	}
	l := &flowLogin{url: login.URL, done: make(chan struct{})}
	f.login = l
	go func() {
		defer cancel()
		_, err := login.Wait(ctx)
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("the sign-in was not finished within 10 minutes; start it again")
		}
		l.err = err
		if err == nil && onDone != nil {
			onDone()
		}
		close(l.done)
	}()
	return l.url, nil
}

// State reports a sign-in in progress (and its address) or how the last one failed.
func (f *Flow) State() (pending bool, url, failed string) {
	f.mu.Lock()
	l := f.login
	f.mu.Unlock()
	if l == nil {
		return false, "", ""
	}
	select {
	case <-l.done:
		if l.err != nil {
			return false, "", l.err.Error()
		}
		return false, "", ""
	default:
		return true, l.url, ""
	}
}

// Wait returns when the sign-in in progress ends, or ctx does.
func (f *Flow) Wait(ctx context.Context) {
	f.mu.Lock()
	l := f.login
	f.mu.Unlock()
	if l == nil {
		return
	}
	select {
	case <-l.done:
	case <-ctx.Done():
	}
}

// Reset forgets the last outcome (after a sign-out).
func (f *Flow) Reset() {
	f.mu.Lock()
	f.login = nil
	f.mu.Unlock()
}
