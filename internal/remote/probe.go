package remote

import (
	"context"
	"strings"

	"github.com/apv022/raygent/internal/core"
)

// ProtoVersion is the remote protocol this build speaks. Bump it when a request changes
// meaning; adding a request does not need it (a host answers "unknown request").
const ProtoVersion = 1

// Info is what a host says about its agent, so a client can pick a runner without trial and
// error: whether it has a model set up and a sandbox, and which request kinds it serves. No
// secrets, paths or session content.
type Info struct {
	CoderShell      string   `json:"coder_shell,omitempty"`
	Node            string   `json:"node"`
	Version         string   `json:"version,omitempty"`
	Proto           int      `json:"proto"`
	ModelConfigured bool     `json:"model_configured"`
	Model           string   `json:"model,omitempty"`
	Sandbox         bool     `json:"sandbox"`
	Caps            []string `json:"caps,omitempty"` // chat, coder, events, workspaces, artifacts
}

// Helloer is implemented by a core that can describe itself to a client.
type Helloer interface {
	Hello(ctx context.Context) Info
}

// baseCaps is what every host of this protocol serves.
var baseCaps = []string{"chat", "coder", "events"}

func helloOf(ctx context.Context, c core.Core) Info {
	if h, ok := c.(Helloer); ok {
		i := h.Hello(ctx)
		i.Proto = ProtoVersion
		if i.Node == "" {
			i.Node = c.Node()
		}
		if len(i.Caps) == 0 {
			i.Caps = baseCaps
		}
		return i
	}
	return Info{Node: c.Node(), Proto: ProtoVersion, Caps: baseCaps}
}

// Hello asks the host to describe its agent. A host from before this request answers "unknown
// request"; it is compatible but says nothing else, so Hello returns what Ping learned.
func (c *Client) Hello(ctx context.Context) (Info, error) {
	var in Info
	err := c.call(ctx, request{M: "hello"}, &in)
	if err != nil && strings.HasPrefix(err.Error(), "unknown request") {
		var node string
		if err = c.call(ctx, request{M: "node"}, &node); err != nil {
			return Info{}, err
		}
		return Info{Node: node, Caps: baseCaps}, nil
	}
	return in, err
}

// Reach is how a runner candidate looks from here.
const (
	StateReady      = "ready"       // answered; Raygent runs there
	StateNoApp      = "no_app"      // its Sol has no Raygent app
	StateNotRunning = "not_running" // installed but stopped
	StateOffline    = "offline"     // the device or its Sol is unreachable
	StateDenied     = "denied"      // Sol refused (no dial scope, or the host refused)
	StateOld        = "old"         // answered, but can't serve what a client needs
)

// State classifies the outcome of reaching a host: err from Hello, and the Info it gave.
func State(in Info, err error) string {
	if err == nil {
		for _, want := range []string{"chat", "events"} {
			found := false
			for _, c := range in.Caps {
				found = found || c == want
			}
			if !found {
				return StateOld
			}
		}
		return StateReady
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "does not accept streams"), strings.Contains(msg, "not installed on"):
		return StateNoApp
	case strings.Contains(msg, "installed on") && strings.Contains(msg, "not running"):
		return StateNotRunning
	case Kind(err) == KindDenied:
		return StateDenied
	}
	return StateOffline
}
