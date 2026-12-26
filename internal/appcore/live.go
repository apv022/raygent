package appcore

import (
	"context"
	"errors"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/sol/sdk/go/sol"
)

// CreateLive binds the paid offer to the selection shown at confirmation.
// A remote choice must never spend a different device's credits.
func (h *hotCore) CreateLive(ctx context.Context, device, offer string) (string, error) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	st := cli.LoadSettings(h.paths)
	h.mu.RLock()
	active := ""
	if h.remoteOn != "" {
		if _, ok := h.c.(*remote.Client); !ok {
			h.mu.RUnlock()
			return "", errors.New("Selected Live runner is offline.")
		}
		active = h.liveDevice
	}
	h.mu.RUnlock()
	if device != st.Host || device != active || (device == "" && clientOnly()) {
		return "", errors.New("Runner changed or unavailable. Check the selected runner before calling.")
	}
	if device == "" {
		return h.localLive(ctx, offer)
	}
	answer, ok := remote.ExchangeLive(ctx, h.modelDial(ctx, device), device, offer)
	if !ok {
		return "", errors.New("Live setup unconfirmed. Check runner version, administrator access, main OpenAI key and credits. No automatic retry.")
	}
	return answer, nil
}

// AcceptLive rechecks the caller after the handshake. Do not forward through
// another device or accept any endpoint or credential from a peer.
func (h *hotCore) AcceptLive(ctx context.Context, caller sol.Caller, id, offer string) (string, bool) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if !h.AllowModelSetup(ctx, caller, id) {
		return "", false
	}
	answer, err := h.localLive(ctx, offer)
	return answer, err == nil
}

func (h *hotCore) localLive(ctx context.Context, offer string) (string, error) {
	if ctx.Err() != nil || !solapp.ValidLiveOffer(offer) || time.Now().Before(h.liveNext) {
		return "", errors.New("Check the audio offer and wait 30 seconds between paid calls.")
	}
	h.liveNext = time.Now().Add(30 * time.Second)
	return cli.CreateLive(ctx, h.paths, offer)
}
