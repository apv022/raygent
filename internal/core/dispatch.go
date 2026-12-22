package core

import (
	"context"
	"errors"
	"strings"
)

// Dispatch is present only on owner-reviewed, same-runner Chat handoffs.
// Approval pins both the directory and the sandbox network policy.
type Dispatch struct {
	Chat     SessionID `json:"chat"`
	Identity string    `json:"identity"`
	Network  string    `json:"network"`
}

type approvedProjects interface {
	projectSandbox
	StopTask(context.Context, string, string) error
	BindApproved(context.Context, string, string, string, string) (string, error)
}

// A request retry has already been resolved by reserveStart. Serialize distinct
// approvals with deletion of this Chat, without blocking its inference loop.
func (a *Agent) admitDispatch(n NewSession) (func(), error) {
	d := n.Dispatch
	if d.Chat == "" || d.Identity == "" || (d.Network != "none" && d.Network != "pasta") ||
		n.Origin != OriginClient || n.Parent != "" || n.Mode != ModeCoder || n.Project == "" ||
		n.RequestID == "" || len(n.Grants) != 0 || !n.Tainted || len(n.Prompt) > 8192 || strings.TrimSpace(n.Prompt) == "" {
		return nil, errors.New("review a named task and an existing project on this Chat's runner")
	}
	p, err := a.owned(d.Chat)
	if err != nil {
		return nil, err
	}
	p.dispatchMu.Lock()
	if current, e := a.get(d.Chat); e != nil || current != p {
		p.dispatchMu.Unlock()
		return nil, errors.New("Chat no longer available")
	}
	info := p.snapshot()
	if info.Mode != ModeChat || info.Parent != "" || info.Origin != OriginClient || info.Archived || a.linkedCoder(d.Chat) != nil {
		p.dispatchMu.Unlock()
		return nil, errors.New("choose an active owner Chat without a linked Coder")
	}
	return p.dispatchMu.Unlock, nil
}

func (a *Agent) linkedCoder(id SessionID) *SessionInfo {
	a.mu.Lock()
	child := a.linked[id]
	a.mu.Unlock()
	if child == nil {
		return nil
	}
	info := child.snapshot()
	return &info
}

// Project output, titles, paths and errors are untrusted. Only a fixed
// lifecycle value goes back into the parent model context, once per request.
func (a *Agent) coderReceipt(id SessionID) string {
	if child := a.linkedCoder(id); child != nil {
		switch child.CoderStatus {
		case "running", "completed", "cancelled", "failed", "confirming", "interrupted":
			return "\nLinked Coder session status: " + child.CoderStatus + ". This reports execution only. Open Coder to review changes and tests.\n"
		}
	}
	return ""
}

func (s *session) coderFinished(success, cancelled bool) {
	if s.info.ChatParent == "" {
		return
	}
	switch {
	case success:
		s.info.CoderStatus = "completed"
	case cancelled:
		s.info.CoderStatus = "cancelled"
	default:
		s.info.CoderStatus = "failed"
	}
}
