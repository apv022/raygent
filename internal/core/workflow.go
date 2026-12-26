package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/runner"
)

// DraftWorkflow is a direct owner command. No model, script replay, or
// inferred permission. Only the final completed exchange is eligible.
func (a *Agent) DraftWorkflow(ctx context.Context, id SessionID) (string, error) {
	s, err := a.owned(id)
	if err != nil {
		return "", err
	}
	check := func() error {
		if s.task != nil || s.info.State != StateIdle || s.info.Tainted || s.info.Archived || s.info.Origin != OriginClient || s.info.Mode != ModeChat {
			return errors.New("use a completed, trusted owner chat")
		}
		if !slices.Contains(s.info.Grants, "run") || !slices.Contains(s.info.Grants, "skills") || a.toolCfg.Skills == nil {
			return errors.New("this chat needs existing Workbox and Skills permissions")
		}
		rs := rules.Session{Origin: string(s.info.Origin), Node: a.node}
		if a.decider.Decide(rules.Call{Tool: "shell"}, rs).Action != rules.Allow {
			return errors.New("current rules do not allow a Workbox test without further approval")
		}
		return nil
	}
	s.mu.Lock()
	if err := check(); err != nil {
		s.mu.Unlock()
		return "", err
	}
	n := len(s.events)
	draft, err := workflow(s.events)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	box, ok := a.toolCfg.Runner.(*runner.Podman)
	if !ok || box == nil {
		return "", errors.New("an offline Podman Workbox is required")
	}
	got, err := box.CheckRecipe(ctx, draft.Steps)
	if err != nil {
		return "", err
	}
	if got != draft.ExampleOutput {
		return "", errors.New("synthetic Workbox result did not match the recipe")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := check(); err != nil {
		return "", err
	}
	if n != len(s.events) || ctx.Err() != nil {
		return "", errors.New("chat changed or test cancelled. Try again")
	}
	draft.Session = string(id)
	draft.Body += fmt.Sprintf("\nOffline Workbox test passed: %q → %q.\nPermissions for reuse: Skills only. Text in, text out. No files, network or commands.", draft.ExampleInput, got)
	saved, err := a.toolCfg.Skills.SaveDraft(draft)
	return saved.Name, err
}

func workflow(events []Event) (learn.Draft, error) {
	var result *Event
	done := false
	invalid := errors.New("finish a successful Workbox text conversion first. Put one input in double quotes and print only the converted text")
	for i := len(events) - 1; i >= 0; i-- {
		e := &events[i]
		switch e.Type {
		case EvError, EvToolDenied, EvWaiting:
			return learn.Draft{}, invalid
		case EvDone:
			if done || result != nil {
				return learn.Draft{}, invalid
			}
			done = true
		case EvToolResult:
			r := e.Result
			if !done || r == nil || r.IsError || r.Interrupted || r.Truncated || e.Call == nil {
				return learn.Draft{}, invalid
			}
			if result == nil && (e.Call.Tool == "shell" || e.Call.Tool == "run") {
				result = e
			}
		case EvUser:
			parts := strings.Split(e.Text, `"`)
			if len(parts) != 3 || result == nil || !strings.HasSuffix(result.Result.Output, "\n[exit 0]") {
				return learn.Draft{}, invalid
			}
			d, err := learn.MatchRecipe(parts[1], strings.TrimSuffix(result.Result.Output, "\n[exit 0]"))
			if err != nil {
				return learn.Draft{}, err
			}
			d.Body = fmt.Sprintf("Apply to a text label: %s. Matched the quoted input at #%d to successful Workbox output #%d. Review the inferred steps before approval.", strings.Join(d.Steps, " → "), e.Seq, result.Seq)
			return d, nil
		}
	}
	return learn.Draft{}, invalid
}
