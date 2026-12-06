package main

import (
	"context"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/solapp"
)

// newCore builds the agent the Sol app serves, and the node-local facts for raygent.status.
//
// WIRING POINT: until internal/core has an implementation this returns a scripted DEMO core
// (internal/fakecore) and says so to the person in the UI. To wire the real core, replace the
// body of this function with the real constructor and status, e.g.
//
//	c, err := core.New(ctx, paths)               // the real core.Core
//	return c, realStatus(c), err                 // model configured? sandbox.Runner.Status()
//
// Nothing else in cmd/raygent or internal/solapp changes.
func newCore(_ context.Context, node string) (core.Core, func(context.Context) solapp.Status, error) {
	c := fakecore.New(node, fakecore.Options{Delay: 40_000_000}) // 40ms between streamed pieces
	return c, func(context.Context) solapp.Status {
		return solapp.Status{Note: "Demo core: scripted answers, not the real agent. The real core is not wired in yet."}
	}, nil
}
