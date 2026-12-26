package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/sollink"
)

// SolActions is the owner's Sol: the actions of their apps, as typed tools.
type SolActions interface {
	Search(ctx context.Context, query string, limit int) ([]sollink.ActionInfo, error)
	Call(ctx context.Context, action string, args json.RawMessage, person string, wait time.Duration) (json.RawMessage, error)
}

// solActionsTool finds actions of the owner's Sol apps.
type solActionsTool struct{ cfg Config }

func (t *solActionsTool) Def() llm.Tool {
	return llm.Tool{
		Name: "sol_actions",
		Description: "Search the actions of the owner's Sol apps (messages, files, passwords, calendar and more). " +
			"Returns each action's name, what it does and its input schema; then call it with sol_call. " +
			"An app's name alone lists all its actions.",
		Parameters: schema(map[string]any{"query": str("Words to find, or an app name, e.g. \"raychat send\" or \"files\"")}, "query"),
	}
}

func (t *solActionsTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a struct {
		Query string `json:"query"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	return &Prepared{
		Rule: rules.Call{Tool: "sol", Cmd: []string{"actions"}},
		Run: func(ctx context.Context) Result {
			found, err := t.cfg.Sol.Search(ctx, a.Query, 25)
			if err != nil {
				return errorf("searching Sol actions: %v", err)
			}
			if len(found) == 0 {
				return Result{Output: "No Sol action matches. Try fewer words, or an app name."}
			}
			b, _ := json.MarshalIndent(found, "", " ")
			return Result{Output: string(b)}
		},
	}, nil
}

// solCallTool runs one action of the owner's Sol apps.
type solCallTool struct{ cfg Config }

func (t *solCallTool) Def() llm.Tool {
	return llm.Tool{
		Name: "sol_call",
		Description: "Run an action of the owner's Sol apps, with arguments that follow its input schema (find it with sol_actions). " +
			"Some actions ask the owner first: the call then waits for their answer in the Sol inbox.",
		Parameters: schema(map[string]any{
			"action": str("Full action name, e.g. raychat.send"),
			"args":   map[string]any{"type": "object", "description": "Arguments, as the action's input schema says"},
			"person": str("A contact's person id, to call their app instead of the owner's (optional)"),
		}, "action"),
	}
}

func (t *solCallTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct {
		Action string          `json:"action"`
		Args   json.RawMessage `json:"args"`
		Person string          `json:"person"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if !strings.Contains(a.Action, ".") {
		return nil, errors.New("action must be app.action, e.g. raychat.send")
	}
	if a.Person == "" {
		if err := plannerDates(s, a.Action, &a.Args); err != nil {
			return nil, err
		}
	}
	if a.Person == "" && SolEffect([]string{"do", a.Action}) != EffectRead {
		if err := t.cfg.checkSolFiles(a.Action, a.Args); err != nil {
			return nil, err
		}
	}
	cmd := []string{"do", a.Action}
	if a.Person != "" {
		cmd = append(cmd, "--person", a.Person)
	}
	return &Prepared{
		// To the rules this is `sol do <action>`, so rules written for sol apply to it.
		Rule: rules.Call{Tool: "sol", Cmd: cmd},
		Run: func(ctx context.Context) Result {
			out, err := t.cfg.Sol.Call(ctx, a.Action, a.Args, a.Person, 10*time.Minute)
			if err != nil {
				return errorf("%s: %v", a.Action, err)
			}
			if len(out) == 0 || string(out) == "null" {
				return Result{Output: fmt.Sprintf("%s: done", a.Action)}
			}
			var v any
			if json.Unmarshal(out, &v) == nil {
				if b, err := json.MarshalIndent(v, "", " "); err == nil {
					return Result{Output: string(b)}
				}
			}
			return Result{Output: string(out)}
		},
	}, nil
}
