package tui

import (
	"context"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// A generation fences all queued messages when the user changes or reopens
// a conversation. Only the terminal's event loop mutates display state.
type streamUpdate struct {
	gen    uint64
	id     core.SessionID
	info   *core.SessionInfo
	reset  bool
	event  *core.Event
	status string
}

// followSession mirrors the web client's resumed subscription. It reconnects
// only to the same core and session, never resends a prompt, and discards a
// previous numbering space after a runner restart. Old runners without an
// epoch get a complete replay rather than assuming old sequence numbers.
func followSession(ctx context.Context, c core.Core, id core.SessionID, gen uint64, out chan<- streamUpdate, interval time.Duration) {
	send := func(u streamUpdate) bool {
		u.gen, u.id = gen, id
		select {
		case out <- u:
			return true
		case <-ctx.Done():
			return false
		}
	}
	var after int64
	var epoch string
	known := false
	delay := interval
	for ctx.Err() == nil {
		info, err := c.Session(ctx, id)
		if err == nil {
			reset := !known || epoch == "" || info.StreamEpoch != epoch
			cursor := after
			if reset {
				cursor = 0
			}
			stream, cancel := context.WithCancel(ctx)
			ch, err := c.Events(stream, id, cursor)
			if err == nil {
				after, epoch, known = cursor, info.StreamEpoch, true
				if !send(streamUpdate{info: &info, reset: reset}) {
					cancel()
					return
				}
			events:
				for {
					select {
					case <-ctx.Done():
						cancel()
						return
					case e, ok := <-ch:
						if !ok {
							break events
						}
						if e.Session != id || e.Seq > after+1 {
							break events
						} // retry from the last good cursor
						if e.Seq <= after {
							continue
						}
						if !send(streamUpdate{event: &e}) {
							cancel()
							return
						}
						after = e.Seq
						delay = interval
					}
				}
			}
			cancel()
		}
		if !send(streamUpdate{status: "Runner disconnected · reconnecting…"}) {
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, 8*time.Second)
	}
}
