package tools

import (
	"context"
	"errors"
	"strings"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
)

// delegateTool starts a child session on another node (spec section 3).
type delegateTool struct{ fn DelegateFunc }

func (t *delegateTool) Def() llm.Tool {
	return llm.Tool{
		Name:        "delegate",
		Description: "Run a prompt as a child session on another node and return its answer.",
		Parameters: schema(map[string]any{
			"node":   str("Target node"),
			"prompt": str("Complete task for the child"),
		}, "node", "prompt"),
	}
}

func (t *delegateTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct {
		Node   string `json:"node"`
		Prompt string `json:"prompt"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Node) == "" || strings.TrimSpace(a.Prompt) == "" {
		return nil, errors.New("node and prompt are required")
	}
	return &Prepared{
		Rule: rules.Call{Tool: "delegate", Node: a.Node},
		Run: func(ctx context.Context) Result {
			// Taint is read when the call runs, not when it was prepared, so a
			// sibling call that tainted the session first is accounted for.
			r, err := t.fn(ctx, DelegateRequest{Parent: s.ID, Node: a.Node, Prompt: a.Prompt, Tainted: s.tainted()})
			if err != nil {
				return errorf("delegate to %s: %v", a.Node, err)
			}
			res := Result{Output: r.Answer, Taints: r.Tainted}
			if r.Tainted {
				res.TaintReason = "the answer of a tainted child session on " + a.Node
			}
			return res
		},
	}, nil
}
