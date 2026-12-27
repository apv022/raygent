package appcore

import (
	"context"
	"errors"
	"fmt"

	"github.com/apv022/raygent/internal/core"
)

// Access reads where a session of the selected runner works and how freely, or with an empty id
// what new work there starts with. An unreachable runner is reported, never replaced.
func (h *hotCore) Access(ctx context.Context, id core.SessionID) (core.AccessState, error) {
	h.settingsMu.Lock()
	ac, err := h.accessTarget()
	h.settingsMu.Unlock() // a move may take minutes, and other settings go on
	if err != nil {
		return core.AccessState{}, err
	}
	st, err := ac.Access(ctx, id)
	h.nameRunner(&st)
	return st, err
}

// SetAccess changes it, on that runner.
func (h *hotCore) SetAccess(ctx context.Context, id core.SessionID, c core.AccessChange) (core.AccessState, error) {
	h.settingsMu.Lock()
	ac, err := h.accessTarget()
	h.settingsMu.Unlock() // a move may take minutes, and other settings go on
	if err != nil {
		return core.AccessState{}, err
	}
	st, err := ac.SetAccess(ctx, id, c)
	h.nameRunner(&st)
	return st, err
}

func (h *hotCore) accessTarget() (core.AccessController, error) {
	h.mu.RLock()
	c, built, why, on := h.c, h.built, h.err, h.remoteOn
	h.mu.RUnlock()
	if ac, ok := c.(core.AccessController); ok && (built != nil || on != "") {
		return ac, nil
	}
	if why != nil {
		return nil, fmt.Errorf("nothing can run here now: %v", why)
	}
	return nil, errors.New("set up a model on the selected device first; access belongs to the device that does the work")
}

func (h *hotCore) nameRunner(st *core.AccessState) {
	h.mu.RLock()
	on := h.remoteOn
	h.mu.RUnlock()
	if on != "" && on != "none" {
		st.Node = on
	}
}
