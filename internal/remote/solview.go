package remote

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/sollink"
)

// SolViewer describes the owner's Sol as a runner sees it (devices, apps, services, what is
// missing and why). It holds no key, token or content.
type SolViewer interface {
	SolView(ctx context.Context) (sollink.Env, error)
}

var errNoSolView = errors.New("the agent on that device can't describe its Sol yet (update Raygent there)")

// SolView asks the runner.
func (c *Client) SolView(ctx context.Context) (out sollink.Env, err error) {
	err = c.call(ctx, request{M: "sol-view"}, &out)
	if err != nil && strings.HasPrefix(err.Error(), "unknown request") {
		err = errNoSolView
	}
	return out, err
}

// SolView says the chosen runner cannot be reached. It never describes this device instead.
func (u Unavailable) SolView(context.Context) (sollink.Env, error) { return sollink.Env{}, u.err() }

// LookAtSol reads this device's Sol now.
func LookAtSol(ctx context.Context, l *sollink.Link) (sollink.Env, error) {
	if l == nil {
		return sollink.Env{}, errors.New("Raygent is not connected to Sol on this device")
	}
	l.Refresh()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	env, ok := l.Env(ctx)
	if !ok {
		return env, errors.New("Sol did not answer in 15 seconds")
	}
	return env, nil
}
