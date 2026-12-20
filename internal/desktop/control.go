package desktop

import (
	"errors"
	"fmt"
	"time"
)

// Clicking and typing for the person is NOT shipped. This file holds the rules a future
// implementation must pass, as code with tests, so they are not lost:
//
//   - It is a separate capability, off by default, enabled only by an explicit setting AND a
//     fresh RemoteDesktop portal grant for one window, made in the portal's own dialog.
//   - Every action is shown first with the exact app, window and action; the person confirms it.
//   - Cancel stops at once; any change to the target window (closed, resized, different content
//     at the action point, a different stream) stops before acting.
//   - No unattended use: a plan expires, and nothing runs without a confirmation per action.
//
// docs/DESKTOP-ASSISTANT.md lists the exact portal calls (RemoteDesktop + ScreenCast).

// Target identifies the one window the person shared for control.
type Target struct {
	App, Window string // as shown to the person; the portal does not give app ids for windows
	Stream      uint32 // PipeWire node of the ScreenCast stream for that window
	Width       int
	Height      int
	// Fingerprint is a hash of the frame region around the action point at confirmation time.
	Fingerprint uint64
}

// Action is one input event the person confirmed.
type Action struct {
	Kind string // "click" or "type"
	X, Y int    // stream coordinates for click
	Text string // for type
}

// Plan is what the surface shows before acting: target + action + when it expires.
type Plan struct {
	Target  Target
	Action  Action
	Expires time.Time
}

// Describe is the exact sentence shown for confirmation.
func (p Plan) Describe() string {
	switch p.Action.Kind {
	case "click":
		return fmt.Sprintf("Click at (%d, %d) in %q (%s)", p.Action.X, p.Action.Y, p.Target.Window, p.Target.App)
	case "type":
		return fmt.Sprintf("Type %d characters into %q (%s)", len([]rune(p.Action.Text)), p.Target.Window, p.Target.App)
	}
	return "Unknown action"
}

// Errors from the gate.
var (
	ErrControlOff     = errors.New("desktop control is off")
	ErrNoGrant        = errors.New("no window was shared for control in the desktop's dialog")
	ErrNotConfirmed   = errors.New("the action was not confirmed")
	ErrExpired        = errors.New("the confirmation expired")
	ErrTargetChanged  = errors.New("the shared window changed; stopped before acting")
	ErrBadAction      = errors.New("the action is outside the shared window or malformed")
	ErrNotImplemented = errors.New("desktop control is designed but not implemented in this build")
)

// Gate decides whether one confirmed action may run. It holds no portal session itself.
type Gate struct {
	Enabled   bool    // explicit setting, default false
	Granted   *Target // set only from a RemoteDesktop+ScreenCast grant for one window
	cancelled bool
}

// Cancel stops everything until a new grant.
func (g *Gate) Cancel() { g.cancelled = true; g.Granted = nil }

// Check returns nil only if every rule holds for this plan against the window as it is now.
func (g *Gate) Check(p Plan, confirmed bool, now time.Time, current Target) error {
	switch {
	case !g.Enabled:
		return ErrControlOff
	case g.cancelled || g.Granted == nil:
		return ErrNoGrant
	case !confirmed:
		return ErrNotConfirmed
	case p.Expires.IsZero() || !now.Before(p.Expires):
		return ErrExpired
	}
	if p.Target.Stream != g.Granted.Stream || current.Stream != p.Target.Stream ||
		current.Width != p.Target.Width || current.Height != p.Target.Height ||
		current.Fingerprint != p.Target.Fingerprint {
		return ErrTargetChanged
	}
	switch p.Action.Kind {
	case "click":
		if p.Action.X < 0 || p.Action.Y < 0 || p.Action.X >= p.Target.Width || p.Action.Y >= p.Target.Height {
			return ErrBadAction
		}
	case "type":
		if p.Action.Text == "" || len(p.Action.Text) > 500 {
			return ErrBadAction
		}
	default:
		return ErrBadAction
	}
	return nil
}

// Act would send the input through the portal. Not implemented: see the file comment.
func (g *Gate) Act(p Plan, confirmed bool, now time.Time, current Target) error {
	if err := g.Check(p, confirmed, now, current); err != nil {
		return err
	}
	return ErrNotImplemented
}
