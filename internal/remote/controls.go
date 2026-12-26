package remote

import (
	"context"
	"strings"

	"github.com/apv022/raygent/internal/core"
)

// The owner's controls over a chat on another of their devices: its background commands, the
// whole output of a step, and continuing paused work.

var (
	_ core.ProcessKeeper = (*Client)(nil)
	_ core.ProcessTyper  = (*Client)(nil)
	_ core.ToolLogger    = (*Client)(nil)
	_ core.Resumer       = (*Client)(nil)
)

// maxControlRead bounds one answer.
const maxControlRead = 256 << 10

// control answers one such request on the host.
func control(ctx context.Context, c core.Core, q request) (any, error) {
	switch q.M {
	case "tool-log":
		if t, ok := c.(core.ToolLogger); ok {
			return t.ToolLog(ctx, q.ID, q.Text, q.After, min(max(q.Max, 1), maxControlRead))
		}
	case "resume":
		if r, ok := c.(core.Resumer); ok {
			return nil, r.Resume(context.WithoutCancel(ctx), q.ID)
		}
	case "process-input":
		if t, ok := c.(core.ProcessTyper); ok && q.Process != nil {
			return nil, t.TypeProcess(ctx, q.ID, q.Process.ID, q.Text)
		}
	default:
		k, ok := c.(core.ProcessKeeper)
		switch {
		case !ok:
		case q.M == "processes":
			return k.Processes(ctx, q.ID)
		case q.Process == nil:
			return nil, core.ErrNoProcess
		case q.M == "process-log":
			return k.ProcessLog(ctx, q.ID, *q.Process)
		default:
			return k.StopProcess(ctx, q.ID, q.Process.ID)
		}
	}
	return nil, core.ErrNoControl
}

func (c *Client) control(ctx context.Context, q request, out any) error {
	err := c.call(ctx, q, out)
	if err != nil && (strings.HasPrefix(err.Error(), "unknown request") || err.Error() == core.ErrNoControl.Error()) {
		return core.ErrNoControl
	}
	return err
}

// Processes implements core.ProcessKeeper.
func (c *Client) Processes(ctx context.Context, id core.SessionID) (out []core.ProcessInfo, err error) {
	return out, c.control(ctx, request{M: "processes", ID: id}, &out)
}

// ProcessLog implements core.ProcessKeeper.
func (c *Client) ProcessLog(ctx context.Context, id core.SessionID, q core.ProcessQuery) (out core.ProcessLog, err error) {
	return out, c.control(ctx, request{M: "process-log", ID: id, Process: &q}, &out)
}

// StopProcess implements core.ProcessKeeper.
func (c *Client) StopProcess(ctx context.Context, id core.SessionID, process string) (out core.ProcessInfo, err error) {
	return out, c.control(ctx, request{M: "process-stop", ID: id, Process: &core.ProcessQuery{ID: process}}, &out)
}

// TypeProcess implements core.ProcessTyper.
func (c *Client) TypeProcess(ctx context.Context, id core.SessionID, process, input string) error {
	return c.control(ctx, request{M: "process-input", ID: id, Process: &core.ProcessQuery{ID: process}, Text: input}, nil)
}

// ToolLog implements core.ToolLogger.
func (c *Client) ToolLog(ctx context.Context, id core.SessionID, call string, after int64, maxBytes int) (out core.LogChunk, err error) {
	return out, c.control(ctx, request{M: "tool-log", ID: id, Text: call, After: after, Max: maxBytes}, &out)
}

// Resume implements core.Resumer. A host from before the control goes on at any message.
func (c *Client) Resume(ctx context.Context, id core.SessionID) error {
	err := c.control(ctx, request{M: "resume", ID: id}, nil)
	if err == core.ErrNoControl {
		return c.Prompt(ctx, id, "Continue.")
	}
	return err
}
