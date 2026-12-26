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
	m := s.info.ProjectAccess
	label := AccessLabels[m]
	if m == "" {
		label = "Project rules"
	}
	return AccessState{
		Project: s.info.ID, Root: s.info.Project, RootKind: "project", Node: s.a.node,
		Network: s.info.ProjectNetwork == "pasta", Mode: m, Label: label, Default: m == "", Available: true,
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
	// Never widen an in-flight request or reuse an old confirmation.
	if s.task != nil {
		s.task.cancel(ErrCanceled)
		clear(s.task.pending)
	}
	if set == AccessOff || set.rank() < before.Mode.rank() || before.Default && set != AccessFull {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if p.StopTask(stop, string(id), s.info.Project) != nil {
			return AccessState{}, errors.New("project level saved, container stop unconfirmed. Check this runner and retry revocation")
		}
	}
	return s.projectAccessLocked(), nil
}
