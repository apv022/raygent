package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/sol/sdk/go/sol"
)

type observedConn struct {
	net.Conn
	deadline chan time.Time
	closed   chan struct{}
}

func (c *observedConn) SetDeadline(t time.Time) error {
	c.deadline <- t
	return c.Conn.SetDeadline(t)
}
func (c *observedConn) Close() error {
	select {
	case c.closed <- struct{}{}:
	default:
	}
	return c.Conn.Close()
}

type waitFixture struct {
	core.Core
	began chan struct{}
	ended chan struct{}
}

func (w waitFixture) Wait(ctx context.Context, _ core.SessionID) (string, error) {
	close(w.began)
	<-ctx.Done()
	close(w.ended)
	return "", ctx.Err()
}

// The Android service gives the whole spoken turn 90 seconds. Observing its
// answer must not impose a second, hidden 30-second cutoff. Cancelling the
// wait must also close the host stream, not cancel the underlying task.
func TestWaitHonorsCallerDeadlineAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	front, back := net.Pipe()
	conn := &observedConn{Conn: front, deadline: make(chan time.Time, 1), closed: make(chan struct{}, 1)}
	host := waitFixture{began: make(chan struct{}), ended: make(chan struct{})}
	go ServeConn(t.Context(), host, back, sol.Caller{Self: true})
	client := NewClient(func(context.Context) (net.Conn, error) { return conn, nil }, "runner")
	result := make(chan error, 1)
	go func() { _, err := client.Wait(ctx, "chat"); result <- err }()
	select {
	case got := <-conn.deadline:
		if !got.Equal(want) {
			t.Fatalf("hidden wait deadline %v vs caller %v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("no deadline")
	}
	select {
	case <-host.began:
	case <-time.After(time.Second):
		t.Fatal("host did not begin waiting")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not release caller")
	}
	select {
	case <-host.ended:
	case <-time.After(time.Second):
		t.Fatal("cancel did not release host observer")
	}
}

func TestClosedOrInvalidEventStreamReleasesConnection(t *testing.T) {
	for _, bad := range []bool{false, true} {
		front, back := net.Pipe()
		conn := &observedConn{Conn: front, deadline: make(chan time.Time, 1), closed: make(chan struct{}, 1)}
		client := NewClient(func(context.Context) (net.Conn, error) { return conn, nil }, "runner")
		go func() {
			defer back.Close()
			line, err := bufio.NewReader(back).ReadBytes('\n')
			if err != nil {
				return
			}
			var r request
			if json.Unmarshal(line, &r) != nil {
				return
			}
			_ = writeLine(back, core.Event{Session: r.ID, Seq: r.After + 1, Type: core.EvText, Text: "ok"})
			if bad {
				_ = writeLine(back, map[string]string{"e": "bad stream"})
				_ = writeLine(back, core.Event{Session: r.ID, Seq: r.After + 3, Type: core.EvDone})
			}
		}()
		// The enclosing session has not been cancelled: an EOF (or protocol
		// error) itself should close both the observer's socket and channel.
		ch, err := client.Events(t.Context(), "chat", 9)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case e := <-ch:
			if e.Seq != 10 {
				t.Fatal(e)
			}
		case <-time.After(time.Second):
			t.Fatal("first event missing")
		}
		select {
		case e, ok := <-ch:
			if ok {
				t.Fatal("gap silently skipped", e)
			}
		case <-time.After(time.Second):
			t.Fatal("channel still open")
		}
		select {
		case <-conn.closed:
		case <-time.After(time.Second):
			t.Fatal("observer connection leaked")
		}
	}
}
