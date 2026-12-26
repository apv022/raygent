package remote

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
)

type procCore struct {
	core.Core
	stopped string
}

func (p *procCore) Processes(context.Context, core.SessionID) ([]core.ProcessInfo, error) {
	return []core.ProcessInfo{{ID: "p-1", Command: "make", State: "running"}}, nil
}
func (p *procCore) ProcessLog(_ context.Context, _ core.SessionID, q core.ProcessQuery) (core.ProcessLog, error) {
	if q.ID != "p-1" {
		return core.ProcessLog{}, core.ErrNoProcess
	}
	return core.ProcessLog{Text: "from " + q.Grep, Next: q.After + 1}, nil
}
func (p *procCore) StopProcess(_ context.Context, _ core.SessionID, id string) (core.ProcessInfo, error) {
	p.stopped = id
	return core.ProcessInfo{ID: id, State: "killed"}, nil
}

func TestProcessesOfARemoteRunner(t *testing.T) {
	ctx := context.Background()
	host := &procCore{Core: fakecore.New("desktop", fakecore.Options{})}
	c := hostClient(t, host)
	if ps, err := c.Processes(ctx, "s"); err != nil || len(ps) != 1 || ps[0].ID != "p-1" {
		t.Fatal(ps, err)
	}
	if l, err := c.ProcessLog(ctx, "s", core.ProcessQuery{ID: "p-1", Grep: "x", After: 4}); err != nil || l.Text != "from x" || l.Next != 5 {
		t.Fatal(l, err)
	}
	if _, err := c.ProcessLog(ctx, "s", core.ProcessQuery{ID: "p-2"}); !errors.Is(err, core.ErrNoProcess) {
		t.Fatal(err)
	}
	if p, err := c.StopProcess(ctx, "s", "p-1"); err != nil || p.State != "killed" || host.stopped != "p-1" {
		t.Fatal(p, err)
	}
	old := hostClient(t, plainCore{fakecore.New("desktop", fakecore.Options{})})
	if _, err := old.Processes(ctx, "s"); !errors.Is(err, errNoProcesses) {
		t.Fatal(err)
	}
	if _, err := (Unavailable{Name: "desktop", Cause: errors.New("offline")}).Processes(ctx, "s"); err == nil || !strings.Contains(err.Error(), "desktop") {
		t.Fatal(err)
	}
}
