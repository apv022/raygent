package tui

import (
	"strings"

	"github.com/apv022/raygent/internal/core"
)

// Where the work runs and how freely, in the status line and by command: /on host, /on podman,
// /access read, /access ask, /access full. Before the first message they choose for the session
// about to start, afterwards for the open one.

func (t *ui) readPlace() {
	ac, ok := t.c.(core.AccessController)
	if !ok {
		return
	}
	go func(id core.SessionID, want core.WorkChoice) {
		st, err := ac.Access(t.ctx, id)
		t.queue(func() {
			if t.cur != id || err != nil {
				return
			}
			if id == "" {
				if want.Location != "" {
					st.Location = want.Location
				}
				if want.Access != "" {
					st.Mode = want.Access
				}
			}
			t.place = core.WorkChoice{Location: st.Location, Access: st.Mode}
		})
	}(t.cur, t.want)
}

func (t *ui) queue(f func()) {
	select {
	case t.do <- f:
	case <-t.ctx.Done():
	}
}

func placeText(c core.WorkChoice) string {
	if c.Location == "" {
		return ""
	}
	return core.LocationLabels[c.Location] + " · " + core.AccessLabels[c.Access]
}

func (t *ui) setPlace(cmd string) {
	f := strings.Fields(cmd)
	arg := ""
	if len(f) > 1 {
		arg = f[1]
	}
	var c core.AccessChange
	var err error
	if f[0] == "/on" {
		c.Location, err = core.ParseLocation(arg)
	} else {
		c.Access, err = core.ParseAccess(arg)
	}
	if err != nil {
		if at := placeText(t.place); at != "" {
			t.say("Now " + at + ". /on host or /on podman, /access read, ask or full")
		} else {
			t.say("/on host or /on podman, /access read, ask or full")
		}
		return
	}
	if t.cur == "" {
		if c.Location != "" {
			t.want.Location = c.Location
		}
		if c.Access != "" {
			t.want.Access = c.Access
		}
		t.readPlace()
		return
	}
	ac, ok := t.c.(core.AccessController)
	if !ok {
		t.say("Update Raygent on " + t.o.Node + " to choose this.")
		return
	}
	go func(id core.SessionID) {
		st, err := ac.Access(t.ctx, id)
		if err == nil {
			c.Revision = st.Revision
			st, err = ac.SetAccess(t.ctx, id, c)
		}
		t.queue(func() {
			if err != nil {
				t.say(err.Error())
			} else if t.cur == id {
				t.place = core.WorkChoice{Location: st.Location, Access: st.Mode}
			}
		})
	}(t.cur)
}
