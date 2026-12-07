package main

import (
	"context"
	"log"
	"os"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/solapp"
)

// newCore builds the real agent the app serves, and the node-local facts for raygent.status.
// Flags come from the environment (RAYGENT_DEV_UNSANDBOXED=1, RAYGENT_AUTO=1) or extraArgs.
// When the agent cannot start (no model configured yet), the UI still opens, on a scripted
// demo core, with a banner that says what to fix.
func newCore(_ context.Context, paths config.Paths, extraArgs ...string) (core.Core, func(context.Context) solapp.Status, error) {
	o := cli.CoreOptions{Paths: paths, Log: os.Stderr}
	o.ParseFlags(extraArgs)
	b, err := cli.BuildCore(o)
	if err != nil {
		log.Printf("agent not started: %v", err)
		note := "Not configured yet: " + err.Error() + ". You are looking at a scripted demo."
		c := fakecore.New(paths.Node, fakecore.Options{Delay: 40_000_000})
		return c, func(context.Context) solapp.Status { return solapp.Status{Note: note} }, nil
	}
	return b.Agent, func(context.Context) solapp.Status {
		st := solapp.Status{ModelConfigured: true, Model: b.Model, Sandbox: b.Sandbox}
		switch {
		case b.Shell && b.Auto:
			st.Note = "Auto mode, shell without a sandbox: keep Raygent in its container."
		case b.Shell:
			st.Note = "Shell runs without a sandbox: keep Raygent in its container."
		case b.Auto:
			st.Note = "Auto mode: confirmations are allowed without asking."
		}
		return st
	}, nil
}
