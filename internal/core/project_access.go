package core

import (
	"context"
	"errors"
	"time"

	"github.com/apv022/raygent/internal/runner"
)

// Reuse the owner access endpoint, with a distinct RPC so an older runner
// can never mistake a project change for a runner-wide Chat setting.
type projectAccessKey struct{}

func WithProjectAccess(ctx context.Context, id SessionID) context.Context {
	return context.WithValue(ctx, projectAccessKey{}, id)
}
func AccessProject(ctx context.Context) SessionID {
	id, _ := ctx.Value(projectAccessKey{}).(SessionID)
	return id
}

func (s *session) projectAccessLocked() AccessState {
	// A task without a choice runs at Full Access: the project folder is its whole world.
	m := s.modeLocked()
	return AccessState{
		Project: s.info.ID, Root: s.info.Project, RootKind: "project", Node: s.a.node,
		Network: s.info.ProjectNetwork == "pasta", Mode: m, Label: AccessLabels[m], Default: s.info.ProjectAccess == "", Available: true,
		Always:   s.a.approvals.list(s.placeLocked()),
		Revision: s.a.accessID + "/" + string(s.info.ID) + "/" + s.projectRev,
	}
}

func (a *Agent) projectAccess(ctx context.Context, set AccessMode) (AccessState, error) {
	id := AccessProject(ctx)
	s, e := a.owned(id)
	p, ok := a.toolCfg.Sandbox.(*runner.Projects)
	if e != nil || !ok {
		return AccessState{}, errors.New("select a dedicated project on this runner")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleting || s.info.Archived || s.info.Mode != ModeCoder || s.info.Origin != OriginClient || s.info.Project == "" || p.Check(string(id), s.info.Project) != nil {
		return AccessState{}, errors.New("project unavailable or changed")
	}
	before := s.projectAccessLocked()
	if set == "" {
		return before, nil
	}
	if AccessRevision(ctx) != before.Revision {
		return AccessState{}, errors.New("reopen project access to verify this task and runner")
	}
	rev := randomHex(12)
	if err := a.writeEntry(s, entry{Type: "project_access", Text: string(set), RequestID: rev}); err != nil {
		return AccessState{}, err
	}
	s.info.ProjectAccess, s.projectRev = set, rev
	narrowed := set == AccessOff || set.rank() < before.Mode.rank()
	if set == AccessOff {
		if err := a.approvals.drop(s.placeLocked()); err != nil {
			a.log.Error("standing approvals not cleared", "err", err)
		}
	}
	// Widening applies from the next call and answers an open prompt. Narrowing ends the task,
	// because its container may hold work started under the wider level.
	s.accessChangedLocked(narrowed)
	if narrowed {
		if s.task != nil {
			s.task.cancel(ErrCanceled)
		}
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_ = a.stopProcesses(stop, id, "stopped because access was narrowed")
		if p.StopTask(stop, string(id), s.info.Project) != nil {
			return AccessState{}, errors.New("project level saved, container stop unconfirmed. Check this runner and retry revocation")
		}
	}
	return s.projectAccessLocked(), nil
}
