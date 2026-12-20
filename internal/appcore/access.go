package appcore

import (
	"context"
	"errors"
	"fmt"

	"github.com/apv022/raygent/internal/core"
)

// ChatAccess reads the selected runner's Chat access level: this device's agent when it runs
// its own, else the chosen runner over Sol. An unreachable runner is reported, never replaced.
func (h *hotCore) ChatAccess(ctx context.Context) (core.AccessState, error) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	ac, err := h.accessTarget()
	if err != nil {
		return core.AccessState{}, err
	}
	st, err := ac.ChatAccess(ctx)
	h.nameRunner(&st)
	return st, err
}

// SetChatAccess sets the selected runner's Chat access level, on that runner.
func (h *hotCore) SetChatAccess(ctx context.Context, mode string) (core.AccessState, error) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	ac, err := h.accessTarget()
	if err != nil {
		return core.AccessState{}, err
	}
	st, err := ac.SetChatAccess(ctx, mode)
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
		return nil, fmt.Errorf("no runner can run Chat now: %v", why)
	}
	return nil, errors.New("set up a model on the selected runner first; Chat access belongs to the runner")
}

func (h *hotCore) nameRunner(st *core.AccessState) {
	h.mu.RLock()
	on := h.remoteOn
	h.mu.RUnlock()
	if on != "" && on != "none" {
		st.Node = on
	}
}
