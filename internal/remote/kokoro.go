package remote

import (
	"context"

	"github.com/apv022/sol/sdk/go/sol"
)

// There are no caller-controlled URLs, paths, commands or credentials.
const KokoroSetup = "runner-kokoro-install-v1"

type KokoroRequest struct {
	Device string `json:"device"`
	Op     string `json:"op"`
}

type KokoroState struct {
	Device  string `json:"device"`
	Phase   string `json:"phase"`
	Message string `json:"message,omitempty"`
}

type KokoroHost interface {
	ManageKokoro(context.Context, sol.Caller, KokoroRequest) KokoroState
}

func (c *Client) Kokoro(ctx context.Context, q KokoroRequest) (KokoroState, error) {
	var s KokoroState
	err := c.call(ctx, request{M: KokoroSetup, Kokoro: &q}, &s)
	return s, err
}
