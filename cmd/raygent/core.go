package main

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/solapp"
)

// hotCore is the agent the app serves. Until a model is set up it is a scripted demo with a
// banner that says so; saving a model (raygent.setup) builds the real agent and swaps it in,
// with no restart. Sessions live on disk, so the new agent sees the old ones.
type hotCore struct {
	paths config.Paths
	args  []string

	mu    sync.RWMutex
	c     core.Core
	built *cli.BuiltCore
	err   error
}

// newCore builds the app's agent. Flags come from the environment (RAYGENT_DEV_UNSANDBOXED=1,
// RAYGENT_AUTO=1) or extraArgs.
func newCore(_ context.Context, paths config.Paths, extraArgs ...string) (*hotCore, func(context.Context) solapp.Status, error) {
	h := &hotCore{paths: paths, args: extraArgs}
	h.rebuild()
	return h, h.Status, nil
}

func (h *hotCore) rebuild() error {
	o := cli.CoreOptions{Paths: h.paths, Log: os.Stderr}
	o.ParseFlags(h.args)
	b, err := cli.BuildCore(o)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		log.Printf("agent not started: %v", err)
		h.err = err
		if h.c == nil {
			h.c = fakecore.New(h.paths.Node, fakecore.Options{Delay: 40_000_000})
		}
		return err
	}
	if h.built != nil {
		_ = h.built.Agent.Close()
	}
	h.c, h.built, h.err = b.Agent, b, nil
	return nil
}

func (h *hotCore) Setup(_ context.Context, s solapp.Setup) error {
	if err := cli.SetupModel(h.paths, s.BaseURL, s.Model, s.Key); err != nil {
		return err
	}
	return h.rebuild()
}

func (h *hotCore) Status(context.Context) solapp.Status {
	h.mu.RLock()
	defer h.mu.RUnlock()
	b := h.built
	if b == nil {
		note := "No model set up yet. Until there is one, this is a scripted demo."
		if h.err != nil && !strings.Contains(h.err.Error(), "[models.main]") {
			note = "The agent could not start: " + h.err.Error() + ". Until it does, this is a scripted demo."
		}
		return solapp.Status{Note: note}
	}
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
}

func (h *hotCore) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.built != nil {
		return h.built.Agent.Close()
	}
	return nil
}

func (h *hotCore) cur() core.Core { h.mu.RLock(); defer h.mu.RUnlock(); return h.c }

func (h *hotCore) Node() string { return h.cur().Node() }
func (h *hotCore) Start(ctx context.Context, s core.NewSession) (core.SessionInfo, error) {
	return h.cur().Start(ctx, s)
}
func (h *hotCore) Prompt(ctx context.Context, id core.SessionID, text string) error {
	return h.cur().Prompt(ctx, id, text)
}
func (h *hotCore) Cancel(ctx context.Context, id core.SessionID) error {
	return h.cur().Cancel(ctx, id)
}
func (h *hotCore) Confirm(ctx context.Context, id core.SessionID, confirmID string, a core.Answer) error {
	return h.cur().Confirm(ctx, id, confirmID, a)
}
func (h *hotCore) Sessions(ctx context.Context) ([]core.SessionInfo, error) {
	return h.cur().Sessions(ctx)
}
func (h *hotCore) Session(ctx context.Context, id core.SessionID) (core.SessionInfo, error) {
	return h.cur().Session(ctx, id)
}
func (h *hotCore) Events(ctx context.Context, id core.SessionID, after int64) (<-chan core.Event, error) {
	return h.cur().Events(ctx, id, after)
}
func (h *hotCore) Wait(ctx context.Context, id core.SessionID) (string, error) {
	return h.cur().Wait(ctx, id)
}

// Learning: memory and skills of the real agent (nil-safe until a model is set up).

func (h *hotCore) learner() *cli.BuiltCore {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.built
}

func (h *hotCore) List() ([]learn.Skill, []learn.Memory) {
	if b := h.learner(); b != nil {
		return b.Learner.List()
	}
	return nil, nil
}

func (h *hotCore) Act(name, action string) error {
	if b := h.learner(); b != nil {
		return b.Learner.Act(name, action)
	}
	return errNoModel
}

func (h *hotCore) Forget(name string) error {
	if b := h.learner(); b != nil {
		return b.Learner.Forget(name)
	}
	return errNoModel
}

func (h *hotCore) Draft(ctx context.Context, id core.SessionID) (string, error) {
	b := h.learner()
	if b == nil {
		return "", errNoModel
	}
	t, err := b.Agent.Transcript(ctx, id)
	if err != nil {
		return "", err
	}
	return b.Learner.Draft(ctx, t)
}

var errNoModel = errors.New("set up a model first")
